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
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/runtime/native"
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
	readOnlySeat        bool
	extraSystemPrompt   string
	promptOverride      string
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
	readOnlySeat           bool
	extraSystemPrompt      string
	promptOverride         string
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
	activeRunID           string
	activeRuntime         sdk.AgentRuntime
	idleCh                chan struct{}
	lastLLMSeenSeq        int64
	externalHistorySeeded bool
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
	rt := r.activeRuntime
	runID := r.activeRunID
	dropped := r.queue
	r.queue = nil
	r.mu.Unlock()

	if rt != nil && rt.Kind() != sdk.RuntimeKindNative {
		cancelCtx, cancelTimeout := context.WithTimeout(context.Background(), 2*time.Second)
		_ = rt.Cancel(cancelCtx, r.sessionID, runID)
		cancelTimeout()
	}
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

func (r *sessionRunner) setActiveRuntime(rt sdk.AgentRuntime, runID string) {
	r.mu.Lock()
	r.activeRuntime = rt
	r.activeRunID = runID
	r.mu.Unlock()
}

func (r *sessionRunner) clearActiveRuntime() {
	r.mu.Lock()
	r.activeRuntime = nil
	r.activeRunID = ""
	r.mu.Unlock()
}

func (r *sessionRunner) drainLoop() {
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			r.running = false
			r.cancelRun = nil
			r.activeRuntime = nil
			r.activeRunID = ""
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
		r.clearActiveRuntime()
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
	r.externalHistorySeeded = false
	r.mu.Unlock()
}

func (r *sessionRunner) isExternalHistorySeeded() bool {
	r.mu.Lock()
	v := r.externalHistorySeeded
	r.mu.Unlock()
	return v
}

func (r *sessionRunner) setExternalHistorySeeded(v bool) {
	r.mu.Lock()
	r.externalHistorySeeded = v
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
		if item.resultCh == nil && r.isTriggerAlreadySeenByLLM(item.triggerEventSeq) {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     item.runID,
				Status:    sdk.SessionStatusIdle,
			}
		}
		return r.runRuntimeTurn(runCtx, item.runID, item.sourceChannel, false, nil, runPolicyOverride{
			approvalPolicy:      item.approvalPolicyOverride,
			unattendedDenyOnAsk: item.unattendedDenyOnAsk,
			readOnlySeat:        item.readOnlySeat,
			extraSystemPrompt:   item.extraSystemPrompt,
			promptOverride:      item.promptOverride,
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
		return r.runRuntimeTurn(runCtx, item.runID, item.sourceChannel, false, item.jobCallback, runPolicyOverride{})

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

	runID := rec.RunID
	if runID == "" {
		runID = item.runID
	}
	sourceChannel := strings.TrimSpace(item.sourceChannel)
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}

	runCtx = logging.WithTrace(runCtx, logging.TraceFields{
		TraceID:   runID,
		SessionID: r.sessionID,
		RunID:     runID,
		Component: "session",
	})

	rt := r.scheduler.nativeRuntime
	r.setActiveRuntime(rt, runID)

	sink := r.newNativeStreamSink(runID)
	res, err := rt.ExecuteApprovalResume(runCtx, sdk.RuntimeTurnRequest{
		SessionID:     r.sessionID,
		RunID:         runID,
		SourceChannel: sourceChannel,
	}, rec, sink)
	if err != nil {
		if errors.Is(err, ErrMaxToolTurns) && res != nil {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     runID,
				Status:    res.Status,
				Content:   res.Content,
				Reasoning: res.Reasoning,
				Err:       err,
			}
		}
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	if res == nil {
		return &RunOutcome{
			SessionID: r.sessionID,
			RunID:     runID,
			Status:    sdk.SessionStatusIdle,
		}
	}
	return &RunOutcome{
		SessionID:         r.sessionID,
		RunID:             runID,
		Status:            res.Status,
		Content:           res.Content,
		Reasoning:         res.Reasoning,
		PendingApprovalID: res.PendingApprovalID,
	}
}

func (r *sessionRunner) runRuntimeTurn(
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

	rt, err := s.resolveRuntime(runCtx, sess.RuntimeID)
	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	r.setActiveRuntime(rt, runID)

	if rt.Kind() == sdk.RuntimeKindNative {
		return r.runNativeTurn(runCtx, rt, runID, sourceChannel, startFromPending, trailingCallback, policyOverride)
	}
	return r.runExternalRuntimeTurn(runCtx, sess, rt, runID, sourceChannel, trailingCallback, policyOverride)
}

func (r *sessionRunner) runNativeTurn(
	runCtx context.Context,
	rt sdk.AgentRuntime,
	runID, sourceChannel string,
	startFromPending bool,
	trailingCallback *JobCallbackPayload,
	policyOverride runPolicyOverride,
) *RunOutcome {
	var trailingCtx string
	if trailingCallback != nil {
		trailingCtx = formatJobCallbackForModel(*trailingCallback)
	}

	sink := r.newNativeStreamSink(runID)
	readOnlySeat := policyOverride.readOnlySeat || r.scheduler.IsSessionReadOnly(r.sessionID)
	res, err := rt.RunTurn(runCtx, sdk.RuntimeTurnRequest{
		SessionID:           r.sessionID,
		RunID:               runID,
		SourceChannel:       sourceChannel,
		ApprovalPolicy:      policyOverride.approvalPolicy,
		UnattendedDenyOnAsk: policyOverride.unattendedDenyOnAsk,
		ReadOnlySeat:        readOnlySeat,
		StartFromPending:    startFromPending,
		TrailingContext:     trailingCtx,
	}, sink)
	if err != nil {
		if errors.Is(err, ErrMaxToolTurns) && res != nil {
			return &RunOutcome{
				SessionID: r.sessionID,
				RunID:     runID,
				Status:    res.Status,
				Content:   res.Content,
				Reasoning: res.Reasoning,
				Err:       err,
			}
		}
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	if res == nil {
		return &RunOutcome{
			SessionID: r.sessionID,
			RunID:     runID,
			Status:    sdk.SessionStatusIdle,
		}
	}
	return &RunOutcome{
		SessionID:         r.sessionID,
		RunID:             runID,
		Status:            res.Status,
		Content:           res.Content,
		Reasoning:         res.Reasoning,
		PendingApprovalID: res.PendingApprovalID,
	}
}

func (r *sessionRunner) runExternalRuntimeTurn(
	runCtx context.Context,
	sess *sdk.Session,
	rt sdk.AgentRuntime,
	runID, sourceChannel string,
	trailingCallback *JobCallbackPayload,
	policyOverride runPolicyOverride,
) *RunOutcome {
	s := r.scheduler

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

	effectivePolicy := sess.ApprovalPolicy
	if policyOverride.approvalPolicy != "" {
		effectivePolicy = policyOverride.approvalPolicy
	}

	prevExternalSessionID := strings.TrimSpace(sess.ExternalSessionID)
	readOnlySeat := policyOverride.readOnlySeat || s.IsSessionReadOnly(r.sessionID)
	spec := s.buildRuntimeSessionSpec(runCtx, sess, ws, effectivePolicy, policyOverride.unattendedDenyOnAsk)
	if readOnlySeat {
		spec.ReadOnlySeat = true
		spec.PrimaryReadOnly = true
		for i := range spec.AdditionalDirs {
			spec.AdditionalDirs[i].ReadOnly = true
		}
	}

	extSessID, err := rt.EnsureSession(runCtx, spec)
	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	extSessID = strings.TrimSpace(extSessID)
	startedFreshExternalSession := (prevExternalSessionID == "" && !r.isExternalHistorySeeded()) ||
		(extSessID != "" && prevExternalSessionID != "" && extSessID != prevExternalSessionID)
	if extSessID != "" && extSessID != sess.ExternalSessionID {
		if s.persistExternalSessionIDIfUnique(runCtx, sess, extSessID) {
			spec.ExternalSessionID = extSessID
		}
	}

	// Determine the latest prompt text to deliver to the external runtime.
	events, err := s.store.ListActiveBranchEvents(runCtx, r.sessionID)
	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	var maxSeenSeq int64
	if len(events) > 0 {
		maxSeenSeq = events[len(events)-1].Seq
	}
	rawLatestPrompt := extractLatestPromptText(events, trailingCallback)
	promptImages := s.extractVisionImagesFromText(rawLatestPrompt, ws)
	promptText := strings.TrimSpace(policyOverride.promptOverride)
	if promptText == "" {
		promptText = rawLatestPrompt
		if skillBlock := s.buildExplicitSkillsBlockFromPrompt(runCtx, sess, ws, rawLatestPrompt); skillBlock != "" {
			promptText = skillBlock + "\n\n" + promptText
		}
		if extraSys := strings.TrimSpace(policyOverride.extraSystemPrompt); extraSys != "" {
			promptText = extraSys + "\n\n" + promptText
		} else if sessCtx := s.sessionPromptContext(runCtx, sess); sessCtx != "" {
			promptText = sessCtx + "\n\n" + promptText
		}
		// When starting a fresh external ACP session (e.g. after Fork, Rewind, failed session/load
		// fallback to session/new, or switching from Owl Native to ACP mid-conversation), seed prior
		// active-branch conversation history into the first turn so the external engine inherits context.
		if startedFreshExternalSession {
			if handoff := buildExternalSessionHandoffContext(events, trailingCallback); handoff != "" {
				promptText = handoff + "\n\n" + promptText
			}
		}
	}
	r.markLLMSeenSeq(maxSeenSeq)

	var (
		mu                     sync.Mutex
		contentBuf             strings.Builder
		reasoningBuf           strings.Builder
		pendingContent         strings.Builder
		pendingReasoning       strings.Builder
		committedSegments      int
		lastCommittedContent   string
		lastCommittedReasoning string
		streamStart            = time.Now()
		firstTokenAt           time.Time
		lastPublishAt          time.Time
		promptTokens           int
		cachedPromptTokens     int
		outputTokens           int
		contextUsedTokens      int
		contextMaxTokens       int
		estOutTokens           int
		toolCallEventByCallID  = make(map[string]string)
	)

	flushDeltaLocked := func(force bool) {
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
		var firstTokenMs int64
		if !firstTokenAt.IsZero() {
			firstTokenMs = firstTokenAt.Sub(streamStart).Milliseconds()
			if elapsed := time.Since(firstTokenAt).Seconds(); elapsed >= 0.1 && estOut > 0 {
				liveTps = roundOneDecimal(float64(estOut) / elapsed)
			}
		}
		if s.bus != nil {
			s.bus.Publish(BusEvent{
				Type:      BusEventStreamDelta,
				SessionID: r.sessionID,
				Payload: StreamDeltaPayload{
					SessionID:      r.sessionID,
					RunID:          runID,
					ContentDelta:   pendingContent.String(),
					ReasoningDelta: pendingReasoning.String(),
					OutputTokens:   estOut,
					FirstTokenMs:   firstTokenMs,
					TokensPerSec:   liveTps,
				},
			})
		}
		pendingContent.Reset()
		pendingReasoning.Reset()
		lastPublishAt = time.Now()
	}

	// commitIntermediateSegment persists any accumulated thinking/text segment as its own
	// chronological assistant_message event before tool calls or a new thinking phase start.
	// This mirrors Owl Native's per-step ReAct persistence so Claude Code, Codex, and other ACP
	// engines never pile all thoughts into one box or concatenate intermediate prose across steps.
	commitIntermediateSegment := func(emitCtx context.Context, rtID, finishReason string) error {
		mu.Lock()
		segContent := contentBuf.String()
		segReasoning := reasoningBuf.String()
		if segContent == "" && segReasoning == "" {
			mu.Unlock()
			return nil
		}
		contentBuf.Reset()
		reasoningBuf.Reset()
		pendingContent.Reset()
		pendingReasoning.Reset()
		committedSegments++
		if strings.TrimSpace(segContent) != "" {
			lastCommittedContent = segContent
		}
		if strings.TrimSpace(segReasoning) != "" {
			lastCommittedReasoning = segReasoning
		}
		mu.Unlock()

		_, err := s.store.AppendEvent(emitCtx, r.sessionID, runID, sourceChannel, sdk.EventAssistantMessage, AssistantMessagePayload{
			Content:      segContent,
			Reasoning:    segReasoning,
			FinishReason: finishReason,
			ProviderID:   rtID,
			Model:        sess.ModelOverride,
			RuntimeID:    rtID,
			Observed:     true,
		})
		return err
	}

	sink := sdk.RuntimeEventSinkFunc(func(emitCtx context.Context, ev sdk.RuntimeEvent) error {
		rtID := strings.TrimSpace(ev.RuntimeID)
		if rtID == "" {
			rtID = rt.ID()
		}
		switch ev.Kind {
		case sdk.RuntimeEventThinkingDelta:
			if ev.Delta == "" {
				return nil
			}
			mu.Lock()
			hasPriorProse := strings.TrimSpace(contentBuf.String()) != ""
			mu.Unlock()
			if hasPriorProse {
				if err := commitIntermediateSegment(emitCtx, rtID, "thinking_boundary"); err != nil {
					return err
				}
			}
			mu.Lock()
			if firstTokenAt.IsZero() {
				firstTokenAt = time.Now()
			}
			reasoningBuf.WriteString(ev.Delta)
			pendingReasoning.WriteString(ev.Delta)
			estOutTokens += memory.EstimateTokens(ev.Delta)
			flushDeltaLocked(false)
			mu.Unlock()

		case sdk.RuntimeEventContentDelta:
			if ev.Delta == "" {
				return nil
			}
			mu.Lock()
			if firstTokenAt.IsZero() {
				firstTokenAt = time.Now()
			}
			contentBuf.WriteString(ev.Delta)
			pendingContent.WriteString(ev.Delta)
			estOutTokens += memory.EstimateTokens(ev.Delta)
			flushDeltaLocked(false)
			mu.Unlock()

		case sdk.RuntimeEventObservedToolCall:
			mu.Lock()
			toolCallID := strings.TrimSpace(ev.ToolCallID)
			if toolCallID == "" {
				toolCallID = storage.NewID()
			}
			existingEvtID := toolCallEventByCallID[toolCallID]
			mu.Unlock()
			if existingEvtID == "" {
				if err := commitIntermediateSegment(emitCtx, rtID, "tool_calls"); err != nil {
					return err
				}
			}
			toolName := strings.TrimSpace(ev.ToolName)
			if toolName == "" {
				toolName = "acp_tool"
			}
			payload := ToolCallPayload{
				ToolCallID: toolCallID,
				ToolName:   toolName,
				Arguments:  normalizeRawJSON(ev.Arguments),
				Observed:   true,
				RuntimeID:  rtID,
				ToolKind:   ev.ToolKind,
			}
			if existingEvtID != "" {
				_, err := s.store.UpdateEventPayload(emitCtx, r.sessionID, existingEvtID, payload)
				return err
			}
			evt, err := s.store.AppendEvent(emitCtx, r.sessionID, runID, sourceChannel, sdk.EventToolCall, payload)
			if err != nil {
				return err
			}
			if evt != nil {
				mu.Lock()
				toolCallEventByCallID[toolCallID] = evt.ID
				mu.Unlock()
			}
			return nil

		case sdk.RuntimeEventObservedToolResult:
			mu.Lock()
			toolCallID := strings.TrimSpace(ev.ToolCallID)
			if toolCallID == "" {
				toolCallID = storage.NewID()
			}
			existingEvtID := toolCallEventByCallID[toolCallID]
			mu.Unlock()
			if existingEvtID == "" {
				if err := commitIntermediateSegment(emitCtx, rtID, "tool_calls"); err != nil {
					return err
				}
			}
			toolName := strings.TrimSpace(ev.ToolName)
			if toolName == "" {
				toolName = "acp_tool"
			}
			// If final tool_call_update carried enriched title/arguments that weren't captured yet, update the tool_call event.
			if existingEvtID != "" && len(ev.Arguments) > 0 && string(ev.Arguments) != "{}" {
				_, _ = s.store.UpdateEventPayload(emitCtx, r.sessionID, existingEvtID, ToolCallPayload{
					ToolCallID: toolCallID,
					ToolName:   toolName,
					Arguments:  normalizeRawJSON(ev.Arguments),
					Observed:   true,
					RuntimeID:  rtID,
					ToolKind:   ev.ToolKind,
				})
			}
			content := ev.Content
			const maxPersistedToolResultBytes = 64 * 1024
			if len(content) > maxPersistedToolResultBytes {
				content = tools.TruncateHeadTail(content, maxPersistedToolResultBytes)
			}
			_, err := s.store.AppendEvent(emitCtx, r.sessionID, runID, sourceChannel, sdk.EventToolResult, ToolResultPayload{
				ToolCallID: toolCallID,
				ToolName:   toolName,
				Content:    content,
				IsError:    ev.IsError,
				Observed:   true,
				RuntimeID:  rtID,
			})
			return err

		case sdk.RuntimeEventPlanUpdate:
			msg := formatPlanNotice(ev.Plan)
			if msg == "" {
				return nil
			}
			if err := commitIntermediateSegment(emitCtx, rtID, "tool_calls"); err != nil {
				return err
			}
			_, err := s.store.AppendEvent(emitCtx, r.sessionID, runID, sourceChannel, sdk.EventSystemNotice, SystemNoticePayload{
				Level:     "info",
				Message:   msg,
				RuntimeID: rtID,
				Plan:      ev.Plan,
			})
			return err

		case sdk.RuntimeEventNotice:
			if strings.TrimSpace(ev.Message) == "" {
				return nil
			}
			level := strings.TrimSpace(ev.Level)
			if level == "" {
				level = "info"
			}
			_, err := s.store.AppendEvent(emitCtx, r.sessionID, runID, sourceChannel, sdk.EventSystemNotice, SystemNoticePayload{
				Level:     level,
				Message:   ev.Message,
				RuntimeID: rtID,
			})
			return err

		case sdk.RuntimeEventUsage:
			mu.Lock()
			if ev.PromptTokens > 0 {
				promptTokens = ev.PromptTokens
			}
			if ev.CachedPromptTokens > 0 {
				cachedPromptTokens = ev.CachedPromptTokens
			}
			if ev.OutputTokens > 0 {
				outputTokens = ev.OutputTokens
			}
			if ev.ContextUsedTokens > 0 {
				contextUsedTokens = ev.ContextUsedTokens
			}
			if ev.ContextMaxTokens > 0 {
				contextMaxTokens = ev.ContextMaxTokens
			}
			mu.Unlock()
		}
		return nil
	})

	turnRes, err := rt.RunTurn(runCtx, sdk.RuntimeTurnRequest{
		SessionID:           r.sessionID,
		ExternalSessionID:   sess.ExternalSessionID,
		RunID:               runID,
		SourceChannel:       sourceChannel,
		Prompt:              promptText,
		Images:              promptImages,
		ModelOverride:       sess.ModelOverride,
		SessionSpec:         spec,
		ApprovalPolicy:      effectivePolicy,
		UnattendedDenyOnAsk: policyOverride.unattendedDenyOnAsk,
		ReadOnlySeat:        readOnlySeat,
	}, sink)

	mu.Lock()
	flushDeltaLocked(true)
	finalContent := contentBuf.String()
	finalReasoning := reasoningBuf.String()
	segCount := committedSegments
	fallbackContent := lastCommittedContent
	fallbackReasoning := lastCommittedReasoning
	finalPromptToks := promptTokens
	finalCachedToks := cachedPromptTokens
	finalOutputToks := outputTokens
	finalCtxUsedToks := contextUsedTokens
	finalCtxMaxToks := contextMaxTokens
	finalEstOutToks := estOutTokens
	firstTokAt := firstTokenAt
	mu.Unlock()

	if err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}

	if turnRes != nil {
		if retExtID := strings.TrimSpace(turnRes.ExternalSessionID); retExtID != "" && retExtID != sess.ExternalSessionID {
			s.persistExternalSessionIDIfUnique(runCtx, sess, retExtID)
		}
		if segCount == 0 && finalContent == "" && turnRes.Content != "" {
			finalContent = turnRes.Content
		}
		if segCount == 0 && finalReasoning == "" && turnRes.Reasoning != "" {
			finalReasoning = turnRes.Reasoning
		}
		if turnRes.PromptTokens > 0 {
			finalPromptToks = turnRes.PromptTokens
		}
		if turnRes.CachedPromptTokens > 0 {
			finalCachedToks = turnRes.CachedPromptTokens
		}
		if turnRes.OutputTokens > 0 {
			finalOutputToks = turnRes.OutputTokens
		}
		if turnRes.ContextUsedTokens > 0 {
			finalCtxUsedToks = turnRes.ContextUsedTokens
		}
		if turnRes.ContextMaxTokens > 0 {
			finalCtxMaxToks = turnRes.ContextMaxTokens
		}
	}
	if finalPromptToks == 0 && finalCtxUsedToks > 0 {
		finalPromptToks = finalCtxUsedToks
	}

	durationMs := time.Since(streamStart).Milliseconds()
	var firstTokenMs int64
	if !firstTokAt.IsZero() {
		firstTokenMs = firstTokAt.Sub(streamStart).Milliseconds()
	}
	if finalOutputToks == 0 {
		if finalEstOutToks > 0 {
			finalOutputToks = finalEstOutToks
		} else if finalContent != "" || finalReasoning != "" {
			finalOutputToks = memory.EstimateTokens(finalContent + finalReasoning)
		}
	}
	var tokPerSec float64
	if finalOutputToks > 0 {
		elapsedSec := time.Since(streamStart).Seconds()
		if !firstTokAt.IsZero() {
			if e := time.Since(firstTokAt).Seconds(); e >= 0.05 {
				elapsedSec = e
			}
		}
		if elapsedSec < 0.001 {
			elapsedSec = 0.001
		}
		tokPerSec = roundOneDecimal(float64(finalOutputToks) / elapsedSec)
	}

	stopReason := "end_turn"
	if turnRes != nil && strings.TrimSpace(turnRes.StopReason) != "" {
		stopReason = turnRes.StopReason
	}

	if turnRes == nil || !turnRes.PersistedByRuntime {
		if _, err := s.store.AppendEvent(runCtx, r.sessionID, runID, sourceChannel, sdk.EventAssistantMessage, AssistantMessagePayload{
			Content:            finalContent,
			Reasoning:          finalReasoning,
			FinishReason:       stopReason,
			ProviderID:         rt.ID(),
			Model:              sess.ModelOverride,
			PromptTokens:       finalPromptToks,
			CachedPromptTokens: finalCachedToks,
			OutputTokens:       finalOutputToks,
			ContextUsedTokens:  finalCtxUsedToks,
			ContextMaxTokens:   finalCtxMaxToks,
			DurationMs:         durationMs,
			FirstTokenMs:       firstTokenMs,
			TokensPerSec:       tokPerSec,
			RuntimeID:          rt.ID(),
			Observed:           true,
		}); err != nil {
			return r.finishWithError(runCtx, runID, sourceChannel, err)
		}
	}

	if err := s.store.UpdateStatus(runCtx, r.sessionID, sdk.SessionStatusIdle); err != nil {
		return r.finishWithError(runCtx, runID, sourceChannel, err)
	}
	r.setExternalHistorySeeded(true)

	outcomeContent := finalContent
	if strings.TrimSpace(outcomeContent) == "" {
		outcomeContent = fallbackContent
	}
	outcomeReasoning := finalReasoning
	if strings.TrimSpace(outcomeReasoning) == "" {
		outcomeReasoning = fallbackReasoning
	}

	return &RunOutcome{
		SessionID: r.sessionID,
		RunID:     runID,
		Status:    sdk.SessionStatusIdle,
		Content:   outcomeContent,
		Reasoning: outcomeReasoning,
	}
}

func (r *sessionRunner) newNativeStreamSink(runID string) sdk.RuntimeEventSink {
	return sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		if r.scheduler.bus == nil {
			return nil
		}
		switch ev.Kind {
		case sdk.RuntimeEventThinkingDelta:
			r.scheduler.bus.Publish(BusEvent{
				Type:      BusEventStreamDelta,
				SessionID: r.sessionID,
				Payload: StreamDeltaPayload{
					SessionID:      r.sessionID,
					RunID:          runID,
					ReasoningDelta: ev.Delta,
					OutputTokens:   ev.OutputTokens,
					FirstTokenMs:   ev.FirstTokenMs,
					TokensPerSec:   ev.TokensPerSec,
				},
			})
		case sdk.RuntimeEventContentDelta:
			r.scheduler.bus.Publish(BusEvent{
				Type:      BusEventStreamDelta,
				SessionID: r.sessionID,
				Payload: StreamDeltaPayload{
					SessionID:    r.sessionID,
					RunID:        runID,
					ContentDelta: ev.Delta,
					OutputTokens: ev.OutputTokens,
					FirstTokenMs: ev.FirstTokenMs,
					TokensPerSec: ev.TokensPerSec,
				},
			})
		}
		return nil
	})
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

func extractLatestPromptText(events []sdk.SessionEvent, trailingCallback *JobCallbackPayload) string {
	if trailingCallback != nil {
		return formatJobCallbackForModel(*trailingCallback)
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].EventType == sdk.EventUserMessage {
			var p UserMessagePayload
			if err := json.Unmarshal(events[i].Payload, &p); err == nil {
				return p.Content
			}
		}
	}
	return ""
}

func formatPlanNotice(entries []sdk.RuntimePlanEntry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Execution Plan:")
	for _, entry := range entries {
		status := strings.TrimSpace(entry.Status)
		if status == "" {
			status = "pending"
		}
		b.WriteString("\n- [")
		b.WriteString(status)
		b.WriteString("] ")
		b.WriteString(strings.TrimSpace(entry.Content))
	}
	return b.String()
}

// BuildRuntimeSessionSpec constructs a RuntimeSessionSpec for sess using its bound workspace,
// approval policy, and currently active MCP servers.
func (s *Scheduler) BuildRuntimeSessionSpec(ctx context.Context, sess *sdk.Session) (sdk.RuntimeSessionSpec, error) {
	if sess == nil {
		return sdk.RuntimeSessionSpec{}, errors.New("session: nil session")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ws, err := s.loadWorkspaceForSession(ctx, sess)
	if err != nil {
		return sdk.RuntimeSessionSpec{}, err
	}
	policy := sess.ApprovalPolicy
	if policy == "" {
		policy = sdk.SessionApprovalDefault
	}
	return s.buildRuntimeSessionSpec(ctx, sess, ws, policy, false), nil
}

func (s *Scheduler) buildRuntimeSessionSpec(
	ctx context.Context,
	sess *sdk.Session,
	ws *sdk.Workspace,
	effectivePolicy sdk.SessionApprovalPolicy,
	unattendedDenyOnAsk bool,
) sdk.RuntimeSessionSpec {
	spec := sdk.RuntimeSessionSpec{
		OwlSessionID:        sess.ID,
		ExternalSessionID:   sess.ExternalSessionID,
		ModelOverride:       sess.ModelOverride,
		ApprovalPolicy:      effectivePolicy,
		UnattendedDenyOnAsk: unattendedDenyOnAsk,
		ReadOnlySeat:        s.IsSessionReadOnly(sess.ID),
	}

	if ws != nil {
		spec.WorkspaceName = ws.Name
		primaryIdx := -1
		for i, wp := range ws.Paths {
			if !wp.Readonly && strings.TrimSpace(wp.Path) != "" {
				primaryIdx = i
				break
			}
		}
		if primaryIdx < 0 && len(ws.Paths) > 0 {
			primaryIdx = 0
		}
		if primaryIdx >= 0 {
			spec.PrimaryCWD = ws.Paths[primaryIdx].Path
			spec.PrimaryReadOnly = ws.Paths[primaryIdx].Readonly
			for i, wp := range ws.Paths {
				if i == primaryIdx || strings.TrimSpace(wp.Path) == "" {
					continue
				}
				spec.AdditionalDirs = append(spec.AdditionalDirs, sdk.WorkspaceRoot{
					Path:     wp.Path,
					ReadOnly: wp.Readonly,
				})
			}
		}
	}

	if strings.TrimSpace(spec.PrimaryCWD) == "" {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			spec.PrimaryCWD = home
		} else if s.dataDir != "" {
			spec.PrimaryCWD = s.dataDir
		} else {
			spec.PrimaryCWD = os.TempDir()
		}
	}

	if s.mcpServerProvider != nil {
		spec.MCPServers = s.mcpServerProvider(ctx, ws)
	}
	return spec
}

// nativeSessionHost adapts Scheduler to native.SessionHost so OwlNativeRuntime executes
// without creating a circular import between core/runtime/native and core/session.
type nativeSessionHost struct {
	s *Scheduler
}

var _ native.SessionHost = (*nativeSessionHost)(nil)

func (h *nativeSessionHost) CurrentConfig() *config.EffectiveConfig {
	return h.s.currentConfig()
}

func (h *nativeSessionHost) Logger(ctx context.Context) *slog.Logger {
	return h.s.logger(ctx)
}

func (h *nativeSessionHost) GetSession(ctx context.Context, sessionID string) (*sdk.Session, error) {
	return h.s.store.GetSession(ctx, sessionID)
}

func (h *nativeSessionHost) LoadWorkspace(ctx context.Context, sess *sdk.Session) (*sdk.Workspace, error) {
	return h.s.loadWorkspaceForSession(ctx, sess)
}

func (h *nativeSessionHost) UpdateStatus(ctx context.Context, sessionID string, status sdk.SessionStatus) error {
	return h.s.store.UpdateStatus(ctx, sessionID, status)
}

func (h *nativeSessionHost) ResolveRootSessionID(ctx context.Context, sessionID string) (string, error) {
	return h.s.store.ResolveRootSessionID(ctx, sessionID)
}

func (h *nativeSessionHost) AppendEvent(ctx context.Context, sessionID, runID, sourceChannel string, evType sdk.EventType, payload any) (*sdk.SessionEvent, error) {
	return h.s.store.AppendEvent(ctx, sessionID, runID, sourceChannel, evType, payload)
}

func (h *nativeSessionHost) ProjectHistory(ctx context.Context, sessionID string) ([]sdk.ChatMessage, []sdk.ToolCall, int64, error) {
	events, err := h.s.store.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return nil, nil, 0, err
	}
	var maxSeenSeq int64
	if len(events) > 0 {
		maxSeenSeq = events[len(events)-1].Seq
	}
	msgs, pending := ProjectChatMessages(events)
	msgs = SanitizeMessagesForLLM(msgs)
	return msgs, pending, maxSeenSeq, nil
}

func (h *nativeSessionHost) ComposeSystemPrompt(ctx context.Context, sess *sdk.Session, ws *sdk.Workspace, effectivePolicy sdk.SessionApprovalPolicy, history []sdk.ChatMessage) (string, error) {
	explicitBlock := h.s.buildExplicitSkillsBlock(ctx, sess, ws, history)
	sessCtx := h.s.sessionPromptContext(ctx, sess)

	var parts []string
	if h.s.promptComposer != nil {
		var skillSummaries []string
		if h.s.skillSummaries != nil {
			skillSummaries, _ = h.s.skillSummaries(ctx, sess.Mode, ws)
		}
		composed, err := h.s.promptComposer.Compose(ctx, memory.ComposeInput{
			Mode:           sess.Mode,
			Workspace:      ws,
			Incognito:      sess.Incognito,
			ApprovalPolicy: effectivePolicy,
			SubagentRole:   sess.SubagentRole,
			ActiveTools:    h.s.activeToolDescriptorsForSession(sess),
			SkillSummaries: skillSummaries,
		})
		if err != nil {
			return "", fmt.Errorf("session: compose system prompt: %w", err)
		}
		if composed != nil && strings.TrimSpace(composed.FullPrompt) != "" {
			parts = append(parts, composed.FullPrompt)
		}
	}
	if sessCtx != "" {
		parts = append(parts, sessCtx)
	}
	if explicitBlock != "" {
		parts = append(parts, explicitBlock)
	}
	return strings.Join(parts, "\n\n"), nil
}

func (h *nativeSessionHost) AttachVisionImages(messages []sdk.ChatMessage, ws *sdk.Workspace) int {
	return h.s.attachVisionImages(messages, ws)
}

func (h *nativeSessionHost) EnableModelVision(ctx context.Context, providerID, modelID string) bool {
	if h.s == nil || h.s.cfgMgr == nil {
		return false
	}
	changed, err := h.s.cfgMgr.EnableModelVision(ctx, providerID, modelID)
	if err != nil || !changed {
		return false
	}
	if h.s.bus != nil {
		h.s.bus.Publish(BusEvent{
			Type: BusEventConfigUpdated,
			Payload: map[string]any{
				"reason":      "auto_vision_enabled",
				"provider_id": providerID,
				"model_id":    modelID,
			},
		})
	}
	return true
}

func (s *Scheduler) persistExternalSessionIDIfUnique(ctx context.Context, sess *sdk.Session, extSessID string) bool {
	if s == nil || s.store == nil || sess == nil {
		return false
	}
	extSessID = strings.TrimSpace(extSessID)
	if extSessID == "" {
		return false
	}
	collides, err := s.store.HasOtherSessionWithExternalID(ctx, sess.ID, sess.RuntimeID, extSessID)
	if err == nil && collides {
		s.logger(ctx).Warn("external ACP runtime returned colliding external_session_id; keeping session isolated",
			slog.String("session_id", sess.ID),
			slog.String("runtime_id", sess.RuntimeID),
			slog.String("external_session_id", extSessID),
		)
		return false
	}
	if err := s.store.SetExternalSessionID(ctx, sess.ID, extSessID); err != nil {
		return false
	}
	sess.ExternalSessionID = extSessID
	return true
}

func (h *nativeSessionHost) ResolveModel(ctx context.Context, cfg *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error) {
	if h.s.modelResolver == nil {
		return nil, "", errors.New("session: model resolver is not configured")
	}
	return h.s.modelResolver(ctx, cfg, sess)
}

func (h *nativeSessionHost) ToolSchemasForSession(sess *sdk.Session) []sdk.ToolSchema {
	return h.s.toolSchemasForSession(sess)
}

func (h *nativeSessionHost) LookupTool(sess *sdk.Session, name string) (sdk.Tool, string) {
	if h.s.toolReg == nil {
		return nil, fmt.Sprintf("Tool %q is not registered.", name)
	}
	tool, ok := h.s.toolReg.Get(name)
	if !ok {
		return nil, fmt.Sprintf("Tool %q is not registered.", name)
	}
	if sess.Mode == sdk.SessionModeChat && !tool.AllowedInChat() {
		return nil, fmt.Sprintf("Tool %q is not allowed in chat mode. Upgrade the session to task mode with a workspace first.", name)
	}
	wsScopeID := ""
	if sess.Mode == sdk.SessionModeTask {
		wsScopeID = sess.WorkspaceID
	}
	if _, allowedInScope := h.s.toolReg.GetForSession(name, sess.Mode, wsScopeID); !allowedInScope {
		return nil, fmt.Sprintf("Tool %q is disabled or outside this session's workspace scope.", name)
	}
	if h.s.IsSessionReadOnly(sess.ID) && isReadOnlyDisallowedTool(name) {
		return nil, fmt.Sprintf("Tool %q is blocked: this group seat is read-only.", name)
	}
	if filter := h.s.toolFilterFor(sess.ID); filter != nil && !filter(tool, sess) {
		return nil, fmt.Sprintf("Tool %q is not permitted in this session.", name)
	}
	return tool, ""
}

func (h *nativeSessionHost) IsReadOnlySeat(sessionID string) bool {
	return h.s.IsSessionReadOnly(sessionID)
}

func (h *nativeSessionHost) MarkLLMSeenSeq(sessionID string, seq int64) {
	if r := h.s.getRunner(sessionID); r != nil {
		r.markLLMSeenSeq(seq)
	}
}

func (h *nativeSessionHost) PublishApprovalUpdated(rec *approval.ApprovalRecord) {
	if h.s.bus != nil && rec != nil {
		h.s.bus.Publish(BusEvent{
			Type:          BusEventApprovalUpdated,
			SessionID:     rec.OriginSessionID,
			RootSessionID: rec.SessionID,
			Payload:       rec,
		})
	}
}

func (h *nativeSessionHost) ResolveMaxContextTokens(cfg *config.EffectiveConfig, providerID, model string) int {
	return resolveMaxContextTokens(cfg, providerID, model)
}

func (s *Scheduler) buildExplicitSkillsBlock(ctx context.Context, sess *sdk.Session, ws *sdk.Workspace, history []sdk.ChatMessage) string {
	if s == nil || s.skillLoader == nil || sess == nil || len(history) == 0 {
		return ""
	}
	var lastUser string
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" {
			lastUser = history[i].Content
			break
		}
	}
	return s.buildExplicitSkillsBlockFromPrompt(ctx, sess, ws, lastUser)
}

func (s *Scheduler) buildExplicitSkillsBlockFromPrompt(ctx context.Context, sess *sdk.Session, ws *sdk.Workspace, prompt string) string {
	if s == nil || s.skillLoader == nil || sess == nil || prompt == "" {
		return ""
	}
	_, _, skillKeys := extractUserPromptMeta(prompt)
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

func (s *Scheduler) allowedVisionRoots(ws *sdk.Workspace) []string {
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
	return allowedRoots
}

func (s *Scheduler) extractVisionImagesFromText(text string, ws *sdk.Workspace) []sdk.ImagePart {
	paths := extractAttachedImagePaths(text)
	if len(paths) == 0 {
		return nil
	}
	allowedRoots := s.allowedVisionRoots(ws)
	if len(allowedRoots) == 0 {
		return nil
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
	return imgs
}

func (s *Scheduler) attachVisionImages(messages []sdk.ChatMessage, ws *sdk.Workspace) int {
	if len(messages) == 0 {
		return 0
	}
	if len(s.allowedVisionRoots(ws)) == 0 {
		return 0
	}
	attached := 0
	for i := range messages {
		if messages[i].Role != "user" || len(messages[i].Images) > 0 {
			continue
		}
		if imgs := s.extractVisionImagesFromText(messages[i].Content, ws); len(imgs) > 0 {
			messages[i].Images = imgs
			attached += len(imgs)
		}
	}
	return attached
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

// buildExternalSessionHandoffContext projects prior active-branch turns (strictly before the
// triggering user turn) into a bounded transcript block so fresh external ACP sessions created
// after Fork, Rewind, or Native->ACP switching seamlessly inherit full conversation context.
func buildExternalSessionHandoffContext(events []sdk.SessionEvent, trailingCallback *JobCallbackPayload) string {
	if len(events) == 0 {
		return ""
	}
	cutoff := len(events)
	if trailingCallback == nil {
		lastUserIdx := -1
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].EventType == sdk.EventUserMessage {
				lastUserIdx = i
				break
			}
		}
		if lastUserIdx <= 0 {
			return ""
		}
		cutoff = lastUserIdx
	}

	prior := events[:cutoff]
	// Respect the latest context_compacted boundary if present.
	startIdx := 0
	for i := len(prior) - 1; i >= 0; i-- {
		if _, ok := parseContextCompactedEvent(prior[i]); ok {
			startIdx = i
			break
		}
	}
	prior = prior[startIdx:]

	const (
		maxTurnRunes      = 4000
		maxToolRunes      = 500
		maxTotalRunes     = 24000
		maxHandoffEntries = 40
	)
	truncateRunes := func(s string, limit int) string {
		s = strings.TrimSpace(s)
		r := []rune(s)
		if len(r) <= limit {
			return s
		}
		return string(r[:limit-1]) + "…"
	}

	entries := make([]string, 0, len(prior))
	for _, ev := range prior {
		if cp, ok := parseContextCompactedEvent(ev); ok {
			if summary := strings.TrimSpace(cp.Summary); summary != "" {
				entries = append(entries, "[Earlier Conversation Summary]:\n"+truncateRunes(summary, maxTurnRunes))
			}
			continue
		}
		switch ev.EventType {
		case sdk.EventUserMessage:
			var p UserMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err == nil {
				if text := strings.TrimSpace(p.Content); text != "" {
					entries = append(entries, "[User]:\n"+truncateRunes(text, maxTurnRunes))
				}
			}
		case sdk.EventAssistantMessage:
			var p AssistantMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err == nil {
				if text := strings.TrimSpace(p.Content); text != "" {
					entries = append(entries, "[Assistant]:\n"+truncateRunes(text, maxTurnRunes))
				}
			}
		case sdk.EventToolResult:
			var p ToolResultPayload
			if err := json.Unmarshal(ev.Payload, &p); err == nil {
				if text := strings.TrimSpace(p.Content); text != "" {
					name := strings.TrimSpace(p.ToolName)
					if name == "" {
						name = "tool"
					}
					entries = append(entries, fmt.Sprintf("[Tool Result (%s)]: %s", name, truncateRunes(text, maxToolRunes)))
				}
			}
		}
	}
	if len(entries) == 0 {
		return ""
	}
	if len(entries) > maxHandoffEntries {
		entries = entries[len(entries)-maxHandoffEntries:]
	}

	// Keep the newest entries within the total rune ceiling while preserving chronological order.
	selected := make([]string, 0, len(entries))
	total := 0
	for i := len(entries) - 1; i >= 0; i-- {
		n := len([]rune(entries[i]))
		if total > 0 && total+n > maxTotalRunes {
			break
		}
		selected = append(selected, entries[i])
		total += n
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}

	var b strings.Builder
	b.WriteString("<prior_conversation_history>\n")
	b.WriteString("This session was forked or resumed from an earlier conversation. Use the exact prior conversation context below to continue seamlessly before responding to the user's new message:\n\n")
	b.WriteString(strings.Join(selected, "\n\n"))
	b.WriteString("\n</prior_conversation_history>")
	return b.String()
}
