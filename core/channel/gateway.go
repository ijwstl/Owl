package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// EventKindMessage identifies inbound chat messages and slash commands.
	EventKindMessage = "message"

	// EventKindApprovalAction identifies interactive approval card button callbacks.
	EventKindApprovalAction = "approval_action"

	// OutboundEventCommandReply is emitted for direct replies to slash commands.
	OutboundEventCommandReply = "command_reply"

	// OutboundEventApprovalUpdated is fanned out when an approval is approved, rejected, or cancelled.
	OutboundEventApprovalUpdated = "approval_updated"

	adapterStopTimeout = 5 * time.Second
)

// GatewayDeps bundles all core microkernel dependencies wired into the Unified Channel Gateway.
type GatewayDeps struct {
	DB          *storage.DB
	Scheduler   *session.Scheduler
	Store       *session.Store
	WsMgr       *workspace.Manager
	ApprovalMgr *approval.Manager
	JobMgr      *jobs.Manager
	CfgMgr      *config.Manager
	Bus         *session.EventBus
	LogMgr      *logging.Manager
}

// ApprovalActionPayload is decoded from ChannelEvent.Payload when Kind == "approval_action".
type ApprovalActionPayload struct {
	ApprovalID   string `json:"approval_id"`
	Approved     bool   `json:"approved"`
	AllowSession bool   `json:"allow_session,omitempty"`
	RejectReason string `json:"reject_reason,omitempty"`
}

// CommandReplyPayload carries optional structured metadata for slash command replies (such as /export or interactive buttons).
type CommandReplyPayload struct {
	SessionID     string            `json:"session_id,omitempty"`
	ExportFormat  string            `json:"export_format,omitempty"`
	ExportContent string            `json:"export_content,omitempty"`
	Buttons       [][]CommandButton `json:"buttons,omitempty"`
}

// SyncEventPayload carries structured session event metadata on fanned-out OutboundMessages,
// including source_channel so Desktop UI and IM adapters can display origin badges.
type SyncEventPayload struct {
	EventID       string          `json:"event_id,omitempty"`
	Seq           int64           `json:"seq,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	SourceChannel string          `json:"source_channel,omitempty"`
	CreatedAt     int64           `json:"created_at,omitempty"`
	EventPayload  json.RawMessage `json:"event_payload,omitempty"`
}

// Gateway unifies Desktop UI (channel:desktop) and remote IM ChannelAdapters,
// routing slash commands, managing channel-to-session bindings, enforcing cross-channel
// operator verification on approvals, and fanning out real-time bidirectional session sync.
type Gateway struct {
	bindings    *BindingStore
	router      *CommandRouter
	scheduler   *session.Scheduler
	store       *session.Store
	wsMgr       *workspace.Manager
	approvalMgr *approval.Manager
	jobMgr      *jobs.Manager
	cfgMgr      *config.Manager
	bus         *session.EventBus
	logMgr      *logging.Manager

	ctx    context.Context
	cancel context.CancelFunc

	busUnsub sdk.DisposeFunc

	mu       sync.RWMutex
	closed   bool
	adapters map[string]sdk.ChannelAdapter
	policies map[string]sdk.ChannelPolicy
	displays map[string]sdk.ChannelDisplayOptions

	deduper *eventDeduper
	routes  *routeContextCache
	streams *streamTracker

	closeOnce sync.Once
}

// NewGateway constructs a Unified Channel Gateway and subscribes to EventBus for real-time fan-out.
func NewGateway(deps GatewayDeps) *Gateway {
	store := deps.Store
	if store == nil && deps.Scheduler != nil {
		store = deps.Scheduler.Store()
	}
	bus := deps.Bus
	if bus == nil && deps.Scheduler != nil {
		bus = deps.Scheduler.Bus()
	}

	bindings := NewBindingStore(deps.DB)
	ctx, cancel := context.WithCancel(context.Background())

	g := &Gateway{
		bindings:    bindings,
		scheduler:   deps.Scheduler,
		store:       store,
		wsMgr:       deps.WsMgr,
		approvalMgr: deps.ApprovalMgr,
		jobMgr:      deps.JobMgr,
		cfgMgr:      deps.CfgMgr,
		bus:         bus,
		logMgr:      deps.LogMgr,
		ctx:         ctx,
		cancel:      cancel,
		adapters:    make(map[string]sdk.ChannelAdapter),
		policies:    make(map[string]sdk.ChannelPolicy),
		displays:    make(map[string]sdk.ChannelDisplayOptions),
		deduper:     newEventDeduper(defaultDeduperCapacity),
		routes:      newRouteContextCache(defaultRouteCacheCapacity),
		streams:     newStreamTracker(),
	}

	g.router = NewCommandRouter(CommandRouterDeps{
		Bindings:       bindings,
		Scheduler:      deps.Scheduler,
		Store:          store,
		WsMgr:          deps.WsMgr,
		ApprovalMgr:    deps.ApprovalMgr,
		JobMgr:         deps.JobMgr,
		CfgMgr:         deps.CfgMgr,
		VerifyOperator: g.verifyOperatorFor,
	})

	if bus != nil {
		g.busUnsub = bus.Subscribe("", g.onBusEvent)
	}

	return g
}

// SetChannelPolicy installs or updates the host-enforced ACL policy for channelID.
func (g *Gateway) SetChannelPolicy(channelID string, policy sdk.ChannelPolicy) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return
	}
	g.mu.Lock()
	g.policies[channelID] = policy
	g.mu.Unlock()
}

// SetChannelDisplay installs or updates outbound rendering options for channelID.
func (g *Gateway) SetChannelDisplay(channelID string, display sdk.ChannelDisplayOptions) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return
	}
	g.mu.Lock()
	g.displays[channelID] = display
	g.mu.Unlock()
}

// ClearChannelRuntime removes cached policy, display, and route metadata for channelID.
func (g *Gateway) ClearChannelRuntime(channelID string) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		return
	}
	g.mu.Lock()
	delete(g.policies, channelID)
	delete(g.displays, channelID)
	g.mu.Unlock()
	if g.routes != nil {
		g.routes.DeleteChannel(channelID)
	}
}

func (g *Gateway) policyFor(channelID string) (sdk.ChannelPolicy, bool) {
	g.mu.RLock()
	p, ok := g.policies[strings.TrimSpace(channelID)]
	g.mu.RUnlock()
	return p, ok
}

func (g *Gateway) displayFor(channelID string) sdk.ChannelDisplayOptions {
	g.mu.RLock()
	d := g.displays[strings.TrimSpace(channelID)]
	g.mu.RUnlock()
	return d
}

// Bindings returns the underlying channel BindingStore.
func (g *Gateway) Bindings() *BindingStore { return g.bindings }

// Router returns the built-in slash CommandRouter.
func (g *Gateway) Router() *CommandRouter { return g.router }

// BindChannel upserts a persistent binding from (channelID, externalChatID) to sessionID.
func (g *Gateway) BindChannel(ctx context.Context, channelID, externalChatID, sessionID, ownerUserID string) error {
	if g.bindings == nil {
		return errors.New("channel: binding store is not initialized")
	}
	return g.bindings.Upsert(ctx, Binding{
		ChannelID:          channelID,
		ExternalChatID:     externalChatID,
		SessionID:          sessionID,
		OwnerChannelUserID: ownerUserID,
	})
}

// Adapter returns the registered ChannelAdapter for channelID, if present.
func (g *Gateway) Adapter(channelID string) (sdk.ChannelAdapter, bool) {
	channelID = strings.TrimSpace(channelID)
	g.mu.RLock()
	adapter, ok := g.adapters[channelID]
	g.mu.RUnlock()
	return adapter, ok
}

// RegisterAdapter registers and starts adapter, wiring inbound channel callbacks into HandleEvent.
// The returned sdk.DisposeFunc cleanly and idempotently unregisters and stops adapter.
func (g *Gateway) RegisterAdapter(ctx context.Context, adapter sdk.ChannelAdapter) (sdk.DisposeFunc, error) {
	if adapter == nil {
		return nil, errors.New("channel: adapter must not be nil")
	}
	id := strings.TrimSpace(adapter.ID())
	if id == "" {
		return nil, errors.New("channel: adapter ID must not be empty")
	}
	if ctx == nil {
		ctx = g.ctx
	}

	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, errors.New("channel: gateway is closed")
	}
	if _, exists := g.adapters[id]; exists {
		g.mu.Unlock()
		return nil, fmt.Errorf("channel: adapter %q is already registered", id)
	}
	g.adapters[id] = adapter
	g.mu.Unlock()

	onEvent := func(evt sdk.ChannelEvent) {
		if strings.TrimSpace(evt.ChannelID) == "" {
			evt.ChannelID = id
		}
		if err := g.HandleEvent(g.ctx, evt); err != nil {
			g.logger(g.ctx).Warn("failed to handle channel event",
				slog.String("channel_id", evt.ChannelID),
				slog.String("external_chat_id", evt.ExternalChatID),
				slog.String("kind", evt.Kind),
				slog.String("error", err.Error()),
			)
		}
	}

	if err := adapter.Start(ctx, onEvent); err != nil {
		g.mu.Lock()
		if g.adapters[id] == adapter {
			delete(g.adapters, id)
		}
		g.mu.Unlock()
		return nil, fmt.Errorf("channel: start adapter %q: %w", id, err)
	}

	var disposeOnce sync.Once
	dispose := func() error {
		var stopErr error
		disposeOnce.Do(func() {
			var shouldStop bool
			g.mu.Lock()
			if cur, ok := g.adapters[id]; ok && cur == adapter {
				delete(g.adapters, id)
				shouldStop = true
			}
			g.mu.Unlock()

			if shouldStop {
				stopCtx, cancel := context.WithTimeout(context.Background(), adapterStopTimeout)
				defer cancel()
				stopErr = adapter.Stop(stopCtx)
			}
		})
		return stopErr
	}

	return dispose, nil
}

// HandleEvent processes an inbound message, slash command, or interactive approval action
// from any channel (Desktop UI or IM).
func (g *Gateway) HandleEvent(ctx context.Context, evt sdk.ChannelEvent) error {
	if ctx == nil {
		ctx = g.ctx
	}

	channelID, externalChatID := normalizeChatTarget(evt.ChannelID, evt.ExternalChatID)
	evt.ChannelID = channelID
	evt.ExternalChatID = externalChatID
	evt.SenderID = strings.TrimSpace(evt.SenderID)

	kind := strings.TrimSpace(evt.Kind)
	switch kind {
	case "", EventKindMessage:
		return g.handleMessageEvent(ctx, evt)
	case EventKindApprovalAction:
		return g.handleApprovalActionEvent(ctx, evt)
	default:
		return fmt.Errorf("channel: unsupported event kind %q", kind)
	}
}

func (g *Gateway) handleMessageEvent(ctx context.Context, evt sdk.ChannelEvent) error {
	// Idempotent deduplication for retried WebSocket / long-polling deliveries.
	if g.deduper != nil && g.deduper.SeenOrAdd(evt.ChannelID, evt.EventID) {
		return nil
	}

	// Remember platform routing metadata so replies, streams, and approvals anchor cleanly.
	if g.routes != nil && evt.ChannelID != session.DefaultChannelDesktop {
		g.routes.Put(evt.ChannelID, evt.ExternalChatID, routeContext{
			MessageID: strings.TrimSpace(evt.MessageID),
			ChatType:  strings.TrimSpace(evt.ChatType),
			ThreadID:  strings.TrimSpace(evt.ThreadID),
			Metadata:  evt.Metadata,
			UpdatedAt: time.Now().UnixMilli(),
		})
	}

	// Enforce unified host-side ACL & group mention gating for IM channels.
	if policy, hasPolicy := g.policyFor(evt.ChannelID); hasPolicy {
		decision := EvaluateAccess(policy, evt)
		if !decision.Allowed {
			if !decision.SilentIgnore && decision.DenyMessage != "" {
				if adapter, ok := g.Adapter(evt.ChannelID); ok && adapter != nil {
					_ = adapter.SendMessage(ctx, sdk.OutboundMessage{
						ChannelID:        evt.ChannelID,
						ExternalChatID:   evt.ExternalChatID,
						ChatType:         evt.ChatType,
						ThreadID:         evt.ThreadID,
						ReplyToMessageID: evt.MessageID,
						EventType:        OutboundEventCommandReply,
						Text:             decision.DenyMessage,
						Metadata:         evt.Metadata,
					})
				}
			}
			return nil
		}
	}

	if g.router != nil {
		res, err := g.router.Handle(ctx, evt)
		if res.Handled {
			if res.BindingChanged && g.bus != nil && evt.ChannelID != session.DefaultChannelDesktop {
				g.bus.Publish(session.BusEvent{
					Type: session.BusEventChannelUpdated,
					Payload: map[string]any{
						"key": NormalizeChannelKey(evt.ChannelID),
					},
				})
			}
			if res.ReplyText != "" {
				if sendErr := g.sendCommandReply(ctx, evt, res); sendErr != nil && err == nil {
					return sendErr
				}
			}
			return err
		}
		if err != nil {
			return err
		}
	}

	content := composeInboundMessageContent(evt.Text, evt.Attachments)
	if strings.TrimSpace(content) == "" {
		return errors.New("channel: message text must not be empty")
	}
	if g.scheduler == nil {
		return errors.New("channel: scheduler is not configured")
	}
	if g.store == nil {
		return errors.New("channel: session store is not configured")
	}
	if g.bindings == nil {
		return errors.New("channel: binding store is not configured")
	}

	sessionID, err := g.resolveOrCreateBoundSession(ctx, evt.ChannelID, evt.ExternalChatID, evt.SenderID)
	if err != nil {
		return err
	}

	return g.scheduler.SendMessage(ctx, session.SendMessageInput{
		SessionID:     sessionID,
		Content:       content,
		SourceChannel: evt.ChannelID,
	})
}

func composeInboundMessageContent(text string, attachments []sdk.ChannelAttachment) string {
	var parts []string
	for _, att := range attachments {
		p := strings.TrimSpace(att.Path)
		if p == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("[Attached File: %s]", p))
	}
	trimmed := strings.TrimSpace(text)
	if trimmed != "" {
		parts = append(parts, trimmed)
	} else if len(parts) > 0 {
		parts = append(parts, "请查看附件内容。")
	}
	return strings.Join(parts, "\n")
}

func (g *Gateway) resolveOrCreateBoundSession(ctx context.Context, channelID, externalChatID, senderID string) (string, error) {
	binding, err := g.bindings.Get(ctx, channelID, externalChatID)
	if err == nil {
		if _, sessErr := g.store.GetSession(ctx, binding.SessionID); sessErr == nil {
			return binding.SessionID, nil
		} else if !errors.Is(sessErr, sdk.ErrNotFound) {
			return "", sessErr
		}
		// Stale binding to a deleted session: recreate below.
	} else if !errors.Is(err, sdk.ErrNotFound) {
		return "", err
	}

	sess, err := g.store.CreateSession(ctx, session.CreateSessionInput{
		Mode: sdk.SessionModeChat,
	})
	if err != nil {
		return "", err
	}

	if err := g.bindings.Upsert(ctx, Binding{
		ChannelID:          channelID,
		ExternalChatID:     externalChatID,
		SessionID:          sess.ID,
		OwnerChannelUserID: senderID,
	}); err != nil {
		return "", err
	}
	if g.bus != nil {
		g.bus.Publish(session.BusEvent{
			Type: session.BusEventChannelUpdated,
			Payload: map[string]any{
				"key": NormalizeChannelKey(channelID),
			},
		})
	}

	return sess.ID, nil
}

func (g *Gateway) handleApprovalActionEvent(ctx context.Context, evt sdk.ChannelEvent) error {
	if g.scheduler == nil {
		return errors.New("channel: scheduler is not configured")
	}
	raw := bytes.TrimSpace(evt.Payload)
	if len(raw) == 0 {
		return errors.New("channel: empty approval_action payload")
	}

	var payload ApprovalActionPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("channel: decode approval_action payload: %w", err)
	}
	payload.ApprovalID = strings.TrimSpace(payload.ApprovalID)
	if payload.ApprovalID == "" {
		return errors.New("channel: approval_action payload missing approval_id")
	}

	_, err := g.scheduler.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      payload.ApprovalID,
		Approved:        payload.Approved,
		AllowSession:    payload.AllowSession,
		OperatorChannel: evt.ChannelID,
		OperatorID:      evt.SenderID,
		RejectReason:    payload.RejectReason,
	}, g.verifyOperatorFor(evt.ExternalChatID))
	return err
}

func (g *Gateway) verifyOperatorFor(externalChatID string) approval.OperatorVerifier {
	externalChatID = strings.TrimSpace(externalChatID)
	return func(ctx context.Context, channelID, operatorID string) (bool, error) {
		channelID = strings.TrimSpace(channelID)
		operatorID = strings.TrimSpace(operatorID)
		if channelID == "" || operatorID == "" {
			return false, nil
		}

		adapter, ok := g.Adapter(channelID)
		if !ok || adapter == nil {
			return false, nil
		}

		verified, err := adapter.VerifyOperator(ctx, operatorID)
		if err != nil || !verified {
			return false, err
		}

		if g.bindings != nil && externalChatID != "" {
			binding, err := g.bindings.Get(ctx, channelID, externalChatID)
			if err != nil {
				if errors.Is(err, sdk.ErrNotFound) {
					return true, nil
				}
				return false, err
			}
			ownerID := strings.TrimSpace(binding.OwnerChannelUserID)
			if ownerID != "" && ownerID != operatorID {
				return false, nil
			}
		}

		return true, nil
	}
}

func (g *Gateway) sendCommandReply(ctx context.Context, evt sdk.ChannelEvent, res CommandResult) error {
	adapter, ok := g.Adapter(evt.ChannelID)
	if !ok || adapter == nil {
		return nil
	}

	var payloadRaw json.RawMessage
	if res.SessionID != "" || res.ExportFormat != "" || res.ExportContent != "" || len(res.Buttons) > 0 {
		if encoded, err := json.Marshal(CommandReplyPayload{
			SessionID:     res.SessionID,
			ExportFormat:  res.ExportFormat,
			ExportContent: res.ExportContent,
			Buttons:       res.Buttons,
		}); err == nil {
			payloadRaw = json.RawMessage(encoded)
		}
	}

	return adapter.SendMessage(ctx, sdk.OutboundMessage{
		ChannelID:        evt.ChannelID,
		ExternalChatID:   evt.ExternalChatID,
		SessionID:        res.SessionID,
		ChatType:         evt.ChatType,
		ThreadID:         evt.ThreadID,
		ReplyToMessageID: evt.MessageID,
		EventType:        OutboundEventCommandReply,
		Text:             res.ReplyText,
		Metadata:         evt.Metadata,
		Payload:          payloadRaw,
	})
}

func (g *Gateway) onBusEvent(evt session.BusEvent) {
	if g.isClosed() || g.bindings == nil {
		return
	}

	switch evt.Type {
	case session.BusEventStreamDelta:
		g.fanOutStreamDelta(evt)
	case session.BusEventStatusChanged:
		g.fanOutStatusChanged(evt)
	case session.BusEventEventAppended:
		g.fanOutEventAppended(evt)
	case session.BusEventApprovalUpdated:
		g.fanOutApprovalUpdated(evt)
	}
}

func (g *Gateway) fanOutStreamDelta(evt session.BusEvent) {
	if g.streams == nil {
		return
	}
	delta, ok := extractStreamDelta(evt.Payload)
	if !ok || delta == nil {
		return
	}
	targetSessionID := strings.TrimSpace(delta.SessionID)
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(evt.SessionID)
	}
	if targetSessionID == "" || strings.TrimSpace(delta.RunID) == "" {
		return
	}

	bindings, err := g.bindings.ListForSession(g.ctx, targetSessionID)
	if err != nil || len(bindings) == 0 {
		return
	}

	type streamDelivery struct {
		streamer sdk.StreamingChannelAdapter
		chunk    sdk.ChannelStreamChunk
	}
	var deliveries []streamDelivery

	g.mu.RLock()
	for _, b := range bindings {
		if b.ChannelID == session.DefaultChannelDesktop {
			continue
		}
		adapter, exists := g.adapters[b.ChannelID]
		if !exists || adapter == nil {
			continue
		}
		streamer, ok := adapter.(sdk.StreamingChannelAdapter)
		if !ok {
			continue
		}
		display := g.displays[b.ChannelID]
		if !display.StreamingEnabled {
			continue
		}
		reasoningDelta := ""
		if display.ShowThinking {
			reasoningDelta = delta.ReasoningDelta
		}
		if delta.ContentDelta == "" && reasoningDelta == "" {
			continue
		}
		chunk, shouldSend := g.streams.Accumulate(
			b.ChannelID,
			b.ExternalChatID,
			targetSessionID,
			delta.RunID,
			delta.ContentDelta,
			reasoningDelta,
			defaultStreamThrottle,
		)
		if !shouldSend {
			continue
		}
		if g.routes != nil {
			if rc, ok := g.routes.Get(b.ChannelID, b.ExternalChatID); ok {
				chunk.ChatType = rc.ChatType
				chunk.ThreadID = rc.ThreadID
				chunk.ReplyToMessageID = rc.MessageID
				chunk.Metadata = rc.Metadata
			}
		}
		deliveries = append(deliveries, streamDelivery{streamer: streamer, chunk: chunk})
	}
	g.mu.RUnlock()

	for _, d := range deliveries {
		if err := d.streamer.SendStreamChunk(g.ctx, d.chunk); err != nil {
			g.logger(g.ctx).Debug("stream chunk delivery skipped or failed",
				slog.String("channel_id", d.chunk.ChannelID),
				slog.String("external_chat_id", d.chunk.ExternalChatID),
				slog.String("phase", d.chunk.Phase),
				slog.String("error", err.Error()),
			)
		}
	}
}

func (g *Gateway) fanOutStatusChanged(evt session.BusEvent) {
	sc, ok := extractStatusChanged(evt.Payload)
	if !ok || sc == nil {
		return
	}
	targetSessionID := strings.TrimSpace(sc.SessionID)
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(evt.SessionID)
	}
	if targetSessionID == "" {
		return
	}

	if sc.Status == sdk.SessionStatusRunning {
		bindings, err := g.bindings.ListForSession(g.ctx, targetSessionID)
		if err != nil || len(bindings) == 0 {
			return
		}
		type typingDelivery struct {
			typer  sdk.TypingChannelAdapter
			target sdk.ChannelTarget
		}
		var deliveries []typingDelivery
		g.mu.RLock()
		for _, b := range bindings {
			if b.ChannelID == session.DefaultChannelDesktop {
				continue
			}
			adapter, exists := g.adapters[b.ChannelID]
			if !exists || adapter == nil {
				continue
			}
			typer, ok := adapter.(sdk.TypingChannelAdapter)
			if !ok {
				continue
			}
			target := sdk.ChannelTarget{
				ChannelID:      b.ChannelID,
				ExternalChatID: b.ExternalChatID,
				SessionID:      targetSessionID,
			}
			if g.routes != nil {
				if rc, ok := g.routes.Get(b.ChannelID, b.ExternalChatID); ok {
					target.ChatType = rc.ChatType
					target.ThreadID = rc.ThreadID
					target.ReplyToMessageID = rc.MessageID
					target.Metadata = rc.Metadata
				}
			}
			deliveries = append(deliveries, typingDelivery{typer: typer, target: target})
		}
		g.mu.RUnlock()

		for _, d := range deliveries {
			_ = d.typer.SendTyping(g.ctx, d.target)
		}
		return
	}

	// Non-running status (idle/error/waiting_approval): close any dangling streams cleanly.
	if g.streams != nil {
		chunks := g.streams.FinishSession(targetSessionID)
		for _, ch := range chunks {
			adapter, ok := g.Adapter(ch.ChannelID)
			if !ok || adapter == nil {
				continue
			}
			streamer, ok := adapter.(sdk.StreamingChannelAdapter)
			if !ok {
				continue
			}
			if g.routes != nil {
				if rc, ok := g.routes.Get(ch.ChannelID, ch.ExternalChatID); ok {
					ch.ChatType = rc.ChatType
					ch.ThreadID = rc.ThreadID
					ch.ReplyToMessageID = rc.MessageID
					ch.Metadata = rc.Metadata
				}
			}
			_ = streamer.SendStreamChunk(g.ctx, ch)
		}
	}
}

func (g *Gateway) fanOutEventAppended(evt session.BusEvent) {
	se, ok := extractSessionEvent(evt.Payload)
	if !ok || se == nil {
		return
	}

	baseText, baseShouldFanOut := formatSessionEventText(se)
	var assistantPayload session.AssistantMessagePayload
	isAssistant := se.EventType == sdk.EventAssistantMessage
	if isAssistant {
		_ = json.Unmarshal(se.Payload, &assistantPayload)
	}
	isToolCall := se.EventType == sdk.EventToolCall
	isToolResult := se.EventType == sdk.EventToolResult

	if !baseShouldFanOut && !isToolCall && !isToolResult &&
		!(isAssistant && strings.TrimSpace(assistantPayload.Reasoning) != "") {
		return
	}

	targetSessionID := strings.TrimSpace(se.SessionID)
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(evt.SessionID)
	}
	if targetSessionID == "" {
		return
	}

	bindings, err := g.bindings.ListForSession(g.ctx, targetSessionID)
	if err != nil {
		g.logger(g.ctx).Warn("failed to list bindings for session event fan-out",
			slog.String("session_id", targetSessionID),
			slog.String("event_type", string(se.EventType)),
			slog.String("error", err.Error()),
		)
		return
	}
	if len(bindings) == 0 {
		return
	}

	payloadRaw, _ := json.Marshal(SyncEventPayload{
		EventID:       se.ID,
		Seq:           se.Seq,
		RunID:         se.RunID,
		SourceChannel: se.SourceChannel,
		CreatedAt:     se.CreatedAt,
		EventPayload:  se.Payload,
	})

	type delivery struct {
		adapter    sdk.ChannelAdapter
		streamer   sdk.StreamingChannelAdapter
		preEnd     *sdk.ChannelStreamChunk
		endChunk   *sdk.ChannelStreamChunk
		skipSend   bool
		msg        sdk.OutboundMessage
	}
	deliveries := make([]delivery, 0, len(bindings))

	g.mu.RLock()
	for _, b := range bindings {
		// Suppress echoing a remote IM user's own raw user_message back to the same IM channel,
		// while always delivering to Desktop UI and all other bound channels.
		if se.EventType == sdk.EventUserMessage &&
			b.ChannelID != session.DefaultChannelDesktop &&
			b.ChannelID == se.SourceChannel {
			continue
		}
		adapter, exists := g.adapters[b.ChannelID]
		if !exists || adapter == nil {
			continue
		}

		isDesktop := b.ChannelID == session.DefaultChannelDesktop
		if isDesktop && !baseShouldFanOut {
			continue
		}

		msgText := baseText
		var rc routeContext
		if g.routes != nil && !isDesktop {
			rc, _ = g.routes.Get(b.ChannelID, b.ExternalChatID)
		}

		var preEnd *sdk.ChannelStreamChunk
		var endChunk *sdk.ChannelStreamChunk
		var streamer sdk.StreamingChannelAdapter
		skipSend := false
		meta := cloneStringMap(rc.Metadata)

		if !isDesktop {
			display := g.displays[b.ChannelID]

			// 1. Tool calls: close any pre-tool streaming segment first, then emit summary if enabled.
			if isToolCall {
				if se.RunID != "" && g.streams != nil {
					if s, ok := adapter.(sdk.StreamingChannelAdapter); ok {
						if seg, had := g.streams.FinishSegment(b.ChannelID, b.ExternalChatID, se.RunID); had {
							seg.ChatType = rc.ChatType
							seg.ThreadID = rc.ThreadID
							seg.ReplyToMessageID = rc.MessageID
							seg.Metadata = cloneStringMap(rc.Metadata)
							streamer = s
							preEnd = &seg
						}
					}
				}
				if !display.ShowToolCalls {
					if preEnd != nil {
						deliveries = append(deliveries, delivery{
							adapter:  adapter,
							streamer: streamer,
							preEnd:   preEnd,
							skipSend: true,
						})
					}
					continue
				}
				toolText, ok := formatToolCallEventText(se, display.ToolCallMaxLength)
				if !ok {
					if preEnd != nil {
						deliveries = append(deliveries, delivery{
							adapter:  adapter,
							streamer: streamer,
							preEnd:   preEnd,
							skipSend: true,
						})
					}
					continue
				}
				msgText = toolText
			}

			// 2. Tool results: emit summary if enabled.
			if isToolResult {
				if !display.ShowToolResults {
					continue
				}
				resText, ok := formatToolResultEventText(se, display.ToolResultMaxLength)
				if !ok {
					continue
				}
				msgText = resText
			}

			// 3. Assistant message: honor ShowThinking (for both intermediate thinking turns and final answers).
			if isAssistant {
				reasoningText := ""
				if display.ShowThinking {
					reasoningText = strings.TrimSpace(assistantPayload.Reasoning)
				}
				contentText := strings.TrimSpace(assistantPayload.Content)

				// Intermediate assistant turn with reasoning only (no user-visible text yet, e.g. before tool calls).
				if contentText == "" {
					if reasoningText == "" {
						continue
					}
					if se.RunID != "" && g.streams != nil {
						if s, ok := adapter.(sdk.StreamingChannelAdapter); ok && display.StreamingEnabled {
							if seg, had := g.streams.FinishSegment(b.ChannelID, b.ExternalChatID, se.RunID); had {
								if strings.TrimSpace(seg.AccumulatedReasoning) == "" {
									seg.AccumulatedReasoning = reasoningText
								}
								seg.ChatType = rc.ChatType
								seg.ThreadID = rc.ThreadID
								seg.ReplyToMessageID = rc.MessageID
								seg.Metadata = cloneStringMap(rc.Metadata)
								deliveries = append(deliveries, delivery{
									adapter:  adapter,
									streamer: s,
									endChunk: &seg,
									skipSend: true,
								})
								continue
							}
						}
					}
					msgText = formatThinkingMarkdown(reasoningText, 1500)
				} else {
					if prefix := strings.TrimSpace(display.BotPrefix); prefix != "" {
						msgText = prefix + " " + contentText
					} else {
						msgText = contentText
					}
					if se.RunID != "" && g.streams != nil {
						if s, ok := adapter.(sdk.StreamingChannelAdapter); ok && display.StreamingEnabled {
							if finishedChunk, hadStream := g.streams.Finish(b.ChannelID, b.ExternalChatID, se.RunID, msgText, reasoningText); hadStream {
								finishedChunk.ChatType = rc.ChatType
								finishedChunk.ThreadID = rc.ThreadID
								finishedChunk.ReplyToMessageID = rc.MessageID
								finishedChunk.Metadata = cloneStringMap(rc.Metadata)
								streamer = s
								endChunk = &finishedChunk
								if meta == nil {
									meta = map[string]string{}
								}
								meta["streamed"] = "true"
							} else if g.streams.WasStreamed(b.ChannelID, b.ExternalChatID, se.RunID) {
								if meta == nil {
									meta = map[string]string{}
								}
								meta["streamed"] = "true"
							}
						}
					}
					if endChunk == nil && reasoningText != "" {
						msgText = formatThinkingMarkdown(reasoningText, 1200) + "\n\n" + msgText
					}
				}
			}
		}

		deliveries = append(deliveries, delivery{
			adapter:  adapter,
			streamer: streamer,
			preEnd:   preEnd,
			endChunk: endChunk,
			skipSend: skipSend,
			msg: sdk.OutboundMessage{
				ChannelID:        b.ChannelID,
				ExternalChatID:   b.ExternalChatID,
				SessionID:        targetSessionID,
				ChatType:         rc.ChatType,
				ThreadID:         rc.ThreadID,
				ReplyToMessageID: rc.MessageID,
				EventType:        string(se.EventType),
				Text:             msgText,
				Metadata:         meta,
				Payload:          json.RawMessage(payloadRaw),
			},
		})
	}
	g.mu.RUnlock()

	for _, d := range deliveries {
		if d.streamer != nil && d.preEnd != nil {
			_ = d.streamer.SendStreamChunk(g.ctx, *d.preEnd)
		}
		if d.streamer != nil && d.endChunk != nil {
			if err := d.streamer.SendStreamChunk(g.ctx, *d.endChunk); err == nil {
				// Final text already rendered into the streaming card/message; skip duplicate SendMessage.
				continue
			}
			// Streaming finalize failed: clear streamed flag and fall back to normal SendMessage.
			if d.msg.Metadata != nil {
				delete(d.msg.Metadata, "streamed")
			}
		}
		if d.skipSend {
			continue
		}
		if err := d.adapter.SendMessage(g.ctx, d.msg); err != nil {
			g.logger(g.ctx).Warn("failed to deliver synced message to channel",
				slog.String("channel_id", d.msg.ChannelID),
				slog.String("external_chat_id", d.msg.ExternalChatID),
				slog.String("session_id", d.msg.SessionID),
				slog.String("event_type", d.msg.EventType),
				slog.String("error", err.Error()),
			)
		}
	}
}

func (g *Gateway) fanOutApprovalUpdated(evt session.BusEvent) {
	rec, ok := extractApprovalRecord(evt.Payload)
	if !ok || rec == nil {
		return
	}

	targetSessionID := strings.TrimSpace(evt.RootSessionID)
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(rec.SessionID)
	}
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(evt.SessionID)
	}
	if targetSessionID == "" {
		return
	}

	bindings, err := g.bindings.ListForSession(g.ctx, targetSessionID)
	if err != nil {
		g.logger(g.ctx).Warn("failed to list bindings for approval fan-out",
			slog.String("session_id", targetSessionID),
			slog.String("approval_id", rec.ID),
			slog.String("error", err.Error()),
		)
		return
	}
	if len(bindings) == 0 {
		return
	}

	if rec.Status == sdk.ApprovalPending {
		baseReq := rec.ToRequest()
		type approvalTarget struct {
			adapter sdk.ChannelAdapter
			req     sdk.ApprovalRequest
		}
		targets := make([]approvalTarget, 0, len(bindings))
		seenDesktop := false

		g.mu.RLock()
		for _, b := range bindings {
			if b.ChannelID == session.DefaultChannelDesktop {
				if seenDesktop {
					continue
				}
				seenDesktop = true
			}
			adapter, exists := g.adapters[b.ChannelID]
			if !exists || adapter == nil {
				continue
			}
			reqCopy := baseReq
			reqCopy.ChannelID = b.ChannelID
			reqCopy.ExternalChatID = b.ExternalChatID
			if g.routes != nil && b.ChannelID != session.DefaultChannelDesktop {
				if rc, ok := g.routes.Get(b.ChannelID, b.ExternalChatID); ok {
					reqCopy.ChatType = rc.ChatType
					reqCopy.ThreadID = rc.ThreadID
					reqCopy.ReplyToMessageID = rc.MessageID
					reqCopy.Metadata = cloneStringMap(rc.Metadata)
				}
			}
			targets = append(targets, approvalTarget{adapter: adapter, req: reqCopy})
		}
		g.mu.RUnlock()

		for _, t := range targets {
			if err := t.adapter.SendApprovalCard(g.ctx, t.req); err != nil {
				g.logger(g.ctx).Warn("failed to send approval card to channel",
					slog.String("channel_id", t.adapter.ID()),
					slog.String("external_chat_id", t.req.ExternalChatID),
					slog.String("session_id", targetSessionID),
					slog.String("approval_id", t.req.ID),
					slog.String("error", err.Error()),
				)
			}
		}
		return
	}

	payloadRaw, _ := json.Marshal(rec)
	summaryText := formatApprovalResolutionText(rec)
	baseReq := rec.ToRequest()
	resolution := sdk.ApprovalResolution{
		ApprovalID:      rec.ID,
		Status:          rec.Status,
		AllowSession:    rec.AllowSession,
		OperatorChannel: rec.OperatorChannel,
		OperatorID:      rec.OperatorID,
		RejectReason:    rec.RejectReason,
		ResolvedAt:      time.Now().UnixMilli(),
	}
	if rec.ResolvedAt != nil {
		resolution.ResolvedAt = *rec.ResolvedAt
	}

	type delivery struct {
		adapter  sdk.ChannelAdapter
		resolver sdk.ApprovalResolvingChannelAdapter
		req      sdk.ApprovalRequest
		msg      sdk.OutboundMessage
	}
	deliveries := make([]delivery, 0, len(bindings))

	g.mu.RLock()
	for _, b := range bindings {
		adapter, exists := g.adapters[b.ChannelID]
		if !exists || adapter == nil {
			continue
		}
		var rc routeContext
		if g.routes != nil && b.ChannelID != session.DefaultChannelDesktop {
			rc, _ = g.routes.Get(b.ChannelID, b.ExternalChatID)
		}
		reqCopy := baseReq
		reqCopy.ChannelID = b.ChannelID
		reqCopy.ExternalChatID = b.ExternalChatID
		reqCopy.ChatType = rc.ChatType
		reqCopy.ThreadID = rc.ThreadID
		reqCopy.ReplyToMessageID = rc.MessageID
		reqCopy.Metadata = cloneStringMap(rc.Metadata)

		var resolver sdk.ApprovalResolvingChannelAdapter
		if b.ChannelID != session.DefaultChannelDesktop {
			if r, ok := adapter.(sdk.ApprovalResolvingChannelAdapter); ok {
				resolver = r
			}
		}
		deliveries = append(deliveries, delivery{
			adapter:  adapter,
			resolver: resolver,
			req:      reqCopy,
			msg: sdk.OutboundMessage{
				ChannelID:        b.ChannelID,
				ExternalChatID:   b.ExternalChatID,
				SessionID:        targetSessionID,
				ChatType:         rc.ChatType,
				ThreadID:         rc.ThreadID,
				ReplyToMessageID: rc.MessageID,
				EventType:        OutboundEventApprovalUpdated,
				Text:             summaryText,
				Metadata:         cloneStringMap(rc.Metadata),
				Payload:          json.RawMessage(payloadRaw),
			},
		})
	}
	g.mu.RUnlock()

	for _, d := range deliveries {
		if d.resolver != nil {
			if err := d.resolver.ResolveApprovalCard(g.ctx, d.req, resolution); err == nil {
				continue
			}
		}
		if err := d.adapter.SendMessage(g.ctx, d.msg); err != nil {
			g.logger(g.ctx).Warn("failed to send approval status update to channel",
				slog.String("channel_id", d.msg.ChannelID),
				slog.String("external_chat_id", d.msg.ExternalChatID),
				slog.String("session_id", d.msg.SessionID),
				slog.String("approval_id", rec.ID),
				slog.String("error", err.Error()),
			)
		}
	}
}

// Close unsubscribes from EventBus and gracefully stops all registered adapters.
func (g *Gateway) Close() error {
	var firstErr error
	g.closeOnce.Do(func() {
		g.cancel()

		if g.busUnsub != nil {
			if err := g.busUnsub(); err != nil && firstErr == nil {
				firstErr = err
			}
		}

		g.mu.Lock()
		g.closed = true
		toStop := make([]sdk.ChannelAdapter, 0, len(g.adapters))
		for id, adapter := range g.adapters {
			toStop = append(toStop, adapter)
			delete(g.adapters, id)
		}
		g.mu.Unlock()

		for _, adapter := range toStop {
			stopCtx, cancel := context.WithTimeout(context.Background(), adapterStopTimeout)
			err := adapter.Stop(stopCtx)
			cancel()
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

func (g *Gateway) isClosed() bool {
	g.mu.RLock()
	closed := g.closed
	g.mu.RUnlock()
	return closed
}

func (g *Gateway) logger(ctx context.Context) *slog.Logger {
	if g.logMgr != nil {
		return g.logMgr.ForContext(ctx, "channel")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func extractSessionEvent(payload any) (*sdk.SessionEvent, bool) {
	switch v := payload.(type) {
	case *sdk.SessionEvent:
		return v, v != nil
	case sdk.SessionEvent:
		cp := v
		return &cp, true
	default:
		return nil, false
	}
}

func extractStreamDelta(payload any) (*session.StreamDeltaPayload, bool) {
	switch v := payload.(type) {
	case *session.StreamDeltaPayload:
		return v, v != nil
	case session.StreamDeltaPayload:
		cp := v
		return &cp, true
	default:
		return nil, false
	}
}

func extractStatusChanged(payload any) (*session.StatusChangedPayload, bool) {
	switch v := payload.(type) {
	case *session.StatusChangedPayload:
		return v, v != nil
	case session.StatusChangedPayload:
		cp := v
		return &cp, true
	default:
		return nil, false
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func extractApprovalRecord(payload any) (*approval.ApprovalRecord, bool) {
	switch v := payload.(type) {
	case *approval.ApprovalRecord:
		return v, v != nil
	case approval.ApprovalRecord:
		cp := v
		return &cp, true
	case *sdk.ApprovalRequest:
		if v == nil {
			return nil, false
		}
		return approvalRecordFromRequest(*v), true
	case sdk.ApprovalRequest:
		return approvalRecordFromRequest(v), true
	default:
		return nil, false
	}
}

func approvalRecordFromRequest(req sdk.ApprovalRequest) *approval.ApprovalRecord {
	return &approval.ApprovalRecord{
		ID:              req.ID,
		SessionID:       req.SessionID,
		OriginSessionID: req.OriginSessionID,
		RunID:           req.RunID,
		ToolCallID:      req.ToolCallID,
		SourceType:      req.SourceType,
		SourceID:        req.SourceID,
		ToolName:        req.ToolName,
		RiskLevel:       req.RiskLevel,
		Summary:         req.Summary,
		Args:            req.Args,
		Status:          req.Status,
		CreatedAt:       req.CreatedAt,
	}
}

func formatSessionEventText(se *sdk.SessionEvent) (string, bool) {
	switch se.EventType {
	case sdk.EventUserMessage:
		var p session.UserMessagePayload
		if err := json.Unmarshal(se.Payload, &p); err != nil {
			return "", false
		}
		return p.Content, true

	case sdk.EventAssistantMessage:
		var p session.AssistantMessagePayload
		if err := json.Unmarshal(se.Payload, &p); err != nil {
			return "", false
		}
		// Skip intermediate assistant turns that only issued tool calls without user-visible text.
		if strings.TrimSpace(p.Content) == "" {
			return "", false
		}
		return p.Content, true

	case sdk.EventModeUpgraded:
		var p session.ModeUpgradedPayload
		if err := json.Unmarshal(se.Payload, &p); err != nil {
			return "", false
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Session upgraded from %s to %s mode (workspace: %s).", p.FromMode, p.ToMode, p.WorkspaceName)
		if len(p.Paths) > 0 {
			fmt.Fprintf(&b, " Paths: %s", strings.Join(p.Paths, ", "))
		}
		return b.String(), true

	case sdk.EventJobCallback:
		var p session.JobCallbackPayload
		if err := json.Unmarshal(se.Payload, &p); err != nil {
			return "", false
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Background job %s (%s) %s", p.JobID, p.JobType, p.Status)
		if strings.TrimSpace(p.Description) != "" {
			fmt.Fprintf(&b, ": %s", strings.TrimSpace(p.Description))
		}
		if p.ExitCode != nil {
			fmt.Fprintf(&b, " (exit code %d)", *p.ExitCode)
		}
		if strings.TrimSpace(p.ResultSummary) != "" {
			fmt.Fprintf(&b, "\n%s", strings.TrimSpace(p.ResultSummary))
		}
		return b.String(), true

	case sdk.EventSystemNotice:
		var p session.SystemNoticePayload
		if err := json.Unmarshal(se.Payload, &p); err != nil {
			return "", false
		}
		return p.Message, true

	default:
		return "", false
	}
}

func formatToolCallEventText(se *sdk.SessionEvent, maxLen int) (string, bool) {
	var p session.ToolCallPayload
	if err := json.Unmarshal(se.Payload, &p); err != nil {
		return "", false
	}
	name := strings.TrimSpace(p.ToolName)
	if name == "" {
		return "", false
	}
	if maxLen <= 0 {
		maxLen = 200
	}
	var compact bytes.Buffer
	argsStr := strings.TrimSpace(string(p.Arguments))
	if argsStr != "" && json.Compact(&compact, p.Arguments) == nil {
		argsStr = compact.String()
	}
	if argsStr == "" || argsStr == "{}" || argsStr == "null" {
		return fmt.Sprintf("🔧 **Tool Call:** `%s`", name), true
	}
	return fmt.Sprintf("🔧 **Tool Call:** `%s`\n```json\n%s\n```", name, truncateRunesEllipsis(argsStr, maxLen)), true
}

func formatToolResultEventText(se *sdk.SessionEvent, maxLen int) (string, bool) {
	var p session.ToolResultPayload
	if err := json.Unmarshal(se.Payload, &p); err != nil {
		return "", false
	}
	name := strings.TrimSpace(p.ToolName)
	if name == "" {
		name = "tool"
	}
	if maxLen <= 0 {
		maxLen = 500
	}
	icon := "✅"
	label := "Tool Result"
	if p.IsError {
		icon = "❌"
		label = "Tool Error"
	}
	content := strings.TrimSpace(p.Content)
	if content == "" {
		return fmt.Sprintf("%s **%s:** `%s`", icon, label, name), true
	}
	return fmt.Sprintf("%s **%s:** `%s`\n```\n%s\n```", icon, label, name, truncateRunesEllipsis(content, maxLen)), true
}

func formatThinkingMarkdown(reasoning string, maxRunes int) string {
	trimmed := strings.TrimSpace(reasoning)
	if trimmed == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = 1200
	}
	return "💭 **Thinking**\n" + truncateRunesEllipsis(trimmed, maxRunes)
}

func truncateRunesEllipsis(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func formatApprovalResolutionText(rec *approval.ApprovalRecord) string {
	channelLabel := strings.TrimSpace(rec.OperatorChannel)
	if channelLabel == "" {
		channelLabel = "local"
	}

	switch rec.Status {
	case sdk.ApprovalApproved:
		if rec.AllowSession {
			return fmt.Sprintf("Approval %s for tool %q approved via %s (session grant enabled).", rec.ID, rec.ToolName, channelLabel)
		}
		return fmt.Sprintf("Approval %s for tool %q approved via %s.", rec.ID, rec.ToolName, channelLabel)
	case sdk.ApprovalRejected:
		if reason := strings.TrimSpace(rec.RejectReason); reason != "" {
			return fmt.Sprintf("Approval %s for tool %q rejected via %s: %s", rec.ID, rec.ToolName, channelLabel, reason)
		}
		return fmt.Sprintf("Approval %s for tool %q rejected via %s.", rec.ID, rec.ToolName, channelLabel)
	case sdk.ApprovalCancelled:
		return fmt.Sprintf("Approval %s for tool %q cancelled.", rec.ID, rec.ToolName)
	default:
		return fmt.Sprintf("Approval %s for tool %q updated to %s.", rec.ID, rec.ToolName, rec.Status)
	}
}
