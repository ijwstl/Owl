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

// CommandReplyPayload carries optional structured metadata for slash command replies (such as /export).
type CommandReplyPayload struct {
	SessionID     string `json:"session_id,omitempty"`
	ExportFormat  string `json:"export_format,omitempty"`
	ExportContent string `json:"export_content,omitempty"`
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
	router := NewCommandRouter(CommandRouterDeps{
		Bindings:    bindings,
		Scheduler:   deps.Scheduler,
		Store:       store,
		WsMgr:       deps.WsMgr,
		ApprovalMgr: deps.ApprovalMgr,
		JobMgr:      deps.JobMgr,
		CfgMgr:      deps.CfgMgr,
	})

	ctx, cancel := context.WithCancel(context.Background())

	g := &Gateway{
		bindings:    bindings,
		router:      router,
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
	}

	if bus != nil {
		g.busUnsub = bus.Subscribe("", g.onBusEvent)
	}

	return g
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
	if g.router != nil {
		res, err := g.router.Handle(ctx, evt)
		if res.Handled {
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

	if strings.TrimSpace(evt.Text) == "" {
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
		Content:       evt.Text,
		SourceChannel: evt.ChannelID,
	})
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
	if res.SessionID != "" || res.ExportFormat != "" || res.ExportContent != "" {
		if encoded, err := json.Marshal(CommandReplyPayload{
			SessionID:     res.SessionID,
			ExportFormat:  res.ExportFormat,
			ExportContent: res.ExportContent,
		}); err == nil {
			payloadRaw = json.RawMessage(encoded)
		}
	}

	return adapter.SendMessage(ctx, sdk.OutboundMessage{
		ChannelID:      evt.ChannelID,
		ExternalChatID: evt.ExternalChatID,
		SessionID:      res.SessionID,
		EventType:      OutboundEventCommandReply,
		Text:           res.ReplyText,
		Payload:        payloadRaw,
	})
}

func (g *Gateway) onBusEvent(evt session.BusEvent) {
	if g.isClosed() || g.bindings == nil {
		return
	}

	switch evt.Type {
	case session.BusEventEventAppended:
		g.fanOutEventAppended(evt)
	case session.BusEventApprovalUpdated:
		g.fanOutApprovalUpdated(evt)
	}
}

func (g *Gateway) fanOutEventAppended(evt session.BusEvent) {
	se, ok := extractSessionEvent(evt.Payload)
	if !ok || se == nil {
		return
	}

	text, shouldFanOut := formatSessionEventText(se)
	if !shouldFanOut {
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
		adapter sdk.ChannelAdapter
		msg     sdk.OutboundMessage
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
		deliveries = append(deliveries, delivery{
			adapter: adapter,
			msg: sdk.OutboundMessage{
				ChannelID:      b.ChannelID,
				ExternalChatID: b.ExternalChatID,
				SessionID:      targetSessionID,
				EventType:      string(se.EventType),
				Text:           text,
				Payload:        json.RawMessage(payloadRaw),
			},
		})
	}
	g.mu.RUnlock()

	for _, d := range deliveries {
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
		req := rec.ToRequest()
		seenChannels := make(map[string]struct{}, len(bindings))
		var targets []sdk.ChannelAdapter

		g.mu.RLock()
		for _, b := range bindings {
			if _, seen := seenChannels[b.ChannelID]; seen {
				continue
			}
			adapter, exists := g.adapters[b.ChannelID]
			if !exists || adapter == nil {
				continue
			}
			seenChannels[b.ChannelID] = struct{}{}
			targets = append(targets, adapter)
		}
		g.mu.RUnlock()

		for _, adapter := range targets {
			if err := adapter.SendApprovalCard(g.ctx, req); err != nil {
				g.logger(g.ctx).Warn("failed to send approval card to channel",
					slog.String("channel_id", adapter.ID()),
					slog.String("session_id", targetSessionID),
					slog.String("approval_id", req.ID),
					slog.String("error", err.Error()),
				)
			}
		}
		return
	}

	payloadRaw, _ := json.Marshal(rec)
	summaryText := formatApprovalResolutionText(rec)

	type delivery struct {
		adapter sdk.ChannelAdapter
		msg     sdk.OutboundMessage
	}
	deliveries := make([]delivery, 0, len(bindings))

	g.mu.RLock()
	for _, b := range bindings {
		adapter, exists := g.adapters[b.ChannelID]
		if !exists || adapter == nil {
			continue
		}
		deliveries = append(deliveries, delivery{
			adapter: adapter,
			msg: sdk.OutboundMessage{
				ChannelID:      b.ChannelID,
				ExternalChatID: b.ExternalChatID,
				SessionID:      targetSessionID,
				EventType:      OutboundEventApprovalUpdated,
				Text:           summaryText,
				Payload:        json.RawMessage(payloadRaw),
			},
		})
	}
	g.mu.RUnlock()

	for _, d := range deliveries {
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
