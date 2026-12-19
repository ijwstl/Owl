package schedule_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/schedule"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

// ---------------------------------------------------------------------------
// Test Doubles & Harness
// ---------------------------------------------------------------------------

type fakeModelProvider struct {
	id string
	fn func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error)
}

func (p *fakeModelProvider) ID() string {
	if p.id == "" {
		return "mock-provider"
	}
	return p.id
}

func (p *fakeModelProvider) ListModels(context.Context) ([]sdk.ModelMeta, error) {
	return []sdk.ModelMeta{{ID: "mock-model", ProviderID: p.ID(), Name: "Mock Model"}}, nil
}

func (p *fakeModelProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	chunks, err := p.fn(ctx, req)
	if err != nil {
		return nil, err
	}
	ch := make(chan sdk.ChatChunk, len(chunks))
	go func() {
		defer close(ch)
		for _, c := range chunks {
			select {
			case ch <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

func (p *fakeModelProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}

type spyAuditSink struct {
	mu     sync.Mutex
	events []sdk.AuditEvent
}

func (s *spyAuditSink) Record(_ context.Context, evt sdk.AuditEvent) error {
	s.mu.Lock()
	s.events = append(s.events, evt)
	s.mu.Unlock()
	return nil
}

func (s *spyAuditSink) Events() []sdk.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.AuditEvent, len(s.events))
	copy(out, s.events)
	return out
}

type scheduleTestEnv struct {
	t         *testing.T
	db        *storage.DB
	cfgMgr    *config.Manager
	wsMgr     *workspace.Manager
	ws        *sdk.Workspace
	bus       *session.EventBus
	store     *session.Store
	scheduler *session.Scheduler
	audit     *spyAuditSink
	mgr       *schedule.Manager
}

func newScheduleTestEnv(t *testing.T, fn func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error)) *scheduleTestEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	wsDir := filepath.Join(tmpDir, "ws")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatalf("mkdir ws: %v", err)
	}

	db, err := storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfgMgr := config.NewManager(config.Options{
		LocalPath: filepath.Join(dataDir, "config.json"),
	})
	if _, err := cfgMgr.Load(ctx); err != nil {
		t.Fatalf("load config: %v", err)
	}

	wsMgr := workspace.NewManager(db)
	ws, err := wsMgr.Create(ctx, "Schedule Test WS", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	bus := session.NewEventBus()
	store := session.NewStore(db, wsMgr, bus)

	if fn == nil {
		fn = func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			return []sdk.ChatChunk{{ContentDelta: "ok: scheduled reply", FinishReason: "stop"}}, nil
		}
	}
	prov := &fakeModelProvider{fn: fn}
	scheduler := session.NewScheduler(session.SchedulerDeps{
		DB:     db,
		Store:  store,
		CfgMgr: cfgMgr,
		WsMgr:  wsMgr,
		Bus:    bus,
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return prov, "mock-model", nil
		},
	})

	audit := &spyAuditSink{}
	mgr := schedule.NewManager(db, scheduler, bus, audit)
	t.Cleanup(func() { mgr.Stop() })

	return &scheduleTestEnv{
		t:         t,
		db:        db,
		cfgMgr:    cfgMgr,
		wsMgr:     wsMgr,
		ws:        ws,
		bus:       bus,
		store:     store,
		scheduler: scheduler,
		audit:     audit,
		mgr:       mgr,
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

// ---------------------------------------------------------------------------
// 1. Cron Parser & ComputeNextRun Tests
// ---------------------------------------------------------------------------

func TestParseCronAndNext(t *testing.T) {
	utc := time.UTC

	tests := []struct {
		name  string
		expr  string
		after time.Time
		want  time.Time
	}{
		{
			name:  "every 5 minutes from non-boundary",
			expr:  "*/5 * * * *",
			after: time.Date(2026, 3, 10, 10, 2, 30, 0, utc),
			want:  time.Date(2026, 3, 10, 10, 5, 0, 0, utc),
		},
		{
			name:  "every 5 minutes strictly after exact boundary",
			expr:  "*/5 * * * *",
			after: time.Date(2026, 3, 10, 10, 5, 0, 0, utc),
			want:  time.Date(2026, 3, 10, 10, 10, 0, 0, utc),
		},
		{
			name:  "weekdays 09:00 skips weekend",
			expr:  "0 9 * * 1-5",
			after: time.Date(2026, 3, 13, 9, 0, 0, 0, utc), // Friday 09:00
			want:  time.Date(2026, 3, 16, 9, 0, 0, 0, utc), // Monday 09:00
		},
		{
			name:  "sunday specified as 7",
			expr:  "30 8 * * 7",
			after: time.Date(2026, 3, 14, 12, 0, 0, 0, utc), // Saturday
			want:  time.Date(2026, 3, 15, 8, 30, 0, 0, utc), // Sunday
		},
		{
			name:  "dow range 5-7 includes friday saturday sunday",
			expr:  "0 18 * * 5-7",
			after: time.Date(2026, 3, 14, 19, 0, 0, 0, utc), // Saturday 19:00
			want:  time.Date(2026, 3, 15, 18, 0, 0, 0, utc), // Sunday 18:00
		},
		{
			name:  "comma list and range step",
			expr:  "15,45 8-12/2 1,15 * *",
			after: time.Date(2026, 3, 1, 8, 15, 0, 0, utc),
			want:  time.Date(2026, 3, 1, 8, 45, 0, 0, utc),
		},
		{
			name:  "alias @hourly",
			expr:  "@hourly",
			after: time.Date(2026, 3, 10, 14, 1, 0, 0, utc),
			want:  time.Date(2026, 3, 10, 15, 0, 0, 0, utc),
		},
		{
			name:  "alias @daily",
			expr:  "@daily",
			after: time.Date(2026, 3, 10, 0, 0, 0, 0, utc),
			want:  time.Date(2026, 3, 11, 0, 0, 0, 0, utc),
		},
		{
			name:  "alias @weekly",
			expr:  "@weekly",
			after: time.Date(2026, 3, 10, 12, 0, 0, 0, utc), // Tuesday
			want:  time.Date(2026, 3, 15, 0, 0, 0, 0, utc),  // Sunday
		},
		{
			name:  "alias @monthly",
			expr:  "@monthly",
			after: time.Date(2026, 3, 1, 0, 0, 0, 0, utc),
			want:  time.Date(2026, 4, 1, 0, 0, 0, 0, utc),
		},
		{
			name:  "leap day searches up to 4 years",
			expr:  "0 0 29 2 *",
			after: time.Date(2024, 2, 29, 0, 0, 0, 0, utc),
			want:  time.Date(2028, 2, 29, 0, 0, 0, 0, utc),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := schedule.ParseCron(tc.expr)
			if err != nil {
				t.Fatalf("ParseCron(%q) unexpected error: %v", tc.expr, err)
			}
			got, err := spec.Next(tc.after)
			if err != nil {
				t.Fatalf("Next(%v) unexpected error: %v", tc.after, err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("cron %q after %v: got %v, want %v", tc.expr, tc.after, got, tc.want)
			}
		})
	}
}

func TestParseCronInvalidExpressions(t *testing.T) {
	invalids := []string{
		"",
		"   ",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 0 *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"*/-2 * * * *",
		"10-5 * * * *",
		"1,,2 * * * *",
		"1-2-3 * * * *",
		"1/2/3 * * * *",
		"@every5m",
		"abc * * * *",
	}

	for _, expr := range invalids {
		if _, err := schedule.ParseCron(expr); err == nil {
			t.Errorf("ParseCron(%q) expected error, got nil", expr)
		}
	}

	// Impossible date (Feb 31) fails within the 4-year search window.
	spec, err := schedule.ParseCron("0 0 31 2 *")
	if err != nil {
		t.Fatalf("ParseCron Feb 31 failed unexpectedly: %v", err)
	}
	if _, err := spec.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatalf("expected error for impossible date Feb 31")
	}
}

func TestComputeNextRunAndTimezones(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load Asia/Shanghai: %v", err)
	}

	// 2026-03-10 00:30 UTC == 2026-03-10 08:30 Asia/Shanghai
	nowUTC := time.Date(2026, 3, 10, 0, 30, 0, 0, time.UTC)
	nextMs, err := schedule.ComputeNextRun(schedule.KindCron, "0 9 * * *", 0, 0, "Asia/Shanghai", nowUTC)
	if err != nil {
		t.Fatalf("ComputeNextRun cron tz: %v", err)
	}
	wantShanghai := time.Date(2026, 3, 10, 9, 0, 0, 0, shanghai)
	if nextMs != wantShanghai.UnixMilli() {
		t.Fatalf("timezone cron mismatch: got %v, want %v", time.UnixMilli(nextMs).In(shanghai), wantShanghai)
	}

	// Invalid timezone fails cleanly.
	if _, err := schedule.ComputeNextRun(schedule.KindCron, "@daily", 0, 0, "Mars/Olympus", nowUTC); err == nil {
		t.Fatalf("expected error for invalid timezone")
	}

	// Interval validation (<60 fails, >=60 succeeds).
	if _, err := schedule.ComputeNextRun(schedule.KindInterval, "", 59, 0, "", nowUTC); err == nil {
		t.Fatalf("expected error for interval_sec < 60")
	}
	intNext, err := schedule.ComputeNextRun(schedule.KindInterval, "", 120, 0, "", nowUTC)
	if err != nil {
		t.Fatalf("ComputeNextRun interval: %v", err)
	}
	if want := nowUTC.UnixMilli() + 120*1000; intNext != want {
		t.Fatalf("interval next_run_at: got %d, want %d", intNext, want)
	}

	// Once validation.
	if _, err := schedule.ComputeNextRun(schedule.KindOnce, "", 0, 0, "", nowUTC); err == nil {
		t.Fatalf("expected error for once run_at <= 0")
	}
	pastMs := nowUTC.Add(-time.Minute).UnixMilli()
	gotPast, err := schedule.ComputeNextRun(schedule.KindOnce, "", 0, pastMs, "", nowUTC)
	if err != nil || gotPast != 0 {
		t.Fatalf("once in past: got (%d, %v), want (0, nil)", gotPast, err)
	}
	futureMs := nowUTC.Add(10 * time.Minute).UnixMilli()
	gotFuture, err := schedule.ComputeNextRun(schedule.KindOnce, "", 0, futureMs, "", nowUTC)
	if err != nil || gotFuture != futureMs {
		t.Fatalf("once in future: got (%d, %v), want (%d, nil)", gotFuture, err, futureMs)
	}

	// Unknown kind fails.
	if _, err := schedule.ComputeNextRun("weekly_magic", "", 0, 0, "", nowUTC); err == nil {
		t.Fatalf("expected error for unknown kind")
	}
}

// ---------------------------------------------------------------------------
// 2. CRUD Lifecycle & Validation Tests
// ---------------------------------------------------------------------------

func TestManagerCRUDLifecycle(t *testing.T) {
	ctx := context.Background()
	env := newScheduleTestEnv(t, nil)

	// Invalid create inputs are rejected.
	if _, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:     "Past Once",
		Kind:     schedule.KindOnce,
		RunAt:    time.Now().Add(-time.Minute).UnixMilli(),
		Prompt:   "too late",
		Enabled:  nil,
	}); err == nil {
		t.Fatalf("expected error creating once task in the past")
	}
	if _, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:       "Task Missing WS",
		Kind:       schedule.KindCron,
		CronExpr:   "@daily",
		Prompt:     "check repo",
		TargetMode: sdk.SessionModeTask,
	}); err == nil {
		t.Fatalf("expected error creating task-mode schedule without workspace_id")
	}

	// Create cron task.
	t1, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:        "Morning Briefing",
		Description: "Daily summary",
		Kind:        schedule.KindCron,
		CronExpr:    "0 9 * * 1-5",
		Timezone:    "Asia/Shanghai",
		Prompt:      "Summarize today's priorities.",
		TargetMode:  sdk.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("Create t1: %v", err)
	}
	if !t1.Enabled || t1.NextRunAt <= time.Now().UnixMilli() {
		t.Fatalf("expected enabled task with future next_run_at, got enabled=%v next=%d", t1.Enabled, t1.NextRunAt)
	}
	if t1.SessionPolicy != schedule.PolicyDedicated || t1.CreatedBy != schedule.CreatedByUser {
		t.Fatalf("unexpected defaults: policy=%q created_by=%q", t1.SessionPolicy, t1.CreatedBy)
	}

	// Create interval task bound to workspace.
	t2, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:          "Repo Watch",
		Kind:          schedule.KindInterval,
		IntervalSec:   300,
		Prompt:        "Check git status",
		TargetMode:    sdk.SessionModeTask,
		WorkspaceID:   env.ws.ID,
		SessionPolicy: schedule.PolicyNewSession,
	})
	if err != nil {
		t.Fatalf("Create t2: %v", err)
	}

	if got := env.mgr.CountEnabled(ctx); got != 2 {
		t.Fatalf("CountEnabled: got %d, want 2", got)
	}

	list, err := env.mgr.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List: got len=%d err=%v, want 2", len(list), err)
	}

	// Update t1 name and cron expression.
	newName := "Weekday Standup"
	newCron := "@hourly"
	updated, err := env.mgr.Update(ctx, t1.ID, schedule.UpdateTaskInput{
		Name:     &newName,
		CronExpr: &newCron,
	})
	if err != nil {
		t.Fatalf("Update t1: %v", err)
	}
	if updated.Name != newName || updated.CronExpr != newCron || updated.NextRunAt <= 0 {
		t.Fatalf("unexpected updated task: %+v", updated)
	}

	// SetEnabled(false) clears next_run_at and decrements CountEnabled.
	disabled, err := env.mgr.SetEnabled(ctx, t1.ID, false)
	if err != nil {
		t.Fatalf("SetEnabled false: %v", err)
	}
	if disabled.Enabled || disabled.NextRunAt != 0 {
		t.Fatalf("expected disabled with next_run_at=0, got enabled=%v next=%d", disabled.Enabled, disabled.NextRunAt)
	}
	if got := env.mgr.CountEnabled(ctx); got != 1 {
		t.Fatalf("CountEnabled after disable: got %d, want 1", got)
	}

	// Re-enable recalculates next_run_at.
	reenabled, err := env.mgr.SetEnabled(ctx, t1.ID, true)
	if err != nil {
		t.Fatalf("SetEnabled true: %v", err)
	}
	if !reenabled.Enabled || reenabled.NextRunAt <= time.Now().UnixMilli() {
		t.Fatalf("expected re-enabled with future next_run_at, got %+v", reenabled)
	}

	// Delete removes task and returns ErrNotFound on subsequent Get.
	if err := env.mgr.Delete(ctx, t2.ID); err != nil {
		t.Fatalf("Delete t2: %v", err)
	}
	if _, err := env.mgr.Get(ctx, t2.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound after Delete, got %v", err)
	}
	if got := env.mgr.CountEnabled(ctx); got != 1 {
		t.Fatalf("CountEnabled after delete: got %d, want 1", got)
	}
}

// ---------------------------------------------------------------------------
// 3. Real Scheduled Execution: RunNow, Policies, Ticker Wakeup, Audit & Bus
// ---------------------------------------------------------------------------

func TestRunNowDedicatedAndNewSessionPolicies(t *testing.T) {
	ctx := context.Background()

	var (
		mu      sync.Mutex
		prompts []string
	)
	env := newScheduleTestEnv(t, func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
		mu.Lock()
		if len(req.Messages) > 0 {
			prompts = append(prompts, req.Messages[len(req.Messages)-1].Content)
		}
		mu.Unlock()
		return []sdk.ChatChunk{{ContentDelta: "Report generated successfully.", FinishReason: "stop"}}, nil
	})

	var (
		busMu     sync.Mutex
		busEvents []session.BusEvent
	)
	unsub := env.bus.Subscribe("", func(evt session.BusEvent) {
		if evt.Type == schedule.BusEventScheduleUpdated {
			busMu.Lock()
			busEvents = append(busEvents, evt)
			busMu.Unlock()
		}
	})
	defer func() { _ = unsub() }()

	// A. Dedicated policy task: two runs reuse the exact same session titled "[定时] <name>".
	dedicatedTask, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:          "Hourly Digest",
		Kind:          schedule.KindCron,
		CronExpr:      "@hourly",
		Prompt:        "Produce hourly digest",
		TargetMode:    sdk.SessionModeChat,
		SessionPolicy: schedule.PolicyDedicated,
	})
	if err != nil {
		t.Fatalf("Create dedicatedTask: %v", err)
	}

	run1, err := env.mgr.RunNow(ctx, dedicatedTask.ID)
	if err != nil {
		t.Fatalf("RunNow #1: %v", err)
	}
	if run1.TriggerType != schedule.TriggerManual || run1.Status != schedule.RunStatusRunning {
		t.Fatalf("unexpected initial run1: %+v", run1)
	}

	waitForCondition(t, 5*time.Second, "dedicated run1 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, dedicatedTask.ID, 10)
		return err == nil && len(runs) == 1 && runs[0].Status == schedule.RunStatusCompleted
	})

	afterRun1, err := env.mgr.Get(ctx, dedicatedTask.ID)
	if err != nil {
		t.Fatalf("Get afterRun1: %v", err)
	}
	if afterRun1.RunCount != 1 || afterRun1.LastStatus != schedule.RunStatusCompleted || afterRun1.LastSessionID == "" {
		t.Fatalf("unexpected task state after run1: %+v", afterRun1)
	}
	firstSessionID := afterRun1.LastSessionID

	sess, err := env.store.GetSession(ctx, firstSessionID)
	if err != nil {
		t.Fatalf("GetSession dedicated: %v", err)
	}
	if sess.Title != "[定时] Hourly Digest" {
		t.Fatalf("unexpected dedicated session title: %q", sess.Title)
	}

	// Verify source channel recorded on session event is "channel:schedule".
	events, err := env.store.ListEvents(ctx, firstSessionID)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	foundScheduleUserMsg := false
	for _, ev := range events {
		if ev.EventType == sdk.EventUserMessage && ev.SourceChannel == schedule.SourceChannelSchedule {
			foundScheduleUserMsg = true
			break
		}
	}
	if !foundScheduleUserMsg {
		t.Fatalf("expected user_message event with source_channel=%q", schedule.SourceChannelSchedule)
	}

	// Second run on dedicated task must reuse firstSessionID.
	if _, err := env.mgr.RunNow(ctx, dedicatedTask.ID); err != nil {
		t.Fatalf("RunNow #2: %v", err)
	}
	waitForCondition(t, 5*time.Second, "dedicated run2 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, dedicatedTask.ID, 10)
		return err == nil && len(runs) == 2 && runs[0].Status == schedule.RunStatusCompleted && runs[1].Status == schedule.RunStatusCompleted
	})

	runsDedicated, err := env.mgr.ListRuns(ctx, dedicatedTask.ID, 10)
	if err != nil {
		t.Fatalf("ListRuns dedicated: %v", err)
	}
	if runsDedicated[0].SessionID != firstSessionID || runsDedicated[1].SessionID != firstSessionID {
		t.Fatalf("expected dedicated policy to reuse session %s, got %s and %s",
			firstSessionID, runsDedicated[0].SessionID, runsDedicated[1].SessionID)
	}
	if !strings.Contains(runsDedicated[0].Summary, "Report generated successfully.") {
		t.Fatalf("unexpected run summary: %q", runsDedicated[0].Summary)
	}

	// B. New-session policy task: two runs create two distinct sessions.
	newSessTask, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:          "Fresh Audit",
		Kind:          schedule.KindInterval,
		IntervalSec:   60,
		Prompt:        "Run fresh audit",
		TargetMode:    sdk.SessionModeTask,
		WorkspaceID:   env.ws.ID,
		SessionPolicy: schedule.PolicyNewSession,
	})
	if err != nil {
		t.Fatalf("Create newSessTask: %v", err)
	}
	if _, err := env.mgr.RunNow(ctx, newSessTask.ID); err != nil {
		t.Fatalf("RunNow new_session #1: %v", err)
	}
	waitForCondition(t, 5*time.Second, "new_session run1 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, newSessTask.ID, 10)
		return err == nil && len(runs) == 1 && runs[0].Status == schedule.RunStatusCompleted
	})
	if _, err := env.mgr.RunNow(ctx, newSessTask.ID); err != nil {
		t.Fatalf("RunNow new_session #2: %v", err)
	}
	waitForCondition(t, 5*time.Second, "new_session run2 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, newSessTask.ID, 10)
		return err == nil && len(runs) == 2 && runs[0].Status == schedule.RunStatusCompleted && runs[1].Status == schedule.RunStatusCompleted
	})

	runsNewSess, err := env.mgr.ListRuns(ctx, newSessTask.ID, 10)
	if err != nil {
		t.Fatalf("ListRuns new_session: %v", err)
	}
	if runsNewSess[0].SessionID == "" || runsNewSess[1].SessionID == "" || runsNewSess[0].SessionID == runsNewSess[1].SessionID {
		t.Fatalf("expected distinct sessions for new_session policy, got %q and %q",
			runsNewSess[0].SessionID, runsNewSess[1].SessionID)
	}

	// C. Verify BusEventScheduleUpdated and AuditSink recorded run completions.
	busMu.Lock()
	var sawRunStarted, sawRunFinished bool
	for _, ev := range busEvents {
		if payload, ok := ev.Payload.(schedule.ScheduleUpdatedPayload); ok {
			if payload.Action == "run_started" {
				sawRunStarted = true
			}
			if payload.Action == "run_finished" {
				sawRunFinished = true
			}
		}
	}
	busMu.Unlock()
	if !sawRunStarted || !sawRunFinished {
		t.Fatalf("expected BusEventScheduleUpdated run_started=%v run_finished=%v", sawRunStarted, sawRunFinished)
	}

	auditEvents := env.audit.Events()
	runAuditCount := 0
	for _, ev := range auditEvents {
		if ev.Action == "schedule.run" && ev.Decision == schedule.RunStatusCompleted {
			runAuditCount++
		}
	}
	if runAuditCount < 4 {
		t.Fatalf("expected at least 4 schedule.run audit events, got %d", runAuditCount)
	}
}

func TestExistingPolicyAndFallback(t *testing.T) {
	ctx := context.Background()
	env := newScheduleTestEnv(t, nil)

	existingSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Existing Thread",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	task, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:          "Post Into Thread",
		Kind:          schedule.KindCron,
		CronExpr:      "@daily",
		Prompt:        "Daily ping",
		TargetMode:    sdk.SessionModeChat,
		SessionPolicy: schedule.PolicyExisting,
		SessionID:     existingSess.ID,
	})
	if err != nil {
		t.Fatalf("Create existing-policy task: %v", err)
	}

	// Run #1 uses existingSess.ID.
	if _, err := env.mgr.RunNow(ctx, task.ID); err != nil {
		t.Fatalf("RunNow existing #1: %v", err)
	}
	waitForCondition(t, 5*time.Second, "existing run1 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, task.ID, 10)
		return err == nil && len(runs) == 1 && runs[0].Status == schedule.RunStatusCompleted
	})
	runs, _ := env.mgr.ListRuns(ctx, task.ID, 10)
	if runs[0].SessionID != existingSess.ID {
		t.Fatalf("expected existing session %s, got %s", existingSess.ID, runs[0].SessionID)
	}

	// Delete the target session and run again -> falls back cleanly to a new session.
	if err := env.store.DeleteSession(ctx, existingSess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := env.mgr.RunNow(ctx, task.ID); err != nil {
		t.Fatalf("RunNow existing fallback #2: %v", err)
	}
	waitForCondition(t, 5*time.Second, "existing fallback run2 completion", func() bool {
		runs, err := env.mgr.ListRuns(ctx, task.ID, 10)
		return err == nil && len(runs) == 2 && runs[0].Status == schedule.RunStatusCompleted
	})
	runs, _ = env.mgr.ListRuns(ctx, task.ID, 10)
	if runs[0].SessionID == "" || runs[0].SessionID == existingSess.ID {
		t.Fatalf("expected fallback to new session ID, got %q", runs[0].SessionID)
	}
}

func TestTickerWakeupAndOnceAutoDisable(t *testing.T) {
	ctx := context.Background()
	env := newScheduleTestEnv(t, func(_ context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
		return []sdk.ChatChunk{{ContentDelta: "one-shot done", FinishReason: "stop"}}, nil
	})

	env.mgr.Start(ctx)
	defer env.mgr.Stop()

	// Schedule a one-shot task ~120ms in the future; manager wakeup timer should fire it promptly.
	fireAt := time.Now().Add(120 * time.Millisecond).UnixMilli()
	onceTask, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:   "One-Shot Reminder",
		Kind:   schedule.KindOnce,
		RunAt:  fireAt,
		Prompt: "Remind user about demo",
	})
	if err != nil {
		t.Fatalf("Create onceTask: %v", err)
	}

	waitForCondition(t, 5*time.Second, "once task ticker execution and auto-disable", func() bool {
		got, err := env.mgr.Get(ctx, onceTask.ID)
		return err == nil && got.RunCount == 1 && !got.Enabled && got.NextRunAt == 0 && got.LastStatus == schedule.RunStatusCompleted
	})

	runs, err := env.mgr.ListRuns(ctx, onceTask.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 run for onceTask, got len=%d err=%v", len(runs), err)
	}
	if runs[0].TriggerType != schedule.TriggerSchedule || runs[0].Status != schedule.RunStatusCompleted {
		t.Fatalf("unexpected once run: %+v", runs[0])
	}
	if runs[0].Summary != "one-shot done" {
		t.Fatalf("unexpected once run summary: %q", runs[0].Summary)
	}
}

func TestRunFailureAndOverlapPrevention(t *testing.T) {
	ctx := context.Background()
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	env := newScheduleTestEnv(t, func(runCtx context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-gate:
			return nil, errors.New("upstream provider unavailable")
		case <-runCtx.Done():
			return nil, runCtx.Err()
		}
	})

	task, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:        "Slow Failing Job",
		Kind:        schedule.KindInterval,
		IntervalSec: 60,
		Prompt:      "Do work",
	})
	if err != nil {
		t.Fatalf("Create task: %v", err)
	}

	if _, err := env.mgr.RunNow(ctx, task.ID); err != nil {
		t.Fatalf("RunNow #1: %v", err)
	}

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for provider call to start")
	}

	// Second concurrent RunNow for the same task must be rejected.
	if _, err := env.mgr.RunNow(ctx, task.ID); !errors.Is(err, schedule.ErrTaskAlreadyRunning) {
		t.Fatalf("expected ErrTaskAlreadyRunning for overlapping run, got %v", err)
	}

	// Release provider to return error.
	close(gate)

	waitForCondition(t, 5*time.Second, "failed run persistence", func() bool {
		got, err := env.mgr.Get(ctx, task.ID)
		return err == nil && got.RunCount == 1 && got.LastStatus == schedule.RunStatusFailed
	})

	got, _ := env.mgr.Get(ctx, task.ID)
	if !strings.Contains(got.LastError, "upstream provider unavailable") {
		t.Fatalf("expected provider error stored in LastError, got %q", got.LastError)
	}
	runs, _ := env.mgr.ListRuns(ctx, task.ID, 5)
	if len(runs) != 1 || runs[0].Status != schedule.RunStatusFailed {
		t.Fatalf("unexpected failed run row: %+v", runs)
	}
}

// ---------------------------------------------------------------------------
// 4. Built-in Agent Tools Tests
// ---------------------------------------------------------------------------

func TestScheduleToolsRegistrationAndExecution(t *testing.T) {
	ctx := context.Background()
	env := newScheduleTestEnv(t, nil)

	reg := tools.NewRegistry()
	dispose := schedule.RegisterTools(reg, env.mgr)

	// Verify metadata registered under Schedule Runtime (builtin, core, global).
	descs := reg.ListDescriptors("global", "")
	found := make(map[string]sdk.ToolMetadata)
	for _, d := range descs {
		found[d.Name] = d
	}
	for _, name := range []string{
		schedule.ToolNameScheduleCreate,
		schedule.ToolNameScheduleList,
		schedule.ToolNameScheduleUpdate,
		schedule.ToolNameScheduleDelete,
	} {
		meta, ok := found[name]
		if !ok {
			t.Fatalf("tool %q not registered", name)
		}
		if meta.Category != "builtin" || meta.SourceID != "core" || meta.SourceName != "Schedule Runtime" || meta.Scope != "global" {
			t.Fatalf("unexpected tool metadata for %q: %+v", name, meta)
		}
		if !meta.AllowedInChat {
			t.Fatalf("expected tool %q to be AllowedInChat", name)
		}
	}

	createTool, _ := reg.Get(schedule.ToolNameScheduleCreate)
	listTool, _ := reg.Get(schedule.ToolNameScheduleList)
	updateTool, _ := reg.Get(schedule.ToolNameScheduleUpdate)
	deleteTool, _ := reg.Get(schedule.ToolNameScheduleDelete)

	// 1. schedule_create in Task mode defaults target_mode=task and workspace_id=execCtx.Workspace.ID.
	taskExecCtx := sdk.ToolExecContext{
		SessionID: "sess-origin-1",
		Mode:      sdk.SessionModeTask,
		Workspace: env.ws,
	}
	createArgs := json.RawMessage(`{
		"name": "Nightly Tests",
		"kind": "cron",
		"cron_expr": "0 2 * * *",
		"prompt": "Run full test suite"
	}`)

	risk, summary, err := createTool.EvaluateRisk(ctx, taskExecCtx, createArgs)
	if err != nil {
		t.Fatalf("schedule_create EvaluateRisk: %v", err)
	}
	if risk != sdk.RiskL2Session {
		t.Fatalf("schedule_create risk: got %q, want %q", risk, sdk.RiskL2Session)
	}
	if len(summary) == 0 || !strings.Contains(string(summary), "Nightly Tests") {
		t.Fatalf("unexpected schedule_create summary: %s", string(summary))
	}

	// Malformed create args rejected during EvaluateRisk.
	if _, _, err := createTool.EvaluateRisk(ctx, taskExecCtx, json.RawMessage(`{"name":"Bad","kind":"cron","cron_expr":"invalid","prompt":"x"}`)); err == nil {
		t.Fatalf("expected EvaluateRisk error for invalid cron")
	}

	createRes, err := createTool.Execute(ctx, taskExecCtx, createArgs)
	if err != nil || createRes.IsError {
		t.Fatalf("schedule_create Execute failed: err=%v res=%+v", err, createRes)
	}
	var createPayload struct {
		Status string        `json:"status"`
		Task   schedule.Task `json:"task"`
	}
	if err := json.Unmarshal([]byte(createRes.Content), &createPayload); err != nil {
		t.Fatalf("unmarshal schedule_create result: %v", err)
	}
	created := createPayload.Task
	if created.CreatedBy != schedule.CreatedByAgent || created.SourceSessionID != "sess-origin-1" {
		t.Fatalf("unexpected provenance: created_by=%q source_session_id=%q", created.CreatedBy, created.SourceSessionID)
	}
	if created.TargetMode != sdk.SessionModeTask || created.WorkspaceID != env.ws.ID {
		t.Fatalf("expected Task mode defaulted from execCtx, got mode=%q ws=%q", created.TargetMode, created.WorkspaceID)
	}

	// 2. schedule_list (L1 Auto).
	listRisk, _, err := listTool.EvaluateRisk(ctx, taskExecCtx, nil)
	if err != nil || listRisk != sdk.RiskL1Auto {
		t.Fatalf("schedule_list EvaluateRisk: got (%q, %v), want L1", listRisk, err)
	}
	listRes, err := listTool.Execute(ctx, taskExecCtx, json.RawMessage(`{"enabled_only": true}`))
	if err != nil || listRes.IsError {
		t.Fatalf("schedule_list Execute: err=%v res=%+v", err, listRes)
	}
	var listPayload struct {
		Count int             `json:"count"`
		Tasks []schedule.Task `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(listRes.Content), &listPayload); err != nil {
		t.Fatalf("unmarshal schedule_list result: %v", err)
	}
	if listPayload.Count != 1 || listPayload.Tasks[0].ID != created.ID {
		t.Fatalf("unexpected schedule_list payload: %+v", listPayload)
	}

	// 3. schedule_update (L2 Session).
	updateArgs, _ := json.Marshal(map[string]any{
		"id":        created.ID,
		"name":      "Nightly Go Tests",
		"cron_expr": "30 2 * * *",
		"enabled":   false,
	})
	updateRisk, updateSummary, err := updateTool.EvaluateRisk(ctx, taskExecCtx, updateArgs)
	if err != nil || updateRisk != sdk.RiskL2Session || !strings.Contains(string(updateSummary), created.ID) {
		t.Fatalf("schedule_update EvaluateRisk: risk=%q summary=%s err=%v", updateRisk, string(updateSummary), err)
	}
	updateRes, err := updateTool.Execute(ctx, taskExecCtx, updateArgs)
	if err != nil || updateRes.IsError {
		t.Fatalf("schedule_update Execute: err=%v res=%+v", err, updateRes)
	}
	refreshed, err := env.mgr.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get after schedule_update: %v", err)
	}
	if refreshed.Name != "Nightly Go Tests" || refreshed.CronExpr != "30 2 * * *" || refreshed.Enabled {
		t.Fatalf("unexpected task after schedule_update: %+v", refreshed)
	}

	// Verify enabled_only filter excludes disabled task.
	listDisabledRes, err := listTool.Execute(ctx, taskExecCtx, json.RawMessage(`{"enabled_only": true}`))
	if err != nil || listDisabledRes.IsError {
		t.Fatalf("schedule_list enabled_only: err=%v res=%+v", err, listDisabledRes)
	}
	if err := json.Unmarshal([]byte(listDisabledRes.Content), &listPayload); err != nil {
		t.Fatalf("unmarshal listDisabledRes: %v", err)
	}
	if listPayload.Count != 0 {
		t.Fatalf("expected 0 enabled tasks, got %d", listPayload.Count)
	}

	// 4. schedule_delete (L2 Session).
	deleteArgs, _ := json.Marshal(map[string]any{"id": created.ID})
	delRisk, delSummary, err := deleteTool.EvaluateRisk(ctx, taskExecCtx, deleteArgs)
	if err != nil || delRisk != sdk.RiskL2Session || !strings.Contains(string(delSummary), "Nightly Go Tests") {
		t.Fatalf("schedule_delete EvaluateRisk: risk=%q summary=%s err=%v", delRisk, string(delSummary), err)
	}
	delRes, err := deleteTool.Execute(ctx, taskExecCtx, deleteArgs)
	if err != nil || delRes.IsError {
		t.Fatalf("schedule_delete Execute: err=%v res=%+v", err, delRes)
	}
	if _, err := env.mgr.Get(ctx, created.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected task deleted, got %v", err)
	}

	// 5. Dispose cleanly removes all 4 tools.
	if err := dispose(); err != nil {
		t.Fatalf("dispose tools: %v", err)
	}
	if _, ok := reg.Get(schedule.ToolNameScheduleCreate); ok {
		t.Fatalf("expected schedule_create unregistered after dispose")
	}
}

func TestStopCancelsInFlightRunCleanly(t *testing.T) {
	ctx := context.Background()
	started := make(chan struct{}, 1)

	env := newScheduleTestEnv(t, func(runCtx context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-runCtx.Done()
		return nil, runCtx.Err()
	})

	env.mgr.Start(ctx)
	task, err := env.mgr.Create(ctx, schedule.CreateTaskInput{
		Name:        "Cancellable Job",
		Kind:        schedule.KindInterval,
		IntervalSec: 60,
		Prompt:      "Long task",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if _, err := env.mgr.RunNow(ctx, task.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for in-flight run to start")
	}

	// Stop must cancel the in-flight run, wait for goroutine exit, and persist terminal failed state.
	env.mgr.Stop()

	runs, err := env.mgr.ListRuns(ctx, task.ID, 5)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns after Stop: len=%d err=%v", len(runs), err)
	}
	if runs[0].Status != schedule.RunStatusFailed || runs[0].FinishedAt == 0 {
		t.Fatalf("expected run marked failed with finished_at after Stop, got %+v", runs[0])
	}
}

type fakeRiskTool struct {
	name string
	risk sdk.RiskLevel
	mu   sync.Mutex
	runs int
}

func (f *fakeRiskTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        f.name,
		Description: "Fake tool for schedule approval policy tests",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`),
	}
}

func (f *fakeRiskTool) AllowedInChat() bool { return true }

func (f *fakeRiskTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, args json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return f.risk, args, nil
}

func (f *fakeRiskTool) Execute(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.ToolResult, error) {
	f.mu.Lock()
	f.runs++
	f.mu.Unlock()
	return sdk.ToolResult{ToolName: f.name, Content: "executed:" + f.name}, nil
}

func (f *fakeRiskTool) RunCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs
}

func TestScheduleIndependentApprovalPolicies(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	wsDir := filepath.Join(tmpDir, "ws")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatalf("mkdir ws: %v", err)
	}

	db, err := storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	cfgMgr := config.NewManager(config.Options{LocalPath: filepath.Join(dataDir, "config.json")})
	if _, err := cfgMgr.Load(ctx); err != nil {
		t.Fatalf("load config: %v", err)
	}
	wsMgr := workspace.NewManager(db)
	ws, err := wsMgr.Create(ctx, "Approval Policy WS", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}

	bus := session.NewEventBus()
	store := session.NewStore(db, wsMgr, bus)
	audit := &spyAuditSink{}
	approvalMgr := approval.NewManager(db, cfgMgr, audit, nil)
	toolReg := tools.NewRegistry()

	l3Tool := &fakeRiskTool{name: "danger_exec", risk: sdk.RiskL3Always}
	toolReg.Register(l3Tool)

	var mu sync.Mutex
	calledForSession := map[string]int{}
	prov := &fakeModelProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			calledForSession[req.SessionID]++
			turn := calledForSession[req.SessionID]
			mu.Unlock()

			if turn == 1 {
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{{
						ID:        "tc-1",
						Name:      "danger_exec",
						Arguments: json.RawMessage(`{"command":"rm -rf tmp"}`),
					}},
					FinishReason: "tool_calls",
				}}, nil
			}
			// Echo last tool result in final assistant reply so assertions can inspect it.
			lastToolOut := ""
			for i := len(req.Messages) - 1; i >= 0; i-- {
				if req.Messages[i].Role == "tool" {
					lastToolOut = req.Messages[i].Content
					break
				}
			}
			return []sdk.ChatChunk{{ContentDelta: "done:" + lastToolOut, FinishReason: "stop"}}, nil
		},
	}

	scheduler := session.NewScheduler(session.SchedulerDeps{
		DB:          db,
		Store:       store,
		CfgMgr:      cfgMgr,
		WsMgr:       wsMgr,
		ToolReg:     toolReg,
		ApprovalMgr: approvalMgr,
		Bus:         bus,
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return prov, "mock-model", nil
		},
	})
	mgr := schedule.NewManager(db, scheduler, bus, audit)
	defer mgr.Stop()

	// 1. Default policy is allow_all: running on an existing interactive session whose own policy is "default"
	//    must auto-execute the L3 tool without pausing AND must NOT mutate the interactive session's policy.
	interactiveSess, err := store.CreateSession(ctx, session.CreateSessionInput{
		Mode:           sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		Title:          "Interactive Default Session",
		ApprovalPolicy: sdk.SessionApprovalDefault,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	taskAllowAll, err := mgr.Create(ctx, schedule.CreateTaskInput{
		Name:          "Nightly Full Auto",
		Kind:          schedule.KindCron,
		CronExpr:      "0 3 * * *",
		Prompt:        "Run nightly maintenance",
		TargetMode:    sdk.SessionModeTask,
		WorkspaceID:   ws.ID,
		SessionPolicy: schedule.PolicyExisting,
		SessionID:     interactiveSess.ID,
	})
	if err != nil {
		t.Fatalf("Create allow_all task: %v", err)
	}
	if taskAllowAll.ApprovalPolicy != schedule.ApprovalPolicyAllowAll {
		t.Fatalf("expected default approval_policy=%q, got %q", schedule.ApprovalPolicyAllowAll, taskAllowAll.ApprovalPolicy)
	}

	if _, err := mgr.RunNow(ctx, taskAllowAll.ID); err != nil {
		t.Fatalf("RunNow allow_all: %v", err)
	}
	waitForCondition(t, 5*time.Second, "allow_all run completed", func() bool {
		runs, err := mgr.ListRuns(ctx, taskAllowAll.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].Status == schedule.RunStatusCompleted
	})
	runsAllow, _ := mgr.ListRuns(ctx, taskAllowAll.ID, 5)
	if !strings.Contains(runsAllow[0].Summary, "done:executed:danger_exec") {
		t.Fatalf("expected allow_all to execute L3 tool, got summary=%q", runsAllow[0].Summary)
	}
	if l3Tool.RunCount() != 1 {
		t.Fatalf("expected danger_exec run count 1, got %d", l3Tool.RunCount())
	}
	reloadedSess, err := store.GetSession(ctx, interactiveSess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if reloadedSess.ApprovalPolicy != sdk.SessionApprovalDefault {
		t.Fatalf("interactive session approval_policy should remain %q, got %q", sdk.SessionApprovalDefault, reloadedSess.ApprovalPolicy)
	}

	// 2. smart_deny: L3 tool must be denied immediately without creating a pending approval ticket.
	taskSmartDeny, err := mgr.Create(ctx, schedule.CreateTaskInput{
		Name:           "Nightly Safe Auto",
		Kind:           schedule.KindCron,
		CronExpr:       "0 4 * * *",
		Prompt:         "Check status safely",
		TargetMode:     sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		ApprovalPolicy: schedule.ApprovalPolicySmartDeny,
	})
	if err != nil {
		t.Fatalf("Create smart_deny task: %v", err)
	}
	if _, err := mgr.RunNow(ctx, taskSmartDeny.ID); err != nil {
		t.Fatalf("RunNow smart_deny: %v", err)
	}
	waitForCondition(t, 5*time.Second, "smart_deny run completed", func() bool {
		runs, err := mgr.ListRuns(ctx, taskSmartDeny.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].Status == schedule.RunStatusCompleted
	})
	runsSmart, _ := mgr.ListRuns(ctx, taskSmartDeny.ID, 5)
	if !strings.Contains(runsSmart[0].Summary, "smart_deny") {
		t.Fatalf("expected smart_deny error feedback in summary, got %q", runsSmart[0].Summary)
	}
	if l3Tool.RunCount() != 1 {
		t.Fatalf("expected smart_deny not to execute L3 tool, run count=%d", l3Tool.RunCount())
	}
	pendingSmart, err := approvalMgr.ListPending(ctx, runsSmart[0].SessionID)
	if err != nil || len(pendingSmart) != 0 {
		t.Fatalf("expected zero pending approvals under smart_deny, got %d (err=%v)", len(pendingSmart), err)
	}

	// 3. ask: explicitly configured manual approval pauses and creates a pending approval ticket.
	taskAsk, err := mgr.Create(ctx, schedule.CreateTaskInput{
		Name:           "Manual Approval Task",
		Kind:           schedule.KindCron,
		CronExpr:       "0 5 * * *",
		Prompt:         "Ask before danger",
		TargetMode:     sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		ApprovalPolicy: schedule.ApprovalPolicyAsk,
	})
	if err != nil {
		t.Fatalf("Create ask task: %v", err)
	}
	if _, err := mgr.RunNow(ctx, taskAsk.ID); err != nil {
		t.Fatalf("RunNow ask: %v", err)
	}
	waitForCondition(t, 5*time.Second, "ask run waiting approval", func() bool {
		runs, err := mgr.ListRuns(ctx, taskAsk.ID, 5)
		return err == nil && len(runs) == 1 && runs[0].FinishedAt > 0
	})
	runsAsk, _ := mgr.ListRuns(ctx, taskAsk.ID, 5)
	if !strings.Contains(runsAsk[0].Summary, "[等待审批]") {
		t.Fatalf("expected ask policy to pause for approval, got summary=%q", runsAsk[0].Summary)
	}
	pendingAsk, err := approvalMgr.ListPending(ctx, runsAsk[0].SessionID)
	if err != nil || len(pendingAsk) != 1 {
		t.Fatalf("expected 1 pending approval under ask policy, got %d (err=%v)", len(pendingAsk), err)
	}
}
