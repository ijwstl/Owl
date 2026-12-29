package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultMaxToolTurns         = 100
	maxPersistedToolResultBytes = 64 * 1024
)

// ErrMaxToolTurns indicates the native ReAct loop reached RuntimeConfig.MaxToolTurns.
var ErrMaxToolTurns = errors.New("session: reached maximum tool turns")

// SessionHost bridges OwlNativeRuntime with the session store, prompt composer, model resolver,
// and event bus without creating a circular dependency on core/session.
type SessionHost interface {
	CurrentConfig() *config.EffectiveConfig
	Logger(ctx context.Context) *slog.Logger
	GetSession(ctx context.Context, sessionID string) (*sdk.Session, error)
	LoadWorkspace(ctx context.Context, sess *sdk.Session) (*sdk.Workspace, error)
	UpdateStatus(ctx context.Context, sessionID string, status sdk.SessionStatus) error
	ResolveRootSessionID(ctx context.Context, sessionID string) (string, error)
	AppendEvent(ctx context.Context, sessionID, runID, sourceChannel string, evType sdk.EventType, payload any) (*sdk.SessionEvent, error)
	ProjectHistory(ctx context.Context, sessionID string) (messages []sdk.ChatMessage, pendingCalls []sdk.ToolCall, maxSeenSeq int64, err error)
	ComposeSystemPrompt(ctx context.Context, sess *sdk.Session, ws *sdk.Workspace, effectivePolicy sdk.SessionApprovalPolicy, history []sdk.ChatMessage) (string, error)
	AttachVisionImages(messages []sdk.ChatMessage, ws *sdk.Workspace) int
	EnableModelVision(ctx context.Context, providerID, modelID string) bool
	ResolveModel(ctx context.Context, cfg *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error)
	ToolSchemasForSession(sess *sdk.Session) []sdk.ToolSchema
	LookupTool(sess *sdk.Session, name string) (sdk.Tool, string)
	MarkLLMSeenSeq(sessionID string, seq int64)
	PublishApprovalUpdated(rec *approval.ApprovalRecord)
	ResolveMaxContextTokens(cfg *config.EffectiveConfig, providerID, model string) int
}

// Deps bundles dependencies for OwlNativeRuntime.
type Deps struct {
	Host        SessionHost
	ApprovalMgr *approval.Manager
	HookPipe    *hook.Pipeline
}

// Runtime implements sdk.AgentRuntime for Owl's built-in ReAct engine.
type Runtime struct {
	host        SessionHost
	approvalMgr *approval.Manager
	hookPipe    *hook.Pipeline

	mu      sync.Mutex
	cancels map[string]context.CancelFunc

	visionMu           sync.RWMutex
	autoVisionRejected map[string]struct{}
}

var _ sdk.AgentRuntime = (*Runtime)(nil)

// New constructs an OwlNativeRuntime.
func New(deps Deps) *Runtime {
	return &Runtime{
		host:               deps.Host,
		approvalMgr:        deps.ApprovalMgr,
		hookPipe:           deps.HookPipe,
		cancels:            make(map[string]context.CancelFunc),
		autoVisionRejected: make(map[string]struct{}),
	}
}

func (r *Runtime) isAutoVisionRejected(key string) bool {
	r.visionMu.RLock()
	_, ok := r.autoVisionRejected[key]
	r.visionMu.RUnlock()
	return ok
}

func (r *Runtime) markAutoVisionRejected(key string) {
	r.visionMu.Lock()
	if r.autoVisionRejected == nil {
		r.autoVisionRejected = make(map[string]struct{})
	}
	r.autoVisionRejected[key] = struct{}{}
	r.visionMu.Unlock()
}

func (r *Runtime) clearAutoVisionRejected(key string) {
	r.visionMu.Lock()
	delete(r.autoVisionRejected, key)
	r.visionMu.Unlock()
}

func (r *Runtime) ID() string   { return sdk.DefaultRuntimeID }
func (r *Runtime) Kind() string { return sdk.RuntimeKindNative }

func (r *Runtime) Capabilities(_ context.Context) (sdk.RuntimeCapabilities, error) {
	return sdk.RuntimeCapabilities{
		SupportsMultiRoot:      true,
		SupportsLoadSession:    true,
		SupportsForkSession:    true,
		SupportsMCPServers:     true,
		SupportsApprovalBridge: true,
		AgentName:              "Owl Native",
	}, nil
}

func (r *Runtime) EnsureSession(_ context.Context, _ sdk.RuntimeSessionSpec) (string, error) {
	return "", nil
}

func (r *Runtime) Cancel(_ context.Context, sessionID, _ string) error {
	r.mu.Lock()
	cancel := r.cancels[strings.TrimSpace(sessionID)]
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (r *Runtime) Close(_ context.Context, sessionID string) error {
	r.mu.Lock()
	cancel := r.cancels[strings.TrimSpace(sessionID)]
	delete(r.cancels, strings.TrimSpace(sessionID))
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// RunTurn executes Owl's complete ReAct loop (PromptComposer -> ChatStream -> executeToolBatch -> approval suspension).
func (r *Runtime) RunTurn(ctx context.Context, req sdk.RuntimeTurnRequest, sink sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	if r.host == nil {
		return nil, errors.New("native runtime: session host is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	turnCtx, cancelTurn := context.WithCancel(ctx)
	r.setCancel(req.SessionID, cancelTurn)
	defer func() {
		r.clearCancel(req.SessionID)
		cancelTurn()
	}()

	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = storage.NewID()
	}
	sourceChannel := strings.TrimSpace(req.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = "channel:desktop"
	}

	sess, err := r.host.GetSession(turnCtx, req.SessionID)
	if err != nil {
		return nil, err
	}
	turnCtx = attachAuditMeta(turnCtx, sess, runID)

	ws, err := r.host.LoadWorkspace(turnCtx, sess)
	if err != nil {
		return nil, err
	}

	if sess.Status != sdk.SessionStatusRunning {
		if err := r.host.UpdateStatus(turnCtx, req.SessionID, sdk.SessionStatusRunning); err != nil {
			return nil, err
		}
		sess.Status = sdk.SessionStatusRunning
	}

	if req.StartFromPending {
		_, pendingCalls, _, err := r.host.ProjectHistory(turnCtx, req.SessionID)
		if err != nil {
			return nil, err
		}
		if len(pendingCalls) > 0 {
			suspended, approvalID, batchErr := r.executeToolBatch(turnCtx, sess, ws, runID, sourceChannel, pendingCalls, req.ApprovalPolicy, req.UnattendedDenyOnAsk, req.ReadOnlySeat)
			if batchErr != nil {
				return nil, batchErr
			}
			if suspended {
				return &sdk.RuntimeTurnResult{
					Status:             sdk.SessionStatusWaitingApproval,
					PendingApprovalID:  approvalID,
					PersistedByRuntime: true,
				}, nil
			}
		}
	}

	var (
		turns         int
		lastContent   string
		lastReasoning string
	)

	for {
		if err := turnCtx.Err(); err != nil {
			return nil, err
		}

		cfg := r.host.CurrentConfig()
		maxTurns := cfg.Runtime.MaxToolTurns
		if maxTurns <= 0 {
			maxTurns = defaultMaxToolTurns
		}
		if turns >= maxTurns {
			msg := fmt.Sprintf("Reached maximum tool turns (%d); stopping execution.", maxTurns)
			_, _ = r.host.AppendEvent(turnCtx, req.SessionID, runID, sourceChannel, sdk.EventSystemNotice, map[string]any{
				"level":   "warn",
				"message": msg,
			})
			_ = r.host.UpdateStatus(turnCtx, req.SessionID, sdk.SessionStatusIdle)
			return &sdk.RuntimeTurnResult{
				Status:             sdk.SessionStatusIdle,
				Content:            lastContent,
				Reasoning:          lastReasoning,
				PersistedByRuntime: true,
			}, ErrMaxToolTurns
		}
		turns++

		provider, modelName, err := r.host.ResolveModel(turnCtx, cfg, sess)
		if err != nil {
			return nil, fmt.Errorf("session: resolve model: %w", err)
		}
		if provider == nil {
			return nil, errors.New("session: model resolver returned nil provider")
		}
		if strings.TrimSpace(modelName) == "" {
			modelName = strings.TrimSpace(sess.ModelOverride)
		}

		llmCtx := hook.WithAuditMeta(turnCtx, hook.AuditMeta{
			ProviderID: provider.ID(),
			Model:      modelName,
		})

		historyMsgs, _, maxSeenSeq, err := r.host.ProjectHistory(llmCtx, req.SessionID)
		if err != nil {
			return nil, err
		}

		if turns == 1 && strings.TrimSpace(req.TrailingContext) != "" && len(historyMsgs) > 0 && historyMsgs[len(historyMsgs)-1].Role == "assistant" {
			historyMsgs = append(historyMsgs, sdk.ChatMessage{
				Role:    "user",
				Content: req.TrailingContext,
			})
		}

		effectivePolicy := sess.ApprovalPolicy
		if req.ApprovalPolicy != "" {
			effectivePolicy = req.ApprovalPolicy
		}

		messages := make([]sdk.ChatMessage, 0, len(historyMsgs)+1)
		sysContent, err := r.host.ComposeSystemPrompt(llmCtx, sess, ws, effectivePolicy, historyMsgs)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(sysContent) != "" {
			messages = append(messages, sdk.ChatMessage{
				Role:    "system",
				Content: sysContent,
			})
		}
		messages = append(messages, historyMsgs...)

		modelCaps := cfg.ResolveModelCapabilities(provider.ID(), modelName)
		visionKey := provider.ID() + "\x00" + strings.ToLower(strings.TrimSpace(modelName))
		attemptedAutoVision := false
		if modelCaps.Vision {
			r.clearAutoVisionRejected(visionKey)
			_ = r.host.AttachVisionImages(messages, ws)
		} else if !r.isAutoVisionRejected(visionKey) {
			if attached := r.host.AttachVisionImages(messages, ws); attached > 0 {
				attemptedAutoVision = true
			}
		}

		effectiveThinking := strings.TrimSpace(sess.ThinkingEffort)
		if effectiveThinking == "" {
			effectiveThinking = strings.TrimSpace(modelCaps.ThinkingEffort)
		}

		chatReq := sdk.ChatRequest{
			SessionID:      req.SessionID,
			RunID:          runID,
			ProviderID:     provider.ID(),
			Model:          modelName,
			Messages:       messages,
			Tools:          r.host.ToolSchemasForSession(sess),
			MaxTokens:      modelCaps.MaxOutputTokens,
			ThinkingEffort: effectiveThinking,
		}

		if r.hookPipe != nil {
			if err := r.hookPipe.BeforeLLMCall(llmCtx, &chatReq); err != nil {
				return nil, err
			}
		}

		callAndConsume := func(reqToSend sdk.ChatRequest, useSink sdk.RuntimeEventSink) (sdk.ChatResponse, bool, error) {
			var emitted atomic.Bool
			wrappedSink := useSink
			if useSink != nil {
				wrappedSink = sdk.RuntimeEventSinkFunc(func(emitCtx context.Context, ev sdk.RuntimeEvent) error {
					if ev.Kind == sdk.RuntimeEventContentDelta || ev.Kind == sdk.RuntimeEventThinkingDelta {
						emitted.Store(true)
					}
					return useSink.Emit(emitCtx, ev)
				})
			}
			ch, streamErr := provider.ChatStream(llmCtx, reqToSend)
			if streamErr != nil {
				return sdk.ChatResponse{}, false, streamErr
			}
			r.host.MarkLLMSeenSeq(req.SessionID, maxSeenSeq)
			resp, consumeErr := r.consumeStream(llmCtx, ch, wrappedSink)
			return resp, emitted.Load(), consumeErr
		}

		chatResp, emittedAny, err := callAndConsume(chatReq, sink)
		if err != nil && attemptedAutoVision && !emittedAny && isLikelyVisionRejectionError(err) {
			r.markAutoVisionRejected(visionKey)
			stripMessageImages(chatReq.Messages)
			if logger := r.host.Logger(llmCtx); logger != nil {
				logger.Info("model rejected optimistic multimodal image input; retrying text-only",
					slog.String("provider_id", provider.ID()),
					slog.String("model", modelName),
					slog.String("error", err.Error()),
				)
			}
			chatResp, _, err = callAndConsume(chatReq, sink)
			attemptedAutoVision = false
		}
		if err != nil {
			return nil, err
		}

		if attemptedAutoVision {
			if r.host.EnableModelVision(llmCtx, provider.ID(), modelName) {
				if logger := r.host.Logger(llmCtx); logger != nil {
					logger.Info("auto-enabled multimodal vision capability after successful image turn",
						slog.String("provider_id", provider.ID()),
						slog.String("model", modelName),
					)
				}
			}
		}

		if r.hookPipe != nil {
			if err := r.hookPipe.AfterLLMCall(llmCtx, &chatResp); err != nil {
				return nil, err
			}
		}

		lastContent = chatResp.Content
		lastReasoning = chatResp.Reasoning

		if _, err := r.host.AppendEvent(llmCtx, req.SessionID, runID, sourceChannel, sdk.EventAssistantMessage, map[string]any{
			"content":              chatResp.Content,
			"reasoning":            chatResp.Reasoning,
			"tool_calls":           chatResp.ToolCalls,
			"finish_reason":        chatResp.FinishReason,
			"model":                chatReq.Model,
			"provider_id":          provider.ID(),
			"prompt_tokens":        chatResp.PromptTokens,
			"cached_prompt_tokens": chatResp.CachedPromptTokens,
			"output_tokens":        chatResp.OutputTokens,
			"duration_ms":          chatResp.DurationMs,
			"first_token_ms":       chatResp.FirstTokenMs,
			"tokens_per_sec":       chatResp.TokensPerSec,
			"context_max_tokens":   r.host.ResolveMaxContextTokens(cfg, provider.ID(), chatReq.Model),
			"runtime_id":           sdk.DefaultRuntimeID,
		}); err != nil {
			return nil, err
		}

		if len(chatResp.ToolCalls) == 0 {
			if err := r.host.UpdateStatus(llmCtx, req.SessionID, sdk.SessionStatusIdle); err != nil {
				return nil, err
			}
			return &sdk.RuntimeTurnResult{
				Status:             sdk.SessionStatusIdle,
				Content:            chatResp.Content,
				Reasoning:          chatResp.Reasoning,
				StopReason:         chatResp.FinishReason,
				PromptTokens:       chatResp.PromptTokens,
				CachedPromptTokens: chatResp.CachedPromptTokens,
				OutputTokens:       chatResp.OutputTokens,
				DurationMs:         chatResp.DurationMs,
				FirstTokenMs:       chatResp.FirstTokenMs,
				TokensPerSec:       chatResp.TokensPerSec,
				PersistedByRuntime: true,
			}, nil
		}

		suspended, approvalID, batchErr := r.executeToolBatch(llmCtx, sess, ws, runID, sourceChannel, chatResp.ToolCalls, req.ApprovalPolicy, req.UnattendedDenyOnAsk, req.ReadOnlySeat)
		if batchErr != nil {
			return nil, batchErr
		}
		if suspended {
			return &sdk.RuntimeTurnResult{
				Status:             sdk.SessionStatusWaitingApproval,
				Content:            chatResp.Content,
				Reasoning:          chatResp.Reasoning,
				PendingApprovalID:  approvalID,
				PersistedByRuntime: true,
			}, nil
		}
	}
}

// ExecuteApprovalResume executes (or records rejection of) the resolved approval ticket, then
// resumes the remaining native ReAct loop from pending tool calls.
func (r *Runtime) ExecuteApprovalResume(
	ctx context.Context,
	req sdk.RuntimeTurnRequest,
	rec *approval.ApprovalRecord,
	sink sdk.RuntimeEventSink,
) (*sdk.RuntimeTurnResult, error) {
	if r.host == nil {
		return nil, errors.New("native runtime: session host is not configured")
	}
	if rec == nil {
		return nil, errors.New("session: missing approval record on resume")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runID := strings.TrimSpace(rec.RunID)
	if runID == "" {
		runID = req.RunID
	}
	sourceChannel := strings.TrimSpace(req.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = "channel:desktop"
	}

	sess, err := r.host.GetSession(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	ctx = attachAuditMeta(ctx, sess, runID)

	ws, err := r.host.LoadWorkspace(ctx, sess)
	if err != nil {
		return nil, err
	}

	if err := r.host.UpdateStatus(ctx, req.SessionID, sdk.SessionStatusRunning); err != nil {
		return nil, err
	}
	sess.Status = sdk.SessionStatusRunning

	if rec.Status == sdk.ApprovalApproved {
		tool, deniedReason := r.host.LookupTool(sess, rec.ToolName)
		if tool == nil {
			msg := deniedReason
			if strings.TrimSpace(msg) == "" {
				msg = fmt.Sprintf("Approved tool %q is no longer registered.", rec.ToolName)
			}
			if _, appendErr := r.host.AppendEvent(ctx, req.SessionID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": rec.ToolCallID,
				"tool_name":    rec.ToolName,
				"content":      msg,
				"is_error":     true,
			}); appendErr != nil {
				return nil, appendErr
			}
		} else {
			call := sdk.ToolCall{
				ID:        rec.ToolCallID,
				Name:      rec.ToolName,
				Arguments: normalizeRawJSON(rec.Args),
			}
			if execErr := r.executeApprovedTool(ctx, sess, ws, runID, sourceChannel, tool, call); execErr != nil {
				return nil, execErr
			}
		}
	} else {
		msg := fmt.Sprintf("User rejected tool call %q.", rec.ToolName)
		if reason := strings.TrimSpace(rec.RejectReason); reason != "" {
			msg = fmt.Sprintf("User rejected tool call %q. Reason: %s", rec.ToolName, reason)
		}
		if _, appendErr := r.host.AppendEvent(ctx, req.SessionID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
			"tool_call_id": rec.ToolCallID,
			"tool_name":    rec.ToolName,
			"content":      msg,
			"is_error":     true,
		}); appendErr != nil {
			return nil, appendErr
		}
	}

	req.RunID = runID
	req.SourceChannel = sourceChannel
	req.StartFromPending = true
	return r.RunTurn(ctx, req, sink)
}

func (r *Runtime) consumeStream(ctx context.Context, chunkCh <-chan sdk.ChatChunk, sink sdk.RuntimeEventSink) (sdk.ChatResponse, error) {
	if chunkCh == nil {
		return sdk.ChatResponse{}, errors.New("session: model provider returned nil stream channel")
	}

	var (
		contentBuf         strings.Builder
		reasoningBuf       strings.Builder
		toolCalls          []sdk.ToolCall
		finishReason       string
		promptTokens       int
		cachedPromptTokens int
		outputTokens       int
		estOutTokens       int
		streamStart        = time.Now()
		firstTokenAt       time.Time
		lastPublishAt      time.Time
		pendingContent     strings.Builder
		pendingReasoning   strings.Builder
	)

	flushPendingDelta := func(force bool) {
		if pendingContent.Len() == 0 && pendingReasoning.Len() == 0 {
			return
		}
		if !force && !lastPublishAt.IsZero() && time.Since(lastPublishAt) < 35*time.Millisecond {
			return
		}
		estOut := outputTokens
		if estOut == 0 {
			estOut = estOutTokens
		}
		var liveTps float64
		if !firstTokenAt.IsZero() {
			if elapsed := time.Since(firstTokenAt).Seconds(); elapsed >= 0.1 && estOut > 0 {
				liveTps = roundOneDecimal(float64(estOut) / elapsed)
			}
		}
		firstTokenMs := int64(0)
		if !firstTokenAt.IsZero() {
			firstTokenMs = firstTokenAt.Sub(streamStart).Milliseconds()
		}
		if sink != nil {
			if pendingReasoning.Len() > 0 {
				_ = sink.Emit(ctx, sdk.RuntimeEvent{
					Kind:         sdk.RuntimeEventThinkingDelta,
					RuntimeID:    sdk.DefaultRuntimeID,
					Delta:        pendingReasoning.String(),
					OutputTokens: estOut,
					FirstTokenMs: firstTokenMs,
					TokensPerSec: liveTps,
				})
			}
			if pendingContent.Len() > 0 {
				_ = sink.Emit(ctx, sdk.RuntimeEvent{
					Kind:         sdk.RuntimeEventContentDelta,
					RuntimeID:    sdk.DefaultRuntimeID,
					Delta:        pendingContent.String(),
					OutputTokens: estOut,
					FirstTokenMs: firstTokenMs,
					TokensPerSec: liveTps,
				})
			}
		}
		pendingContent.Reset()
		pendingReasoning.Reset()
		lastPublishAt = time.Now()
	}

	for {
		select {
		case <-ctx.Done():
			return sdk.ChatResponse{}, ctx.Err()
		case chunk, ok := <-chunkCh:
			if !ok {
				flushPendingDelta(true)
				totalElapsed := time.Since(streamStart)
				durationMs := totalElapsed.Milliseconds()
				var firstTokenMs int64
				if !firstTokenAt.IsZero() {
					firstTokenMs = firstTokenAt.Sub(streamStart).Milliseconds()
				}
				contentStr := contentBuf.String()
				reasoningStr := reasoningBuf.String()
				effectiveOut := outputTokens
				if effectiveOut == 0 && (contentStr != "" || reasoningStr != "") {
					effectiveOut = memory.EstimateTokens(contentStr + reasoningStr)
				}
				var tokPerSec float64
				if effectiveOut > 0 {
					genStart := firstTokenAt
					if genStart.IsZero() {
						genStart = streamStart
					}
					elapsedSec := time.Since(genStart).Seconds()
					if elapsedSec < 0.05 {
						elapsedSec = totalElapsed.Seconds()
					}
					if elapsedSec < 0.001 {
						elapsedSec = 0.001
					}
					tokPerSec = float64(effectiveOut) / elapsedSec
				}
				return sdk.ChatResponse{
					Content:            contentStr,
					Reasoning:          reasoningStr,
					ToolCalls:          toolCalls,
					FinishReason:       finishReason,
					PromptTokens:       promptTokens,
					CachedPromptTokens: cachedPromptTokens,
					OutputTokens:       effectiveOut,
					DurationMs:         durationMs,
					FirstTokenMs:       firstTokenMs,
					TokensPerSec:       roundOneDecimal(tokPerSec),
				}, nil
			}
			if chunk.Err != nil {
				return sdk.ChatResponse{}, chunk.Err
			}

			if chunk.ContentDelta != "" || chunk.ReasoningDelta != "" {
				if firstTokenAt.IsZero() {
					firstTokenAt = time.Now()
				}
				if chunk.ContentDelta != "" {
					contentBuf.WriteString(chunk.ContentDelta)
					pendingContent.WriteString(chunk.ContentDelta)
					estOutTokens += memory.EstimateTokens(chunk.ContentDelta)
				}
				if chunk.ReasoningDelta != "" {
					reasoningBuf.WriteString(chunk.ReasoningDelta)
					pendingReasoning.WriteString(chunk.ReasoningDelta)
					estOutTokens += memory.EstimateTokens(chunk.ReasoningDelta)
				}
				flushPendingDelta(false)
			}

			if len(chunk.ToolCalls) > 0 {
				flushPendingDelta(true)
			}
			for _, tc := range chunk.ToolCalls {
				if firstTokenAt.IsZero() {
					firstTokenAt = time.Now()
				}
				if strings.TrimSpace(tc.ID) == "" {
					tc.ID = storage.NewID()
				}
				tc.Arguments = normalizeRawJSON(tc.Arguments)
				toolCalls = append(toolCalls, tc)
			}
			if chunk.FinishReason != "" {
				finishReason = chunk.FinishReason
			}
			if chunk.PromptTokens > 0 {
				promptTokens = chunk.PromptTokens
			}
			if chunk.CachedPromptTokens > 0 {
				cachedPromptTokens = chunk.CachedPromptTokens
			}
			if chunk.OutputTokens > 0 {
				outputTokens = chunk.OutputTokens
			}
		}
	}
}

func (r *Runtime) executeToolBatch(
	ctx context.Context,
	sess *sdk.Session,
	ws *sdk.Workspace,
	runID, sourceChannel string,
	calls []sdk.ToolCall,
	policyOverride sdk.SessionApprovalPolicy,
	unattendedDenyOnAsk bool,
	readOnlyOverride bool,
) (suspended bool, approvalID string, err error) {
	readOnlySeat := readOnlyOverride
	if !readOnlySeat {
		if checker, ok := r.host.(interface{ IsReadOnlySeat(string) bool }); ok && checker.IsReadOnlySeat(sess.ID) {
			readOnlySeat = true
		}
	}
	for _, rawCall := range calls {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, "", ctxErr
		}

		call := cloneToolCall(rawCall)
		if strings.TrimSpace(call.ID) == "" {
			call.ID = storage.NewID()
		}

		tool, deniedReason := r.host.LookupTool(sess, call.Name)
		if tool == nil {
			msg := deniedReason
			if strings.TrimSpace(msg) == "" {
				msg = fmt.Sprintf("Tool %q is not registered.", call.Name)
			}
			if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": call.ID,
				"tool_name":    call.Name,
				"content":      msg,
				"is_error":     true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		effectiveApprovalPolicy := sess.ApprovalPolicy
		if policyOverride != "" {
			effectiveApprovalPolicy = policyOverride
		}

		execCtx := sdk.ToolExecContext{
			SessionID:           sess.ID,
			RunID:               runID,
			SourceChannel:       sourceChannel,
			Mode:                sess.Mode,
			Workspace:           ws,
			Incognito:           sess.Incognito,
			ApprovalPolicy:      effectiveApprovalPolicy,
			UnattendedDenyOnAsk: unattendedDenyOnAsk,
			ReadOnlySeat:        readOnlySeat,
		}

		var (
			risk     sdk.RiskLevel
			decision sdk.Decision
			summary  json.RawMessage
			evalErr  error
		)
		if r.approvalMgr != nil {
			risk, decision, summary, evalErr = r.approvalMgr.EvaluateToolCall(ctx, execCtx, tool, call.Arguments)
		} else {
			risk, summary, evalErr = tool.EvaluateRisk(ctx, execCtx, call.Arguments)
			if evalErr == nil {
				if risk == sdk.RiskL1Auto {
					decision = sdk.DecisionAllow
				} else {
					decision = sdk.DecisionDeny
				}
			}
		}

		if evalErr != nil {
			if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": call.ID,
				"tool_name":    call.Name,
				"content":      fmt.Sprintf("Tool call denied: %v", evalErr),
				"is_error":     true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		switch decision {
		case sdk.DecisionDeny:
			if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": call.ID,
				"tool_name":    call.Name,
				"content":      fmt.Sprintf("Tool %q is denied by approval policy.", call.Name),
				"is_error":     true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue

		case sdk.DecisionAsk:
			if unattendedDenyOnAsk {
				if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
					"tool_call_id": call.ID,
					"tool_name":    call.Name,
					"content":      fmt.Sprintf("Tool %q requires manual approval, which is blocked under this scheduled task's unattended smart_deny policy. Report this limitation and complete the run without executing it.", call.Name),
					"is_error":     true,
				}); appendErr != nil {
					return false, "", appendErr
				}
				continue
			}

			if r.approvalMgr == nil {
				if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
					"tool_call_id": call.ID,
					"tool_name":    call.Name,
					"content":      fmt.Sprintf("Tool %q requires approval, but no approval manager is configured.", call.Name),
					"is_error":     true,
				}); appendErr != nil {
					return false, "", appendErr
				}
				continue
			}

			rootID, err := r.host.ResolveRootSessionID(ctx, sess.ID)
			if err != nil {
				return false, "", fmt.Errorf("session: resolve root session for approval bubbling: %w", err)
			}

			sourceType := approval.SourceTypeAgent
			sourceID := "core"
			if sess.ParentSessionID != "" {
				sourceType = approval.SourceTypeSubagent
				if strings.TrimSpace(sess.SubagentRole) != "" {
					sourceID = strings.TrimSpace(sess.SubagentRole)
				}
			}

			rec, err := r.approvalMgr.CreatePending(ctx, approval.CreateApprovalInput{
				SessionID:       rootID,
				OriginSessionID: sess.ID,
				RunID:           runID,
				ToolCallID:      call.ID,
				SourceType:      sourceType,
				SourceID:        sourceID,
				ToolName:        call.Name,
				RiskLevel:       risk,
				Summary:         summary,
				Args:            call.Arguments,
			})
			if err != nil {
				return false, "", fmt.Errorf("session: create pending approval: %w", err)
			}

			if _, err := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventApprovalRequested, map[string]any{
				"approval_id":       rec.ID,
				"session_id":        rec.SessionID,
				"origin_session_id": rec.OriginSessionID,
				"tool_call_id":      rec.ToolCallID,
				"tool_name":         rec.ToolName,
				"risk_level":        rec.RiskLevel,
				"status":            rec.Status,
				"summary":           rec.Summary,
			}); err != nil {
				return false, "", fmt.Errorf("session: append approval_requested event: %w", err)
			}

			if err := r.host.UpdateStatus(ctx, sess.ID, sdk.SessionStatusWaitingApproval); err != nil {
				return false, "", err
			}

			r.host.PublishApprovalUpdated(rec)
			return true, rec.ID, nil

		case sdk.DecisionAllow:
			if execErr := r.executeApprovedTool(ctx, sess, ws, runID, sourceChannel, tool, call); execErr != nil {
				return false, "", execErr
			}

		default:
			if _, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": call.ID,
				"tool_name":    call.Name,
				"content":      fmt.Sprintf("Tool %q returned unsupported approval decision %q.", call.Name, decision),
				"is_error":     true,
			}); appendErr != nil {
				return false, "", appendErr
			}
		}
	}

	return false, "", nil
}

func (r *Runtime) executeApprovedTool(
	ctx context.Context,
	sess *sdk.Session,
	ws *sdk.Workspace,
	runID, sourceChannel string,
	tool sdk.Tool,
	call sdk.ToolCall,
) error {
	callCopy := cloneToolCall(call)

	if _, err := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolCall, map[string]any{
		"tool_call_id": callCopy.ID,
		"tool_name":    callCopy.Name,
		"arguments":    callCopy.Arguments,
	}); err != nil {
		return err
	}

	if r.hookPipe != nil {
		if err := r.hookPipe.BeforeToolCall(ctx, &callCopy); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, appendErr := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
				"tool_call_id": callCopy.ID,
				"tool_name":    callCopy.Name,
				"content":      fmt.Sprintf("Tool execution blocked by lifecycle hook: %v", err),
				"is_error":     true,
			})
			return appendErr
		}
	}

	execCtx := sdk.ToolExecContext{
		SessionID:     sess.ID,
		RunID:         runID,
		SourceChannel: sourceChannel,
		Mode:          sess.Mode,
		Workspace:     ws,
		Incognito:     sess.Incognito,
	}

	res, execErr := tool.Execute(ctx, execCtx, callCopy.Arguments)
	res.ToolCallID = callCopy.ID
	if strings.TrimSpace(res.ToolName) == "" {
		res.ToolName = callCopy.Name
	}

	if execErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res.IsError = true
		if strings.TrimSpace(res.Content) == "" {
			res.Content = execErr.Error()
		}
	}

	if r.hookPipe != nil {
		if hookErr := r.hookPipe.AfterToolCall(ctx, &res); hookErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(hookErr, sdk.ErrBlockedByHook) {
				res.IsError = true
				res.Content = fmt.Sprintf("Tool result blocked by lifecycle hook: %v", hookErr)
			} else {
				r.logger(ctx).Warn("after_tool_call hook returned error",
					slog.String("tool_name", callCopy.Name),
					slog.String("error", hookErr.Error()),
				)
			}
		}
	}

	if len(res.Content) > maxPersistedToolResultBytes {
		res.Content = tools.TruncateHeadTail(res.Content, maxPersistedToolResultBytes)
	}

	_, err := r.host.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, map[string]any{
		"tool_call_id": res.ToolCallID,
		"tool_name":    res.ToolName,
		"content":      res.Content,
		"is_error":     res.IsError,
		"job_id":       res.JobID,
	})
	return err
}

func (r *Runtime) setCancel(sessionID string, cancel context.CancelFunc) {
	r.mu.Lock()
	r.cancels[strings.TrimSpace(sessionID)] = cancel
	r.mu.Unlock()
}

func (r *Runtime) clearCancel(sessionID string) {
	r.mu.Lock()
	delete(r.cancels, strings.TrimSpace(sessionID))
	r.mu.Unlock()
}

func (r *Runtime) logger(ctx context.Context) *slog.Logger {
	if r.host != nil {
		if l := r.host.Logger(ctx); l != nil {
			return l
		}
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func attachAuditMeta(ctx context.Context, sess *sdk.Session, runID string) context.Context {
	source := approval.SourceTypeAgent
	if sess != nil && sess.ParentSessionID != "" {
		if role := strings.TrimSpace(sess.SubagentRole); role != "" {
			source = "subagent:" + role
		} else {
			source = approval.SourceTypeSubagent
		}
	}
	return hook.WithAuditMeta(ctx, hook.AuditMeta{
		Actor:     "local",
		Source:    source,
		SessionID: sess.ID,
		RunID:     runID,
	})
}

func normalizeRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return json.RawMessage("{}")
	}
	out := make(json.RawMessage, len(trimmed))
	copy(out, trimmed)
	return out
}

func cloneToolCall(tc sdk.ToolCall) sdk.ToolCall {
	return sdk.ToolCall{
		ID:        tc.ID,
		Name:      tc.Name,
		Arguments: normalizeRawJSON(tc.Arguments),
	}
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}

func stripMessageImages(messages []sdk.ChatMessage) {
	for i := range messages {
		if len(messages[i].Images) > 0 {
			messages[i].Images = nil
		}
	}
}

// isLikelyVisionRejectionError identifies 4xx/schema errors indicating a text-only model rejected
// multimodal image blocks, while avoiding retries on auth, rate-limit, timeout, or 5xx outages.
func isLikelyVisionRejectionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Never treat auth, rate-limit, quota, network, or 5xx outages as vision unsupported.
	for _, nonVision := range []string{
		"401", "403", "unauthorized", "invalid api key", "incorrect api key",
		"429", "rate limit", "quota", "insufficient", "billing",
		"500", "502", "503", "504", "connection refused", "no such host", "eof", "timed out", "timeout",
	} {
		if strings.Contains(msg, nonVision) {
			return false
		}
	}
	for _, signal := range []string{
		"image", "vision", "multimodal", "image_url", "media", "base64",
		"unknown variant", "expected a string", "invalid type", "invalid content",
		"content_type", "does not support", "not support", "unsupported",
		"400", "415", "422", "bad request", "unprocessable", "invalid_request", "invalid argument",
	} {
		if strings.Contains(msg, signal) {
			return true
		}
	}
	return false
}
