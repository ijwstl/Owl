package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// Job types matching background_jobs.job_type CHECK constraint.
	JobTypeShell    = "shell"
	JobTypeSubagent = "subagent"
	JobTypePlugin   = "plugin"

	// Job statuses matching background_jobs.status CHECK constraint.
	StatusRunning     = "running"
	StatusCompleted   = "completed"
	StatusFailed      = "failed"
	StatusCancelled   = "cancelled"
	StatusInterrupted = "interrupted"

	// Notification modes matching background_jobs.notify_mode CHECK constraint.
	NotifyModeWakeupAgent = "wakeup_agent"
	NotifyModeNotifyOnly  = "notify_only"

	// Interactive pre-promotion countdown actions submitted by the user before auto-promotion.
	PromoteActionPromoteNow = "promote_now"
	PromoteActionExtend     = "extend"
	PromoteActionBlockWait  = "block_wait"

	defaultSyncWait         = 10 * time.Second
	defaultMaxTimeout       = 30 * time.Minute
	defaultSummaryTailLen   = 4096
	defaultInitialCapLen    = 32 * 1024
	killReapWaitTimeout     = 2 * time.Second
	finalizeDBTimeout       = 5 * time.Second
	defaultPromoteCountdown = 10 * time.Second
	defaultMinSyncForPrompt = 3 * time.Second
	defaultMinSilentWait    = 2 * time.Second
	defaultPromoteExtend    = 30 * time.Second
)

// PromotePrompt carries live countdown metadata pushed to the UI during the final
// pre-promotion window before a long-running shell command auto-promotes to background.
type PromotePrompt struct {
	JobID     string `json:"job_id"`
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id,omitempty"`
	Command   string `json:"command"`
	StartedAt int64  `json:"started_at"`
	PromoteAt int64  `json:"promote_at"`
	ExtendSec int    `json:"extend_sec"`
	Active    bool   `json:"active"`
}

// PromoteDecision represents a user choice during the pre-promotion countdown.
type PromoteDecision struct {
	Action    string
	ExtendSec int
}

// PromotePromptHandler receives real-time pre-promotion countdown prompts (Active=true/false).
type PromotePromptHandler func(prompt PromotePrompt)

// JobCallback carries structured completion metadata delivered to the registered CallbackHandler
// when a background job reaches a terminal state.
type JobCallback struct {
	JobID         string `json:"job_id"`
	SessionID     string `json:"session_id"`
	RunID         string `json:"run_id,omitempty"`
	JobType       string `json:"job_type"` // "shell" | "subagent" | "plugin"
	Status        string `json:"status"`   // "completed" | "failed" | "cancelled" | "interrupted"
	Description   string `json:"description"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
	ResultSummary string `json:"result_summary,omitempty"`
	LogPath       string `json:"log_path,omitempty"`
	NotifyMode    string `json:"notify_mode"` // "wakeup_agent" | "notify_only"
}

// CallbackHandler receives completion notifications for background jobs.
type CallbackHandler func(ctx context.Context, cb JobCallback)

// LogStreamHandler receives real-time output chunks emitted by promoted shell background jobs.
type LogStreamHandler func(jobID, sessionID, chunk string)

// StartHandler receives real-time notifications as soon as a background job is created/promoted.
type StartHandler func(job sdk.BackgroundJob)

type activeJob struct {
	jobID     string
	sessionID string
	jobType   string
	pgid      int
	cancel    context.CancelFunc
	output    *jobOutputWriter // non-nil for managed shell jobs
	done      chan struct{}    // non-nil for managed shell jobs; closed after reap + DB finalize
	killed    atomic.Bool
}

// Manager coordinates long-running shell commands, async subagents, and plugin background jobs,
// persisting lifecycle transitions in SQLite and emitting completion callbacks exactly once.
type Manager struct {
	appCtx  context.Context
	db      *storage.DB
	logsDir string
	logMgr  *logging.Manager

	cbMu                 sync.RWMutex
	callbackHandler      CallbackHandler
	logStreamHandler     LogStreamHandler
	startHandler         StartHandler
	promotePromptHandler PromotePromptHandler

	// Pre-promotion interactive countdown timings (defaults: 10s window, >=3s syncWait, >=2s silent wait, +30s extend).
	promoteCountdown time.Duration
	minSyncForPrompt time.Duration
	minSilentWait    time.Duration
	defaultExtend    time.Duration

	mu                sync.RWMutex
	active            map[string]*activeJob
	pendingPromotions map[string]chan PromoteDecision
}

// NewManager creates a background job Manager backed by storage.DB.
// appCtx controls detached background watchers; if nil, context.Background() is used.
func NewManager(appCtx context.Context, db *storage.DB, logsDir string, logMgr *logging.Manager) *Manager {
	if appCtx == nil {
		appCtx = context.Background()
	}
	return &Manager{
		appCtx:            appCtx,
		db:                db,
		logsDir:           strings.TrimSpace(logsDir),
		logMgr:            logMgr,
		promoteCountdown:  defaultPromoteCountdown,
		minSyncForPrompt:  defaultMinSyncForPrompt,
		minSilentWait:     defaultMinSilentWait,
		defaultExtend:     defaultPromoteExtend,
		active:            make(map[string]*activeJob),
		pendingPromotions: make(map[string]chan PromoteDecision),
	}
}

// SetCallbackHandler registers or replaces the completion callback handler safely across goroutines.
func (m *Manager) SetCallbackHandler(fn CallbackHandler) {
	m.cbMu.Lock()
	m.callbackHandler = fn
	m.cbMu.Unlock()
}

// SetLogStreamHandler registers or replaces the live log stream handler safely across goroutines.
func (m *Manager) SetLogStreamHandler(fn LogStreamHandler) {
	m.cbMu.Lock()
	m.logStreamHandler = fn
	m.cbMu.Unlock()
}

// SetStartHandler registers or replaces the job-started handler safely across goroutines.
func (m *Manager) SetStartHandler(fn StartHandler) {
	m.cbMu.Lock()
	m.startHandler = fn
	m.cbMu.Unlock()
}

// SetPromotePromptHandler registers or replaces the interactive pre-promotion countdown handler.
func (m *Manager) SetPromotePromptHandler(fn PromotePromptHandler) {
	m.cbMu.Lock()
	m.promotePromptHandler = fn
	m.cbMu.Unlock()
}

func (m *Manager) getPromotePromptHandler() PromotePromptHandler {
	m.cbMu.RLock()
	fn := m.promotePromptHandler
	m.cbMu.RUnlock()
	return fn
}

// DecidePromotion delivers a user decision ("promote_now" | "extend" | "block_wait")
// to a running shell command currently inside its pre-promotion countdown window.
func (m *Manager) DecidePromotion(jobID, action string, extendSec int) error {
	jobID = strings.TrimSpace(jobID)
	action = strings.TrimSpace(action)
	if jobID == "" {
		return fmt.Errorf("%w: job_id is required", sdk.ErrNotFound)
	}
	switch action {
	case PromoteActionPromoteNow, PromoteActionExtend, PromoteActionBlockWait:
	default:
		return fmt.Errorf("jobs: invalid promotion action %q (expected promote_now, extend, or block_wait)", action)
	}

	m.mu.RLock()
	ch, ok := m.pendingPromotions[jobID]
	m.mu.RUnlock()
	if !ok || ch == nil {
		return fmt.Errorf("%w: no pending promotion countdown for job %s", sdk.ErrNotFound, jobID)
	}

	select {
	case ch <- PromoteDecision{Action: action, ExtendSec: extendSec}:
		return nil
	default:
		return fmt.Errorf("jobs: promotion decision already submitted for job %s", jobID)
	}
}

func (m *Manager) getStartHandler() StartHandler {
	m.cbMu.RLock()
	fn := m.startHandler
	m.cbMu.RUnlock()
	return fn
}

func (m *Manager) getCallbackHandler() CallbackHandler {
	m.cbMu.RLock()
	fn := m.callbackHandler
	m.cbMu.RUnlock()
	return fn
}

func (m *Manager) getLogStreamHandler() LogStreamHandler {
	m.cbMu.RLock()
	fn := m.logStreamHandler
	m.cbMu.RUnlock()
	return fn
}

func (m *Manager) invokeCallback(cb JobCallback) {
	if fn := m.getCallbackHandler(); fn != nil {
		fn(m.appCtx, cb)
	}
}

func (m *Manager) logger(ctx context.Context) *slog.Logger {
	if m.logMgr != nil {
		return m.logMgr.ForContext(ctx, "jobs")
	}
	return slog.Default().With("component", "jobs")
}

func (m *Manager) isActive(jobID string) bool {
	m.mu.RLock()
	_, ok := m.active[jobID]
	m.mu.RUnlock()
	return ok
}

func (m *Manager) removeActive(jobID string) {
	m.mu.Lock()
	delete(m.active, jobID)
	m.mu.Unlock()
}

// RunOrPromote executes command via /bin/sh -c inside an isolated process group.
// If the command finishes within syncWait, it returns (output, exitCode, "", nil) cleanly without
// creating a background_jobs record or leaving a log file behind.
// If syncWait elapses while the command is still running, it persists a background_jobs row,
// spawns a detached watcher bound to appCtx and remaining maxTimeout, and immediately returns
// (initialOutput, 0, jobID, nil).
//
// Implements tools.ShellJobPromoter.
func (m *Manager) RunOrPromote(
	ctx context.Context,
	execCtx sdk.ToolExecContext,
	command, cwd string,
	syncWait, maxTimeout time.Duration,
) (output string, exitCode int, jobID string, err error) {
	if strings.TrimSpace(command) == "" {
		return "", 0, "", errors.New("jobs: command must not be empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if syncWait < 0 {
		syncWait = defaultSyncWait
	}
	if maxTimeout <= 0 {
		maxTimeout = defaultMaxTimeout
	}

	candidateID := storage.NewID()

	var (
		logPath string
		logFile *os.File
	)
	if m.logsDir != "" {
		jobsLogDir := filepath.Join(m.logsDir, "jobs")
		if mkErr := os.MkdirAll(jobsLogDir, 0o700); mkErr != nil {
			return "", 0, "", fmt.Errorf("jobs: create log directory: %w", mkErr)
		}
		logPath = filepath.Join(jobsLogDir, candidateID+".log")
		f, openErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if openErr != nil {
			return "", 0, "", fmt.Errorf("jobs: open job log file: %w", openErr)
		}
		logFile = f
	}

	writer := newJobOutputWriter(candidateID, execCtx.SessionID, logFile, m.getLogStreamHandler)

	cleanupSyncLog := func() {
		writer.CloseLog()
		if logPath != "" {
			_ = os.Remove(logPath)
		}
	}

	cmd := newJobShellCommand(command)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Stdout = writer
	cmd.Stderr = writer

	startedAt := time.Now()
	if startErr := cmd.Start(); startErr != nil {
		cleanupSyncLog()
		return "", 0, "", fmt.Errorf("jobs: start command: %w", startErr)
	}
	pgid := cmd.Process.Pid

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	finishSync := func(waitErr error) (string, int, string, error) {
		cleanupSyncLog()
		out := writer.HeadTailString()
		if waitErr == nil {
			return out, 0, "", nil
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return out, exitErr.ExitCode(), "", nil
		}
		return out, -1, "", fmt.Errorf("jobs: wait command: %w", waitErr)
	}

	deadline := startedAt.Add(maxTimeout)
	maxTimer := time.NewTimer(maxTimeout)
	defer maxTimer.Stop()

	promptHandler := m.getPromotePromptHandler()
	useInteractiveCountdown := promptHandler != nil &&
		syncWait < maxTimeout &&
		syncWait >= m.minSyncForPrompt

	if !useInteractiveCountdown {
		var (
			syncTimer *time.Timer
			syncCh    <-chan time.Time
		)
		if syncWait < maxTimeout {
			syncTimer = time.NewTimer(syncWait)
			syncCh = syncTimer.C
		}

		stopSyncTimer := func() {
			if syncTimer != nil {
				syncTimer.Stop()
			}
		}

		select {
		case waitErr := <-waitDone:
			stopSyncTimer()
			return finishSync(waitErr)

		case <-ctx.Done():
			stopSyncTimer()
			killProcessGroup(pgid)
			<-waitDone
			cleanupSyncLog()
			return writer.HeadTailString(), 0, "", ctx.Err()

		case <-m.appCtx.Done():
			stopSyncTimer()
			killProcessGroup(pgid)
			<-waitDone
			cleanupSyncLog()
			return writer.HeadTailString(), 0, "", m.appCtx.Err()

		case <-maxTimer.C:
			stopSyncTimer()
			killProcessGroup(pgid)
			<-waitDone
			cleanupSyncLog()
			return writer.HeadTailString(), 0, "", context.DeadlineExceeded

		case <-syncCh:
			stopSyncTimer()
			// Re-check non-blocking in case the command exited right as syncWait elapsed.
			select {
			case waitErr := <-waitDone:
				return finishSync(waitErr)
			default:
			}
		}
	} else {
		promoteAt := startedAt.Add(syncWait)
		blockWait := false
		promptActive := false
		var decisionCh chan PromoteDecision

		extendSecDefault := int(m.defaultExtend / time.Second)
		if extendSecDefault <= 0 {
			extendSecDefault = 30
		}

		dismissPrompt := func() {
			if !promptActive {
				return
			}
			promptActive = false
			m.mu.Lock()
			delete(m.pendingPromotions, candidateID)
			m.mu.Unlock()
			if fn := m.getPromotePromptHandler(); fn != nil {
				fn(PromotePrompt{
					JobID:     candidateID,
					SessionID: execCtx.SessionID,
					RunID:     execCtx.RunID,
					Command:   command,
					StartedAt: startedAt.UnixMilli(),
					PromoteAt: promoteAt.UnixMilli(),
					ExtendSec: extendSecDefault,
					Active:    false,
				})
			}
		}
		defer dismissPrompt()

	waitLoop:
		for {
			if blockWait {
				select {
				case waitErr := <-waitDone:
					return finishSync(waitErr)
				case <-ctx.Done():
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", ctx.Err()
				case <-m.appCtx.Done():
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", m.appCtx.Err()
				case <-maxTimer.C:
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", context.DeadlineExceeded
				}
			}

			now := time.Now()
			if !now.Before(promoteAt) {
				dismissPrompt()
				select {
				case waitErr := <-waitDone:
					return finishSync(waitErr)
				default:
				}
				break waitLoop
			}

			earliestPromptAt := startedAt.Add(m.minSilentWait)
			promptAt := promoteAt.Add(-m.promoteCountdown)
			if promptAt.Before(earliestPromptAt) {
				promptAt = earliestPromptAt
			}
			if promptAt.After(promoteAt) {
				promptAt = promoteAt
			}

			// Phase A: silent wait until the final countdown window begins.
			if !promptActive && now.Before(promptAt) {
				silentTimer := time.NewTimer(promptAt.Sub(now))
				select {
				case waitErr := <-waitDone:
					silentTimer.Stop()
					return finishSync(waitErr)
				case <-ctx.Done():
					silentTimer.Stop()
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", ctx.Err()
				case <-m.appCtx.Done():
					silentTimer.Stop()
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", m.appCtx.Err()
				case <-maxTimer.C:
					silentTimer.Stop()
					killProcessGroup(pgid)
					<-waitDone
					cleanupSyncLog()
					return writer.HeadTailString(), 0, "", context.DeadlineExceeded
				case <-silentTimer.C:
					silentTimer.Stop()
				}
				continue
			}

			// Phase B: final countdown window — notify UI and wait for user choice or timeout.
			if !promptActive {
				decisionCh = make(chan PromoteDecision, 1)
				m.mu.Lock()
				m.pendingPromotions[candidateID] = decisionCh
				m.mu.Unlock()
				promptActive = true
				if fn := m.getPromotePromptHandler(); fn != nil {
					fn(PromotePrompt{
						JobID:     candidateID,
						SessionID: execCtx.SessionID,
						RunID:     execCtx.RunID,
						Command:   command,
						StartedAt: startedAt.UnixMilli(),
						PromoteAt: promoteAt.UnixMilli(),
						ExtendSec: extendSecDefault,
						Active:    true,
					})
				}
			}

			remaining := time.Until(promoteAt)
			if remaining <= 0 {
				dismissPrompt()
				select {
				case waitErr := <-waitDone:
					return finishSync(waitErr)
				default:
				}
				break waitLoop
			}

			promoteTimer := time.NewTimer(remaining)
			select {
			case waitErr := <-waitDone:
				promoteTimer.Stop()
				dismissPrompt()
				return finishSync(waitErr)
			case <-ctx.Done():
				promoteTimer.Stop()
				dismissPrompt()
				killProcessGroup(pgid)
				<-waitDone
				cleanupSyncLog()
				return writer.HeadTailString(), 0, "", ctx.Err()
			case <-m.appCtx.Done():
				promoteTimer.Stop()
				dismissPrompt()
				killProcessGroup(pgid)
				<-waitDone
				cleanupSyncLog()
				return writer.HeadTailString(), 0, "", m.appCtx.Err()
			case <-maxTimer.C:
				promoteTimer.Stop()
				dismissPrompt()
				killProcessGroup(pgid)
				<-waitDone
				cleanupSyncLog()
				return writer.HeadTailString(), 0, "", context.DeadlineExceeded
			case dec := <-decisionCh:
				promoteTimer.Stop()
				dismissPrompt()
				switch dec.Action {
				case PromoteActionPromoteNow:
					select {
					case waitErr := <-waitDone:
						return finishSync(waitErr)
					default:
					}
					break waitLoop
				case PromoteActionExtend:
					ext := time.Duration(dec.ExtendSec) * time.Second
					if ext <= 0 {
						ext = m.defaultExtend
					}
					promoteAt = time.Now().Add(ext)
					if promoteAt.After(deadline) {
						promoteAt = deadline
					}
				case PromoteActionBlockWait:
					blockWait = true
				}
			case <-promoteTimer.C:
				promoteTimer.Stop()
				dismissPrompt()
				select {
				case waitErr := <-waitDone:
					return finishSync(waitErr)
				default:
				}
				break waitLoop
			}
		}
	}

	// Promote to background job.
	if m.db == nil {
		killProcessGroup(pgid)
		<-waitDone
		cleanupSyncLog()
		return "", 0, "", errors.New("jobs: database is not initialized")
	}

	startedAtMs := startedAt.UnixMilli()
	_, insertErr := m.db.Writer().ExecContext(ctx, `
		INSERT INTO background_jobs(
			id, session_id, run_id, job_type, status, description,
			pid, log_path, notify_mode, started_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		candidateID,
		execCtx.SessionID,
		execCtx.RunID,
		JobTypeShell,
		StatusRunning,
		command,
		pgid,
		logPath,
		NotifyModeWakeupAgent,
		startedAtMs,
	)
	if insertErr != nil {
		killProcessGroup(pgid)
		<-waitDone
		cleanupSyncLog()
		return "", 0, "", fmt.Errorf("jobs: persist promoted background job: %w", insertErr)
	}

	jobCtx, jobCancel := context.WithCancel(m.appCtx)
	handle := &activeJob{
		jobID:     candidateID,
		sessionID: execCtx.SessionID,
		jobType:   JobTypeShell,
		pgid:      pgid,
		cancel:    jobCancel,
		output:    writer,
		done:      make(chan struct{}),
	}

	m.mu.Lock()
	m.active[candidateID] = handle
	m.mu.Unlock()

	initialOutput := writer.MarkPromoted()

	if onStart := m.getStartHandler(); onStart != nil {
		onStart(sdk.BackgroundJob{
			ID:          candidateID,
			SessionID:   execCtx.SessionID,
			RunID:       execCtx.RunID,
			JobType:     JobTypeShell,
			Status:      StatusRunning,
			Description: command,
			PID:         pgid,
			LogPath:     logPath,
			NotifyMode:  NotifyModeWakeupAgent,
			StartedAt:   startedAtMs,
		})
	}

	traceCtx := logging.WithTrace(ctx, logging.TraceFields{
		SessionID: execCtx.SessionID,
		RunID:     execCtx.RunID,
		JobID:     candidateID,
		Component: "jobs",
	})
	m.logger(traceCtx).Info("shell command promoted to background job",
		"pid", pgid,
		"log_path", logPath,
		"max_timeout_sec", int(maxTimeout.Seconds()),
	)

	go m.watchShellJob(handle, jobCtx, waitDone, deadline, maxTimeout, execCtx.RunID, logPath)

	return initialOutput, 0, candidateID, nil
}

func (m *Manager) watchShellJob(
	handle *activeJob,
	jobCtx context.Context,
	waitDone <-chan error,
	deadline time.Time,
	maxTimeout time.Duration,
	runID, logPath string,
) {
	defer handle.cancel()

	// Emit buffered initial output now that the job row is persisted.
	handle.output.DrainChunks()

	remaining := time.Until(deadline)
	if remaining < 0 {
		remaining = 0
	}
	timeoutTimer := time.NewTimer(remaining)
	defer timeoutTimer.Stop()

	var (
		waitErr  error
		timedOut bool
	)

	select {
	case waitErr = <-waitDone:
		// Exited naturally or via Kill sending SIGKILL.
	case <-timeoutTimer.C:
		timedOut = true
		killProcessGroup(handle.pgid)
		waitErr = <-waitDone
	case <-jobCtx.Done():
		killProcessGroup(handle.pgid)
		waitErr = <-waitDone
	}

	// Drain any final streamed chunks and close log file before updating DB and invoking callback.
	handle.output.DrainChunks()
	handle.output.CloseLog()

	tailSummary := handle.output.TailString()

	var (
		status   string
		exitCode *int
		summary  string
	)

	switch {
	case handle.killed.Load():
		status = StatusCancelled
		summary = buildPrefixedTailSummary("job cancelled", tailSummary, defaultSummaryTailLen)
	case timedOut:
		status = StatusFailed
		summary = buildPrefixedTailSummary(fmt.Sprintf("command timed out after %s", maxTimeout), tailSummary, defaultSummaryTailLen)
	case m.appCtx.Err() != nil:
		status = StatusInterrupted
		summary = buildPrefixedTailSummary("job interrupted by shutdown", tailSummary, defaultSummaryTailLen)
	default:
		code := 0
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		exitCode = &code
		if code == 0 {
			status = StatusCompleted
		} else {
			status = StatusFailed
		}
		summary = tailSummary
	}

	dbCtx, dbCancel := context.WithTimeout(context.Background(), finalizeDBTimeout)
	cb, won, _, err := m.finalizeJob(dbCtx, handle.jobID, status, summary, exitCode)
	dbCancel()

	m.removeActive(handle.jobID)
	close(handle.done)

	traceCtx := logging.WithTrace(context.Background(), logging.TraceFields{
		SessionID: handle.sessionID,
		RunID:     runID,
		JobID:     handle.jobID,
		Component: "jobs",
	})
	if err != nil {
		m.logger(traceCtx).Error("failed to finalize background shell job", "status", status, "error", err)
		return
	}
	if won {
		m.logger(traceCtx).Info("background shell job finished",
			"status", cb.Status,
			"duration_ms", cb.DurationMs,
			"log_path", logPath,
			"notify_mode", cb.NotifyMode,
		)
		m.invokeCallback(cb)
	}
}

// RegisterAsyncJob persists a new running async job (such as a subagent or plugin task)
// and tracks its cancel function in memory so Kill and CancelForSession can abort it.
func (m *Manager) RegisterAsyncJob(
	ctx context.Context,
	sessionID, runID, jobType, description, notifyMode string,
	cancelFn context.CancelFunc,
) (*sdk.BackgroundJob, error) {
	if m.db == nil {
		return nil, errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("jobs: session_id must not be empty")
	}
	if !isValidJobType(jobType) {
		return nil, fmt.Errorf("jobs: invalid job_type %q", jobType)
	}
	if strings.TrimSpace(notifyMode) == "" {
		notifyMode = NotifyModeWakeupAgent
	}
	if !isValidNotifyMode(notifyMode) {
		return nil, fmt.Errorf("jobs: invalid notify_mode %q", notifyMode)
	}

	jobID := storage.NewID()
	startedAt := time.Now().UnixMilli()

	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO background_jobs(
			id, session_id, run_id, job_type, status, description,
			pid, log_path, notify_mode, started_at
		) VALUES (?, ?, ?, ?, ?, ?, 0, '', ?, ?)
	`,
		jobID,
		sessionID,
		runID,
		jobType,
		StatusRunning,
		description,
		notifyMode,
		startedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("jobs: insert async job: %w", err)
	}

	m.mu.Lock()
	m.active[jobID] = &activeJob{
		jobID:     jobID,
		sessionID: sessionID,
		jobType:   jobType,
		cancel:    cancelFn,
	}
	m.mu.Unlock()

	traceCtx := logging.WithTrace(ctx, logging.TraceFields{
		SessionID: sessionID,
		RunID:     runID,
		JobID:     jobID,
		Component: "jobs",
	})
	m.logger(traceCtx).Info("registered async background job",
		"job_type", jobType,
		"notify_mode", notifyMode,
	)

	job := sdk.BackgroundJob{
		ID:          jobID,
		SessionID:   sessionID,
		RunID:       runID,
		JobType:     jobType,
		Status:      StatusRunning,
		Description: description,
		NotifyMode:  notifyMode,
		StartedAt:   startedAt,
	}
	if onStart := m.getStartHandler(); onStart != nil {
		onStart(job)
	}

	return &job, nil
}

// CompleteAsyncJob atomically transitions a running background job to a terminal status,
// clears its in-memory active handle, and invokes CallbackHandler exactly once.
func (m *Manager) CompleteAsyncJob(
	ctx context.Context,
	jobID, status, resultSummary string,
	exitCode *int,
) error {
	if m.db == nil {
		return errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return errors.New("jobs: job_id must not be empty")
	}
	if !isTerminalStatus(status) {
		return fmt.Errorf("jobs: invalid terminal status %q", status)
	}

	cb, won, exists, err := m.finalizeJob(ctx, jobID, status, resultSummary, exitCode)
	if err != nil {
		return err
	}
	m.removeActive(jobID)

	if !exists {
		return sdk.ErrNotFound
	}
	if won {
		traceCtx := logging.WithTrace(ctx, logging.TraceFields{
			SessionID: cb.SessionID,
			RunID:     cb.RunID,
			JobID:     cb.JobID,
			Component: "jobs",
		})
		m.logger(traceCtx).Info("async background job completed",
			"job_type", cb.JobType,
			"status", cb.Status,
			"duration_ms", cb.DurationMs,
			"notify_mode", cb.NotifyMode,
		)
		m.invokeCallback(cb)
	}
	return nil
}

// Get retrieves a background job record by ID.
func (m *Manager) Get(ctx context.Context, jobID string) (*sdk.BackgroundJob, error) {
	if m.db == nil {
		return nil, errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, session_id, run_id, job_type, status, description,
		       pid, log_path, exit_code, result_summary, notify_mode, started_at, finished_at
		FROM background_jobs
		WHERE id = ?
	`, jobID)
	job, err := scanBackgroundJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sdk.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("jobs: get %s: %w", jobID, err)
	}
	return &job, nil
}

// ListBySession returns all background jobs belonging to sessionID ordered newest first.
func (m *Manager) ListBySession(ctx context.Context, sessionID string) ([]sdk.BackgroundJob, error) {
	if m.db == nil {
		return nil, errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, session_id, run_id, job_type, status, description,
		       pid, log_path, exit_code, result_summary, notify_mode, started_at, finished_at
		FROM background_jobs
		WHERE session_id = ?
		ORDER BY started_at DESC
	`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("jobs: list by session %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	result := []sdk.BackgroundJob{}
	for rows.Next() {
		job, scanErr := scanBackgroundJob(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("jobs: scan job: %w", scanErr)
		}
		result = append(result, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: iterate jobs: %w", err)
	}
	return result, nil
}

// ReadLogTail reads up to the trailing maxBytes from a background job's log file.
// Defaults to 4096 bytes if maxBytes <= 0.
func (m *Manager) ReadLogTail(ctx context.Context, jobID string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = defaultSummaryTailLen
	}
	job, err := m.Get(ctx, jobID)
	if err != nil {
		return "", err
	}

	if job.LogPath == "" {
		// Fall back to in-memory tail or stored summary if no log file exists.
		m.mu.RLock()
		handle := m.active[jobID]
		m.mu.RUnlock()
		if handle != nil && handle.output != nil {
			return tailString(handle.output.TailString(), maxBytes), nil
		}
		return tailString(job.ResultSummary, maxBytes), nil
	}

	return readFileTail(job.LogPath, maxBytes)
}

// SetNotifyMode updates a job's completion notification behavior ("wakeup_agent" or "notify_only").
func (m *Manager) SetNotifyMode(ctx context.Context, jobID, notifyMode string) error {
	if m.db == nil {
		return errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !isValidNotifyMode(notifyMode) {
		return fmt.Errorf("jobs: invalid notify_mode %q", notifyMode)
	}
	job, err := m.Get(ctx, jobID)
	if err != nil {
		return err
	}
	if isTerminalStatus(job.Status) {
		return fmt.Errorf("jobs: cannot change notify_mode for finished job %s (status=%s)", jobID, job.Status)
	}
	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE background_jobs SET notify_mode = ? WHERE id = ? AND status = ?
	`, notifyMode, jobID, StatusRunning)
	if err != nil {
		return fmt.Errorf("jobs: set notify_mode for %s: %w", jobID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("jobs: set notify_mode rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("jobs: job %s is no longer running", jobID)
	}
	return nil
}

// Kill terminates a running background job (killing its process group for shell jobs or invoking
// its cancel function for async jobs), marks it as cancelled, and ensures callbacks fire at most once.
func (m *Manager) Kill(ctx context.Context, jobID string) error {
	if m.db == nil {
		return errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return errors.New("jobs: job_id must not be empty")
	}

	m.mu.RLock()
	handle := m.active[jobID]
	m.mu.RUnlock()

	if handle != nil {
		handle.killed.Store(true)
		if handle.cancel != nil {
			handle.cancel()
		}
		if handle.pgid > 0 {
			killProcessGroup(handle.pgid)
		}

		// For managed shell jobs, wait briefly for the watcher goroutine to reap the process,
		// close the log file, and persist the cancelled status cleanly.
		if handle.done != nil {
			timer := time.NewTimer(killReapWaitTimeout)
			defer timer.Stop()
			select {
			case <-handle.done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				// Fallback if reaping took unexpectedly long: force DB state transition.
				tail := ""
				if handle.output != nil {
					tail = handle.output.TailString()
				}
				cb, won, _, err := m.finalizeJob(ctx, jobID, StatusCancelled, buildPrefixedTailSummary("job cancelled", tail, defaultSummaryTailLen), nil)
				m.removeActive(jobID)
				if err != nil {
					return err
				}
				if won {
					m.invokeCallback(cb)
				}
				return nil
			}
		}

		// Managed non-shell async job (subagent/plugin).
		cb, won, exists, err := m.finalizeJob(ctx, jobID, StatusCancelled, "job cancelled", nil)
		m.removeActive(jobID)
		if err != nil {
			return err
		}
		if !exists {
			return sdk.ErrNotFound
		}
		if won {
			m.invokeCallback(cb)
		}
		return nil
	}

	// Not in active map: check persisted DB record (e.g., already terminal or orphan shell PID).
	job, err := m.Get(ctx, jobID)
	if err != nil {
		return err
	}
	if job.Status != StatusRunning {
		return nil
	}
	if job.JobType == JobTypeShell && job.PID > 0 {
		killProcessGroup(job.PID)
	}

	cb, won, _, err := m.finalizeJob(ctx, jobID, StatusCancelled, "job cancelled", nil)
	if err != nil {
		return err
	}
	if won {
		m.invokeCallback(cb)
	}
	return nil
}

// CancelForSession kills all currently running background jobs belonging to sessionID.
func (m *Manager) CancelForSession(ctx context.Context, sessionID string) error {
	if m.db == nil {
		return errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	idSet := make(map[string]struct{})
	var ids []string

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id FROM background_jobs WHERE session_id = ? AND status = ?
	`, sessionID, StatusRunning)
	if err != nil {
		return fmt.Errorf("jobs: query running jobs for session %s: %w", sessionID, err)
	}
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("jobs: scan running job id: %w", scanErr)
		}
		if _, seen := idSet[id]; !seen {
			idSet[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("jobs: iterate running jobs: %w", err)
	}
	_ = rows.Close()

	// Also include any in-memory active jobs for this session.
	m.mu.RLock()
	for id, h := range m.active {
		if h.sessionID == sessionID {
			if _, seen := idSet[id]; !seen {
				idSet[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	m.mu.RUnlock()

	var firstErr error
	for _, id := range ids {
		if kerr := m.Kill(ctx, id); kerr != nil && !errors.Is(kerr, sdk.ErrNotFound) {
			if firstErr == nil {
				firstErr = kerr
			}
		}
	}
	return firstErr
}

// RecoverOrphans scans background_jobs WHERE status = 'running' at startup.
// Shell jobs whose PID is no longer alive and all stale in-process subagent/plugin jobs are
// transitioned to status='interrupted' and returned so the caller can emit system notices.
func (m *Manager) RecoverOrphans(ctx context.Context) ([]sdk.BackgroundJob, error) {
	if m.db == nil {
		return nil, errors.New("jobs: database is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, session_id, run_id, job_type, status, description,
		       pid, log_path, exit_code, result_summary, notify_mode, started_at, finished_at
		FROM background_jobs
		WHERE status = ?
		ORDER BY started_at ASC
	`, StatusRunning)
	if err != nil {
		return nil, fmt.Errorf("jobs: query running jobs for orphan recovery: %w", err)
	}

	var running []sdk.BackgroundJob
	for rows.Next() {
		job, scanErr := scanBackgroundJob(rows)
		if scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("jobs: scan orphan candidate: %w", scanErr)
		}
		running = append(running, job)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("jobs: iterate orphan candidates: %w", err)
	}
	_ = rows.Close()

	recovered := []sdk.BackgroundJob{}
	now := time.Now().UnixMilli()

	for _, job := range running {
		if m.isActive(job.ID) {
			continue
		}
		if job.JobType == JobTypeShell && job.PID > 0 && isProcessAlive(job.PID) {
			continue
		}

		summary := job.ResultSummary
		if summary == "" {
			if job.JobType == JobTypeShell {
				var tail string
				if job.LogPath != "" {
					tail, _ = readFileTail(job.LogPath, defaultSummaryTailLen)
				}
				summary = buildPrefixedTailSummary("interrupted: process no longer running after restart", tail, defaultSummaryTailLen)
			} else {
				summary = "interrupted: process restarted while job was running"
			}
		}

		res, updErr := m.db.Writer().ExecContext(ctx, `
			UPDATE background_jobs
			SET status = ?, result_summary = ?, finished_at = ?
			WHERE id = ? AND status = ?
		`, StatusInterrupted, summary, now, job.ID, StatusRunning)
		if updErr != nil {
			return recovered, fmt.Errorf("jobs: mark orphan %s interrupted: %w", job.ID, updErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return recovered, fmt.Errorf("jobs: orphan %s rows affected: %w", job.ID, affErr)
		}
		if affected == 1 {
			finished := now
			job.Status = StatusInterrupted
			job.ResultSummary = summary
			job.FinishedAt = &finished
			recovered = append(recovered, job)
		}
	}

	if len(recovered) > 0 {
		m.logger(ctx).Warn("recovered orphaned background jobs on startup", "count", len(recovered))
	}
	return recovered, nil
}

// finalizeJob atomically transitions a running job to a terminal status inside a single writer
// transaction and reads back the authoritative row (capturing the latest notify_mode).
// Returns won=true ONLY when this call transitioned the row from 'running', guaranteeing
// callbacks never double-fire.
func (m *Manager) finalizeJob(
	ctx context.Context,
	jobID, status, resultSummary string,
	exitCode *int,
) (cb JobCallback, won bool, exists bool, err error) {
	tx, err := m.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return JobCallback{}, false, false, fmt.Errorf("jobs: begin finalize tx: %w", err)
	}

	var exitCodeArg any
	if exitCode != nil {
		exitCodeArg = *exitCode
	}
	finishedAt := time.Now().UnixMilli()

	res, err := tx.ExecContext(ctx, `
		UPDATE background_jobs
		SET status = ?, exit_code = ?, result_summary = ?, finished_at = ?
		WHERE id = ? AND status = ?
	`, status, exitCodeArg, resultSummary, finishedAt, jobID, StatusRunning)
	if err != nil {
		_ = tx.Rollback()
		return JobCallback{}, false, false, fmt.Errorf("jobs: finalize update %s: %w", jobID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return JobCallback{}, false, false, fmt.Errorf("jobs: finalize rows affected %s: %w", jobID, err)
	}
	if affected == 0 {
		var count int
		checkErr := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM background_jobs WHERE id = ?`, jobID).Scan(&count)
		_ = tx.Rollback()
		if checkErr != nil {
			return JobCallback{}, false, false, fmt.Errorf("jobs: check existence %s: %w", jobID, checkErr)
		}
		return JobCallback{}, false, count > 0, nil
	}

	row := tx.QueryRowContext(ctx, `
		SELECT id, session_id, run_id, job_type, status, description,
		       pid, log_path, exit_code, result_summary, notify_mode, started_at, finished_at
		FROM background_jobs
		WHERE id = ?
	`, jobID)
	job, err := scanBackgroundJob(row)
	if err != nil {
		_ = tx.Rollback()
		return JobCallback{}, false, true, fmt.Errorf("jobs: reload finalized job %s: %w", jobID, err)
	}

	if err := tx.Commit(); err != nil {
		return JobCallback{}, false, true, fmt.Errorf("jobs: commit finalize tx %s: %w", jobID, err)
	}

	var durationMs int64
	if job.FinishedAt != nil && *job.FinishedAt >= job.StartedAt {
		durationMs = *job.FinishedAt - job.StartedAt
	}

	return JobCallback{
		JobID:         job.ID,
		SessionID:     job.SessionID,
		RunID:         job.RunID,
		JobType:       job.JobType,
		Status:        job.Status,
		Description:   job.Description,
		ExitCode:      job.ExitCode,
		DurationMs:    durationMs,
		ResultSummary: job.ResultSummary,
		LogPath:       job.LogPath,
		NotifyMode:    job.NotifyMode,
	}, true, true, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBackgroundJob(s rowScanner) (sdk.BackgroundJob, error) {
	var (
		job        sdk.BackgroundJob
		exitCode   sql.NullInt64
		finishedAt sql.NullInt64
	)
	err := s.Scan(
		&job.ID,
		&job.SessionID,
		&job.RunID,
		&job.JobType,
		&job.Status,
		&job.Description,
		&job.PID,
		&job.LogPath,
		&exitCode,
		&job.ResultSummary,
		&job.NotifyMode,
		&job.StartedAt,
		&finishedAt,
	)
	if err != nil {
		return sdk.BackgroundJob{}, err
	}
	if exitCode.Valid {
		code := int(exitCode.Int64)
		job.ExitCode = &code
	}
	if finishedAt.Valid {
		ts := finishedAt.Int64
		job.FinishedAt = &ts
	}
	return job, nil
}

func isValidJobType(t string) bool {
	switch t {
	case JobTypeShell, JobTypeSubagent, JobTypePlugin:
		return true
	default:
		return false
	}
}

func isValidNotifyMode(mode string) bool {
	switch mode {
	case NotifyModeWakeupAgent, NotifyModeNotifyOnly:
		return true
	default:
		return false
	}
}

func isTerminalStatus(status string) bool {
	switch status {
	case StatusCompleted, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

func readFileTail(path string, maxBytes int) (string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("jobs: open log file: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("jobs: stat log file: %w", err)
	}
	size := info.Size()
	if size == 0 {
		return "", nil
	}

	trimmed := false
	readLen := size
	var offset int64
	if size > int64(maxBytes) {
		offset = size - int64(maxBytes)
		readLen = int64(maxBytes)
		trimmed = true
	}

	buf := make([]byte, readLen)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("jobs: read log tail: %w", err)
	}
	data := buf[:n]
	if trimmed {
		data = trimLeadingInvalidUTF8(data)
	}
	return string(data), nil
}

func tailString(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return string(trimLeadingInvalidUTF8([]byte(s[len(s)-maxBytes:])))
}

func buildPrefixedTailSummary(prefix, tail string, maxBytes int) string {
	tail = strings.TrimSpace(tail)
	if tail == "" {
		return prefix
	}
	combined := prefix + "\n" + tail
	if len(combined) <= maxBytes {
		return combined
	}
	avail := maxBytes - len(prefix) - 1
	if avail <= 0 {
		if len(prefix) > maxBytes {
			return prefix[:maxBytes]
		}
		return prefix
	}
	cut := trimLeadingInvalidUTF8([]byte(tail[len(tail)-avail:]))
	return prefix + "\n" + string(cut)
}

// trimLeadingInvalidUTF8 drops up to 3 leading UTF-8 continuation bytes so slicing into the
// middle of a multi-byte rune produces valid UTF-8.
func trimLeadingInvalidUTF8(b []byte) []byte {
	for i := 0; i < len(b) && i < utf8.UTFMax; i++ {
		if utf8.RuneStart(b[i]) {
			return b[i:]
		}
	}
	return b
}

// jobOutputWriter multiplexes combined stdout/stderr into a bounded head/tail buffer,
// a bounded 4KB tail ring buffer, an optional log file on disk, and ordered LogStreamHandler chunks
// once the command is promoted to a background job.
type jobOutputWriter struct {
	jobID      string
	sessionID  string
	getHandler func() LogStreamHandler

	mu            sync.Mutex
	headTail      *headTailBuffer
	tail          *tailRingBuffer
	logFile       *os.File
	promoted      bool
	pendingChunks []string

	emitMu sync.Mutex
}

func newJobOutputWriter(jobID, sessionID string, logFile *os.File, getHandler func() LogStreamHandler) *jobOutputWriter {
	return &jobOutputWriter{
		jobID:      jobID,
		sessionID:  sessionID,
		getHandler: getHandler,
		headTail:   newHeadTailBuffer(defaultInitialCapLen),
		tail:       newTailRingBuffer(defaultSummaryTailLen),
		logFile:    logFile,
	}
}

func (w *jobOutputWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	w.mu.Lock()
	_, _ = w.headTail.Write(p)
	_, _ = w.tail.Write(p)
	if w.logFile != nil {
		// Never fail Write on disk errors so the child process pipe is never broken.
		_, _ = w.logFile.Write(p)
	}
	promoted := w.promoted
	if promoted {
		w.pendingChunks = append(w.pendingChunks, string(p))
	}
	w.mu.Unlock()

	if promoted {
		w.DrainChunks()
	}
	return len(p), nil
}

// MarkPromoted switches the writer into promoted streaming mode, queueing the initial output
// captured prior to promotion and returning it for the immediate shell_exec response.
func (w *jobOutputWriter) MarkPromoted() string {
	w.mu.Lock()
	w.promoted = true
	initial := w.headTail.String()
	if initial != "" {
		w.pendingChunks = append(w.pendingChunks, initial)
	}
	w.mu.Unlock()
	return initial
}

// DrainChunks flushes queued output chunks to the registered LogStreamHandler in FIFO order
// without holding w.mu across user callbacks.
func (w *jobOutputWriter) DrainChunks() {
	w.emitMu.Lock()
	defer w.emitMu.Unlock()

	for {
		w.mu.Lock()
		if len(w.pendingChunks) == 0 {
			w.mu.Unlock()
			return
		}
		chunk := w.pendingChunks[0]
		w.pendingChunks[0] = ""
		w.pendingChunks = w.pendingChunks[1:]
		w.mu.Unlock()

		if w.getHandler != nil {
			if fn := w.getHandler(); fn != nil {
				fn(w.jobID, w.sessionID, chunk)
			}
		}
	}
}

func (w *jobOutputWriter) HeadTailString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.headTail.String()
}

func (w *jobOutputWriter) TailString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tail.String()
}

func (w *jobOutputWriter) CloseLog() {
	w.mu.Lock()
	f := w.logFile
	w.logFile = nil
	w.mu.Unlock()
	if f != nil {
		_ = f.Close()
	}
}

// tailRingBuffer retains the last N bytes written in constant memory.
type tailRingBuffer struct {
	buf     []byte
	pos     int
	wrapped bool
}

func newTailRingBuffer(capacity int) *tailRingBuffer {
	if capacity <= 0 {
		capacity = defaultSummaryTailLen
	}
	return &tailRingBuffer{
		buf: make([]byte, capacity),
	}
}

func (r *tailRingBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	capLen := len(r.buf)
	if n >= capLen {
		copy(r.buf, p[n-capLen:])
		r.pos = 0
		r.wrapped = true
		return n, nil
	}
	first := capLen - r.pos
	if n <= first {
		copy(r.buf[r.pos:], p)
		r.pos += n
		if r.pos == capLen {
			r.pos = 0
			r.wrapped = true
		}
	} else {
		copy(r.buf[r.pos:], p[:first])
		rem := p[first:]
		copy(r.buf, rem)
		r.pos = len(rem)
		r.wrapped = true
	}
	return n, nil
}

func (r *tailRingBuffer) String() string {
	if !r.wrapped {
		return string(r.buf[:r.pos])
	}
	out := make([]byte, len(r.buf))
	n := copy(out, r.buf[r.pos:])
	copy(out[n:], r.buf[:r.pos])
	return string(trimLeadingInvalidUTF8(out))
}

// headTailBuffer retains up to headCap bytes from the beginning and tailCap bytes from the end
// without ever exceeding headCap+tailCap memory.
type headTailBuffer struct {
	headCap   int
	tailCap   int
	head      []byte
	tail      []byte
	tailPos   int
	tailTotal int
}

func newHeadTailBuffer(maxBytes int) *headTailBuffer {
	if maxBytes < 2 {
		maxBytes = 2
	}
	headCap := maxBytes / 2
	tailCap := maxBytes - headCap
	return &headTailBuffer{
		headCap: headCap,
		tailCap: tailCap,
	}
}

func (b *headTailBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if len(b.head) < b.headCap {
		need := b.headCap - len(b.head)
		if len(p) <= need {
			b.head = append(b.head, p...)
			return origLen, nil
		}
		b.head = append(b.head, p[:need]...)
		p = p[need:]
	}

	if len(p) > 0 && b.tailCap > 0 {
		if b.tail == nil {
			b.tail = make([]byte, b.tailCap)
		}
		b.tailTotal += len(p)
		if len(p) >= b.tailCap {
			copy(b.tail, p[len(p)-b.tailCap:])
			b.tailPos = 0
		} else {
			first := b.tailCap - b.tailPos
			if len(p) <= first {
				copy(b.tail[b.tailPos:], p)
				b.tailPos = (b.tailPos + len(p)) % b.tailCap
			} else {
				copy(b.tail[b.tailPos:], p[:first])
				rest := p[first:]
				copy(b.tail, rest)
				b.tailPos = len(rest) % b.tailCap
			}
		}
	}

	return origLen, nil
}

func (b *headTailBuffer) String() string {
	if b.tailTotal == 0 {
		return string(b.head)
	}
	if b.tailTotal <= b.tailCap {
		out := make([]byte, 0, len(b.head)+b.tailTotal)
		out = append(out, b.head...)
		out = append(out, b.tail[:b.tailTotal]...)
		return string(out)
	}

	dropped := b.tailTotal - b.tailCap
	notice := fmt.Sprintf("\n... [truncated %d bytes] ...\n", dropped)
	tailBytes := make([]byte, b.tailCap)
	n := copy(tailBytes, b.tail[b.tailPos:])
	copy(tailBytes[n:], b.tail[:b.tailPos])
	tailBytes = trimLeadingInvalidUTF8(tailBytes)

	out := make([]byte, 0, len(b.head)+len(notice)+len(tailBytes))
	out = append(out, b.head...)
	out = append(out, notice...)
	out = append(out, tailBytes...)
	return string(out)
}
