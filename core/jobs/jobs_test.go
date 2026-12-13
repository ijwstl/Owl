package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

// Compile-time check that *Manager satisfies tools.ShellJobPromoter.
var _ tools.ShellJobPromoter = (*Manager)(nil)

func newTestEnv(t *testing.T) (context.Context, context.CancelFunc, *storage.DB, *Manager, string) {
	t.Helper()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "owl_test.db")
	logsDir := filepath.Join(tmpDir, "logs")

	ctx := context.Background()
	db, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	logMgr, err := logging.NewManager(logging.Options{
		LogPath: filepath.Join(logsDir, "owl.log"),
		Level:   "debug",
	})
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = logMgr.Close() })

	appCtx, appCancel := context.WithCancel(context.Background())
	t.Cleanup(appCancel)

	mgr := NewManager(appCtx, db, logsDir, logMgr)
	return appCtx, appCancel, db, mgr, logsDir
}

func insertTestSession(t *testing.T, db *storage.DB, sessionID string) {
	t.Helper()
	now := time.Now().UnixMilli()
	_, err := db.Writer().ExecContext(context.Background(), `
		INSERT INTO sessions(id, mode, title, status, created_at, updated_at)
		VALUES (?, 'task', 'test-session', 'idle', ?, ?)
	`, sessionID, now, now)
	if err != nil {
		t.Fatalf("insert test session %s: %v", sessionID, err)
	}
}

func countBackgroundJobs(t *testing.T, db *storage.DB) int {
	t.Helper()
	var n int
	if err := db.Reader().QueryRowContext(context.Background(), `SELECT COUNT(1) FROM background_jobs`).Scan(&n); err != nil {
		t.Fatalf("count background_jobs: %v", err)
	}
	return n
}

func TestRunOrPromote_FastSyncCompletesWithoutJobRow(t *testing.T) {
	_, _, db, mgr, logsDir := newTestEnv(t)
	sessID := "sess-sync-1"
	insertTestSession(t, db, sessID)

	var cbCount atomic.Int32
	var streamCount atomic.Int32
	mgr.SetCallbackHandler(func(_ context.Context, _ JobCallback) {
		cbCount.Add(1)
	})
	mgr.SetLogStreamHandler(func(_, _, _ string) {
		streamCount.Add(1)
	})

	execCtx := sdk.ToolExecContext{
		SessionID: sessID,
		RunID:     "run-sync-1",
		Mode:      sdk.SessionModeTask,
	}

	// 1. Fast command exits 0.
	out, code, jobID, err := mgr.RunOrPromote(context.Background(), execCtx, `echo "hello owl sync"`, t.TempDir(), 2*time.Second, 10*time.Second)
	if err != nil {
		t.Fatalf("fast command error: %v", err)
	}
	if jobID != "" {
		t.Fatalf("expected empty jobID for fast command, got %q", jobID)
	}
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	if !strings.Contains(out, "hello owl sync") {
		t.Fatalf("expected output to contain hello owl sync, got %q", out)
	}
	if n := countBackgroundJobs(t, db); n != 0 {
		t.Fatalf("expected 0 background_jobs rows, got %d", n)
	}

	// 2. Fast command with non-zero exit code still completes synchronously without DB row.
	out2, code2, jobID2, err := mgr.RunOrPromote(context.Background(), execCtx, `echo "boom" >&2; exit 7`, t.TempDir(), 2*time.Second, 10*time.Second)
	if err != nil {
		t.Fatalf("fast failing command unexpected error: %v", err)
	}
	if jobID2 != "" {
		t.Fatalf("expected empty jobID, got %q", jobID2)
	}
	if code2 != 7 {
		t.Fatalf("expected exit code 7, got %d", code2)
	}
	if !strings.Contains(out2, "boom") {
		t.Fatalf("expected stderr captured, got %q", out2)
	}

	// 3. Context cancelled before syncWait kills process group and leaves no DB row.
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, _, jobID3, err := mgr.RunOrPromote(cancelCtx, execCtx, `sleep 20`, t.TempDir(), 2*time.Second, 10*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if jobID3 != "" {
		t.Fatalf("expected empty jobID on pre-promotion cancel, got %q", jobID3)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("pre-promotion cancel took too long: %s", time.Since(start))
	}

	if n := countBackgroundJobs(t, db); n != 0 {
		t.Fatalf("expected 0 background_jobs rows after all sync runs, got %d", n)
	}
	if cbCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for sync commands, got %d", cbCount.Load())
	}
	if streamCount.Load() != 0 {
		t.Fatalf("expected 0 log stream chunks for sync commands, got %d", streamCount.Load())
	}

	// Verify temporary log files were cleaned up cleanly.
	entries, err := os.ReadDir(filepath.Join(logsDir, "jobs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read jobs log dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 leftover log files after sync runs, got %d", len(entries))
	}
}

func TestRunOrPromote_SlowCommandPromotesStreamsAndCallsBack(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-promote-1"
	insertTestSession(t, db, sessID)

	cbCh := make(chan JobCallback, 2)
	var cbCount atomic.Int32
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbCount.Add(1)
		cbCh <- cb
	})

	var streamMu sync.Mutex
	var streamedJobIDs []string
	var streamedSessions []string
	var streamedBuf strings.Builder
	mgr.SetLogStreamHandler(func(jobID, sessionID, chunk string) {
		streamMu.Lock()
		streamedJobIDs = append(streamedJobIDs, jobID)
		streamedSessions = append(streamedSessions, sessionID)
		streamedBuf.WriteString(chunk)
		streamMu.Unlock()
	})

	execCtx := sdk.ToolExecContext{
		SessionID: sessID,
		RunID:     "run-promote-1",
		Mode:      sdk.SessionModeTask,
	}

	// Caller context will be cancelled right after promotion to prove the background watcher
	// is detached and bound to appCtx, not the tool call ctx.
	callCtx, callCancel := context.WithCancel(context.Background())

	start := time.Now()
	initialOut, exitCode, jobID, err := mgr.RunOrPromote(
		callCtx,
		execCtx,
		`echo "phase-1"; sleep 0.35; echo "phase-2"; echo "phase-3"`,
		t.TempDir(),
		120*time.Millisecond,
		10*time.Second,
	)
	callCancel() // Cancel caller context immediately after promotion.

	if err != nil {
		t.Fatalf("RunOrPromote failed: %v", err)
	}
	if jobID == "" {
		t.Fatalf("expected non-empty jobID on promotion")
	}
	if exitCode != 0 {
		t.Fatalf("expected exitCode 0 on promotion return, got %d", exitCode)
	}
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Fatalf("promotion should return promptly after syncWait, took %s", elapsed)
	}
	if !strings.Contains(initialOut, "phase-1") {
		t.Fatalf("expected initial output to include phase-1, got %q", initialOut)
	}

	// Verify DB row is running right after promotion.
	runningJob, err := mgr.Get(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Get promoted job: %v", err)
	}
	if runningJob.JobType != JobTypeShell || runningJob.PID <= 0 || runningJob.LogPath == "" {
		t.Fatalf("unexpected promoted job metadata: %+v", runningJob)
	}

	// Wait for completion callback.
	var cb JobCallback
	select {
	case cb = <-cbCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for JobCallback")
	}

	if cb.JobID != jobID {
		t.Fatalf("callback JobID mismatch: got %q want %q", cb.JobID, jobID)
	}
	if cb.SessionID != sessID || cb.RunID != "run-promote-1" {
		t.Fatalf("callback session/run mismatch: %+v", cb)
	}
	if cb.JobType != JobTypeShell {
		t.Fatalf("expected JobType shell, got %q", cb.JobType)
	}
	if cb.Status != StatusCompleted {
		t.Fatalf("expected Status completed, got %q (summary=%q)", cb.Status, cb.ResultSummary)
	}
	if cb.ExitCode == nil || *cb.ExitCode != 0 {
		t.Fatalf("expected ExitCode 0, got %v", cb.ExitCode)
	}
	if cb.DurationMs <= 0 {
		t.Fatalf("expected positive DurationMs, got %d", cb.DurationMs)
	}
	if cb.NotifyMode != NotifyModeWakeupAgent {
		t.Fatalf("expected NotifyMode wakeup_agent, got %q", cb.NotifyMode)
	}
	if !strings.Contains(cb.ResultSummary, "phase-2") || !strings.Contains(cb.ResultSummary, "phase-3") {
		t.Fatalf("expected ResultSummary to contain phase-2 and phase-3, got %q", cb.ResultSummary)
	}

	// Verify log file on disk has full output.
	logBytes, err := os.ReadFile(cb.LogPath)
	if err != nil {
		t.Fatalf("read job log file %s: %v", cb.LogPath, err)
	}
	logText := string(logBytes)
	for _, want := range []string{"phase-1", "phase-2", "phase-3"} {
		if !strings.Contains(logText, want) {
			t.Fatalf("expected log file to contain %q, got %q", want, logText)
		}
	}

	// Verify ReadLogTail returns the tail output.
	tail, err := mgr.ReadLogTail(context.Background(), jobID, 4096)
	if err != nil {
		t.Fatalf("ReadLogTail: %v", err)
	}
	if !strings.Contains(tail, "phase-3") {
		t.Fatalf("expected ReadLogTail to contain phase-3, got %q", tail)
	}

	// Verify LogStreamHandler streamed chunks with correct jobID & sessionID.
	streamMu.Lock()
	streamed := streamedBuf.String()
	nChunks := len(streamedJobIDs)
	for i := range streamedJobIDs {
		if streamedJobIDs[i] != jobID || streamedSessions[i] != sessID {
			t.Fatalf("unexpected stream metadata at %d: job=%q sess=%q", i, streamedJobIDs[i], streamedSessions[i])
		}
	}
	streamMu.Unlock()

	if nChunks == 0 {
		t.Fatal("expected at least 1 streamed log chunk")
	}
	for _, want := range []string{"phase-1", "phase-2", "phase-3"} {
		if !strings.Contains(streamed, want) {
			t.Fatalf("expected streamed log to contain %q, got %q", want, streamed)
		}
	}

	// Ensure callback fired exactly once.
	time.Sleep(100 * time.Millisecond)
	if cbCount.Load() != 1 {
		t.Fatalf("expected exactly 1 callback, got %d", cbCount.Load())
	}
}

func TestRunOrPromote_NonZeroExitAndBounded4KBSummary(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-tail-cap"
	insertTestSession(t, db, sessID)

	cbCh := make(chan JobCallback, 1)
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbCh <- cb
	})

	// Emit > 8KB of output across > syncWait, then print a final marker and exit 42.
	cmd := `i=0; while [ $i -lt 250 ]; do echo "line-$i-0123456789abcdefghijklmnopqrstuvwxyz"; i=$((i+1)); done; sleep 0.25; echo "FINAL_ERROR_MARKER" >&2; exit 42`
	_, _, jobID, err := mgr.RunOrPromote(
		context.Background(),
		sdk.ToolExecContext{SessionID: sessID, RunID: "run-fail"},
		cmd,
		t.TempDir(),
		80*time.Millisecond,
		10*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote: %v", err)
	}
	if jobID == "" {
		t.Fatal("expected promotion")
	}

	var cb JobCallback
	select {
	case cb = <-cbCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for failed job callback")
	}

	if cb.Status != StatusFailed {
		t.Fatalf("expected status failed, got %q", cb.Status)
	}
	if cb.ExitCode == nil || *cb.ExitCode != 42 {
		t.Fatalf("expected exit code 42, got %v", cb.ExitCode)
	}
	if len(cb.ResultSummary) > defaultSummaryTailLen {
		t.Fatalf("expected ResultSummary <= %d bytes, got %d", defaultSummaryTailLen, len(cb.ResultSummary))
	}
	if !strings.Contains(cb.ResultSummary, "FINAL_ERROR_MARKER") {
		t.Fatalf("expected ResultSummary to contain FINAL_ERROR_MARKER, got %q", cb.ResultSummary)
	}

	// Full log file on disk should retain > 8KB.
	info, err := os.Stat(cb.LogPath)
	if err != nil {
		t.Fatalf("stat log file: %v", err)
	}
	if info.Size() <= defaultSummaryTailLen {
		t.Fatalf("expected full log file > %d bytes, got %d", defaultSummaryTailLen, info.Size())
	}

	// ReadLogTail respects custom maxBytes cap.
	shortTail, err := mgr.ReadLogTail(context.Background(), jobID, 64)
	if err != nil {
		t.Fatalf("ReadLogTail(64): %v", err)
	}
	if len(shortTail) > 64 {
		t.Fatalf("expected ReadLogTail(64) <= 64 bytes, got %d", len(shortTail))
	}
	if !strings.Contains(shortTail, "FINAL_ERROR_MARKER") {
		t.Fatalf("expected short tail to contain FINAL_ERROR_MARKER, got %q", shortTail)
	}
}

func TestRunOrPromote_MaxTimeoutKillsPromotedJob(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-timeout"
	insertTestSession(t, db, sessID)

	cbCh := make(chan JobCallback, 1)
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbCh <- cb
	})

	_, _, jobID, err := mgr.RunOrPromote(
		context.Background(),
		sdk.ToolExecContext{SessionID: sessID},
		`echo "ticking"; sleep 15`,
		t.TempDir(),
		80*time.Millisecond,
		320*time.Millisecond,
	)
	if err != nil {
		t.Fatalf("RunOrPromote: %v", err)
	}
	if jobID == "" {
		t.Fatal("expected promotion before maxTimeout")
	}

	jobBefore, err := mgr.Get(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	var cb JobCallback
	select {
	case cb = <-cbCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for timeout callback")
	}

	if cb.Status != StatusFailed {
		t.Fatalf("expected status failed on timeout, got %q", cb.Status)
	}
	if !strings.Contains(cb.ResultSummary, "timed out") {
		t.Fatalf("expected timeout notice in ResultSummary, got %q", cb.ResultSummary)
	}
	if isProcessAlive(jobBefore.PID) {
		t.Fatalf("expected timed-out process PID %d to be terminated", jobBefore.PID)
	}
}

func TestKill_TerminatesShellProcessGroupAndCancels(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-kill-1"
	insertTestSession(t, db, sessID)

	cbCh := make(chan JobCallback, 2)
	var cbCount atomic.Int32
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbCount.Add(1)
		cbCh <- cb
	})

	// Spawn a child sleep inside the shell so we verify the entire process group is killed.
	_, _, jobID, err := mgr.RunOrPromote(
		context.Background(),
		sdk.ToolExecContext{SessionID: sessID, RunID: "run-kill-1"},
		`echo "running-long"; sleep 30; echo "should-not-run"`,
		t.TempDir(),
		80*time.Millisecond,
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote: %v", err)
	}
	if jobID == "" {
		t.Fatal("expected promotion")
	}

	runningJob, err := mgr.Get(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Get running job: %v", err)
	}
	if !isProcessAlive(runningJob.PID) {
		t.Fatalf("expected shell process PID %d to be alive before Kill", runningJob.PID)
	}

	killStart := time.Now()
	if err := mgr.Kill(context.Background(), jobID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if elapsed := time.Since(killStart); elapsed > 2*time.Second {
		t.Fatalf("Kill took too long (%s); process group may not have been killed", elapsed)
	}

	if isProcessAlive(runningJob.PID) {
		t.Fatalf("expected process PID %d to be dead immediately after Kill", runningJob.PID)
	}

	afterJob, err := mgr.Get(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Get after Kill: %v", err)
	}
	if afterJob.Status != StatusCancelled {
		t.Fatalf("expected status cancelled, got %q", afterJob.Status)
	}
	if afterJob.FinishedAt == nil {
		t.Fatal("expected FinishedAt to be set after Kill")
	}

	var cb JobCallback
	select {
	case cb = <-cbCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancellation callback")
	}
	if cb.Status != StatusCancelled {
		t.Fatalf("expected callback status cancelled, got %q", cb.Status)
	}

	// Second Kill must be idempotent and must not double-fire callbacks.
	if err := mgr.Kill(context.Background(), jobID); err != nil {
		t.Fatalf("second Kill should be idempotent, got: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if cbCount.Load() != 1 {
		t.Fatalf("expected callback to fire exactly once, got %d", cbCount.Load())
	}

	// Killing a nonexistent job returns sdk.ErrNotFound.
	if err := mgr.Kill(context.Background(), "nonexistent-job"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound for nonexistent job, got %v", err)
	}
}

func TestSetNotifyMode_ReflectedInCallback(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-notify"
	insertTestSession(t, db, sessID)

	cbCh := make(chan JobCallback, 1)
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbCh <- cb
	})

	_, _, jobID, err := mgr.RunOrPromote(
		context.Background(),
		sdk.ToolExecContext{SessionID: sessID},
		`echo "quiet-job"; sleep 0.35; echo "done"`,
		t.TempDir(),
		80*time.Millisecond,
		10*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote: %v", err)
	}
	if jobID == "" {
		t.Fatal("expected promotion")
	}

	if err := mgr.SetNotifyMode(context.Background(), jobID, "invalid_mode"); err == nil {
		t.Fatal("expected error for invalid notify_mode")
	}
	if err := mgr.SetNotifyMode(context.Background(), "missing-job", NotifyModeNotifyOnly); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound, got %v", err)
	}

	if err := mgr.SetNotifyMode(context.Background(), jobID, NotifyModeNotifyOnly); err != nil {
		t.Fatalf("SetNotifyMode: %v", err)
	}

	var cb JobCallback
	select {
	case cb = <-cbCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for callback")
	}

	if cb.NotifyMode != NotifyModeNotifyOnly {
		t.Fatalf("expected callback NotifyMode %q, got %q", NotifyModeNotifyOnly, cb.NotifyMode)
	}
	if cb.Status != StatusCompleted {
		t.Fatalf("expected completed, got %q", cb.Status)
	}
}

func TestGenericAsyncJob_RegisterCompleteAndExactlyOnceCallback(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-async-1"
	insertTestSession(t, db, sessID)

	var cbCount atomic.Int32
	var lastCB JobCallback
	var cbMu sync.Mutex
	mgr.SetCallbackHandler(func(_ context.Context, cb JobCallback) {
		cbMu.Lock()
		lastCB = cb
		cbMu.Unlock()
		cbCount.Add(1)
	})

	var cancelled atomic.Bool
	job, err := mgr.RegisterAsyncJob(
		context.Background(),
		sessID,
		"run-sub-1",
		JobTypeSubagent,
		"research codebase architecture",
		NotifyModeWakeupAgent,
		func() { cancelled.Store(true) },
	)
	if err != nil {
		t.Fatalf("RegisterAsyncJob: %v", err)
	}
	if job.Status != StatusRunning || job.JobType != JobTypeSubagent {
		t.Fatalf("unexpected registered job: %+v", job)
	}

	// Complete concurrently from multiple goroutines to verify atomic exactly-once firing.
	exitZero := 0
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = mgr.CompleteAsyncJob(context.Background(), job.ID, StatusCompleted, fmt.Sprintf("summary-%d", idx), &exitZero)
		}(i)
	}
	wg.Wait()

	if cbCount.Load() != 1 {
		t.Fatalf("expected callback count 1, got %d", cbCount.Load())
	}

	cbMu.Lock()
	cb := lastCB
	cbMu.Unlock()

	if cb.JobID != job.ID || cb.JobType != JobTypeSubagent || cb.Status != StatusCompleted {
		t.Fatalf("unexpected callback payload: %+v", cb)
	}
	if cb.ExitCode == nil || *cb.ExitCode != 0 {
		t.Fatalf("expected exit code 0, got %v", cb.ExitCode)
	}
	if cancelled.Load() {
		t.Fatal("cancelFn should not have been called on normal completion")
	}

	// Test Kill on a running async plugin job invokes cancelFn and prevents subsequent CompleteAsyncJob from double-firing.
	var pluginCancelled atomic.Bool
	pluginJob, err := mgr.RegisterAsyncJob(
		context.Background(),
		sessID,
		"run-plug-1",
		JobTypePlugin,
		"sync remote index",
		NotifyModeNotifyOnly,
		func() { pluginCancelled.Store(true) },
	)
	if err != nil {
		t.Fatalf("RegisterAsyncJob plugin: %v", err)
	}

	if err := mgr.Kill(context.Background(), pluginJob.ID); err != nil {
		t.Fatalf("Kill plugin job: %v", err)
	}
	if !pluginCancelled.Load() {
		t.Fatal("expected plugin cancelFn to be called on Kill")
	}
	if cbCount.Load() != 2 {
		t.Fatalf("expected callback count 2 after plugin Kill, got %d", cbCount.Load())
	}

	// Late CompleteAsyncJob after Kill must NOT overwrite cancelled or fire another callback.
	if err := mgr.CompleteAsyncJob(context.Background(), pluginJob.ID, StatusCompleted, "late finish", nil); err != nil {
		t.Fatalf("late CompleteAsyncJob should succeed as no-op, got: %v", err)
	}
	if cbCount.Load() != 2 {
		t.Fatalf("expected no duplicate callback after late CompleteAsyncJob, got %d", cbCount.Load())
	}
	gotPlugin, err := mgr.Get(context.Background(), pluginJob.ID)
	if err != nil {
		t.Fatalf("Get plugin job: %v", err)
	}
	if gotPlugin.Status != StatusCancelled {
		t.Fatalf("expected plugin job to remain cancelled, got %q", gotPlugin.Status)
	}
}

func TestCancelForSession_KillsOnlyTargetSession(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessA := "sess-cancel-A"
	sessB := "sess-cancel-B"
	insertTestSession(t, db, sessA)
	insertTestSession(t, db, sessB)

	var aCancelled, bCancelled atomic.Bool
	jobA1, err := mgr.RegisterAsyncJob(context.Background(), sessA, "r1", JobTypeSubagent, "A subagent", "", func() {
		aCancelled.Store(true)
	})
	if err != nil {
		t.Fatalf("RegisterAsyncJob A: %v", err)
	}
	_, _, jobA2, err := mgr.RunOrPromote(
		context.Background(),
		sdk.ToolExecContext{SessionID: sessA},
		`sleep 20`,
		t.TempDir(),
		60*time.Millisecond,
		20*time.Second,
	)
	if err != nil || jobA2 == "" {
		t.Fatalf("RunOrPromote A shell: jobID=%q err=%v", jobA2, err)
	}

	jobB, err := mgr.RegisterAsyncJob(context.Background(), sessB, "r2", JobTypeSubagent, "B subagent", "", func() {
		bCancelled.Store(true)
	})
	if err != nil {
		t.Fatalf("RegisterAsyncJob B: %v", err)
	}

	if err := mgr.CancelForSession(context.Background(), sessA); err != nil {
		t.Fatalf("CancelForSession: %v", err)
	}

	if !aCancelled.Load() {
		t.Fatal("expected sessA async job cancelFn to be called")
	}
	if bCancelled.Load() {
		t.Fatal("expected sessB job cancelFn NOT to be called")
	}

	gotA1, _ := mgr.Get(context.Background(), jobA1.ID)
	gotA2, _ := mgr.Get(context.Background(), jobA2)
	gotB, _ := mgr.Get(context.Background(), jobB.ID)

	if gotA1.Status != StatusCancelled || gotA2.Status != StatusCancelled {
		t.Fatalf("expected sessA jobs cancelled, got A1=%q A2=%q", gotA1.Status, gotA2.Status)
	}
	if gotB.Status != StatusRunning {
		t.Fatalf("expected sessB job still running, got %q", gotB.Status)
	}
}

func TestRecoverOrphans_MarksDeadShellAndStaleInProcessInterrupted(t *testing.T) {
	_, _, db, mgr, logsDir := newTestEnv(t)
	sessID := "sess-orphan"
	insertTestSession(t, db, sessID)

	// 1. Obtain a guaranteed-dead PID by starting and waiting for a trivial process.
	deadCmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := deadCmd.Run(); err != nil {
		t.Fatalf("run deadCmd: %v", err)
	}
	deadPID := deadCmd.Process.Pid

	// Write a simulated log file for the dead shell job.
	deadLogPath := filepath.Join(logsDir, "jobs", "job-dead-shell.log")
	if err := os.MkdirAll(filepath.Dir(deadLogPath), 0o700); err != nil {
		t.Fatalf("mkdir dead log dir: %v", err)
	}
	if err := os.WriteFile(deadLogPath, []byte("last output before crash\n"), 0o600); err != nil {
		t.Fatalf("write dead log file: %v", err)
	}

	// 2. Start a genuinely alive external process to simulate a surviving shell job.
	liveCmd := exec.Command("/bin/sh", "-c", "sleep 15")
	if err := liveCmd.Start(); err != nil {
		t.Fatalf("start liveCmd: %v", err)
	}
	livePID := liveCmd.Process.Pid
	t.Cleanup(func() {
		_ = liveCmd.Process.Kill()
		_ = liveCmd.Wait()
	})

	now := time.Now().UnixMilli()
	insertRow := func(id, jobType, status, desc string, pid int, logPath string) {
		t.Helper()
		_, err := db.Writer().ExecContext(context.Background(), `
			INSERT INTO background_jobs(id, session_id, run_id, job_type, status, description, pid, log_path, notify_mode, started_at)
			VALUES (?, ?, '', ?, ?, ?, ?, ?, 'wakeup_agent', ?)
		`, id, sessID, jobType, status, desc, pid, logPath, now)
		if err != nil {
			t.Fatalf("insert orphan test row %s: %v", id, err)
		}
	}

	insertRow("job-dead-shell", JobTypeShell, StatusRunning, "dead build", deadPID, deadLogPath)
	insertRow("job-stale-subagent", JobTypeSubagent, StatusRunning, "stale research", 0, "")
	insertRow("job-stale-plugin", JobTypePlugin, StatusRunning, "stale plugin sync", 0, "")
	insertRow("job-live-shell", JobTypeShell, StatusRunning, "still alive", livePID, "")
	insertRow("job-already-done", JobTypeShell, StatusCompleted, "already done", deadPID, "")

	recovered, err := mgr.RecoverOrphans(context.Background())
	if err != nil {
		t.Fatalf("RecoverOrphans: %v", err)
	}

	if len(recovered) != 3 {
		t.Fatalf("expected 3 recovered orphans, got %d: %+v", len(recovered), recovered)
	}

	recoveredIDs := map[string]sdk.BackgroundJob{}
	for _, j := range recovered {
		recoveredIDs[j.ID] = j
		if j.Status != StatusInterrupted {
			t.Fatalf("expected recovered job %s to have status interrupted, got %q", j.ID, j.Status)
		}
		if j.FinishedAt == nil {
			t.Fatalf("expected recovered job %s to have FinishedAt set", j.ID)
		}
	}

	for _, wantID := range []string{"job-dead-shell", "job-stale-subagent", "job-stale-plugin"} {
		if _, ok := recoveredIDs[wantID]; !ok {
			t.Fatalf("expected %s in recovered orphans", wantID)
		}
		persisted, err := mgr.Get(context.Background(), wantID)
		if err != nil {
			t.Fatalf("Get %s: %v", wantID, err)
		}
		if persisted.Status != StatusInterrupted {
			t.Fatalf("expected %s persisted as interrupted, got %q", wantID, persisted.Status)
		}
	}
	if !strings.Contains(recoveredIDs["job-dead-shell"].ResultSummary, "last output before crash") {
		t.Fatalf("expected dead shell summary to contain log tail, got %q", recoveredIDs["job-dead-shell"].ResultSummary)
	}

	livePersisted, err := mgr.Get(context.Background(), "job-live-shell")
	if err != nil {
		t.Fatalf("Get live shell: %v", err)
	}
	if livePersisted.Status != StatusRunning {
		t.Fatalf("expected live shell job to stay running, got %q", livePersisted.Status)
	}

	donePersisted, err := mgr.Get(context.Background(), "job-already-done")
	if err != nil {
		t.Fatalf("Get completed job: %v", err)
	}
	if donePersisted.Status != StatusCompleted {
		t.Fatalf("expected completed job unchanged, got %q", donePersisted.Status)
	}
}

func TestTools_JobStatusAndJobKillEndToEnd(t *testing.T) {
	_, _, db, mgr, _ := newTestEnv(t)
	sessID := "sess-tools-1"
	insertTestSession(t, db, sessID)

	statusTool := NewStatusTool(mgr)
	killTool := NewKillTool(mgr)

	if !statusTool.AllowedInChat() {
		t.Fatal("job_status must be AllowedInChat")
	}
	if !killTool.AllowedInChat() {
		t.Fatal("job_kill must be AllowedInChat")
	}
	if statusTool.Schema().Name != ToolNameJobStatus {
		t.Fatalf("unexpected status tool name: %q", statusTool.Schema().Name)
	}
	if killTool.Schema().Name != ToolNameJobKill {
		t.Fatalf("unexpected kill tool name: %q", killTool.Schema().Name)
	}

	execCtx := sdk.ToolExecContext{
		SessionID: sessID,
		RunID:     "run-tools-1",
		Mode:      sdk.SessionModeTask,
	}

	// EvaluateRisk for job_status is always L1.
	risk, _, err := statusTool.EvaluateRisk(context.Background(), execCtx, json.RawMessage(`{}`))
	if err != nil || risk != sdk.RiskL1Auto {
		t.Fatalf("expected job_status risk L1, got risk=%q err=%v", risk, err)
	}

	// Launch a promoted background shell job.
	_, _, jobID, err := mgr.RunOrPromote(
		context.Background(),
		execCtx,
		`echo "hello-from-bg-tool-test"; sleep 20`,
		t.TempDir(),
		80*time.Millisecond,
		20*time.Second,
	)
	if err != nil || jobID == "" {
		t.Fatalf("RunOrPromote: jobID=%q err=%v", jobID, err)
	}

	// 1. job_status without job_id lists jobs for execCtx.SessionID.
	listRes, err := statusTool.Execute(context.Background(), execCtx, json.RawMessage(`{}`))
	if err != nil || listRes.IsError {
		t.Fatalf("job_status list failed: res=%+v err=%v", listRes, err)
	}
	var listPayload struct {
		SessionID string              `json:"session_id"`
		Count     int                 `json:"count"`
		Jobs      []sdk.BackgroundJob `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(listRes.Content), &listPayload); err != nil {
		t.Fatalf("unmarshal list response: %v (raw=%s)", err, listRes.Content)
	}
	if listPayload.SessionID != sessID || listPayload.Count != 1 || listPayload.Jobs[0].ID != jobID {
		t.Fatalf("unexpected job_status list payload: %+v", listPayload)
	}

	// 2. job_status with job_id returns metadata + latest 4KB log tail.
	detailArgs, _ := json.Marshal(map[string]string{"job_id": jobID})
	detailRes, err := statusTool.Execute(context.Background(), execCtx, detailArgs)
	if err != nil || detailRes.IsError {
		t.Fatalf("job_status detail failed: res=%+v err=%v", detailRes, err)
	}
	var detailPayload struct {
		Job        sdk.BackgroundJob `json:"job"`
		ElapsedSec int64             `json:"elapsed_sec"`
		LogTail    string            `json:"log_tail"`
	}
	if err := json.Unmarshal([]byte(detailRes.Content), &detailPayload); err != nil {
		t.Fatalf("unmarshal detail response: %v", err)
	}
	if detailPayload.Job.ID != jobID || detailPayload.Job.Status != StatusRunning {
		t.Fatalf("unexpected detail job: %+v", detailPayload.Job)
	}
	if !strings.Contains(detailPayload.LogTail, "hello-from-bg-tool-test") {
		t.Fatalf("expected log_tail to contain hello-from-bg-tool-test, got %q", detailPayload.LogTail)
	}

	// 3. job_kill EvaluateRisk returns L2 with structured summary.
	killRisk, summaryRaw, err := killTool.EvaluateRisk(context.Background(), execCtx, detailArgs)
	if err != nil {
		t.Fatalf("job_kill EvaluateRisk: %v", err)
	}
	if killRisk != sdk.RiskL2Session {
		t.Fatalf("expected RiskL2Session, got %q", killRisk)
	}
	var summary JobKillSummary
	if err := json.Unmarshal(summaryRaw, &summary); err != nil {
		t.Fatalf("unmarshal job_kill summary: %v", err)
	}
	if summary.JobID != jobID || summary.Status != StatusRunning || !strings.Contains(summary.Description, "hello-from-bg-tool-test") || summary.ElapsedSec < 0 {
		t.Fatalf("unexpected job_kill summary: %+v", summary)
	}

	// 4. job_kill Execute terminates the background job.
	killRes, err := killTool.Execute(context.Background(), execCtx, detailArgs)
	if err != nil || killRes.IsError {
		t.Fatalf("job_kill Execute failed: res=%+v err=%v", killRes, err)
	}
	var killPayload map[string]any
	if err := json.Unmarshal([]byte(killRes.Content), &killPayload); err != nil {
		t.Fatalf("unmarshal job_kill response: %v", err)
	}
	if killPayload["job_id"] != jobID || killPayload["status"] != StatusCancelled {
		t.Fatalf("unexpected job_kill response: %+v", killPayload)
	}

	// Verify DB reflects cancelled status.
	after, err := mgr.Get(context.Background(), jobID)
	if err != nil {
		t.Fatalf("Get after job_kill: %v", err)
	}
	if after.Status != StatusCancelled {
		t.Fatalf("expected cancelled after job_kill, got %q", after.Status)
	}

	// 5. Verify shell_exec integration with Manager as ShellJobPromoter.
	shellTool := tools.NewShellExecTool(nil, mgr)
	wsDir := t.TempDir()
	execCtx.Workspace = &sdk.Workspace{
		ID:   "ws-1",
		Name: "test",
		Paths: []sdk.WorkspacePath{
			{ID: "wp-1", WorkspaceID: "ws-1", Path: wsDir},
		},
	}
	shellArgs, _ := json.Marshal(map[string]any{
		"command": "echo 'via-shell-exec'",
		"cwd":     wsDir,
	})
	shellRes, err := shellTool.Execute(context.Background(), execCtx, shellArgs)
	if err != nil || shellRes.IsError {
		t.Fatalf("shell_exec via promoter failed: res=%+v err=%v", shellRes, err)
	}
	if shellRes.JobID != "" {
		t.Fatalf("expected fast shell_exec to finish synchronously, got jobID=%q", shellRes.JobID)
	}
	if !strings.Contains(shellRes.Content, "via-shell-exec") {
		t.Fatalf("expected shell_exec output via-shell-exec, got %q", shellRes.Content)
	}
}
