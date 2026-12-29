package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	KindCron     = "cron"
	KindInterval = "interval"
	KindOnce     = "once"

	PolicyDedicated  = "dedicated"
	PolicyNewSession = "new_session"
	PolicyExisting   = "existing"

	// Independent per-task tool approval policies (decoupled from interactive session policy).
	ApprovalPolicyAllowAll  = "allow_all"  // Unattended: auto-allow L1/L2/L3 (global hard guardrails still apply)
	ApprovalPolicySmartDeny = "smart_deny" // Unattended safe: auto-allow L1/L2 & read-only shell; deny L3 without waiting
	ApprovalPolicyAsk       = "ask"        // Manual HITL: pause and request approval (e.g. desktop / IM approval)

	CreatedByUser  = "user"
	CreatedByAgent = "agent"

	TriggerSchedule = "schedule"
	TriggerManual   = "manual"

	RunStatusRunning   = "running"
	RunStatusCompleted = "completed"
	RunStatusFailed    = "failed"

	SourceChannelSchedule = "channel:schedule"

	BusEventScheduleUpdated = "schedule.updated"

	defaultTickInterval  = 15 * time.Second
	minPollDelay         = 20 * time.Millisecond
	defaultRunListLimit  = 20
	maxRunListLimit      = 200
	defaultMaxConcurrent = 4
	defaultRunTimeout    = 15 * time.Minute
	cleanupDBTimeout     = 5 * time.Second
	maxSummaryRunes      = 500
	maxErrorRunes        = 1000
)

var (
	// ErrTaskAlreadyRunning is returned when attempting to start a run for a task that is already active.
	ErrTaskAlreadyRunning = errors.New("schedule: task is already running")
)

// Task represents a persisted scheduled task row from `scheduled_tasks`.
type Task struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Kind            string          `json:"kind"`
	CronExpr        string          `json:"cron_expr"`
	IntervalSec     int             `json:"interval_sec"`
	RunAt           int64           `json:"run_at"`
	Timezone        string          `json:"timezone"`
	Prompt          string          `json:"prompt"`
	TargetMode      sdk.SessionMode `json:"target_mode"`
	WorkspaceID     string          `json:"workspace_id"`
	SessionPolicy   string          `json:"session_policy"`
	SessionID       string          `json:"session_id"`
	ApprovalPolicy  string          `json:"approval_policy"`
	ModelOverride   string          `json:"model_override"`
	CreatedBy       string          `json:"created_by"`
	SourceSessionID string          `json:"source_session_id"`
	Enabled         bool            `json:"enabled"`
	NextRunAt       int64           `json:"next_run_at"`
	LastRunAt       int64           `json:"last_run_at"`
	LastStatus      string          `json:"last_status"`
	LastError       string          `json:"last_error"`
	LastSessionID   string          `json:"last_session_id"`
	RunCount        int             `json:"run_count"`
	CreatedAt       int64           `json:"created_at"`
	UpdatedAt       int64           `json:"updated_at"`
}

// TaskRun represents a single execution history row from `scheduled_task_runs`.
type TaskRun struct {
	ID          string `json:"id"`
	TaskID      string `json:"task_id"`
	SessionID   string `json:"session_id"`
	TriggerType string `json:"trigger_type"`
	Status      string `json:"status"`
	Summary     string `json:"summary"`
	Error       string `json:"error"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at"`
}

// CreateTaskInput configures a newly created scheduled task.
type CreateTaskInput struct {
	Name            string          `json:"name"`
	Description     string          `json:"description,omitempty"`
	Kind            string          `json:"kind,omitempty"`
	CronExpr        string          `json:"cron_expr,omitempty"`
	IntervalSec     int             `json:"interval_sec,omitempty"`
	RunAt           int64           `json:"run_at,omitempty"`
	Timezone        string          `json:"timezone,omitempty"`
	Prompt          string          `json:"prompt"`
	TargetMode      sdk.SessionMode `json:"target_mode,omitempty"`
	WorkspaceID     string          `json:"workspace_id,omitempty"`
	SessionPolicy   string          `json:"session_policy,omitempty"`
	SessionID       string          `json:"session_id,omitempty"`
	ApprovalPolicy  string          `json:"approval_policy,omitempty"`
	ModelOverride   string          `json:"model_override,omitempty"`
	CreatedBy       string          `json:"created_by,omitempty"`
	SourceSessionID string          `json:"source_session_id,omitempty"`
	Enabled         *bool           `json:"enabled,omitempty"`
}

// UpdateTaskInput specifies partial updates to an existing scheduled task.
// Nil pointer fields are left unchanged.
type UpdateTaskInput struct {
	Name          *string          `json:"name,omitempty"`
	Description   *string          `json:"description,omitempty"`
	Kind          *string          `json:"kind,omitempty"`
	CronExpr      *string          `json:"cron_expr,omitempty"`
	IntervalSec   *int             `json:"interval_sec,omitempty"`
	RunAt         *int64           `json:"run_at,omitempty"`
	Timezone      *string          `json:"timezone,omitempty"`
	Prompt        *string          `json:"prompt,omitempty"`
	TargetMode    *sdk.SessionMode `json:"target_mode,omitempty"`
	WorkspaceID   *string          `json:"workspace_id,omitempty"`
	SessionPolicy  *string          `json:"session_policy,omitempty"`
	SessionID      *string          `json:"session_id,omitempty"`
	ApprovalPolicy *string          `json:"approval_policy,omitempty"`
	ModelOverride  *string          `json:"model_override,omitempty"`
	Enabled       *bool            `json:"enabled,omitempty"`
}

// ScheduleUpdatedPayload is emitted with BusEventScheduleUpdated whenever tasks or runs change.
type ScheduleUpdatedPayload struct {
	Action string   `json:"action"` // "created" | "updated" | "deleted" | "run_started" | "run_finished"
	TaskID string   `json:"task_id"`
	Task   *Task    `json:"task,omitempty"`
	Run    *TaskRun `json:"run,omitempty"`
}

// Manager persists, schedules, and executes recurring and one-shot agent tasks.
type Manager struct {
	db        *storage.DB
	scheduler *session.Scheduler
	bus       *session.EventBus
	auditSink sdk.AuditSink

	tickInterval time.Duration
	nowFn        func() time.Time

	mu         sync.Mutex
	started    bool
	stopping   bool
	runCtx     context.Context
	runCancel  context.CancelFunc
	doneCh     chan struct{}
	wakeupCh   chan struct{}
	activeRuns map[string]bool
	sem        chan struct{}
	wg         sync.WaitGroup
}

// NewManager constructs a Scheduled Tasks Manager backed by SQLite, session.Scheduler,
// session.EventBus, and an optional sdk.AuditSink.
func NewManager(db *storage.DB, scheduler *session.Scheduler, bus *session.EventBus, auditSink sdk.AuditSink) *Manager {
	if bus == nil && scheduler != nil {
		bus = scheduler.Bus()
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Manager{
		db:           db,
		scheduler:    scheduler,
		bus:          bus,
		auditSink:    auditSink,
		tickInterval: defaultTickInterval,
		nowFn:        time.Now,
		runCtx:       baseCtx,
		runCancel:    baseCancel,
		wakeupCh:     make(chan struct{}, 1),
		activeRuns:   make(map[string]bool),
		sem:          make(chan struct{}, defaultMaxConcurrent),
	}
}

func (m *Manager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// Start launches the background schedule ticker loop. Calling Start on an already
// running Manager is a no-op.
func (m *Manager) Start(ctx context.Context) {
	if m == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	if m.runCancel != nil {
		m.runCancel()
	}
	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	m.started = true
	m.stopping = false
	m.runCtx = runCtx
	m.runCancel = cancel
	m.doneCh = doneCh
	m.mu.Unlock()

	go m.loop(runCtx, doneCh)
}

// Stop cancels the background ticker loop and any in-flight scheduled executions,
// then waits cleanly until all tracked worker goroutines have exited.
func (m *Manager) Stop() {
	if m == nil {
		return
	}

	m.mu.Lock()
	m.stopping = true
	cancel := m.runCancel
	doneCh := m.doneCh
	m.started = false
	m.doneCh = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		<-doneCh
	}
	m.wg.Wait()

	// Reset base context so Manager can safely be restarted or inspected after Stop.
	baseCtx, baseCancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.stopping = false
	m.runCtx = baseCtx
	m.runCancel = baseCancel
	m.mu.Unlock()
}

func (m *Manager) signalWakeup() {
	if m == nil || m.wakeupCh == nil {
		return
	}
	select {
	case m.wakeupCh <- struct{}{}:
	default:
	}
}

func (m *Manager) loop(ctx context.Context, doneCh chan struct{}) {
	defer close(doneCh)

	m.markStaleRunsFailed(ctx)
	m.pollAndDispatch(ctx)

	timer := time.NewTimer(m.nextPollDelay(ctx))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			m.pollAndDispatch(ctx)
			timer.Reset(m.nextPollDelay(ctx))
		case <-m.wakeupCh:
			m.pollAndDispatch(ctx)
			timer.Reset(m.nextPollDelay(ctx))
		}
	}
}

func (m *Manager) markStaleRunsFailed(ctx context.Context) {
	if m.db == nil {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		return
	}

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, task_id FROM scheduled_task_runs WHERE status = ?
	`, RunStatusRunning)
	if err != nil {
		return
	}
	type staleRow struct {
		id     string
		taskID string
	}
	var stale []staleRow
	for rows.Next() {
		var r staleRow
		if scanErr := rows.Scan(&r.id, &r.taskID); scanErr == nil {
			stale = append(stale, r)
		}
	}
	_ = rows.Close()
	if len(stale) == 0 {
		return
	}

	nowMs := m.now().UnixMilli()
	m.mu.Lock()
	active := make(map[string]bool, len(m.activeRuns))
	for k, v := range m.activeRuns {
		active[k] = v
	}
	m.mu.Unlock()

	for _, r := range stale {
		if active[r.taskID] {
			continue
		}
		_, _ = m.db.Writer().ExecContext(ctx, `
			UPDATE scheduled_task_runs
			SET status = ?, error = ?, finished_at = ?
			WHERE id = ? AND status = ?
		`, RunStatusFailed, "interrupted by restart", nowMs, r.id, RunStatusRunning)
	}
}

func (m *Manager) nextPollDelay(ctx context.Context) time.Duration {
	delay := m.tickInterval
	if delay <= 0 {
		delay = defaultTickInterval
	}
	if m.db == nil || ctx.Err() != nil {
		return delay
	}

	// Snapshot activeRuns before acquiring a DB reader connection so m.mu and a
	// SQLite reader connection are never held simultaneously.
	m.mu.Lock()
	active := make(map[string]bool, len(m.activeRuns))
	for k, v := range m.activeRuns {
		active[k] = v
	}
	m.mu.Unlock()

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, next_run_at
		FROM scheduled_tasks
		WHERE enabled = 1 AND next_run_at > 0
		ORDER BY next_run_at ASC
	`)
	if err != nil {
		return delay
	}
	defer func() { _ = rows.Close() }()

	nowMs := m.now().UnixMilli()
	for rows.Next() {
		var id string
		var nextRunAt int64
		if scanErr := rows.Scan(&id, &nextRunAt); scanErr != nil {
			break
		}
		if active[id] {
			continue
		}
		delta := time.Duration(nextRunAt-nowMs) * time.Millisecond
		if delta <= 0 {
			return minPollDelay
		}
		if delta < delay {
			return delta
		}
		return delay
	}
	return delay
}

func (m *Manager) pollAndDispatch(ctx context.Context) {
	if m.db == nil || m.scheduler == nil || m.scheduler.Store() == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}

	nowMs := m.now().UnixMilli()
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT `+taskSelectColumns+`
		FROM scheduled_tasks
		WHERE enabled = 1 AND next_run_at > 0 AND next_run_at <= ?
		ORDER BY next_run_at ASC, created_at ASC, id ASC
	`, nowMs)
	if err != nil {
		return
	}

	var due []Task
	for rows.Next() {
		t, scanErr := scanTask(rows)
		if scanErr == nil {
			due = append(due, t)
		}
	}
	_ = rows.Close()

	for _, task := range due {
		if ctx.Err() != nil {
			return
		}
		_, _ = m.startTaskRun(ctx, task, TriggerSchedule)
	}
}

// List returns all scheduled tasks ordered with enabled soonest-running tasks first.
func (m *Manager) List(ctx context.Context) ([]Task, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT `+taskSelectColumns+`
		FROM scheduled_tasks
		ORDER BY enabled DESC,
		         CASE WHEN next_run_at > 0 THEN 0 ELSE 1 END ASC,
		         next_run_at ASC,
		         created_at DESC,
		         id DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("schedule: list tasks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Task{}
	for rows.Next() {
		t, scanErr := scanTask(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("schedule: scan task: %w", scanErr)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schedule: iterate tasks: %w", err)
	}
	return out, nil
}

// Get returns a single scheduled task by ID, or sdk.ErrNotFound if absent.
func (m *Manager) Get(ctx context.Context, id string) (*Task, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty scheduled task id", sdk.ErrNotFound)
	}

	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT `+taskSelectColumns+`
		FROM scheduled_tasks
		WHERE id = ?
	`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: scheduled task %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("schedule: get task %s: %w", id, err)
	}
	return &t, nil
}

// Create validates and persists a new scheduled task, computes its initial next_run_at,
// wakes the scheduler loop, records an audit event, and broadcasts BusEventScheduleUpdated.
func (m *Manager) Create(ctx context.Context, in CreateTaskInput) (*Task, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	now := m.now()
	nowMs := now.UnixMilli()

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		switch {
		case strings.TrimSpace(in.CronExpr) != "":
			kind = KindCron
		case in.IntervalSec > 0:
			kind = KindInterval
		case in.RunAt > 0:
			kind = KindOnce
		default:
			kind = KindCron
		}
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	targetMode := in.TargetMode
	if targetMode == "" {
		if wsID != "" {
			targetMode = sdk.SessionModeTask
		} else {
			targetMode = sdk.SessionModeChat
		}
	}

	policy := strings.TrimSpace(in.SessionPolicy)
	if policy == "" {
		policy = PolicyDedicated
	}

	approvalPolicy := normalizeTaskApprovalPolicy(in.ApprovalPolicy)

	createdBy := strings.TrimSpace(in.CreatedBy)
	if createdBy == "" {
		createdBy = CreatedByUser
	}

	task := Task{
		ID:              storage.NewID(),
		Name:            strings.TrimSpace(in.Name),
		Description:     strings.TrimSpace(in.Description),
		Kind:            kind,
		CronExpr:        strings.TrimSpace(in.CronExpr),
		IntervalSec:     in.IntervalSec,
		RunAt:           in.RunAt,
		Timezone:        strings.TrimSpace(in.Timezone),
		Prompt:          strings.TrimSpace(in.Prompt),
		TargetMode:      targetMode,
		WorkspaceID:     wsID,
		SessionPolicy:   policy,
		SessionID:       strings.TrimSpace(in.SessionID),
		ApprovalPolicy:  approvalPolicy,
		ModelOverride:   strings.TrimSpace(in.ModelOverride),
		CreatedBy:       createdBy,
		SourceSessionID: strings.TrimSpace(in.SourceSessionID),
		Enabled:         enabled,
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}

	nextRunAt, err := validateAndNormalizeTask(&task, now, true)
	if err != nil {
		return nil, err
	}
	if task.Enabled {
		task.NextRunAt = nextRunAt
	} else {
		task.NextRunAt = 0
	}

	_, err = m.db.Writer().ExecContext(ctx, `
		INSERT INTO scheduled_tasks(
			id, name, description, kind, cron_expr, interval_sec, run_at, timezone,
			prompt, target_mode, workspace_id, session_policy, session_id, approval_policy, model_override,
			created_by, source_session_id, enabled, next_run_at, last_run_at, last_status,
			last_error, last_session_id, run_count, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		task.ID, task.Name, task.Description, task.Kind, task.CronExpr, task.IntervalSec,
		task.RunAt, task.Timezone, task.Prompt, string(task.TargetMode), task.WorkspaceID,
		task.SessionPolicy, task.SessionID, task.ApprovalPolicy, task.ModelOverride, task.CreatedBy,
		task.SourceSessionID, boolToInt(task.Enabled), task.NextRunAt, task.LastRunAt,
		task.LastStatus, task.LastError, task.LastSessionID, task.RunCount,
		task.CreatedAt, task.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("schedule: insert task: %w", err)
	}

	m.signalWakeup()
	m.recordAudit(ctx, "schedule", task.SourceSessionID, "schedule.create", "allow", map[string]any{
		"task_id":         task.ID,
		"name":            task.Name,
		"kind":            task.Kind,
		"cron_expr":       task.CronExpr,
		"interval":        task.IntervalSec,
		"run_at":          task.RunAt,
		"created_by":      task.CreatedBy,
		"target_mode":     task.TargetMode,
		"approval_policy": task.ApprovalPolicy,
		"enabled":         task.Enabled,
	})
	m.publishUpdate("created", task.ID, task.SourceSessionID, &task, nil, nowMs)

	return &task, nil
}

// Update applies partial updates to a scheduled task, revalidates schedule fields,
// recalculates next_run_at when needed, and notifies the ticker loop and EventBus.
func (m *Manager) Update(ctx context.Context, id string, in UpdateTaskInput) (*Task, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	existing, err := m.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	updated := *existing
	scheduleChanged := false

	if in.Name != nil {
		updated.Name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		updated.Description = strings.TrimSpace(*in.Description)
	}
	if in.Kind != nil {
		newKind := strings.TrimSpace(*in.Kind)
		if newKind != updated.Kind {
			updated.Kind = newKind
			scheduleChanged = true
		}
	}
	if in.CronExpr != nil {
		newExpr := strings.TrimSpace(*in.CronExpr)
		if newExpr != updated.CronExpr {
			updated.CronExpr = newExpr
			scheduleChanged = true
		}
	}
	if in.IntervalSec != nil {
		if *in.IntervalSec != updated.IntervalSec {
			updated.IntervalSec = *in.IntervalSec
			scheduleChanged = true
		}
	}
	if in.RunAt != nil {
		if *in.RunAt != updated.RunAt {
			updated.RunAt = *in.RunAt
			scheduleChanged = true
		}
	}
	if in.Timezone != nil {
		newTZ := strings.TrimSpace(*in.Timezone)
		if newTZ != updated.Timezone {
			updated.Timezone = newTZ
			scheduleChanged = true
		}
	}
	if in.Prompt != nil {
		updated.Prompt = strings.TrimSpace(*in.Prompt)
	}
	if in.TargetMode != nil {
		updated.TargetMode = *in.TargetMode
		if updated.TargetMode == sdk.SessionModeChat && in.WorkspaceID == nil {
			updated.WorkspaceID = ""
		}
	}
	if in.WorkspaceID != nil {
		updated.WorkspaceID = strings.TrimSpace(*in.WorkspaceID)
	}
	if in.SessionPolicy != nil {
		updated.SessionPolicy = strings.TrimSpace(*in.SessionPolicy)
	}
	if in.SessionID != nil {
		updated.SessionID = strings.TrimSpace(*in.SessionID)
	}
	if in.ApprovalPolicy != nil {
		updated.ApprovalPolicy = strings.TrimSpace(*in.ApprovalPolicy)
	}
	if in.ModelOverride != nil {
		updated.ModelOverride = strings.TrimSpace(*in.ModelOverride)
	}
	if in.Enabled != nil {
		updated.Enabled = *in.Enabled
	}

	now := m.now()
	nowMs := now.UnixMilli()
	requireFutureOnce := updated.Enabled && (scheduleChanged || !existing.Enabled)

	computedNext, err := validateAndNormalizeTask(&updated, now, requireFutureOnce)
	if err != nil {
		return nil, err
	}

	if !updated.Enabled {
		updated.NextRunAt = 0
	} else if scheduleChanged || !existing.Enabled || existing.NextRunAt <= 0 {
		updated.NextRunAt = computedNext
	}
	updated.UpdatedAt = nowMs

	res, err := m.db.Writer().ExecContext(ctx, `
		UPDATE scheduled_tasks
		SET name = ?, description = ?, kind = ?, cron_expr = ?, interval_sec = ?,
		    run_at = ?, timezone = ?, prompt = ?, target_mode = ?, workspace_id = ?,
		    session_policy = ?, session_id = ?, approval_policy = ?, model_override = ?, enabled = ?,
		    next_run_at = ?, updated_at = ?
		WHERE id = ?
	`,
		updated.Name, updated.Description, updated.Kind, updated.CronExpr, updated.IntervalSec,
		updated.RunAt, updated.Timezone, updated.Prompt, string(updated.TargetMode), updated.WorkspaceID,
		updated.SessionPolicy, updated.SessionID, updated.ApprovalPolicy, updated.ModelOverride, boolToInt(updated.Enabled),
		updated.NextRunAt, updated.UpdatedAt, updated.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("schedule: update task %s: %w", updated.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("schedule: update task rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fmt.Errorf("%w: scheduled task %s", sdk.ErrNotFound, updated.ID)
	}

	m.signalWakeup()
	m.recordAudit(ctx, "schedule", updated.SourceSessionID, "schedule.update", "allow", map[string]any{
		"task_id":     updated.ID,
		"name":        updated.Name,
		"kind":        updated.Kind,
		"enabled":     updated.Enabled,
		"next_run_at": updated.NextRunAt,
	})
	m.publishUpdate("updated", updated.ID, firstNonEmpty(updated.LastSessionID, updated.SourceSessionID), &updated, nil, nowMs)

	return &updated, nil
}

// SetEnabled enables or disables a scheduled task and recalculates its next_run_at.
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) (*Task, error) {
	return m.Update(ctx, id, UpdateTaskInput{Enabled: &enabled})
}

// Delete removes a scheduled task (and cascades its run history via foreign key).
func (m *Manager) Delete(ctx context.Context, id string) error {
	if m == nil || m.db == nil {
		return errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty scheduled task id", sdk.ErrNotFound)
	}

	existing, err := m.Get(ctx, id)
	if err != nil {
		return err
	}

	res, err := m.db.Writer().ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("schedule: delete task %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("schedule: delete task rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: scheduled task %s", sdk.ErrNotFound, id)
	}

	nowMs := m.now().UnixMilli()
	m.signalWakeup()
	m.recordAudit(ctx, "schedule", existing.SourceSessionID, "schedule.delete", "allow", map[string]any{
		"task_id": id,
		"name":    existing.Name,
	})
	m.publishUpdate("deleted", id, firstNonEmpty(existing.LastSessionID, existing.SourceSessionID), nil, nil, nowMs)

	return nil
}

// ListRuns returns execution history entries for taskID (or all tasks if taskID is empty),
// ordered newest first.
func (m *Manager) ListRuns(ctx context.Context, taskID string, limit int) ([]TaskRun, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = defaultRunListLimit
	}
	if limit > maxRunListLimit {
		limit = maxRunListLimit
	}

	taskID = strings.TrimSpace(taskID)
	var (
		rows *sql.Rows
		err  error
	)
	if taskID != "" {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, task_id, session_id, trigger_type, status, summary, error, started_at, finished_at
			FROM scheduled_task_runs
			WHERE task_id = ?
			ORDER BY started_at DESC, id DESC
			LIMIT ?
		`, taskID, limit)
	} else {
		rows, err = m.db.Reader().QueryContext(ctx, `
			SELECT id, task_id, session_id, trigger_type, status, summary, error, started_at, finished_at
			FROM scheduled_task_runs
			ORDER BY started_at DESC, id DESC
			LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("schedule: list runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []TaskRun{}
	for rows.Next() {
		var r TaskRun
		if scanErr := rows.Scan(
			&r.ID, &r.TaskID, &r.SessionID, &r.TriggerType, &r.Status,
			&r.Summary, &r.Error, &r.StartedAt, &r.FinishedAt,
		); scanErr != nil {
			return nil, fmt.Errorf("schedule: scan task run: %w", scanErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schedule: iterate task runs: %w", err)
	}
	return out, nil
}

// CountEnabled returns the number of currently enabled scheduled tasks.
func (m *Manager) CountEnabled(ctx context.Context) int {
	if m == nil || m.db == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var count int
	if err := m.db.Reader().QueryRowContext(ctx, `SELECT COUNT(1) FROM scheduled_tasks WHERE enabled = 1`).Scan(&count); err != nil {
		return 0
	}
	return count
}

// RunNow triggers an immediate manual execution of the specified scheduled task.
// It persists a running TaskRun, broadcasts BusEventScheduleUpdated, and dispatches
// execution asynchronously in a bounded, WaitGroup-tracked worker goroutine.
func (m *Manager) RunNow(ctx context.Context, id string) (*TaskRun, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("schedule: database is nil")
	}
	if m.scheduler == nil || m.scheduler.Store() == nil {
		return nil, errors.New("schedule: session scheduler is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	task, err := m.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	return m.startTaskRun(ctx, *task, TriggerManual)
}

func (m *Manager) startTaskRun(ctx context.Context, task Task, triggerType string) (*TaskRun, error) {
	if m.db == nil || m.scheduler == nil || m.scheduler.Store() == nil {
		return nil, errors.New("schedule: runtime dependencies are not initialized")
	}

	m.mu.Lock()
	if m.stopping {
		m.mu.Unlock()
		return nil, errors.New("schedule: manager is stopping")
	}
	if m.activeRuns[task.ID] {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrTaskAlreadyRunning, task.ID)
	}
	m.activeRuns[task.ID] = true
	baseCtx := m.runCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	m.wg.Add(1)
	m.mu.Unlock()

	startedAt := m.now().UnixMilli()
	run := TaskRun{
		ID:          storage.NewID(),
		TaskID:      task.ID,
		SessionID:   "",
		TriggerType: triggerType,
		Status:      RunStatusRunning,
		StartedAt:   startedAt,
	}

	insertCtx := ctx
	if insertCtx == nil || insertCtx.Err() != nil {
		insertCtx = context.Background()
	}
	_, err := m.db.Writer().ExecContext(insertCtx, `
		INSERT INTO scheduled_task_runs(
			id, task_id, session_id, trigger_type, status, summary, error, started_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, run.ID, run.TaskID, run.SessionID, run.TriggerType, run.Status, run.Summary, run.Error, run.StartedAt, run.FinishedAt)
	if err != nil {
		m.mu.Lock()
		delete(m.activeRuns, task.ID)
		m.mu.Unlock()
		m.wg.Done()
		return nil, fmt.Errorf("schedule: insert task run: %w", err)
	}

	m.publishUpdate("run_started", task.ID, firstNonEmpty(task.LastSessionID, task.SourceSessionID), &task, &run, startedAt)

	go m.executeTask(baseCtx, task, run)

	runCopy := run
	return &runCopy, nil
}

func (m *Manager) executeTask(baseCtx context.Context, task Task, run TaskRun) {
	defer func() {
		m.mu.Lock()
		delete(m.activeRuns, task.ID)
		m.mu.Unlock()
		m.signalWakeup()
		m.wg.Done()
	}()

	runCtx, cancel := context.WithTimeout(baseCtx, defaultRunTimeout)
	defer cancel()

	// Enforce bounded concurrency while remaining responsive to Stop()/cancellation.
	acquired := false
	select {
	case m.sem <- struct{}{}:
		acquired = true
		defer func() { <-m.sem }()
	case <-runCtx.Done():
	}

	var (
		targetSessionID string
		runStatus       = RunStatusCompleted
		runSummary      string
		runError        string
	)

	if !acquired {
		runStatus = RunStatusFailed
		runError = fmt.Sprintf("cancelled before execution: %v", runCtx.Err())
	} else {
		sessID, sessErr := m.resolveTargetSession(runCtx, task)
		if sessErr != nil {
			runStatus = RunStatusFailed
			runError = truncateRunes(sessErr.Error(), maxErrorRunes)
		} else {
			targetSessionID = sessID
			run.SessionID = targetSessionID

			// Persist resolved session_id early so UI clients can follow live streaming progress.
			_, _ = m.db.Writer().ExecContext(runCtx, `
				UPDATE scheduled_task_runs SET session_id = ? WHERE id = ?
			`, targetSessionID, run.ID)

			approvalOverride, denyOnAsk := resolveRunApprovalOverride(task.ApprovalPolicy)
			outcome, execErr := m.scheduler.RunSync(runCtx, session.SendMessageInput{
				SessionID:              targetSessionID,
				Content:                task.Prompt,
				SourceChannel:          SourceChannelSchedule,
				ApprovalPolicyOverride: approvalOverride,
				UnattendedDenyOnAsk:    denyOnAsk,
			})

			switch {
			case execErr != nil:
				runStatus = RunStatusFailed
				runError = truncateRunes(execErr.Error(), maxErrorRunes)
				if outcome != nil && strings.TrimSpace(outcome.Content) != "" {
					runSummary = truncateRunes(strings.TrimSpace(outcome.Content), maxSummaryRunes)
				}
			case outcome == nil:
				runStatus = RunStatusFailed
				runError = "scheduler returned empty outcome"
			case outcome.Status == sdk.SessionStatusError:
				runStatus = RunStatusFailed
				runError = "session execution ended with error status"
				runSummary = truncateRunes(strings.TrimSpace(outcome.Content), maxSummaryRunes)
			case outcome.Status == sdk.SessionStatusWaitingApproval:
				runStatus = RunStatusCompleted
				content := strings.TrimSpace(outcome.Content)
				if content != "" {
					runSummary = truncateRunes("[等待审批] "+content, maxSummaryRunes)
				} else {
					runSummary = fmt.Sprintf("[等待审批] 任务已暂停，等待工具审批 (%s)", outcome.PendingApprovalID)
				}
			default:
				runStatus = RunStatusCompleted
				runSummary = truncateRunes(strings.TrimSpace(outcome.Content), maxSummaryRunes)
			}
		}
	}

	// Always persist terminal run state using a fresh short timeout context so Stop()
	// cancellation never leaves an orphaned "running" record in SQLite.
	dbCtx, dbCancel := context.WithTimeout(context.Background(), cleanupDBTimeout)
	defer dbCancel()

	finishedAt := m.now().UnixMilli()
	run.SessionID = targetSessionID
	run.Status = runStatus
	run.Summary = runSummary
	run.Error = runError
	run.FinishedAt = finishedAt

	_, _ = m.db.Writer().ExecContext(dbCtx, `
		UPDATE scheduled_task_runs
		SET session_id = ?, status = ?, summary = ?, error = ?, finished_at = ?
		WHERE id = ?
	`, run.SessionID, run.Status, run.Summary, run.Error, run.FinishedAt, run.ID)

	var updatedTask *Task
	if latest, err := m.Get(dbCtx, task.ID); err == nil && latest != nil {
		nextEnabled := latest.Enabled
		var nextRunAt int64

		switch latest.Kind {
		case KindOnce:
			// One-shot tasks auto-disable after execution.
			nextEnabled = false
			nextRunAt = 0
		default:
			if nextEnabled {
				if computed, cerr := ComputeNextRun(
					latest.Kind, latest.CronExpr, latest.IntervalSec, latest.RunAt, latest.Timezone, m.now(),
				); cerr == nil {
					nextRunAt = computed
				}
			}
		}

		lastSessionID := latest.LastSessionID
		if targetSessionID != "" {
			lastSessionID = targetSessionID
		}

		_, _ = m.db.Writer().ExecContext(dbCtx, `
			UPDATE scheduled_tasks
			SET enabled = ?,
			    next_run_at = ?,
			    last_run_at = ?,
			    last_status = ?,
			    last_error = ?,
			    last_session_id = ?,
			    run_count = run_count + 1,
			    updated_at = ?
			WHERE id = ?
		`, boolToInt(nextEnabled), nextRunAt, finishedAt, run.Status, run.Error, lastSessionID, finishedAt, latest.ID)

		if refreshed, rerr := m.Get(dbCtx, latest.ID); rerr == nil {
			updatedTask = refreshed
		}
	}

	m.recordAudit(dbCtx, "schedule:"+task.ID, targetSessionID, "schedule.run", run.Status, map[string]any{
		"task_id":      task.ID,
		"task_name":    task.Name,
		"run_id":       run.ID,
		"trigger_type": run.TriggerType,
		"session_id":   targetSessionID,
		"status":       run.Status,
		"error":        run.Error,
	})
	m.publishUpdate("run_finished", task.ID, firstNonEmpty(targetSessionID, task.SourceSessionID), updatedTask, &run, finishedAt)
}

func (m *Manager) resolveTargetSession(ctx context.Context, task Task) (string, error) {
	store := m.scheduler.Store()

	switch task.SessionPolicy {
	case PolicyExisting:
		if task.SessionID != "" {
			if _, err := store.GetSession(ctx, task.SessionID); err == nil {
				return task.SessionID, nil
			}
		}
		return m.createTaskSession(ctx, store, task)

	case PolicyDedicated:
		if task.LastSessionID != "" {
			if _, err := store.GetSession(ctx, task.LastSessionID); err == nil {
				return task.LastSessionID, nil
			}
		}
		return m.createTaskSession(ctx, store, task)

	case PolicyNewSession:
		return m.createTaskSession(ctx, store, task)

	default:
		return m.createTaskSession(ctx, store, task)
	}
}

func (m *Manager) createTaskSession(ctx context.Context, store *session.Store, task Task) (string, error) {
	mode := task.TargetMode
	wsID := strings.TrimSpace(task.WorkspaceID)
	if mode == "" {
		if wsID != "" {
			mode = sdk.SessionModeTask
		} else {
			mode = sdk.SessionModeChat
		}
	}
	if mode == sdk.SessionModeChat {
		wsID = ""
	}

	initialPolicy, _ := resolveRunApprovalOverride(task.ApprovalPolicy)
	sess, err := store.CreateSession(ctx, session.CreateSessionInput{
		Mode:           mode,
		WorkspaceID:    wsID,
		Title:          fmt.Sprintf("[定时] %s", task.Name),
		ModelOverride:  task.ModelOverride,
		ApprovalPolicy: initialPolicy,
	})
	if err != nil {
		return "", fmt.Errorf("schedule: create target session: %w", err)
	}
	return sess.ID, nil
}

func (m *Manager) recordAudit(ctx context.Context, source, sessionID, action, decision string, payload any) {
	if m == nil || m.auditSink == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, _ := json.Marshal(payload)
	_ = m.auditSink.Record(ctx, sdk.AuditEvent{
		Actor:          "local",
		Source:         source,
		SessionID:      sessionID,
		Action:         action,
		Decision:       decision,
		PayloadSummary: raw,
		CreatedAt:      m.now().UnixMilli(),
	})
}

func (m *Manager) publishUpdate(action, taskID, sessionID string, task *Task, run *TaskRun, ts int64) {
	if m == nil || m.bus == nil {
		return
	}
	var taskCopy *Task
	if task != nil {
		c := *task
		taskCopy = &c
	}
	var runCopy *TaskRun
	if run != nil {
		c := *run
		runCopy = &c
	}
	m.bus.Publish(session.BusEvent{
		Type:      BusEventScheduleUpdated,
		SessionID: sessionID,
		Payload: ScheduleUpdatedPayload{
			Action: action,
			TaskID: taskID,
			Task:   taskCopy,
			Run:    runCopy,
		},
		Timestamp: ts,
	})
}

func validateAndNormalizeTask(task *Task, now time.Time, requireFutureOnce bool) (int64, error) {
	if task.Name == "" {
		return 0, errors.New("schedule: name must not be empty")
	}
	if task.Prompt == "" {
		return 0, errors.New("schedule: prompt must not be empty")
	}

	switch task.Kind {
	case KindCron:
		task.IntervalSec = 0
		task.RunAt = 0
	case KindInterval:
		task.CronExpr = ""
		task.RunAt = 0
	case KindOnce:
		task.CronExpr = ""
		task.IntervalSec = 0
	default:
		return 0, fmt.Errorf("schedule: invalid kind %q (expected cron, interval, or once)", task.Kind)
	}

	switch task.TargetMode {
	case sdk.SessionModeChat:
		if task.WorkspaceID != "" {
			return 0, errors.New("schedule: chat target_mode cannot bind a workspace_id")
		}
	case sdk.SessionModeTask:
		if task.WorkspaceID == "" {
			return 0, errors.New("schedule: task target_mode requires a non-empty workspace_id")
		}
	default:
		return 0, fmt.Errorf("schedule: invalid target_mode %q (expected chat or task)", task.TargetMode)
	}

	switch task.SessionPolicy {
	case PolicyDedicated, PolicyNewSession:
	case PolicyExisting:
		if task.SessionID == "" {
			return 0, errors.New("schedule: existing session_policy requires a non-empty session_id")
		}
	default:
		return 0, fmt.Errorf("schedule: invalid session_policy %q (expected dedicated, new_session, or existing)", task.SessionPolicy)
	}

	if strings.TrimSpace(task.ApprovalPolicy) == "" {
		task.ApprovalPolicy = ApprovalPolicyAllowAll
	}
	switch task.ApprovalPolicy {
	case ApprovalPolicyAllowAll, ApprovalPolicySmartDeny, ApprovalPolicyAsk:
	default:
		return 0, fmt.Errorf("schedule: invalid approval_policy %q (expected allow_all, smart_deny, or ask)", task.ApprovalPolicy)
	}

	if task.CreatedBy != CreatedByUser && task.CreatedBy != CreatedByAgent {
		return 0, fmt.Errorf("schedule: invalid created_by %q (expected user or agent)", task.CreatedBy)
	}

	nextRunAt, err := ComputeNextRun(task.Kind, task.CronExpr, task.IntervalSec, task.RunAt, task.Timezone, now)
	if err != nil {
		return 0, err
	}
	if task.Kind == KindOnce && requireFutureOnce && nextRunAt <= 0 {
		return 0, errors.New("schedule: run_at must be in the future for once tasks")
	}
	return nextRunAt, nil
}

const taskSelectColumns = `
	id, name, description, kind, cron_expr, interval_sec, run_at, timezone,
	prompt, target_mode, workspace_id, session_policy, session_id, approval_policy, model_override,
	created_by, source_session_id, enabled, next_run_at, last_run_at, last_status,
	last_error, last_session_id, run_count, created_at, updated_at
`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(s rowScanner) (Task, error) {
	var (
		t          Task
		targetMode string
		enabledInt int
	)
	err := s.Scan(
		&t.ID, &t.Name, &t.Description, &t.Kind, &t.CronExpr, &t.IntervalSec, &t.RunAt, &t.Timezone,
		&t.Prompt, &targetMode, &t.WorkspaceID, &t.SessionPolicy, &t.SessionID, &t.ApprovalPolicy, &t.ModelOverride,
		&t.CreatedBy, &t.SourceSessionID, &enabledInt, &t.NextRunAt, &t.LastRunAt, &t.LastStatus,
		&t.LastError, &t.LastSessionID, &t.RunCount, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return Task{}, err
	}
	t.TargetMode = sdk.SessionMode(targetMode)
	t.ApprovalPolicy = normalizeTaskApprovalPolicy(t.ApprovalPolicy)
	t.Enabled = enabledInt != 0
	return t, nil
}

func normalizeTaskApprovalPolicy(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ApprovalPolicyAllowAll
	}
	return trimmed
}

func resolveRunApprovalOverride(taskPolicy string) (sdk.SessionApprovalPolicy, bool) {
	switch normalizeTaskApprovalPolicy(taskPolicy) {
	case ApprovalPolicySmartDeny:
		return sdk.SessionApprovalSmart, true
	case ApprovalPolicyAsk:
		return sdk.SessionApprovalDefault, false
	default:
		return sdk.SessionApprovalAllowAll, false
	}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}
