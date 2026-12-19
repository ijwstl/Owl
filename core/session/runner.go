package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

type workKind int

const (
	workKindTurn workKind = iota
	workKindApprovalResume
	workKindJobWakeup
)

type runPolicyOverride struct {
	approvalPolicy      sdk.SessionApprovalPolicy
	unattendedDenyOnAsk bool
}

type workItem struct {
	kind                   workKind
	runID                  string
	sourceChannel          string
	triggerEventSeq        int64
	approvalRec            *approval.ApprovalRecord
	jobCallback            *JobCallbackPayload
	approvalPolicyOverride sdk.SessionApprovalPolicy
	unattendedDenyOnAsk    bool
	resultCh               chan *RunOutcome
}

// sessionRunner serializes work items for a single sessionID while allowing all other
// sessions in the Scheduler to execute concurrently. No idle goroutine is retained once
// the session queue drains.
type sessionRunner struct {
	scheduler *Scheduler
	sessionID string

	mu             sync.Mutex
	running        bool
	queue          []*workItem
	cancelRun      context.CancelFunc
	idleCh         chan struct{}
	lastLLMSeenSeq int64
}

func (r *sessionRunner) enqueue(item *workItem) {
	r.mu.Lock()
	// Coalesce consecutive queued background-job wakeups when no caller is awaiting a specific
	// resultCh: all job_callback events are already persisted and will be processed together.
	if item.kind == workKindJobWakeup && item.resultCh == nil && len(r.queue) > 0 {
		last := r.queue[len(r.queue)-1]
		if last.kind == workKindJobWakeup && last.resultCh == nil {
			last.jobCallback = item.jobCallback
			if item.triggerEventSeq > last.triggerEventSeq {
				last.triggerEventSeq = item.triggerEventSeq
			}
			r.mu.Unlock()
			return
		}
	}
	r.queue = append(r.queue, item)
	if !r.running {
		r.running = true
		r.idleCh = make(chan struct{})
		go r.drainLoop()
	}
	r.mu.Unlock()
}

func (r *sessionRunner) waitIdle(ctx context.Context) error {
	for {
		r.mu.Lock()
		if !r.running && len(r.queue) == 0 {
			r.mu.Unlock()
			return nil
		}
		ch := r.idleCh
		r.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *sessionRunner) cancelActive() {
	r.mu.Lock()
	cancel := r.cancelRun
	dropped := r.queue
	r.queue = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, item := range dropped {
		if item.resultCh != nil {
			item.resultCh <- &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusIdle,
				Err:       context.Canceled,
			}
		}
	}
}

func (r *sessionRunner) drainLoop() {
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			r.running = false
			r.cancelRun = nil
			if r.idleCh != nil {
				close(r.idleCh)
				r.idleCh = nil
			}
			r.mu.Unlock()
			return
		}
		item := r.queue[0]
		r.queue = r.queue[1:]
		runCtx, cancel := context.WithCancel(r.scheduler.appCtx)
		r.cancelRun = cancel
		r.mu.Unlock()

		outcome := r.executeItem(runCtx, item)
		cancel()

		if item.resultCh != nil {
			item.resultCh <- outcome
		}
	}
}

func (r *sessionRunner) isTriggerAlreadySeenByLLM(triggerSeq int64) bool {
	if triggerSeq <= 0 {
		return false
	}
	r.mu.Lock()
	seen := r.lastLLMSeenSeq
	r.mu.Unlock()
	return triggerSeq <= seen
}

func (r *sessionRunner) resetLLMSeenSeq() {
	r.mu.Lock()
	r.lastLLMSeenSeq = 0
	r.mu.Unlock()
}

func (r *sessionRunner) markLLMSeenSeq(seq int64) {
	if seq <= 0 {
		return
	}
	r.mu.Lock()
	if seq > r.lastLLMSeenSeq {
		r.lastLLMSeenSeq = seq
	}
	r.mu.Unlock()
}

func (r *sessionRunner) executeItem(runCtx context.Context, item *workItem) *RunOutcome {
	switch item.kind {
	case workKindTurn:
		// If a user message arrived while an earlier multi-step ReAct turn was running and that
		// turn's subsequent LLM call already included triggerEventSeq in its prompt, skip a duplicate turn.
		if item.resultCh == nil && r.isTriggerAlreadySeenByLLM(item.triggerEventSeq) {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusIdle,
			}
		}
		return r.runAgentLoop(runCtx, item.runID, item.sourceChannel, false, nil, runPolicyOverride{
			approvalPolicy:      item.approvalPolicyOverride,
			unattendedDenyOnAsk: item.unattendedDenyOnAsk,
		})

	case workKindJobWakeup:
		sess, err := r.scheduler.store.GetSession(runCtx, r.sessionID)
		if err != nil {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusError,
				Err:       err,
			}
		}
		// Do not interrupt a suspended approval batch with an unprompted LLM turn; the
		// job_callback event is already persisted and will be visible once approval resumes.
		if sess.Status == sdk.SessionStatusWaitingApproval {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusWaitingApproval,
			}
		}
		if item.resultCh == nil && r.isTriggerAlreadySeenByLLM(item.triggerEventSeq) {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusIdle,
			}
		}
		return r.runAgentLoop(runCtx, item.runID, item.sourceChannel, false, item.jobCallback, runPolicyOverride{})

	case workKindApprovalResume:
		return r.executeApprovalResume(runCtx, item)

	default:
		return &RunOutcome{
			SessionID: r.sessionID,
			RunID:     item.runID,
			Status:    sdk.SessionStatusError,
			Err:       fmt.Errorf("session: unknown work kind %d", item.kind),
		}
	}
}

func (r *sessionRunner) executeApprovalResume(runCtx context.Context, item *workItem) *RunOutcome {
	rec := item.approvalRec
	if rec == nil {
		return &RunOutcome{
			SessionID: r.sessionID,
			RunID:     item.runID,
			Status:    sdk.SessionStatusError,
			Err:       errors.New("session: missing approval record on resume"),
		}
	}

	s := r.scheduler
	runID := rec.RunID
	if runID == "" {
		runID = item.runID
	}

	runCtx = logging.WithTrace(runCtx, logging.TraceFields{
		TraceID:   runID,
		SessionID: r.sessionID,
		RunID:     runID,
		Component: "session",
	})

	sess, err := s.store.GetSession(runCtx, r.sessionID)
	if err != nil {
		return r.finishWithError(runCtx, runID, item.sourceChannel, err)
	}
	runCtx = attachAuditMeta(runCtx, sess, runID)

	ws, err := s.loadWorkspaceForSession(runCtx, sess)
	if err != nil {
		return r.finishWithError(runCtx, runID, item.sourceChannel, err)
	}

	if err := s.store.UpdateStatus(runCtx, r.sessionID, sdk.SessionStatusRunning); err != nil {
		return r.finishWithError(runCtx, runID, item.sourceChannel, err)
	}
	sess.Status = sdk.SessionStatusRunning

	if rec.Status == sdk.ApprovalApproved {
		var (
			tool sdk.Tool
			ok   bool
		)
		if s.toolReg != nil {
			tool, ok = s.toolReg.Get(rec.ToolName)
		}
		if !ok {
			if _, appendErr := s.store.AppendEvent(runCtx, r.sessionID, runID, item.sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: rec.ToolCallID,
				ToolName:   rec.ToolName,
				Content:    fmt.Sprintf("Approved tool %q is no longer registered.", rec.ToolName),
				IsError:    true,
			}); appendErr != nil {
				return r.finishWithError(runCtx, runID, item.sourceChannel, appendErr)
			}
		} else {
			call := sdk.ToolCall{
				ID:        rec.ToolCallID,
				Name:      rec.ToolName,
				Arguments: normalizeRawJSON(rec.Args),
			}
			if execErr := r.executeApprovedTool(runCtx, sess, ws, runID, item.sourceChannel, tool, call); execErr != nil {
				return r.finishWithError(runCtx, runID, item.sourceChannel, execErr)
			}
		}
	} else {
		msg := fmt.Sprintf("User rejected tool call %q.", rec.ToolName)
		if reason := strings.TrimSpace(rec.RejectReason); reason != "" {
			msg = fmt.Sprintf("User rejected tool call %q. Reason: %s", rec.ToolName, reason)
		}
		if _, appendErr := s.store.AppendEvent(runCtx, r.sessionID, runID, item.sourceChannel, sdk.EventToolResult, ToolResultPayload{
			ToolCallID: rec.ToolCallID,
			ToolName:   rec.ToolName,
			Content:    msg,
			IsError:    true,
		}); appendErr != nil {
			return r.finishWithError(runCtx, runID, item.sourceChannel, appendErr)
		}
	}

	// Continue draining any remaining pending tool_calls in the same assistant_message batch
	// and then resume the ReAct LLM loop seamlessly (works identically after process restart).
	return r.runAgentLoop(runCtx, runID, item.sourceChannel, true, nil, runPolicyOverride{})
}

func (r *sessionRunner) runAgentLoop(
	runCtx context.Context,
	runID, sourceChannel string,
	startFromPending bool,
	trailingCallback *JobCallbackPayload,
	policyOverride runPolicyOverride,
) *RunOutcome {
	s := r.scheduler
	if runID == "" {
		runID = storage.NewID()
	}
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}

	runCtx = logging.WithTrace(runCtx, logging.TraceFields{
		TraceID:   runID,
		SessionID: r.sessionID,
		RunID:     runID,
		Component: "session",
	})

	sess, err := s.store.GetSession(runCtx, r.sessionID)
	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	runCtx = attachAuditMeta(runCtx, sess, runID)

	ws, err := s.loadWorkspaceForSession(runCtx, sess)
	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}

	if sess.Status != sdk.SessionStatusRunning {
		if err := s.store.UpdateStatus(runCtx, r.sessionID, sdk.SessionStatusRunning); err != nil {
			return r.finishWithError(runCtx, runID, sourceChannel, err)
		}
		sess.Status = sdk.SessionStatusRunning
	}

	// If resuming from a suspended approval, first drain any remaining unexecuted tool_calls
	// belonging to the same assistant_message batch before calling the LLM again.
	if startFromPending {
		events, err := s.store.ListActiveBranchEvents(runCtx, r.sessionID)
		if err != nil {
			return r.finishWithError(runCtx, runID, sourceChannel, err)
		}
		_, pendingCalls := ProjectChatMessages(events)
		if len(pendingCalls) > 0 {
			suspended, approvalID, batchErr := r.executeToolBatch(runCtx, sess, ws, runID, sourceChannel, pendingCalls, policyOverride)
			if batchErr != nil {
				return r.finishWithError(runCtx, runID, sourceChannel, batchErr)
			}
			if suspended {
				return &RunOutcome{
					SessionID:         r.sessionID,
					RunID:             runID,
					Status:            sdk.SessionStatusWaitingApproval,
					PendingApprovalID: approvalID,
				}
			}
		}
	}

	var (
		turns         int
		lastContent   string
		lastReasoning string
	)

	for {
		if err := runCtx.Err(); err != nil {
			return r.finishWithError(runCtx, runID, sourceChannel, err)
		}

		// Hot-read latest config snapshot every ReAct turn so runtime parameter edits apply live.
		cfg := s.currentConfig()
		maxTurns := cfg.Runtime.MaxToolTurns
		if maxTurns <= 0 {
			maxTurns = defaultMaxToolTurns
		}
		if turns >= maxTurns {
			msg := fmt.Sprintf("Reached maximum tool turns (%d); stopping execution.", maxTurns)
			_, _ = s.store.AppendEvent(runCtx, r.sessionID, runID, sourceChannel, sdk.EventSystemNotice, SystemNoticePayload{
				Level:   "warn",
				Message: msg,
			})
			_ = s.store.UpdateStatus(runCtx, r.sessionID, sdk.SessionStatusIdle)
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     runID,
				Status:    sdk.SessionStatusIdle,
				Content:   lastContent,
				Reasoning: lastReasoning,
				Err:       ErrMaxToolTurns,
			}
		}
		turns++

		if s.modelResolver == nil {
			return r.finishWithError(runCtx, runID, sourceChannel, errors.New("session: model resolver is not configured"))
		}
		provider, modelName, err := s.modelResolver(runCtx, cfg, sess)
		if err != nil {
			return r.finishWithError(runCtx, runID, sourceChannel, fmt.Errorf("session: resolve model: %w", err))
		}
		if provider == nil {
			return r.finishWithError(runCtx, runID, sourceChannel, errors.New("session: model resolver returned nil provider"))
		}
		if strings.TrimSpace(modelName) == "" {
			modelName = strings.TrimSpace(sess.ModelOverride)
		}

		turnCtx := hook.WithAuditMeta(runCtx, hook.AuditMeta{
			ProviderID: provider.ID(),
			Model:      modelName,
		})

		// Assemble messages: dynamic System Prompt (if PromptComposer attached) + projected branch events.
		events, err := s.store.ListActiveBranchEvents(turnCtx, r.sessionID)
		if err != nil {
			return r.finishWithError(turnCtx, runID, sourceChannel, err)
		}
		var maxSeenSeq int64
		if len(events) > 0 {
			maxSeenSeq = events[len(events)-1].Seq
		}
		historyMsgs, _ := ProjectChatMessages(events)
		historyMsgs = SanitizeMessagesForLLM(historyMsgs)

		// If a job callback arrived while the previous turn was mid-stream, its persisted event
		// may precede that turn's assistant_message. Ensure the wakeup LLM request ends on a
		// user message carrying the job callback summary.
		if turns == 1 && trailingCallback != nil && len(historyMsgs) > 0 && historyMsgs[len(historyMsgs)-1].Role == "assistant" {
			historyMsgs = append(historyMsgs, sdk.ChatMessage{
				Role:    "user",
				Content: formatJobCallbackForModel(*trailingCallback),
			})
		}

		messages := make([]sdk.ChatMessage, 0, len(historyMsgs)+1)
		if s.promptComposer != nil {
			var skillSummaries []string
			if s.skillSummaries != nil {
				skillSummaries, _ = s.skillSummaries(turnCtx, sess.Mode, ws)
			}
			effectivePolicy := sess.ApprovalPolicy
			if policyOverride.approvalPolicy != "" {
				effectivePolicy = policyOverride.approvalPolicy
			}
			composed, err := s.promptComposer.Compose(turnCtx, memory.ComposeInput{
				Mode:           sess.Mode,
				Workspace:      ws,
				Incognito:      sess.Incognito,
				ApprovalPolicy: effectivePolicy,
				SubagentRole:   sess.SubagentRole,
				ActiveTools:    s.activeToolDescriptorsForSession(sess),
				SkillSummaries: skillSummaries,
			})
			if err != nil {
				return r.finishWithError(turnCtx, runID, sourceChannel, fmt.Errorf("session: compose system prompt: %w", err))
			}
			if composed != nil && strings.TrimSpace(composed.FullPrompt) != "" {
				sysContent := composed.FullPrompt
				if explicitBlock := s.buildExplicitSkillsBlock(turnCtx, sess, ws, historyMsgs); explicitBlock != "" {
					sysContent += "\n\n" + explicitBlock
				}
				messages = append(messages, sdk.ChatMessage{
					Role:    "system",
					Content: sysContent,
				})
			} else if explicitBlock := s.buildExplicitSkillsBlock(turnCtx, sess, ws, historyMsgs); explicitBlock != "" {
				messages = append(messages, sdk.ChatMessage{
					Role:    "system",
					Content: explicitBlock,
				})
			}
		} else if explicitBlock := s.buildExplicitSkillsBlock(turnCtx, sess, ws, historyMsgs); explicitBlock != "" {
			messages = append(messages, sdk.ChatMessage{
				Role:    "system",
				Content: explicitBlock,
			})
		}
		messages = append(messages, historyMsgs...)

		modelCaps := cfg.ResolveModelCapabilities(provider.ID(), modelName)
		if modelCaps.Vision {
			s.attachVisionImages(messages, ws)
		}
		chatReq := sdk.ChatRequest{
			SessionID:      r.sessionID,
			RunID:          runID,
			ProviderID:     provider.ID(),
			Model:          modelName,
			Messages:       messages,
			Tools:          s.toolSchemasForSession(sess),
			MaxTokens:      modelCaps.MaxOutputTokens,
			ThinkingEffort: modelCaps.ThinkingEffort,
		}

		if s.hookPipe != nil {
			if err := s.hookPipe.BeforeLLMCall(turnCtx, &chatReq); err != nil {
				return r.finishWithError(turnCtx, runID, sourceChannel, err)
			}
		}

		chunkCh, err := provider.ChatStream(turnCtx, chatReq)
		if err != nil {
			return r.finishWithError(turnCtx, runID, sourceChannel, err)
		}
		r.markLLMSeenSeq(maxSeenSeq)

		chatResp, err := r.consumeStream(turnCtx, runID, chunkCh)
		if err != nil {
			return r.finishWithError(turnCtx, runID, sourceChannel, err)
		}

		if s.hookPipe != nil {
			if err := s.hookPipe.AfterLLMCall(turnCtx, &chatResp); err != nil {
				return r.finishWithError(turnCtx, runID, sourceChannel, err)
			}
		}

		lastContent = chatResp.Content
		lastReasoning = chatResp.Reasoning

		if _, err := s.store.AppendEvent(turnCtx, r.sessionID, runID, sourceChannel, sdk.EventAssistantMessage, AssistantMessagePayload{
			Content:            chatResp.Content,
			Reasoning:          chatResp.Reasoning,
			ToolCalls:          chatResp.ToolCalls,
			FinishReason:       chatResp.FinishReason,
			Model:              chatReq.Model,
			ProviderID:         provider.ID(),
			PromptTokens:       chatResp.PromptTokens,
			CachedPromptTokens: chatResp.CachedPromptTokens,
			OutputTokens:       chatResp.OutputTokens,
			DurationMs:         chatResp.DurationMs,
			FirstTokenMs:       chatResp.FirstTokenMs,
			TokensPerSec:       chatResp.TokensPerSec,
			ContextMaxTokens:   resolveMaxContextTokens(cfg, provider.ID(), chatReq.Model),
		}); err != nil {
			return r.finishWithError(turnCtx, runID, sourceChannel, err)
		}

		// Final text turn with no tool calls: transition cleanly back to idle.
		if len(chatResp.ToolCalls) == 0 {
			if err := s.store.UpdateStatus(turnCtx, r.sessionID, sdk.SessionStatusIdle); err != nil {
				return r.finishWithError(turnCtx, runID, sourceChannel, err)
			}
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     runID,
				Status:    sdk.SessionStatusIdle,
				Content:   chatResp.Content,
				Reasoning: chatResp.Reasoning,
			}
		}

		// Execute requested tool_calls sequentially; may suspend statelessly if any hits L2/L3 approval.
		suspended, approvalID, batchErr := r.executeToolBatch(turnCtx, sess, ws, runID, sourceChannel, chatResp.ToolCalls, policyOverride)
		if batchErr != nil {
			return r.finishWithError(turnCtx, runID, sourceChannel, batchErr)
		}
		if suspended {
			return &RunOutcome{
				SessionID:         r.sessionID,
				RunID:             runID,
				Status:            sdk.SessionStatusWaitingApproval,
				Content:           chatResp.Content,
				Reasoning:         chatResp.Reasoning,
				PendingApprovalID: approvalID,
			}
		}
	}
}

func (r *sessionRunner) consumeStream(ctx context.Context, runID string, chunkCh <-chan sdk.ChatChunk) (sdk.ChatResponse, error) {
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
		if r.scheduler.bus != nil {
			r.scheduler.bus.Publish(BusEvent{
				Type:      BusEventStreamDelta,
				SessionID: r.sessionID,
				Payload: StreamDeltaPayload{
					SessionID:      r.sessionID,
					RunID:          runID,
					ContentDelta:   pendingContent.String(),
					ReasoningDelta: pendingReasoning.String(),
					OutputTokens:   estOut,
					FirstTokenMs:   firstTokenAt.Sub(streamStart).Milliseconds(),
					TokensPerSec:   liveTps,
				},
			})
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

func (r *sessionRunner) executeToolBatch(
	ctx context.Context,
	sess *sdk.Session,
	ws *sdk.Workspace,
	runID, sourceChannel string,
	calls []sdk.ToolCall,
	policyOverride runPolicyOverride,
) (suspended bool, approvalID string, err error) {
	s := r.scheduler
	filter := s.toolFilterFor(sess.ID)

	for _, rawCall := range calls {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, "", ctxErr
		}

		call := cloneToolCall(rawCall)
		if strings.TrimSpace(call.ID) == "" {
			call.ID = storage.NewID()
		}

		var (
			tool sdk.Tool
			ok   bool
		)
		if s.toolReg != nil {
			tool, ok = s.toolReg.Get(call.Name)
		}
		if !ok {
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool %q is not registered.", call.Name),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		if sess.Mode == sdk.SessionModeChat && !tool.AllowedInChat() {
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool %q is not allowed in chat mode. Upgrade the session to task mode with a workspace first.", call.Name),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		wsScopeID := ""
		if sess.Mode == sdk.SessionModeTask {
			wsScopeID = sess.WorkspaceID
		}
		if s.toolReg != nil {
			if _, allowedInScope := s.toolReg.GetForSession(call.Name, sess.Mode, wsScopeID); !allowedInScope {
				if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
					ToolCallID: call.ID,
					ToolName:   call.Name,
					Content:    fmt.Sprintf("Tool %q is disabled or outside this session's workspace scope.", call.Name),
					IsError:    true,
				}); appendErr != nil {
					return false, "", appendErr
				}
				continue
			}
		}

		if filter != nil && !filter(tool, sess) {
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool %q is not permitted in this session.", call.Name),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		effectiveApprovalPolicy := sess.ApprovalPolicy
		if policyOverride.approvalPolicy != "" {
			effectiveApprovalPolicy = policyOverride.approvalPolicy
		}

		execCtx := sdk.ToolExecContext{
			SessionID:           sess.ID,
			RunID:               runID,
			SourceChannel:       sourceChannel,
			Mode:                sess.Mode,
			Workspace:           ws,
			Incognito:           sess.Incognito,
			ApprovalPolicy:      effectiveApprovalPolicy,
			UnattendedDenyOnAsk: policyOverride.unattendedDenyOnAsk,
		}

		var (
			risk     sdk.RiskLevel
			decision sdk.Decision
			summary  json.RawMessage
			evalErr  error
		)
		if s.approvalMgr != nil {
			risk, decision, summary, evalErr = s.approvalMgr.EvaluateToolCall(ctx, execCtx, tool, call.Arguments)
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

		// Risk evaluation hard-stops (e.g., sdk.ErrProtectedMemoryFile or invalid arguments)
		// are fed back to the LLM as error tool_result events rather than crashing the loop.
		if evalErr != nil {
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool call denied: %v", evalErr),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue
		}

		switch decision {
		case sdk.DecisionDeny:
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool %q is denied by approval policy.", call.Name),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
			continue

		case sdk.DecisionAsk:
			if policyOverride.unattendedDenyOnAsk {
				if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
					ToolCallID: call.ID,
					ToolName:   call.Name,
					Content:    fmt.Sprintf("Tool %q requires manual approval, which is blocked under this scheduled task's unattended smart_deny policy. Report this limitation and complete the run without executing it.", call.Name),
					IsError:    true,
				}); appendErr != nil {
					return false, "", appendErr
				}
				continue
			}

			if s.approvalMgr == nil {
				if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
					ToolCallID: call.ID,
					ToolName:   call.Name,
					Content:    fmt.Sprintf("Tool %q requires approval, but no approval manager is configured.", call.Name),
					IsError:    true,
				}); appendErr != nil {
					return false, "", appendErr
				}
				continue
			}

			rootID, err := s.store.ResolveRootSessionID(ctx, sess.ID)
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

			rec, err := s.approvalMgr.CreatePending(ctx, approval.CreateApprovalInput{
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

			if _, err := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventApprovalRequested, ApprovalEventPayload{
				ApprovalID:      rec.ID,
				SessionID:       rec.SessionID,
				OriginSessionID: rec.OriginSessionID,
				ToolCallID:      rec.ToolCallID,
				ToolName:        rec.ToolName,
				RiskLevel:       rec.RiskLevel,
				Status:          rec.Status,
				Summary:         rec.Summary,
			}); err != nil {
				return false, "", fmt.Errorf("session: append approval_requested event: %w", err)
			}

			if err := s.store.UpdateStatus(ctx, sess.ID, sdk.SessionStatusWaitingApproval); err != nil {
				return false, "", err
			}

			if s.bus != nil {
				s.bus.Publish(BusEvent{
					Type:          BusEventApprovalUpdated,
					SessionID:     rec.OriginSessionID,
					RootSessionID: rec.SessionID,
					Payload:       rec,
				})
			}

			// Stateless suspension: exit turn goroutine immediately without holding memory state.
			return true, rec.ID, nil

		case sdk.DecisionAllow:
			if execErr := r.executeApprovedTool(ctx, sess, ws, runID, sourceChannel, tool, call); execErr != nil {
				return false, "", execErr
			}

		default:
			if _, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("Tool %q returned unsupported approval decision %q.", call.Name, decision),
				IsError:    true,
			}); appendErr != nil {
				return false, "", appendErr
			}
		}
	}

	return false, "", nil
}

func (r *sessionRunner) executeApprovedTool(
	ctx context.Context,
	sess *sdk.Session,
	ws *sdk.Workspace,
	runID, sourceChannel string,
	tool sdk.Tool,
	call sdk.ToolCall,
) error {
	s := r.scheduler
	callCopy := cloneToolCall(call)

	if _, err := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolCall, ToolCallPayload{
		ToolCallID: callCopy.ID,
		ToolName:   callCopy.Name,
		Arguments:  callCopy.Arguments,
	}); err != nil {
		return err
	}

	if s.hookPipe != nil {
		if err := s.hookPipe.BeforeToolCall(ctx, &callCopy); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, appendErr := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: callCopy.ID,
				ToolName:   callCopy.Name,
				Content:    fmt.Sprintf("Tool execution blocked by lifecycle hook: %v", err),
				IsError:    true,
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

	if s.hookPipe != nil {
		if hookErr := s.hookPipe.AfterToolCall(ctx, &res); hookErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(hookErr, sdk.ErrBlockedByHook) {
				res.IsError = true
				res.Content = fmt.Sprintf("Tool result blocked by lifecycle hook: %v", hookErr)
			} else {
				s.logger(ctx).Warn("after_tool_call hook returned error",
					slog.String("tool_name", callCopy.Name),
					slog.String("error", hookErr.Error()),
				)
			}
		}
	}

	const maxPersistedToolResultBytes = 64 * 1024
	if len(res.Content) > maxPersistedToolResultBytes {
		res.Content = tools.TruncateHeadTail(res.Content, maxPersistedToolResultBytes)
	}

	_, err := s.store.AppendEvent(ctx, sess.ID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
		ToolCallID: res.ToolCallID,
		ToolName:   res.ToolName,
		Content:    res.Content,
		IsError:    res.IsError,
		JobID:      res.JobID,
	})
	return err
}

func (r *sessionRunner) finishWithError(runCtx context.Context, runID, sourceChannel string, err error) *RunOutcome {
	s := r.scheduler
	isCanceled := errors.Is(err, context.Canceled) || (runCtx != nil && errors.Is(runCtx.Err(), context.Canceled))

	cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupWriteTimeout)
	defer cancel()

	if isCanceled {
		if sess, getErr := s.store.GetSession(cleanupCtx, r.sessionID); getErr == nil && sess.Status != sdk.SessionStatusIdle {
			_ = s.store.UpdateStatus(cleanupCtx, r.sessionID, sdk.SessionStatusIdle)
		}
		return &RunOutcome{
			SessionID: r.sessionID,
			RunID:     runID,
			Status:    sdk.SessionStatusIdle,
			Err:       context.Canceled,
		}
	}

	s.logger(runCtx).Error("session turn failed",
		slog.String("session_id", r.sessionID),
		slog.String("run_id", runID),
		slog.String("error", err.Error()),
	)

	_, _ = s.store.AppendEvent(cleanupCtx, r.sessionID, runID, sourceChannel, sdk.EventSystemNotice, SystemNoticePayload{
		Level:   "error",
		Message: err.Error(),
	})
	_ = s.store.updateStatusWithError(cleanupCtx, r.sessionID, sdk.SessionStatusError, err.Error())

	return &RunOutcome{
		SessionID: r.sessionID,
		RunID:     runID,
		Status:    sdk.SessionStatusError,
		Err:       err,
	}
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

func (s *Scheduler) buildExplicitSkillsBlock(ctx context.Context, sess *sdk.Session, ws *sdk.Workspace, history []sdk.ChatMessage) string {
	if s == nil || s.skillLoader == nil || sess == nil || len(history) == 0 {
		return ""
	}
	// Find the most recent user message to extract explicitly invoked `[Skill: <key>]` directives.
	var lastUser string
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" {
			lastUser = history[i].Content
			break
		}
	}
	if lastUser == "" {
		return ""
	}
	_, _, skillKeys := extractUserPromptMeta(lastUser)
	if len(skillKeys) == 0 {
		return ""
	}

	seen := make(map[string]struct{}, len(skillKeys))
	var blocks []string
	for _, key := range skillKeys {
		norm := strings.ToLower(strings.TrimSpace(key))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}

		body, err := s.skillLoader(ctx, key, sess.Mode, ws)
		if err != nil || strings.TrimSpace(body) == "" {
			continue
		}
		blocks = append(blocks, strings.TrimSpace(body))
	}
	if len(blocks) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("## Explicitly Invoked Skills (User Selected via `/`)\n")
	b.WriteString("The user explicitly requested the following skill(s) for this turn. Follow their instructions carefully:\n\n")
	b.WriteString(strings.Join(blocks, "\n\n---\n\n"))
	return b.String()
}

const (
	maxVisionImageBytes   = 10 * 1024 * 1024 // 10 MiB per image
	maxVisionImagesPerMsg = 6
)

func (s *Scheduler) attachVisionImages(messages []sdk.ChatMessage, ws *sdk.Workspace) {
	if len(messages) == 0 {
		return
	}
	allowedRoots := make([]string, 0, 4)
	if s.dataDir != "" {
		if canon, err := workspace.CanonicalizePath(filepath.Join(s.dataDir, "attachments")); err == nil {
			allowedRoots = append(allowedRoots, canon)
		}
	}
	if ws != nil {
		for _, wp := range ws.Paths {
			if canon, err := workspace.CanonicalizePath(wp.Path); err == nil {
				allowedRoots = append(allowedRoots, canon)
			}
		}
	}
	if len(allowedRoots) == 0 {
		return
	}

	for i := range messages {
		if messages[i].Role != "user" || len(messages[i].Images) > 0 {
			continue
		}
		paths := extractAttachedImagePaths(messages[i].Content)
		if len(paths) == 0 {
			continue
		}
		imgs := make([]sdk.ImagePart, 0, len(paths))
		for _, rawPath := range paths {
			if len(imgs) >= maxVisionImagesPerMsg {
				break
			}
			canon, err := workspace.CanonicalizePath(rawPath)
			if err != nil {
				continue
			}
			within := false
			for _, root := range allowedRoots {
				if workspace.IsWithinDir(canon, root) {
					within = true
					break
				}
			}
			if !within {
				continue
			}
			info, err := os.Stat(canon)
			if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxVisionImageBytes {
				continue
			}
			mime := visionMIMEFromExt(filepath.Ext(canon))
			if mime == "" {
				continue
			}
			data, err := os.ReadFile(canon)
			if err != nil || len(data) == 0 {
				continue
			}
			imgs = append(imgs, sdk.ImagePart{
				MIMEType: mime,
				Base64:   base64.StdEncoding.EncodeToString(data),
			})
		}
		if len(imgs) > 0 {
			messages[i].Images = imgs
		}
	}
}

func extractAttachedImagePaths(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[Attached Image:") && strings.HasSuffix(trimmed, "]") {
			p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached Image:"), "]"))
			if p != "" {
				out = append(out, p)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[Attached File:") && strings.HasSuffix(trimmed, "]") {
			p := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached File:"), "]"))
			if p != "" && visionMIMEFromExt(filepath.Ext(p)) != "" {
				out = append(out, p)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[Attached Folder:") || strings.HasPrefix(trimmed, "[Skill:") {
			continue
		}
		break
	}
	return out
}

func visionMIMEFromExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return ""
	}
}
