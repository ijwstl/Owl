package jobs

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

func seedTestSession(t *testing.T, mgr *Manager, sessionID string) {
	t.Helper()
	now := time.Now().UnixMilli()
	_, err := mgr.db.Writer().ExecContext(context.Background(), `
		INSERT INTO sessions(id, mode, title, status, created_at, updated_at)
		VALUES (?, 'task', 'promote-test', 'running', ?, ?)
	`, sessionID, now, now)
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func TestRunOrPromote_InteractiveCountdown_PromoteNow(t *testing.T) {
	appCtx, cancel, _, mgr, _ := newTestEnv(t)
	defer cancel()
	seedTestSession(t, mgr, "sess-promote-now")

	mgr.promoteCountdown = 600 * time.Millisecond
	mgr.minSyncForPrompt = 100 * time.Millisecond
	mgr.minSilentWait = 50 * time.Millisecond
	mgr.defaultExtend = 500 * time.Millisecond

	var (
		mu      sync.Mutex
		prompts []PromotePrompt
	)
	mgr.SetPromotePromptHandler(func(p PromotePrompt) {
		mu.Lock()
		prompts = append(prompts, p)
		mu.Unlock()
		if p.Active {
			go func(id string) {
				_ = mgr.DecidePromotion(id, PromoteActionPromoteNow, 0)
			}(p.JobID)
		}
	})

	start := time.Now()
	_, _, jobID, err := mgr.RunOrPromote(
		appCtx,
		sdk.ToolExecContext{SessionID: "sess-promote-now", RunID: "run-1"},
		"sleep 0.5 && echo done",
		"",
		800*time.Millisecond,
		5*time.Second,
	)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunOrPromote failed: %v", err)
	}
	if jobID == "" {
		t.Fatalf("expected immediate background promotion, got empty jobID")
	}
	if elapsed >= 700*time.Millisecond {
		t.Fatalf("expected promote_now to promote before full syncWait (800ms), took %s", elapsed)
	}
	_ = mgr.Kill(appCtx, jobID)

	mu.Lock()
	defer mu.Unlock()
	if len(prompts) < 2 || !prompts[0].Active || prompts[len(prompts)-1].Active {
		t.Fatalf("expected active=true then active=false prompt lifecycle, got %+v", prompts)
	}
}

func TestRunOrPromote_InteractiveCountdown_ExtendAndFinishSync(t *testing.T) {
	appCtx, cancel, _, mgr, _ := newTestEnv(t)
	defer cancel()
	seedTestSession(t, mgr, "sess-extend")

	mgr.promoteCountdown = 250 * time.Millisecond
	mgr.minSyncForPrompt = 100 * time.Millisecond
	mgr.minSilentWait = 50 * time.Millisecond
	mgr.defaultExtend = 800 * time.Millisecond

	extended := false
	mgr.SetPromotePromptHandler(func(p PromotePrompt) {
		if p.Active && !extended {
			extended = true
			go func(id string) {
				_ = mgr.DecidePromotion(id, PromoteActionExtend, 0)
			}(p.JobID)
		}
	})

	out, exitCode, jobID, err := mgr.RunOrPromote(
		appCtx,
		sdk.ToolExecContext{SessionID: "sess-extend", RunID: "run-2"},
		"sleep 0.45 && echo extended-ok",
		"",
		300*time.Millisecond,
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote failed: %v", err)
	}
	if jobID != "" {
		t.Fatalf("expected extended command to finish synchronously without promoting, got jobID=%s", jobID)
	}
	if exitCode != 0 || !strings.Contains(out, "extended-ok") {
		t.Fatalf("unexpected output/exit: code=%d out=%q", exitCode, out)
	}
}

func TestRunOrPromote_InteractiveCountdown_BlockWait(t *testing.T) {
	appCtx, cancel, _, mgr, _ := newTestEnv(t)
	defer cancel()
	seedTestSession(t, mgr, "sess-block")

	mgr.promoteCountdown = 250 * time.Millisecond
	mgr.minSyncForPrompt = 100 * time.Millisecond
	mgr.minSilentWait = 50 * time.Millisecond

	mgr.SetPromotePromptHandler(func(p PromotePrompt) {
		if p.Active {
			go func(id string) {
				_ = mgr.DecidePromotion(id, PromoteActionBlockWait, 0)
			}(p.JobID)
		}
	})

	out, exitCode, jobID, err := mgr.RunOrPromote(
		appCtx,
		sdk.ToolExecContext{SessionID: "sess-block", RunID: "run-3"},
		"sleep 0.5 && echo blocked-ok",
		"",
		300*time.Millisecond,
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote failed: %v", err)
	}
	if jobID != "" {
		t.Fatalf("expected block_wait to prevent promotion, got jobID=%s", jobID)
	}
	if exitCode != 0 || !strings.Contains(out, "blocked-ok") {
		t.Fatalf("unexpected output/exit: code=%d out=%q", exitCode, out)
	}
}

func TestRunOrPromote_InteractiveCountdown_TimeoutAutoPromotes(t *testing.T) {
	appCtx, cancel, _, mgr, _ := newTestEnv(t)
	defer cancel()
	seedTestSession(t, mgr, "sess-timeout")

	mgr.promoteCountdown = 150 * time.Millisecond
	mgr.minSyncForPrompt = 100 * time.Millisecond
	mgr.minSilentWait = 50 * time.Millisecond

	var (
		mu      sync.Mutex
		prompts []PromotePrompt
	)
	mgr.SetPromotePromptHandler(func(p PromotePrompt) {
		mu.Lock()
		prompts = append(prompts, p)
		mu.Unlock()
		// Deliberately make no choice so countdown expires and auto-promotes.
	})

	_, _, jobID, err := mgr.RunOrPromote(
		appCtx,
		sdk.ToolExecContext{SessionID: "sess-timeout", RunID: "run-4"},
		"sleep 1 && echo auto-bg",
		"",
		250*time.Millisecond,
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("RunOrPromote failed: %v", err)
	}
	if jobID == "" {
		t.Fatalf("expected auto-promotion after countdown expired, got empty jobID")
	}
	_ = mgr.Kill(appCtx, jobID)

	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 || !prompts[0].Active || prompts[1].Active {
		t.Fatalf("expected exact active=true then active=false prompt lifecycle, got %+v", prompts)
	}
}
