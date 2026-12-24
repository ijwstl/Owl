package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// RoleResearch is the built-in read-only research subagent profile name.
	RoleResearch = "research"

	// RoleWorker is the built-in task execution subagent profile name.
	RoleWorker = "worker"

	defaultMaxSubagentDepth       = 2
	defaultMaxConcurrentSubagents = 4
	cleanupTimeout                = 5 * time.Second
	childWaitPollInterval         = 100 * time.Millisecond
)

var (
	// ErrUnknownProfile indicates the requested subagent role is not registered.
	ErrUnknownProfile = errors.New("subagent: unknown profile")

	// ErrMaxSubagentDepth indicates spawning another child would exceed RuntimeConfig.MaxSubagentDepth.
	ErrMaxSubagentDepth = errors.New("subagent: maximum nesting depth exceeded")

	// ErrMaxConcurrentSubagents indicates active children for the root session reached RuntimeConfig.MaxConcurrentSubagents.
	ErrMaxConcurrentSubagents = errors.New("subagent: maximum concurrent subagents exceeded")

	// ErrChatModeRestricted indicates a non-readonly profile was requested from a Chat-mode session.
	ErrChatModeRestricted = errors.New("subagent: non-readonly profile requires a workspace task session")
)

// Profile defines the tool permissions, model routing preference, and prompt prefix
// for a class of child subagents.
type Profile struct {
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	AllowedTools       []string `json:"allowed_tools,omitempty"` // Empty means inherit all non-restricted mode tools.
	ReadonlyOnly       bool     `json:"readonly_only"`
	UseLightModel      bool     `json:"use_light_model"`
	SystemPromptPrefix string   `json:"system_prompt_prefix,omitempty"`
}

// SpawnRequest carries parameters to spawn an isolated child subagent session.
type SpawnRequest struct {
	ParentSessionID        string                    `json:"parent_session_id"`
	ParentRunID            string                    `json:"parent_run_id,omitempty"`
	SourceChannel          string                    `json:"source_channel,omitempty"`
	Role                   string                    `json:"role"`
	Task                   string                    `json:"task"`
	Async                  bool                      `json:"async,omitempty"`
	NotifyMode             string                    `json:"notify_mode,omitempty"`
	ApprovalPolicyOverride sdk.SessionApprovalPolicy `json:"approval_policy_override,omitempty"`
	UnattendedDenyOnAsk    bool                      `json:"unattended_deny_on_ask,omitempty"`
}

// SpawnResult describes the outcome of spawning a sync or async child subagent.
type SpawnResult struct {
	ChildSessionID    string            `json:"child_session_id"`
	Role              string            `json:"role"`
	Async             bool              `json:"async"`
	JobID             string            `json:"job_id,omitempty"`
	Status            sdk.SessionStatus `json:"status"`
	Summary           string            `json:"summary,omitempty"`
	PendingApprovalID string            `json:"pending_approval_id,omitempty"`
}

// SubagentSpawnedPayload is recorded on the parent session for sdk.EventSubagentSpawned.
type SubagentSpawnedPayload struct {
	ChildSessionID string `json:"child_session_id"`
	Role           string `json:"role"`
	Task           string `json:"task"`
	Async          bool   `json:"async"`
	JobID          string `json:"job_id,omitempty"`
	ModelOverride  string `json:"model_override,omitempty"`
	Depth          int    `json:"depth"`
}

// SubagentCompletedPayload is recorded on the parent session for sdk.EventSubagentCompleted.
type SubagentCompletedPayload struct {
	ChildSessionID    string            `json:"child_session_id"`
	Role              string            `json:"role"`
	Async             bool              `json:"async"`
	JobID             string            `json:"job_id,omitempty"`
	Status            sdk.SessionStatus `json:"status"`
	Summary           string            `json:"summary,omitempty"`
	PendingApprovalID string            `json:"pending_approval_id,omitempty"`
	Error             string            `json:"error,omitempty"`
}

type registeredProfile struct {
	id      uint64
	profile Profile
}

// Orchestrator manages subagent profiles, enforces depth and concurrency limits,
// spawns isolated child sessions on Scheduler, and bridges async subagents with JobManager.
type Orchestrator struct {
	scheduler *session.Scheduler
	jobMgr    *jobs.Manager
	cfgMgr    *config.Manager

	profMu        sync.RWMutex
	nextProfileID uint64
	profiles      map[string]registeredProfile

	activeMu     sync.Mutex
	activeByRoot map[string]int
}

// NewOrchestrator constructs a subagent Orchestrator pre-populated with Owl's built-in
// "research" (read-only, light model) and "worker" (full workspace tools) profiles.
func NewOrchestrator(scheduler *session.Scheduler, jobMgr *jobs.Manager, cfgMgr *config.Manager) *Orchestrator {
	o := &Orchestrator{
		scheduler:    scheduler,
		jobMgr:       jobMgr,
		cfgMgr:       cfgMgr,
		profiles:     make(map[string]registeredProfile),
		activeByRoot: make(map[string]int),
	}

	o.RegisterProfile(Profile{
		Name:               RoleResearch,
		Description:        "Read-only research subagent for exploring codebases, files, web, and memory with isolated context.",
		AllowedTools:       []string{"fs_read", "fs_list", "fs_search", "memory_search", "web_search"},
		ReadonlyOnly:       true,
		UseLightModel:      true,
		SystemPromptPrefix: "You are a read-only research subagent. Investigate the assigned task using only read and search tools, and return a concise, factual summary of your findings.",
	})

	o.RegisterProfile(Profile{
		Name:               RoleWorker,
		Description:        "Task execution subagent with full workspace tools for implementing changes and running commands.",
		ReadonlyOnly:       false,
		UseLightModel:      false,
		SystemPromptPrefix: "You are a task execution subagent. Complete the assigned task carefully and return a concise summary of changes and outcomes.",
	})

	return o
}

// RegisterProfile registers or replaces a subagent Profile by Name and returns a reversible
// sdk.DisposeFunc. Calling the DisposeFunc removes the profile only if it has not been
// superseded by a later registration under the same name.
func (o *Orchestrator) RegisterProfile(p Profile) sdk.DisposeFunc {
	if o == nil {
		return func() error { return nil }
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return func() error { return nil }
	}
	p.Name = name
	cloned := cloneProfile(p)

	o.profMu.Lock()
	o.nextProfileID++
	regID := o.nextProfileID
	o.profiles[name] = registeredProfile{id: regID, profile: cloned}
	o.profMu.Unlock()

	var once sync.Once
	return func() error {
		once.Do(func() {
			o.profMu.Lock()
			if cur, ok := o.profiles[name]; ok && cur.id == regID {
				delete(o.profiles, name)
			}
			o.profMu.Unlock()
		})
		return nil
	}
}

// GetProfile retrieves a copy of a registered subagent Profile by name.
func (o *Orchestrator) GetProfile(name string) (Profile, bool) {
	if o == nil {
		return Profile{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Profile{}, false
	}

	o.profMu.RLock()
	entry, ok := o.profiles[name]
	o.profMu.RUnlock()
	if !ok {
		return Profile{}, false
	}
	return cloneProfile(entry.profile), true
}

// ListProfiles returns copies of all registered subagent profiles sorted by Name.
func (o *Orchestrator) ListProfiles() []Profile {
	if o == nil {
		return nil
	}

	o.profMu.RLock()
	out := make([]Profile, 0, len(o.profiles))
	for _, entry := range o.profiles {
		out = append(out, cloneProfile(entry.profile))
	}
	o.profMu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// ActiveCount returns the number of currently active subagents tracked under rootSessionID.
func (o *Orchestrator) ActiveCount(rootSessionID string) int {
	if o == nil {
		return 0
	}
	rootSessionID = strings.TrimSpace(rootSessionID)
	o.activeMu.Lock()
	n := o.activeByRoot[rootSessionID]
	o.activeMu.Unlock()
	return n
}

// Spawn creates a controlled child session for req.Role, installs its per-session tool filter,
// records sdk.EventSubagentSpawned on the parent session, and executes the child turn either
// synchronously or asynchronously (backed by JobManager for wakeup callbacks).
func (o *Orchestrator) Spawn(ctx context.Context, req SpawnRequest) (*SpawnResult, error) {
	if o == nil || o.scheduler == nil || o.scheduler.Store() == nil {
		return nil, errors.New("subagent: orchestrator scheduler or store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	role := strings.TrimSpace(req.Role)
	if role == "" {
		return nil, fmt.Errorf("%w: role must not be empty", ErrUnknownProfile)
	}
	profile, ok := o.GetProfile(role)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProfile, role)
	}

	task := strings.TrimSpace(req.Task)
	if task == "" {
		return nil, errors.New("subagent: task must not be empty")
	}

	parentSessionID := strings.TrimSpace(req.ParentSessionID)
	if parentSessionID == "" {
		return nil, fmt.Errorf("%w: empty parent_session_id", sdk.ErrNotFound)
	}

	sourceChannel := strings.TrimSpace(req.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = session.DefaultChannelDesktop
	}

	notifyMode := strings.TrimSpace(req.NotifyMode)
	if req.Async {
		if o.jobMgr == nil {
			return nil, errors.New("subagent: async spawn requires a job manager")
		}
		if notifyMode == "" {
			notifyMode = jobs.NotifyModeWakeupAgent
		}
		if notifyMode != jobs.NotifyModeWakeupAgent && notifyMode != jobs.NotifyModeNotifyOnly {
			return nil, fmt.Errorf("subagent: invalid notify_mode %q", notifyMode)
		}
	}

	store := o.scheduler.Store()
	parent, err := store.GetSession(ctx, parentSessionID)
	if err != nil {
		return nil, fmt.Errorf("subagent: load parent session: %w", err)
	}

	if parent.Mode == sdk.SessionModeChat && !profile.ReadonlyOnly {
		return nil, fmt.Errorf("%w: role %q is not read-only and requires a workspace task session", ErrChatModeRestricted, profile.Name)
	}

	cfg := o.currentConfig()
	maxDepth := resolveMaxDepth(cfg)
	parentDepth, err := store.SessionDepth(ctx, parent.ID)
	if err != nil {
		return nil, fmt.Errorf("subagent: resolve session depth: %w", err)
	}
	childDepth := parentDepth + 1
	if childDepth > maxDepth {
		return nil, fmt.Errorf("%w: depth %d exceeds limit %d", ErrMaxSubagentDepth, childDepth, maxDepth)
	}

	rootSessionID, err := store.ResolveRootSessionID(ctx, parent.ID)
	if err != nil {
		return nil, fmt.Errorf("subagent: resolve root session: %w", err)
	}

	maxConcurrent := resolveMaxConcurrent(cfg)
	releaseSlot, err := o.acquireSlot(rootSessionID, maxConcurrent)
	if err != nil {
		return nil, err
	}

	// Determine inherited mode/workspace for the child session.
	childMode := sdk.SessionModeChat
	childWorkspaceID := ""
	if strings.TrimSpace(parent.WorkspaceID) != "" {
		childMode = sdk.SessionModeTask
		childWorkspaceID = parent.WorkspaceID
	}

	var modelOverride string
	if profile.UseLightModel && strings.TrimSpace(cfg.Models.Roles.LightModel) != "" {
		modelOverride = strings.TrimSpace(cfg.Models.Roles.LightModel)
	}

	childApprovalPolicy := parent.ApprovalPolicy
	if req.ApprovalPolicyOverride != "" {
		childApprovalPolicy = req.ApprovalPolicyOverride
	}

	childTitle := fmt.Sprintf("[%s] %s", profile.Name, truncate(task, 80))
	child, err := store.CreateSession(ctx, session.CreateSessionInput{
		Mode:            childMode,
		WorkspaceID:     childWorkspaceID,
		ParentSessionID: parent.ID,
		ParentRunID:     strings.TrimSpace(req.ParentRunID),
		SubagentRole:    profile.Name,
		Incognito:       parent.Incognito,
		Title:           childTitle,
		ModelOverride:   modelOverride,
		ApprovalPolicy:  childApprovalPolicy,
	})
	if err != nil {
		releaseSlot()
		return nil, fmt.Errorf("subagent: create child session: %w", err)
	}

	o.scheduler.SetSessionToolFilter(child.ID, o.buildToolFilter(profile, childDepth))

	prompt := buildChildPrompt(profile, task)

	if req.Async {
		return o.spawnAsync(
			ctx,
			parent.ID,
			strings.TrimSpace(req.ParentRunID),
			sourceChannel,
			child,
			profile,
			task,
			prompt,
			notifyMode,
			childDepth,
			childApprovalPolicy,
			req.UnattendedDenyOnAsk,
			releaseSlot,
		)
	}

	defer releaseSlot()
	return o.spawnSync(
		ctx,
		parent.ID,
		strings.TrimSpace(req.ParentRunID),
		sourceChannel,
		child,
		profile,
		task,
		prompt,
		childDepth,
		childApprovalPolicy,
		req.UnattendedDenyOnAsk,
	)
}

func (o *Orchestrator) spawnSync(
	ctx context.Context,
	parentSessionID, parentRunID, sourceChannel string,
	child *sdk.Session,
	profile Profile,
	task, prompt string,
	childDepth int,
	approvalPolicyOverride sdk.SessionApprovalPolicy,
	unattendedDenyOnAsk bool,
) (*SpawnResult, error) {
	store := o.scheduler.Store()

	if _, err := store.AppendEvent(ctx, parentSessionID, parentRunID, sourceChannel, sdk.EventSubagentSpawned, SubagentSpawnedPayload{
		ChildSessionID: child.ID,
		Role:           profile.Name,
		Task:           task,
		Async:          false,
		ModelOverride:  child.ModelOverride,
		Depth:          childDepth,
	}); err != nil {
		return nil, fmt.Errorf("subagent: append spawned event: %w", err)
	}

	outcome, runErr := o.scheduler.RunSync(ctx, session.SendMessageInput{
		SessionID:              child.ID,
		Content:                prompt,
		SourceChannel:          sourceChannel,
		ApprovalPolicyOverride: approvalPolicyOverride,
		UnattendedDenyOnAsk:    unattendedDenyOnAsk,
	})

	var (
		status            sdk.SessionStatus
		summary           string
		pendingApprovalID string
		errStr            string
	)

	// When a synchronous child suspends on a bubbled HITL approval, keep the parent
	// tool call waiting until the user approves/rejects and the child finishes its turn
	// (or the parent session cancels ctx), instead of prematurely advancing the parent.
	if runErr == nil && ctx.Err() == nil && outcome != nil && outcome.Status == sdk.SessionStatusWaitingApproval {
		st, sum, cancelled, waitErr := o.waitForChildTerminal(ctx, child.ID)
		switch {
		case ctx.Err() != nil || cancelled:
			cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			_ = o.scheduler.CancelSession(cleanupCtx, child.ID)
			cancel()
			status = sdk.SessionStatusIdle
			if ctx.Err() != nil {
				runErr = ctx.Err()
				errStr = ctx.Err().Error()
			} else {
				runErr = context.Canceled
				errStr = context.Canceled.Error()
			}
			summary = "subagent cancelled"

		case waitErr != nil || st == sdk.SessionStatusError:
			status = sdk.SessionStatusError
			if waitErr != nil {
				runErr = waitErr
				errStr = waitErr.Error()
				summary = fmt.Sprintf("subagent failed: %v", waitErr)
			} else {
				errStr = "subagent execution failed"
				summary = errStr
			}

		default:
			status = sdk.SessionStatusIdle
			summary = strings.TrimSpace(sum)
		}
	} else {
		if ctx.Err() != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			_ = o.scheduler.CancelSession(cleanupCtx, child.ID)
			cancel()
		}
		if outcome != nil {
			status = outcome.Status
			summary = strings.TrimSpace(outcome.Content)
			pendingApprovalID = outcome.PendingApprovalID
		}
		if runErr != nil {
			errStr = runErr.Error()
			if status == "" {
				if errors.Is(runErr, context.Canceled) {
					status = sdk.SessionStatusIdle
				} else {
					status = sdk.SessionStatusError
				}
			}
		} else if status == "" {
			status = sdk.SessionStatusIdle
		}
	}

	if summary == "" && status == sdk.SessionStatusIdle && runErr == nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		summary = o.extractFinalSummary(cleanupCtx, child.ID)
		cancel()
	}

	eventCtx := ctx
	var eventCancel context.CancelFunc
	if ctx.Err() != nil {
		eventCtx, eventCancel = context.WithTimeout(context.Background(), cleanupTimeout)
		defer eventCancel()
	}

	_, _ = store.AppendEvent(eventCtx, parentSessionID, parentRunID, sourceChannel, sdk.EventSubagentCompleted, SubagentCompletedPayload{
		ChildSessionID:    child.ID,
		Role:              profile.Name,
		Async:             false,
		Status:            status,
		Summary:           summary,
		PendingApprovalID: pendingApprovalID,
		Error:             errStr,
	})

	res := &SpawnResult{
		ChildSessionID:    child.ID,
		Role:              profile.Name,
		Async:             false,
		Status:            status,
		Summary:           summary,
		PendingApprovalID: pendingApprovalID,
	}
	return res, runErr
}

func (o *Orchestrator) spawnAsync(
	ctx context.Context,
	parentSessionID, parentRunID, sourceChannel string,
	child *sdk.Session,
	profile Profile,
	task, prompt, notifyMode string,
	childDepth int,
	approvalPolicyOverride sdk.SessionApprovalPolicy,
	unattendedDenyOnAsk bool,
	releaseSlot func(),
) (*SpawnResult, error) {
	store := o.scheduler.Store()

	// Async subagent outlives the spawning tool turn until completion or explicit cancellation.
	childCtx, childCancel := context.WithCancel(context.Background())

	desc := fmt.Sprintf("[%s] %s", profile.Name, truncate(task, 120))
	job, err := o.jobMgr.RegisterAsyncJob(
		ctx,
		parentSessionID,
		parentRunID,
		jobs.JobTypeSubagent,
		desc,
		notifyMode,
		childCancel,
	)
	if err != nil {
		childCancel()
		releaseSlot()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		_ = store.DeleteSession(cleanupCtx, child.ID)
		cancel()
		return nil, fmt.Errorf("subagent: register async job: %w", err)
	}

	if _, err := store.AppendEvent(ctx, parentSessionID, parentRunID, sourceChannel, sdk.EventSubagentSpawned, SubagentSpawnedPayload{
		ChildSessionID: child.ID,
		Role:           profile.Name,
		Task:           task,
		Async:          true,
		JobID:          job.ID,
		ModelOverride:  child.ModelOverride,
		Depth:          childDepth,
	}); err != nil {
		childCancel()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		_ = o.jobMgr.CompleteAsyncJob(cleanupCtx, job.ID, jobs.StatusFailed, err.Error(), nil)
		_ = store.DeleteSession(cleanupCtx, child.ID)
		cancel()
		releaseSlot()
		return nil, fmt.Errorf("subagent: append spawned event: %w", err)
	}

	go o.runAsyncChild(
		childCtx,
		childCancel,
		releaseSlot,
		parentSessionID,
		parentRunID,
		sourceChannel,
		child.ID,
		profile.Name,
		prompt,
		job.ID,
		approvalPolicyOverride,
		unattendedDenyOnAsk,
	)

	return &SpawnResult{
		ChildSessionID: child.ID,
		Role:           profile.Name,
		Async:          true,
		JobID:          job.ID,
		Status:         sdk.SessionStatusRunning,
	}, nil
}

func (o *Orchestrator) runAsyncChild(
	childCtx context.Context,
	childCancel context.CancelFunc,
	releaseSlot func(),
	parentSessionID, parentRunID, sourceChannel string,
	childSessionID, role, prompt, jobID string,
	approvalPolicyOverride sdk.SessionApprovalPolicy,
	unattendedDenyOnAsk bool,
) {
	defer childCancel()
	defer releaseSlot()

	outcome, runErr := o.scheduler.RunSync(childCtx, session.SendMessageInput{
		SessionID:              childSessionID,
		Content:                prompt,
		SourceChannel:          sourceChannel,
		ApprovalPolicyOverride: approvalPolicyOverride,
		UnattendedDenyOnAsk:    unattendedDenyOnAsk,
	})

	var (
		finalStatus sdk.SessionStatus
		summary     string
		jobStatus   string
		errStr      string
	)

	switch {
	case childCtx.Err() != nil:
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		_ = o.scheduler.CancelSession(cleanupCtx, childSessionID)
		cancel()
		finalStatus = sdk.SessionStatusIdle
		jobStatus = jobs.StatusCancelled
		errStr = childCtx.Err().Error()
		summary = "subagent cancelled"

	case runErr != nil:
		if errors.Is(runErr, context.Canceled) {
			finalStatus = sdk.SessionStatusIdle
			jobStatus = jobs.StatusCancelled
			errStr = runErr.Error()
			summary = "subagent cancelled"
		} else {
			finalStatus = sdk.SessionStatusError
			if outcome != nil && outcome.Status != "" {
				finalStatus = outcome.Status
			}
			jobStatus = jobs.StatusFailed
			errStr = runErr.Error()
			if outcome != nil && strings.TrimSpace(outcome.Content) != "" {
				summary = strings.TrimSpace(outcome.Content)
			} else {
				summary = fmt.Sprintf("subagent failed: %v", runErr)
			}
		}

	case outcome != nil && outcome.Status == sdk.SessionStatusWaitingApproval:
		st, sum, cancelled, waitErr := o.waitForChildTerminal(childCtx, childSessionID)
		switch {
		case childCtx.Err() != nil || cancelled:
			cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			_ = o.scheduler.CancelSession(cleanupCtx, childSessionID)
			cancel()
			finalStatus = sdk.SessionStatusIdle
			jobStatus = jobs.StatusCancelled
			if childCtx.Err() != nil {
				errStr = childCtx.Err().Error()
			} else {
				errStr = context.Canceled.Error()
			}
			summary = "subagent cancelled"

		case waitErr != nil || st == sdk.SessionStatusError:
			finalStatus = sdk.SessionStatusError
			jobStatus = jobs.StatusFailed
			if waitErr != nil {
				errStr = waitErr.Error()
				summary = fmt.Sprintf("subagent failed: %v", waitErr)
			} else {
				errStr = "subagent execution failed"
				summary = errStr
			}

		default:
			finalStatus = sdk.SessionStatusIdle
			jobStatus = jobs.StatusCompleted
			summary = sum
		}

	default:
		finalStatus = sdk.SessionStatusIdle
		jobStatus = jobs.StatusCompleted
		if outcome != nil {
			if outcome.Status != "" {
				finalStatus = outcome.Status
			}
			summary = strings.TrimSpace(outcome.Content)
		}
		if summary == "" {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			summary = o.extractFinalSummary(cleanupCtx, childSessionID)
			cancel()
		}
	}

	finishCtx, finishCancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer finishCancel()

	_, _ = o.scheduler.Store().AppendEvent(finishCtx, parentSessionID, parentRunID, sourceChannel, sdk.EventSubagentCompleted, SubagentCompletedPayload{
		ChildSessionID: childSessionID,
		Role:           role,
		Async:          true,
		JobID:          jobID,
		Status:         finalStatus,
		Summary:        summary,
		Error:          errStr,
	})

	// Release concurrency slot before triggering CompleteAsyncJob so any wakeup turn
	// on the parent session immediately observes the freed slot.
	releaseSlot()

	jobSummary := summary
	if jobSummary == "" {
		if errStr != "" {
			jobSummary = errStr
		} else {
			jobSummary = fmt.Sprintf("subagent %q (%s) completed", role, childSessionID)
		}
	}
	_ = o.jobMgr.CompleteAsyncJob(finishCtx, jobID, jobStatus, jobSummary, nil)
}

// waitForChildTerminal waits for a child session suspended on a bubbled approval to reach
// a terminal status (idle, error, or cancelled) via EventBus notifications plus periodic fallback checks.
func (o *Orchestrator) waitForChildTerminal(
	ctx context.Context,
	childSessionID string,
) (status sdk.SessionStatus, summary string, cancelled bool, err error) {
	wakeCh := make(chan struct{}, 1)
	var (
		errMu      sync.Mutex
		lastBusErr string
	)

	if bus := o.scheduler.Bus(); bus != nil {
		dispose := bus.Subscribe(childSessionID, func(ev session.BusEvent) {
			if ev.Type != session.BusEventStatusChanged {
				return
			}
			if p, ok := ev.Payload.(session.StatusChangedPayload); ok && p.Error != "" {
				errMu.Lock()
				lastBusErr = p.Error
				errMu.Unlock()
			}
			select {
			case wakeCh <- struct{}{}:
			default:
			}
		})
		defer func() { _ = dispose() }()
	}

	check := func() (done bool, st sdk.SessionStatus, sum string, isCancelled bool, retErr error) {
		queryCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()

		sess, getErr := o.scheduler.Store().GetSession(queryCtx, childSessionID)
		if getErr != nil {
			if errors.Is(getErr, sdk.ErrNotFound) {
				return true, sdk.SessionStatusIdle, "", true, nil
			}
			return true, sdk.SessionStatusError, "", false, getErr
		}

		switch sess.Status {
		case sdk.SessionStatusIdle:
			if o.childEndedByApprovalCancel(queryCtx, childSessionID) {
				return true, sdk.SessionStatusIdle, "", true, nil
			}
			return true, sdk.SessionStatusIdle, o.extractFinalSummary(queryCtx, childSessionID), false, nil

		case sdk.SessionStatusError:
			errMu.Lock()
			msg := lastBusErr
			errMu.Unlock()
			if msg == "" {
				msg = o.extractLastError(queryCtx, childSessionID)
			}
			if msg == "" {
				msg = "subagent execution failed"
			}
			return true, sdk.SessionStatusError, "", false, errors.New(msg)

		default:
			return false, sess.Status, "", false, nil
		}
	}

	if done, st, sum, isCancelled, retErr := check(); done {
		return st, sum, isCancelled, retErr
	}

	ticker := time.NewTicker(childWaitPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return sdk.SessionStatusIdle, "", true, ctx.Err()
		case <-wakeCh:
			if done, st, sum, isCancelled, retErr := check(); done {
				return st, sum, isCancelled, retErr
			}
		case <-ticker.C:
			if done, st, sum, isCancelled, retErr := check(); done {
				return st, sum, isCancelled, retErr
			}
		}
	}
}

func (o *Orchestrator) extractFinalSummary(ctx context.Context, sessionID string) string {
	events, err := o.scheduler.Store().ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].EventType != sdk.EventAssistantMessage {
			continue
		}
		var p session.AssistantMessagePayload
		if err := json.Unmarshal(events[i].Payload, &p); err == nil {
			return strings.TrimSpace(p.Content)
		}
	}
	return ""
}

func (o *Orchestrator) extractLastError(ctx context.Context, sessionID string) string {
	events, err := o.scheduler.Store().ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].EventType != sdk.EventSystemNotice {
			continue
		}
		var p session.SystemNoticePayload
		if err := json.Unmarshal(events[i].Payload, &p); err == nil && strings.EqualFold(p.Level, "error") {
			return strings.TrimSpace(p.Message)
		}
	}
	return ""
}

func (o *Orchestrator) childEndedByApprovalCancel(ctx context.Context, sessionID string) bool {
	events, err := o.scheduler.Store().ListActiveBranchEvents(ctx, sessionID)
	if err != nil {
		return false
	}
	for i := len(events) - 1; i >= 0; i-- {
		switch events[i].EventType {
		case sdk.EventAssistantMessage:
			return false
		case sdk.EventApprovalResolved:
			var p session.ApprovalEventPayload
			if err := json.Unmarshal(events[i].Payload, &p); err == nil {
				return p.Status == sdk.ApprovalCancelled
			}
			return false
		}
	}
	return false
}

func (o *Orchestrator) buildToolFilter(profile Profile, childDepth int) session.ToolFilter {
	var allowed map[string]struct{}
	if len(profile.AllowedTools) > 0 {
		allowed = make(map[string]struct{}, len(profile.AllowedTools))
		for _, name := range profile.AllowedTools {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				allowed[trimmed] = struct{}{}
			}
		}
	}

	return func(tool sdk.Tool, _ *sdk.Session) bool {
		if tool == nil {
			return false
		}
		name := strings.TrimSpace(tool.Schema().Name)
		if name == ToolNameSpawnSubagent && childDepth >= resolveMaxDepth(o.currentConfig()) {
			return false
		}
		if len(allowed) > 0 {
			_, ok := allowed[name]
			return ok
		}
		return true
	}
}

func (o *Orchestrator) acquireSlot(rootSessionID string, limit int) (func(), error) {
	o.activeMu.Lock()
	cur := o.activeByRoot[rootSessionID]
	if cur >= limit {
		o.activeMu.Unlock()
		return nil, fmt.Errorf("%w: root session %s already has %d active subagents (limit %d)",
			ErrMaxConcurrentSubagents, rootSessionID, cur, limit)
	}
	o.activeByRoot[rootSessionID] = cur + 1
	o.activeMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			o.activeMu.Lock()
			if c := o.activeByRoot[rootSessionID]; c <= 1 {
				delete(o.activeByRoot, rootSessionID)
			} else {
				o.activeByRoot[rootSessionID] = c - 1
			}
			o.activeMu.Unlock()
		})
	}, nil
}

func (o *Orchestrator) currentConfig() *config.EffectiveConfig {
	if o.cfgMgr != nil {
		if cfg := o.cfgMgr.Current(); cfg != nil {
			return cfg
		}
	}
	return config.DefaultEffectiveConfig()
}

func resolveMaxDepth(cfg *config.EffectiveConfig) int {
	if cfg != nil && cfg.Runtime.MaxSubagentDepth > 0 {
		return cfg.Runtime.MaxSubagentDepth
	}
	return defaultMaxSubagentDepth
}

func resolveMaxConcurrent(cfg *config.EffectiveConfig) int {
	if cfg != nil && cfg.Runtime.MaxConcurrentSubagents > 0 {
		return cfg.Runtime.MaxConcurrentSubagents
	}
	return defaultMaxConcurrentSubagents
}

func cloneProfile(p Profile) Profile {
	out := p
	if len(p.AllowedTools) > 0 {
		out.AllowedTools = make([]string, len(p.AllowedTools))
		copy(out.AllowedTools, p.AllowedTools)
	} else {
		out.AllowedTools = nil
	}
	return out
}

func buildChildPrompt(profile Profile, task string) string {
	prefix := strings.TrimSpace(profile.SystemPromptPrefix)
	if prefix == "" {
		return task
	}
	return prefix + "\n\n" + task
}

func truncate(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
