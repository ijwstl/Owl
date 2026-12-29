package session

import (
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
	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/runtime/native"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultMaxToolTurns = 100
	cleanupWriteTimeout = 5 * time.Second
)

// ModelResolver resolves the active sdk.ModelProvider and model identifier for a session turn
// using the latest hot-reloaded EffectiveConfig snapshot and session overrides.
type ModelResolver func(ctx context.Context, cfg *config.EffectiveConfig, sess *sdk.Session) (provider sdk.ModelProvider, modelName string, err error)

// ToolFilter restricts which registered tools are visible and callable within a specific session
// (for example, limiting read-only research subagents to read/search tools).
type ToolFilter func(tool sdk.Tool, sess *sdk.Session) bool

// SendMessageInput carries an inbound user turn for a session.
type SendMessageInput struct {
	SessionID              string                    `json:"session_id"`
	Content                string                    `json:"content"`
	SourceChannel          string                    `json:"source_channel,omitempty"`
	ApprovalPolicyOverride sdk.SessionApprovalPolicy `json:"approval_policy_override,omitempty"`
	UnattendedDenyOnAsk    bool                      `json:"unattended_deny_on_ask,omitempty"`
	ReadOnlySeat           bool                      `json:"readonly_seat,omitempty"`
	SkipAppendUserEvent    bool                      `json:"-"`
	ExtraSystemPrompt      string                    `json:"-"`
	PromptOverride         string                    `json:"-"`
}

// RunOutcome summarizes the terminal state reached by a single scheduled session execution slice.
type RunOutcome struct {
	SessionID         string            `json:"session_id"`
	RunID             string            `json:"run_id"`
	Status            sdk.SessionStatus `json:"status"`
	Content           string            `json:"content,omitempty"`
	Reasoning         string            `json:"reasoning,omitempty"`
	PendingApprovalID string            `json:"pending_approval_id,omitempty"`
	Err               error             `json:"-"`
}

// SkillSummaryProvider resolves progressive-disclosure SKILL.md catalog lines for a session turn.
type SkillSummaryProvider func(ctx context.Context, mode sdk.SessionMode, ws *sdk.Workspace) ([]string, error)

// SkillInstructionLoader resolves full SKILL.md instructions for an explicitly invoked `/skill` key.
type SkillInstructionLoader func(ctx context.Context, nameOrKey string, mode sdk.SessionMode, ws *sdk.Workspace) (string, error)

// RuntimeResolver resolves a configured sdk.AgentRuntime by its runtime ID.
type RuntimeResolver func(ctx context.Context, runtimeID string) (sdk.AgentRuntime, error)

// MCPServerProvider resolves active MCP server descriptors to forward to external runtimes.
type MCPServerProvider func(ctx context.Context, ws *sdk.Workspace) []sdk.MCPServerSpec

// SessionPromptContextProvider injects dynamic session-scoped system instructions (e.g. LAN room roster).
type SessionPromptContextProvider func(ctx context.Context, sess *sdk.Session) string

// LiveApprovalInput describes a live permission approval requested by an in-flight external runtime
// (such as ACP session/request_permission) that waits for user resolution before replying.
type LiveApprovalInput struct {
	SessionID     string
	RunID         string
	SourceChannel string
	SourceID      string
	ToolCallID    string
	ToolName      string
	RiskLevel     sdk.RiskLevel
	Summary       json.RawMessage
	Args          json.RawMessage
}

// SchedulerDeps bundles all microkernel collaborators wired into a Scheduler.
type SchedulerDeps struct {
	DB                *storage.DB
	Store             *Store
	CfgMgr            *config.Manager
	LogMgr            *logging.Manager
	WsMgr             *workspace.Manager
	ToolReg           *tools.Registry
	HookPipe          *hook.Pipeline
	ApprovalMgr       *approval.Manager
	JobMgr            *jobs.Manager
	PromptComposer    *memory.PromptComposer
	SkillSummaries    SkillSummaryProvider
	SkillLoader       SkillInstructionLoader
	Bus               *EventBus
	ModelResolver     ModelResolver
	RuntimeResolver   RuntimeResolver
	MCPServerProvider MCPServerProvider
	DataDir           string
	AppCtx            context.Context
}

// Scheduler orchestrates concurrent multi-session execution: distinct sessions run completely
// in parallel, while work items targeting the same sessionID execute serially in FIFO order.
type Scheduler struct {
	db                *storage.DB
	store             *Store
	cfgMgr            *config.Manager
	logMgr            *logging.Manager
	wsMgr             *workspace.Manager
	toolReg           *tools.Registry
	hookPipe          *hook.Pipeline
	approvalMgr       *approval.Manager
	jobMgr            *jobs.Manager
	promptComposer    *memory.PromptComposer
	skillSummaries    SkillSummaryProvider
	skillLoader       SkillInstructionLoader
	bus               *EventBus
	modelResolver     ModelResolver
	runtimeResolver       RuntimeResolver
	mcpServerProvider     MCPServerProvider
	promptContextProvider SessionPromptContextProvider
	nativeRuntime         *native.Runtime
	dataDir           string
	appCtx            context.Context

	mu              sync.Mutex
	runners         map[string]*sessionRunner
	toolFilters     map[string]ToolFilter
	readOnlySeats   map[string]bool
	autoTitling     map[string]struct{}
	compacting      map[string]struct{}
	approvalWaiters map[string]chan *approval.ApprovalRecord
}

// NewScheduler constructs a multi-session Scheduler and attaches EventBus/callback bridges
// onto JobMgr when provided.
func NewScheduler(deps SchedulerDeps) *Scheduler {
	appCtx := deps.AppCtx
	if appCtx == nil {
		appCtx = context.Background()
	}

	bus := deps.Bus
	if bus == nil {
		bus = NewEventBus()
	}

	store := deps.Store
	if store == nil && deps.DB != nil {
		store = NewStore(deps.DB, deps.WsMgr, bus)
	}

	s := &Scheduler{
		db:                deps.DB,
		store:             store,
		cfgMgr:            deps.CfgMgr,
		logMgr:            deps.LogMgr,
		wsMgr:             deps.WsMgr,
		toolReg:           deps.ToolReg,
		hookPipe:          deps.HookPipe,
		approvalMgr:       deps.ApprovalMgr,
		jobMgr:            deps.JobMgr,
		promptComposer:    deps.PromptComposer,
		skillSummaries:    deps.SkillSummaries,
		skillLoader:       deps.SkillLoader,
		bus:               bus,
		modelResolver:     deps.ModelResolver,
		runtimeResolver:   deps.RuntimeResolver,
		mcpServerProvider: deps.MCPServerProvider,
		dataDir:           strings.TrimSpace(deps.DataDir),
		appCtx:            appCtx,
		runners:           make(map[string]*sessionRunner),
		toolFilters:       make(map[string]ToolFilter),
		readOnlySeats:     make(map[string]bool),
		autoTitling:       make(map[string]struct{}),
		compacting:        make(map[string]struct{}),
		approvalWaiters:   make(map[string]chan *approval.ApprovalRecord),
	}
	s.nativeRuntime = native.New(native.Deps{
		Host:        &nativeSessionHost{s: s},
		ApprovalMgr: deps.ApprovalMgr,
		HookPipe:    deps.HookPipe,
	})

	if s.jobMgr != nil {
		s.jobMgr.SetStartHandler(func(job sdk.BackgroundJob) {
			if s.bus == nil {
				return
			}
			s.bus.Publish(BusEvent{
				Type:      BusEventJobUpdated,
				SessionID: job.SessionID,
				Payload:   job,
			})
		})
		s.jobMgr.SetPromotePromptHandler(func(prompt jobs.PromotePrompt) {
			if s.bus == nil {
				return
			}
			s.bus.Publish(BusEvent{
				Type:      BusEventJobPromotePrompt,
				SessionID: prompt.SessionID,
				Payload:   prompt,
			})
		})
		s.jobMgr.SetLogStreamHandler(func(jobID, sessionID, chunk string) {
			if s.bus == nil {
				return
			}
			s.bus.Publish(BusEvent{
				Type:      BusEventJobLogChunk,
				SessionID: sessionID,
				Payload: JobLogChunkPayload{
					JobID:     jobID,
					SessionID: sessionID,
					Chunk:     chunk,
				},
			})
		})
		s.jobMgr.SetCallbackHandler(func(cbCtx context.Context, cb jobs.JobCallback) {
			if err := s.DeliverJobCallback(cbCtx, cb); err != nil {
				s.logger(cbCtx).Warn("failed to deliver background job callback",
					slog.String("job_id", cb.JobID),
					slog.String("session_id", cb.SessionID),
					slog.String("error", err.Error()),
				)
			}
		})
	}

	return s
}

// Store returns the underlying session Store.
func (s *Scheduler) Store() *Store { return s.store }

// Bus returns the underlying session EventBus.
func (s *Scheduler) Bus() *EventBus { return s.bus }

// NativeRuntime returns the built-in OwlNativeRuntime instance wired into this Scheduler.
func (s *Scheduler) NativeRuntime() *native.Runtime { return s.nativeRuntime }

// SetRuntimeResolver configures the resolver used for non-native AgentRuntime IDs.
func (s *Scheduler) SetRuntimeResolver(fn RuntimeResolver) {
	s.mu.Lock()
	s.runtimeResolver = fn
	s.mu.Unlock()
}

// SetMCPServerProvider configures the provider that supplies workspace MCP servers to external runtimes.
func (s *Scheduler) SetMCPServerProvider(fn MCPServerProvider) {
	s.mu.Lock()
	s.mcpServerProvider = fn
	s.mu.Unlock()
}

// SetSessionPromptContextProvider installs a dynamic session-scoped system prompt injector.
func (s *Scheduler) SetSessionPromptContextProvider(fn SessionPromptContextProvider) {
	s.mu.Lock()
	s.promptContextProvider = fn
	s.mu.Unlock()
}

func (s *Scheduler) sessionPromptContext(ctx context.Context, sess *sdk.Session) string {
	s.mu.Lock()
	fn := s.promptContextProvider
	s.mu.Unlock()
	if fn == nil || sess == nil {
		return ""
	}
	return strings.TrimSpace(fn(ctx, sess))
}

func (s *Scheduler) resolveRuntime(ctx context.Context, runtimeID string) (sdk.AgentRuntime, error) {
	runtimeID = normalizeRuntimeID(runtimeID)
	s.mu.Lock()
	resolver := s.runtimeResolver
	s.mu.Unlock()

	if resolver != nil {
		rt, err := resolver(ctx, runtimeID)
		if err == nil && rt != nil {
			return rt, nil
		}
		if runtimeID != sdk.DefaultRuntimeID {
			return nil, err
		}
	}
	if runtimeID == sdk.DefaultRuntimeID {
		return s.nativeRuntime, nil
	}
	return nil, fmt.Errorf("%w: runtime %s is not configured", sdk.ErrNotFound, runtimeID)
}

// RequestLiveApproval creates a persisted pending approval ticket for an in-flight external
// runtime (such as ACP session/request_permission), notifies UI/IM channels, and blocks until
// the user resolves the ticket or ctx is cancelled.
func (s *Scheduler) RequestLiveApproval(ctx context.Context, in LiveApprovalInput) (*approval.ApprovalRecord, error) {
	if s.approvalMgr == nil || s.store == nil {
		return nil, errors.New("session: approval manager or store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sourceChannel := strings.TrimSpace(in.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}
	rootID, err := s.store.ResolveRootSessionID(ctx, in.SessionID)
	if err != nil {
		return nil, fmt.Errorf("session: resolve root session for live approval: %w", err)
	}
	sourceID := strings.TrimSpace(in.SourceID)
	if sourceID == "" {
		sourceID = "acp"
	}
	risk := in.RiskLevel
	if risk == "" {
		risk = sdk.RiskL3Always
	}

	rec, err := s.approvalMgr.CreatePending(ctx, approval.CreateApprovalInput{
		SessionID:       rootID,
		OriginSessionID: in.SessionID,
		RunID:           in.RunID,
		ToolCallID:      in.ToolCallID,
		SourceType:      approval.SourceTypeAgent,
		SourceID:        sourceID,
		ToolName:        in.ToolName,
		RiskLevel:       risk,
		Summary:         normalizeRawJSON(in.Summary),
		Args:            normalizeRawJSON(in.Args),
	})
	if err != nil {
		return nil, fmt.Errorf("session: create pending live approval: %w", err)
	}

	waitCh := make(chan *approval.ApprovalRecord, 1)
	s.mu.Lock()
	s.approvalWaiters[rec.ID] = waitCh
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.approvalWaiters, rec.ID)
		s.mu.Unlock()
	}()

	if _, err := s.store.AppendEvent(ctx, in.SessionID, in.RunID, sourceChannel, sdk.EventApprovalRequested, ApprovalEventPayload{
		ApprovalID:      rec.ID,
		SessionID:       rec.SessionID,
		OriginSessionID: rec.OriginSessionID,
		ToolCallID:      rec.ToolCallID,
		ToolName:        rec.ToolName,
		RiskLevel:       rec.RiskLevel,
		Status:          rec.Status,
		Summary:         rec.Summary,
	}); err != nil {
		return nil, fmt.Errorf("session: append live approval_requested: %w", err)
	}

	if err := s.store.UpdateStatus(ctx, in.SessionID, sdk.SessionStatusWaitingApproval); err != nil {
		return nil, err
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:          BusEventApprovalUpdated,
			SessionID:     rec.OriginSessionID,
			RootSessionID: rec.SessionID,
			Payload:       rec,
		})
	}

	select {
	case resolved := <-waitCh:
		if resolved != nil && (resolved.Status == sdk.ApprovalApproved || resolved.Status == sdk.ApprovalRejected) {
			_ = s.store.UpdateStatus(context.Background(), in.SessionID, sdk.SessionStatusRunning)
		}
		return resolved, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Scheduler) deliverLiveApproval(rec *approval.ApprovalRecord) bool {
	if rec == nil {
		return false
	}
	s.mu.Lock()
	ch, ok := s.approvalWaiters[rec.ID]
	if ok {
		delete(s.approvalWaiters, rec.ID)
	}
	s.mu.Unlock()
	if !ok || ch == nil {
		return false
	}
	select {
	case ch <- rec:
	default:
	}
	return true
}

// SetSessionToolFilter installs or removes (when filter == nil) a per-session tool allowlist.
func (s *Scheduler) SetSessionToolFilter(sessionID string, filter ToolFilter) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	if filter == nil {
		delete(s.toolFilters, sessionID)
	} else {
		s.toolFilters[sessionID] = filter
	}
	s.mu.Unlock()
}

func (s *Scheduler) toolFilterFor(sessionID string) ToolFilter {
	s.mu.Lock()
	fn := s.toolFilters[sessionID]
	s.mu.Unlock()
	return fn
}

// SetSessionReadOnly marks or unmarks a session as a hard read-only group seat.
func (s *Scheduler) SetSessionReadOnly(sessionID string, readonly bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	if s.readOnlySeats == nil {
		s.readOnlySeats = make(map[string]bool)
	}
	if readonly {
		s.readOnlySeats[sessionID] = true
	} else {
		delete(s.readOnlySeats, sessionID)
	}
	s.mu.Unlock()
}

// IsSessionReadOnly reports whether sessionID is restricted by a hard read-only seat policy.
func (s *Scheduler) IsSessionReadOnly(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	s.mu.Lock()
	ro := s.readOnlySeats[sessionID]
	s.mu.Unlock()
	return ro
}

// CloseSessionRuntime gracefully closes any external runtime subprocess bound to sessionID.
func (s *Scheduler) CloseSessionRuntime(ctx context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || s.store == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil || sess == nil {
		return nil
	}
	rt, err := s.resolveRuntime(ctx, sess.RuntimeID)
	if err != nil || rt == nil {
		return nil
	}
	return rt.Close(ctx, sessionID)
}

func isReadOnlyDisallowedTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "fs_write", "fs_edit", "fs_delete", "memory_propose", "skill_save":
		return true
	default:
		return false
	}
}

func (s *Scheduler) getOrCreateRunner(sessionID string) *sessionRunner {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runners[sessionID]
	if !ok {
		r = &sessionRunner{
			scheduler: s,
			sessionID: sessionID,
		}
		s.runners[sessionID] = r
	}
	return r
}

func (s *Scheduler) getRunner(sessionID string) *sessionRunner {
	s.mu.Lock()
	r := s.runners[sessionID]
	s.mu.Unlock()
	return r
}

// SendMessage appends a user_message event and asynchronously enqueues an agent turn
// onto the target session's serialized runner.
func (s *Scheduler) SendMessage(ctx context.Context, in SendMessageInput) error {
	_, err := s.enqueueUserMessage(ctx, in, false)
	return err
}

// RunSync appends a user_message event, runs the turn on the session's serialized runner,
// and blocks until that turn reaches idle, waiting_approval, or an error (or ctx expires).
func (s *Scheduler) RunSync(ctx context.Context, in SendMessageInput) (*RunOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resultCh, err := s.enqueueUserMessage(ctx, in, true)
	if err != nil {
		return nil, err
	}

	select {
	case outcome := <-resultCh:
		if outcome == nil {
			return nil, errors.New("session: runner finished without outcome")
		}
		return outcome, outcome.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Scheduler) enqueueUserMessage(ctx context.Context, in SendMessageInput, wantResult bool) (<-chan *RunOutcome, error) {
	if s.store == nil {
		return nil, errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if !in.SkipAppendUserEvent && strings.TrimSpace(in.Content) == "" {
		return nil, errors.New("session: message content must not be empty")
	}
	sourceChannel := strings.TrimSpace(in.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}

	// Reject new user turns while context compaction is actively summarizing this session.
	s.mu.Lock()
	_, isCompacting := s.compacting[sessionID]
	s.mu.Unlock()
	if isCompacting {
		return nil, ErrSessionBusy
	}

	// Verify session exists before generating run ID and appending.
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	runID := storage.NewID()
	var triggerSeq int64
	if !in.SkipAppendUserEvent {
		ev, err := s.store.AppendEvent(ctx, sessionID, runID, sourceChannel, sdk.EventUserMessage, UserMessagePayload{
			Content: in.Content,
		})
		if err != nil {
			return nil, err
		}
		triggerSeq = ev.Seq

		// Trigger immediate async LLM title generation on the first user message of a root session
		// whose title is still the default placeholder (no waiting for the assistant turn to finish).
		if sess.ParentSessionID == "" && sess.SessionKind != "lan_group" && isDefaultSessionTitle(sess.Title) {
			s.maybeScheduleAutoTitleFromPrompt(sess, in.Content)
		}
	}

	var resultCh chan *RunOutcome
	if wantResult {
		resultCh = make(chan *RunOutcome, 1)
	}

	runner := s.getOrCreateRunner(sessionID)
	runner.enqueue(&workItem{
		kind:                   workKindTurn,
		runID:                  runID,
		sourceChannel:          sourceChannel,
		triggerEventSeq:        triggerSeq,
		approvalPolicyOverride: in.ApprovalPolicyOverride,
		unattendedDenyOnAsk:    in.UnattendedDenyOnAsk,
		readOnlySeat:           in.ReadOnlySeat,
		extraSystemPrompt:      in.ExtraSystemPrompt,
		promptOverride:         in.PromptOverride,
		resultCh:               resultCh,
	})
	return resultCh, nil
}

// WaitIdle blocks until sessionID's runner has drained its queue and is no longer executing,
// or until ctx is cancelled.
func (s *Scheduler) WaitIdle(ctx context.Context, sessionID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	runner := s.getRunner(sessionID)
	if runner == nil {
		return nil
	}
	return runner.waitIdle(ctx)
}

// ResumeAfterApproval atomically resolves a persisted approval ticket (with cross-channel
// idempotency and IM operator verification), appends approval_resolved, broadcasts
// BusEventApprovalUpdated (bubbled with RootSessionID = rec.SessionID), and enqueues
// a restart-safe resume slice onto rec.OriginSessionID's runner.
func (s *Scheduler) ResumeAfterApproval(
	ctx context.Context,
	in approval.ResolveInput,
	verify approval.OperatorVerifier,
) (*approval.ApprovalRecord, error) {
	if s.approvalMgr == nil {
		return nil, errors.New("session: approval manager is not initialized")
	}
	if s.store == nil {
		return nil, errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rec, err := s.approvalMgr.Resolve(ctx, in, verify)
	if err != nil {
		return nil, err
	}

	originSessionID := strings.TrimSpace(rec.OriginSessionID)
	if originSessionID == "" {
		originSessionID = rec.SessionID
	}
	sourceChannel := strings.TrimSpace(rec.OperatorChannel)
	if sourceChannel == "" {
		sourceChannel = DefaultChannelDesktop
	}

	if _, err := s.store.AppendEvent(ctx, originSessionID, rec.RunID, sourceChannel, sdk.EventApprovalResolved, ApprovalEventPayload{
		ApprovalID:      rec.ID,
		SessionID:       rec.SessionID,
		OriginSessionID: originSessionID,
		ToolCallID:      rec.ToolCallID,
		ToolName:        rec.ToolName,
		RiskLevel:       rec.RiskLevel,
		Status:          rec.Status,
		AllowSession:    rec.AllowSession,
		OperatorChannel: rec.OperatorChannel,
		OperatorID:      rec.OperatorID,
		RejectReason:    rec.RejectReason,
	}); err != nil {
		return rec, fmt.Errorf("session: append approval_resolved event: %w", err)
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:          BusEventApprovalUpdated,
			SessionID:     originSessionID,
			RootSessionID: rec.SessionID,
			Payload:       rec,
		})
	}

	// If an active external runtime (e.g. ACP) is awaiting this approval in-flight, deliver directly.
	if s.deliverLiveApproval(rec) {
		return rec, nil
	}

	runner := s.getOrCreateRunner(originSessionID)
	runner.enqueue(&workItem{
		kind:          workKindApprovalResume,
		runID:         rec.RunID,
		sourceChannel: sourceChannel,
		approvalRec:   rec,
	})

	return rec, nil
}

// DeliverJobCallback persists a background job completion callback into session_events,
// publishes BusEventJobUpdated, and when NotifyMode == wakeup_agent (for non-cancelled/
// non-interrupted terminal states) enqueues a wakeup turn onto the session's runner.
func (s *Scheduler) DeliverJobCallback(ctx context.Context, cb jobs.JobCallback) error {
	if s.store == nil {
		return errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := strings.TrimSpace(cb.SessionID)
	if sessionID == "" {
		return errors.New("session: job callback session_id must not be empty")
	}

	payload := JobCallbackPayload{
		JobID:         cb.JobID,
		JobType:       cb.JobType,
		Status:        cb.Status,
		Description:   cb.Description,
		ExitCode:      cb.ExitCode,
		DurationMs:    cb.DurationMs,
		ResultSummary: cb.ResultSummary,
		LogPath:       cb.LogPath,
		NotifyMode:    cb.NotifyMode,
	}

	cbEvent, err := s.store.AppendEvent(ctx, sessionID, cb.RunID, DefaultChannelDesktop, sdk.EventJobCallback, payload)
	if err != nil {
		return fmt.Errorf("session: append job_callback event: %w", err)
	}

	if s.bus != nil {
		s.bus.Publish(BusEvent{
			Type:      BusEventJobUpdated,
			SessionID: sessionID,
			Payload:   cb,
		})
	}

	if cb.NotifyMode == jobs.NotifyModeWakeupAgent &&
		cb.Status != jobs.StatusCancelled &&
		cb.Status != jobs.StatusInterrupted {
		wakeupRunID := storage.NewID()
		cbCopy := payload
		runner := s.getOrCreateRunner(sessionID)
		runner.enqueue(&workItem{
			kind:            workKindJobWakeup,
			runID:           wakeupRunID,
			sourceChannel:   DefaultChannelDesktop,
			triggerEventSeq: cbEvent.Seq,
			jobCallback:     &cbCopy,
		})
	}

	return nil
}

// CancelSession cancels the active run, all pending approvals, and all running background jobs
// for sessionID and recursively for every descendant child subagent session, leaving all
// affected sessions cleanly in the idle state.
func (s *Scheduler) CancelSession(ctx context.Context, sessionID string) error {
	if s.store == nil {
		return errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}

	if _, err := s.store.GetSession(ctx, sessionID); err != nil {
		return err
	}

	// 1. Discover sessionID and all descendant child sessions (BFS with cycle guard).
	targetIDs, err := s.collectSessionSubtree(ctx, sessionID)
	if err != nil {
		return err
	}

	// 2. Immediately cancel all active run contexts and drain queued work across the subtree
	//    so synchronous parent->child waits unwind without deadlock.
	for _, id := range targetIDs {
		if r := s.getRunner(id); r != nil {
			r.cancelActive()
		}
	}

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// 3. Cancel pending approvals across the subtree and broadcast updates.
	if s.approvalMgr != nil {
		cancelledIDs := make(map[string]struct{})
		for _, id := range targetIDs {
			recs, err := s.approvalMgr.CancelPendingForSession(ctx, id)
			if err != nil {
				recordErr(err)
				continue
			}
			for _, rec := range recs {
				if _, seen := cancelledIDs[rec.ID]; seen {
					continue
				}
				cancelledIDs[rec.ID] = struct{}{}

				originID := strings.TrimSpace(rec.OriginSessionID)
				if originID == "" {
					originID = rec.SessionID
				}
				_, _ = s.store.AppendEvent(ctx, originID, rec.RunID, DefaultChannelDesktop, sdk.EventApprovalResolved, ApprovalEventPayload{
					ApprovalID:      rec.ID,
					SessionID:       rec.SessionID,
					OriginSessionID: originID,
					ToolCallID:      rec.ToolCallID,
					ToolName:        rec.ToolName,
					RiskLevel:       rec.RiskLevel,
					Status:          rec.Status,
				})
				if rec.ToolCallID != "" {
					_, _ = s.store.AppendEvent(ctx, originID, rec.RunID, DefaultChannelDesktop, sdk.EventToolResult, ToolResultPayload{
						ToolCallID: rec.ToolCallID,
						ToolName:   rec.ToolName,
						Content:    fmt.Sprintf("Tool call %q was cancelled by user.", rec.ToolName),
						IsError:    true,
					})
				}
				if s.bus != nil {
					recCopy := rec
					s.bus.Publish(BusEvent{
						Type:          BusEventApprovalUpdated,
						SessionID:     originID,
						RootSessionID: rec.SessionID,
						Payload:       &recCopy,
					})
				}
				recCopy := rec
				s.deliverLiveApproval(&recCopy)
			}
		}
	}

	// 4. Cancel running background jobs across the subtree.
	if s.jobMgr != nil {
		for _, id := range targetIDs {
			recordErr(s.jobMgr.CancelForSession(ctx, id))
		}
	}

	// 5. Wait for all cancelled runners in the subtree to finish unwinding.
	for _, id := range targetIDs {
		if r := s.getRunner(id); r != nil {
			recordErr(r.waitIdle(ctx))
		}
	}

	// 6. Mark any non-idle session in the subtree back to idle.
	for _, id := range targetIDs {
		sess, err := s.store.GetSession(ctx, id)
		if err != nil {
			if !errors.Is(err, sdk.ErrNotFound) {
				recordErr(err)
			}
			continue
		}
		if sess.Status != sdk.SessionStatusIdle {
			recordErr(s.store.UpdateStatus(ctx, id, sdk.SessionStatusIdle))
		}
	}

	return firstErr
}

// RewindSession cancels any active execution / pending approvals / background jobs in sessionID,
// resets the runner's seen sequence cursor, and transactionally deletes userEventID and every
// event after it, returning the recalled message text and updated session state.
func (s *Scheduler) RewindSession(ctx context.Context, sessionID, userEventID string) (*RewindResult, error) {
	if s.store == nil {
		return nil, errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	userEventID = strings.TrimSpace(userEventID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w: empty session id", sdk.ErrNotFound)
	}
	if userEventID == "" {
		return nil, fmt.Errorf("%w: empty event id", sdk.ErrNotFound)
	}

	// Pre-validate that the target event exists and is a user_message before cancelling active runs.
	events, err := s.store.ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var found *sdk.SessionEvent
	for i := range events {
		if events[i].ID == userEventID {
			found = &events[i]
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("%w: event %s not found in session %s", sdk.ErrNotFound, userEventID, sessionID)
	}
	if found.EventType != sdk.EventUserMessage {
		return nil, fmt.Errorf("session: only user_message events can be recalled (got %s)", found.EventType)
	}

	// Stop active turns, approvals, and background jobs so no goroutine appends after the rewind.
	_ = s.CancelSession(ctx, sessionID)

	if r := s.getRunner(sessionID); r != nil {
		r.resetLLMSeenSeq()
	}

	res, err := s.store.RewindToBeforeEvent(ctx, sessionID, userEventID)
	if err != nil {
		return nil, err
	}

	if s.bus != nil {
		if res.Session != nil {
			s.bus.Publish(BusEvent{
				Type:      BusEventSessionUpdated,
				SessionID: sessionID,
				Payload:   res.Session,
			})
		}
		s.bus.Publish(BusEvent{
			Type:      BusEventStatusChanged,
			SessionID: sessionID,
			Payload: StatusChangedPayload{
				SessionID: sessionID,
				Status:    sdk.SessionStatusIdle,
			},
		})
	}

	return res, nil
}

func (s *Scheduler) collectSessionSubtree(ctx context.Context, rootID string) ([]string, error) {
	order := []string{rootID}
	visited := map[string]struct{}{rootID: {}}

	for i := 0; i < len(order); i++ {
		children, err := s.store.ListChildSessions(ctx, order[i])
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if _, seen := visited[child.ID]; seen {
				continue
			}
			visited[child.ID] = struct{}{}
			order = append(order, child.ID)
		}
	}
	return order, nil
}

// PreviewSystemPrompt loads sessionID and its optional bound Workspace and delegates to
// PromptComposer.Compose for white-box prompt inspection.
func (s *Scheduler) PreviewSystemPrompt(ctx context.Context, sessionID string) (*memory.ComposedPrompt, error) {
	if s.store == nil {
		return nil, errors.New("session: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	ws, err := s.loadWorkspaceForSession(ctx, sess)
	if err != nil {
		return nil, err
	}

	composer := s.promptComposer
	if composer == nil {
		composer = memory.NewPromptComposer(nil, s.cfgMgr)
	}
	var skillSummaries []string
	if s.skillSummaries != nil {
		skillSummaries, _ = s.skillSummaries(ctx, sess.Mode, ws)
	}
	return composer.Compose(ctx, memory.ComposeInput{
		Mode:           sess.Mode,
		Workspace:      ws,
		Incognito:      sess.Incognito,
		ApprovalPolicy: sess.ApprovalPolicy,
		SubagentRole:   sess.SubagentRole,
		ActiveTools:    s.activeToolDescriptorsForSession(sess),
		SkillSummaries: skillSummaries,
	})
}

func (s *Scheduler) currentConfig() *config.EffectiveConfig {
	if s.cfgMgr != nil {
		if cfg := s.cfgMgr.Current(); cfg != nil {
			return cfg
		}
	}
	return config.DefaultEffectiveConfig()
}

func (s *Scheduler) logger(ctx context.Context) *slog.Logger {
	if s.logMgr != nil {
		return s.logMgr.ForContext(ctx, "session")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (s *Scheduler) loadWorkspaceForSession(ctx context.Context, sess *sdk.Session) (*sdk.Workspace, error) {
	if sess == nil || sess.Mode != sdk.SessionModeTask || sess.WorkspaceID == "" {
		return nil, nil
	}
	if s.wsMgr != nil {
		ws, err := s.wsMgr.Get(ctx, sess.WorkspaceID)
		if errors.Is(err, sdk.ErrNotFound) {
			return nil, nil
		}
		return ws, err
	}
	ws, err := s.store.loadWorkspace(ctx, sess.WorkspaceID)
	if errors.Is(err, sdk.ErrNotFound) {
		return nil, nil
	}
	return ws, err
}

func (s *Scheduler) toolSchemasForSession(sess *sdk.Session) []sdk.ToolSchema {
	if s.toolReg == nil || sess == nil {
		return nil
	}
	wsID := ""
	if sess.Mode == sdk.SessionModeTask {
		wsID = sess.WorkspaceID
	}
	filter := s.toolFilterFor(sess.ID)
	ro := s.IsSessionReadOnly(sess.ID)
	baseSchemas := s.toolReg.SchemasForSession(sess.Mode, wsID)
	if filter == nil && !ro {
		return baseSchemas
	}
	schemas := make([]sdk.ToolSchema, 0, len(baseSchemas))
	for _, sc := range baseSchemas {
		if ro && isReadOnlyDisallowedTool(sc.Name) {
			continue
		}
		if filter != nil {
			t, ok := s.toolReg.Get(sc.Name)
			if !ok || !filter(t, sess) {
				continue
			}
		}
		schemas = append(schemas, sc)
	}
	return schemas
}

func (s *Scheduler) activeToolDescriptorsForSession(sess *sdk.Session) []sdk.ToolMetadata {
	if s.toolReg == nil || sess == nil {
		return nil
	}
	wsID := ""
	if sess.Mode == sdk.SessionModeTask {
		wsID = sess.WorkspaceID
	}
	base := s.toolReg.ListDescriptorsForSession(sess.Mode, wsID)
	filter := s.toolFilterFor(sess.ID)
	ro := s.IsSessionReadOnly(sess.ID)
	if filter == nil && !ro {
		return base
	}
	filtered := make([]sdk.ToolMetadata, 0, len(base))
	for _, meta := range base {
		if ro && isReadOnlyDisallowedTool(meta.Name) {
			continue
		}
		if filter != nil {
			t, ok := s.toolReg.Get(meta.Name)
			if !ok || !filter(t, sess) {
				continue
			}
		}
		filtered = append(filtered, meta)
	}
	return filtered
}
