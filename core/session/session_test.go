package session_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

// scriptedProvider is a flexible, thread-safe mock sdk.ModelProvider for testing.
type scriptedProvider struct {
	id string
	fn func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error)
}

func (p *scriptedProvider) ID() string {
	if p.id == "" {
		return "mock-provider"
	}
	return p.id
}

func (p *scriptedProvider) ListModels(context.Context) ([]sdk.ModelMeta, error) {
	return []sdk.ModelMeta{{ID: "mock-model", ProviderID: p.ID(), Name: "Mock Model"}}, nil
}

func (p *scriptedProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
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

func (p *scriptedProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}

type testEnv struct {
	t           *testing.T
	tmpDir      string
	dataDir     string
	wsDir       string
	db          *storage.DB
	cfgMgr      *config.Manager
	logMgr      *logging.Manager
	wsMgr       *workspace.Manager
	ws          *sdk.Workspace
	toolReg     *tools.Registry
	hookPipe    *hook.Pipeline
	approvalMgr *approval.Manager
	jobMgr      *jobs.Manager
	memMgr      *memory.Manager
	promptComp  *memory.PromptComposer
	bus         *session.EventBus
	store       *session.Store
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	wsDir := filepath.Join(tmpDir, "workspace")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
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

	logMgr, err := logging.NewManager(logging.Options{
		LogPath: filepath.Join(dataDir, "logs", "owl.log"),
		Level:   "debug",
	})
	if err != nil {
		t.Fatalf("init logger: %v", err)
	}
	t.Cleanup(func() { _ = logMgr.Close() })

	wsMgr := workspace.NewManager(db)
	ws, err := wsMgr.Create(ctx, "OwlProject", "Test workspace", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	auditSink := storage.NewLocalAuditSink(db)
	hookPipe := hook.NewPipeline(hook.NewAuditLifecycleHook(auditSink))
	approvalMgr := approval.NewManager(db, cfgMgr, auditSink, nil)
	jobMgr := jobs.NewManager(ctx, db, filepath.Join(dataDir, "logs"), logMgr)

	toolReg := tools.NewRegistry()
	tools.RegisterBuiltinTools(toolReg, dataDir, cfgMgr, jobMgr)

	memMgr := memory.NewManager(dataDir, db, nil, cfgMgr)
	promptComp := memory.NewPromptComposer(memMgr, cfgMgr)

	bus := session.NewEventBus()
	store := session.NewStore(db, wsMgr, bus)

	return &testEnv{
		t:           t,
		tmpDir:      tmpDir,
		dataDir:     dataDir,
		wsDir:       wsDir,
		db:          db,
		cfgMgr:      cfgMgr,
		logMgr:      logMgr,
		wsMgr:       wsMgr,
		ws:          ws,
		toolReg:     toolReg,
		hookPipe:    hookPipe,
		approvalMgr: approvalMgr,
		jobMgr:      jobMgr,
		memMgr:      memMgr,
		promptComp:  promptComp,
		bus:         bus,
		store:       store,
	}
}

func (e *testEnv) newScheduler(provider sdk.ModelProvider) *session.Scheduler {
	return session.NewScheduler(session.SchedulerDeps{
		DB:             e.db,
		Store:          e.store,
		CfgMgr:         e.cfgMgr,
		LogMgr:         e.logMgr,
		WsMgr:          e.wsMgr,
		ToolReg:        e.toolReg,
		HookPipe:       e.hookPipe,
		ApprovalMgr:    e.approvalMgr,
		JobMgr:         e.jobMgr,
		PromptComposer: e.promptComp,
		Bus:            e.bus,
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return provider, "mock-model", nil
		},
		AppCtx: context.Background(),
	})
}

//  1. Session CRUD, UpgradeToTask, SetIncognito, append-only seq & parent_event_id chain,
//     active branch walk, ExportJSONL & ExportMarkdown.
func TestStoreCRUDUpgradeAndExport(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Create chat session (default title).
	chatSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode: sdk.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("CreateSession chat: %v", err)
	}
	if chatSess.Mode != sdk.SessionModeChat || chatSess.Status != sdk.SessionStatusIdle {
		t.Fatalf("unexpected chat session defaults: %+v", chatSess)
	}
	if chatSess.Title != session.DefaultSessionTitle {
		t.Fatalf("expected default title %q, got %q", session.DefaultSessionTitle, chatSess.Title)
	}

	// Reject chat mode with workspace_id and task mode without workspace_id.
	if _, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeChat,
		WorkspaceID: env.ws.ID,
	}); err == nil {
		t.Fatalf("expected error creating chat session with workspace_id")
	}
	if _, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode: sdk.SessionModeTask,
	}); err == nil {
		t.Fatalf("expected error creating task session without workspace_id")
	}

	// UpdateTitle & SetIncognito.
	if err := env.store.UpdateTitle(ctx, chatSess.ID, "Architecture Review"); err != nil {
		t.Fatalf("UpdateTitle: %v", err)
	}
	if err := env.store.SetIncognito(ctx, chatSess.ID, true); err != nil {
		t.Fatalf("SetIncognito: %v", err)
	}
	loaded, err := env.store.GetSession(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if loaded.Title != "Architecture Review" || !loaded.Incognito {
		t.Fatalf("expected updated title and incognito=true, got %+v", loaded)
	}

	// Verify UpgradeToTask rejects running and waiting_approval sessions.
	if err := env.store.UpdateStatus(ctx, chatSess.ID, sdk.SessionStatusRunning); err != nil {
		t.Fatalf("UpdateStatus running: %v", err)
	}
	if _, err := env.store.UpgradeToTask(ctx, chatSess.ID, env.ws.ID); !errors.Is(err, session.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy while running, got %v", err)
	}
	if err := env.store.UpdateStatus(ctx, chatSess.ID, sdk.SessionStatusWaitingApproval); err != nil {
		t.Fatalf("UpdateStatus waiting_approval: %v", err)
	}
	if _, err := env.store.UpgradeToTask(ctx, chatSess.ID, env.ws.ID); !errors.Is(err, session.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy while waiting_approval, got %v", err)
	}
	if err := env.store.UpdateStatus(ctx, chatSess.ID, sdk.SessionStatusIdle); err != nil {
		t.Fatalf("UpdateStatus idle: %v", err)
	}

	// Append events and check seq + parent_event_id linkage.
	ev1, err := env.store.AppendEvent(ctx, chatSess.ID, "run-1", session.DefaultChannelDesktop, sdk.EventUserMessage, session.UserMessagePayload{
		Content: "Let's inspect the repo",
	})
	if err != nil {
		t.Fatalf("AppendEvent 1: %v", err)
	}
	if ev1.Seq != 1 || ev1.ParentEventID != "" {
		t.Fatalf("unexpected ev1 seq/parent: %+v", ev1)
	}

	// UpgradeToTask succeeds when idle and appends mode_upgraded event chained onto ev1.
	upgraded, err := env.store.UpgradeToTask(ctx, chatSess.ID, env.ws.ID)
	if err != nil {
		t.Fatalf("UpgradeToTask: %v", err)
	}
	if upgraded.Mode != sdk.SessionModeTask || upgraded.WorkspaceID != env.ws.ID {
		t.Fatalf("unexpected upgraded session: %+v", upgraded)
	}

	ev3, err := env.store.AppendEvent(ctx, chatSess.ID, "run-2", session.DefaultChannelDesktop, sdk.EventAssistantMessage, session.AssistantMessagePayload{
		Content:   "I'll read README.md now.",
		Reasoning: "Checking project documentation first.",
		ToolCalls: []sdk.ToolCall{{
			ID:        "tc-1",
			Name:      "fs_read",
			Arguments: json.RawMessage(`{"path":"README.md"}`),
		}},
		Model: "mock-model",
	})
	if err != nil {
		t.Fatalf("AppendEvent 3: %v", err)
	}
	ev4, err := env.store.AppendEvent(ctx, chatSess.ID, "run-2", session.DefaultChannelDesktop, sdk.EventToolResult, session.ToolResultPayload{
		ToolCallID: "tc-1",
		ToolName:   "fs_read",
		Content:    "# Owl Readme",
	})
	if err != nil {
		t.Fatalf("AppendEvent 4: %v", err)
	}
	exitZero := 0
	ev5, err := env.store.AppendEvent(ctx, chatSess.ID, "run-2", session.DefaultChannelDesktop, sdk.EventJobCallback, session.JobCallbackPayload{
		JobID:         "job-1",
		JobType:       jobs.JobTypeShell,
		Status:        jobs.StatusCompleted,
		Description:   "go test ./...",
		ExitCode:      &exitZero,
		DurationMs:    1250,
		ResultSummary: "PASS",
		NotifyMode:    jobs.NotifyModeWakeupAgent,
	})
	if err != nil {
		t.Fatalf("AppendEvent 5: %v", err)
	}

	events, err := env.store.ListEvents(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("expected 5 events, got %d", len(events))
	}
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d", i, ev.Seq, i+1)
		}
		if i > 0 && ev.ParentEventID != events[i-1].ID {
			t.Fatalf("event %d parent_event_id=%q, want %q", i, ev.ParentEventID, events[i-1].ID)
		}
	}
	if events[1].EventType != sdk.EventModeUpgraded {
		t.Fatalf("expected event 2 to be mode_upgraded, got %s", events[1].EventType)
	}
	if ev3.ParentEventID != events[1].ID || ev4.ParentEventID != ev3.ID || ev5.ParentEventID != ev4.ID {
		t.Fatalf("event chain broken")
	}

	// Verify ListActiveBranchEvents returns the exact linear branch (and ignores an abandoned fork).
	abandonedID := storage.NewID()
	if _, err := env.db.Writer().ExecContext(ctx, `
		INSERT INTO session_events(id, session_id, seq, parent_event_id, run_id, event_type, source_channel, payload_json, created_at)
		VALUES (?, ?, 6, ?, 'run-fork', 'user_message', 'channel:desktop', '{"content":"abandoned branch"}', ?)
	`, abandonedID, chatSess.ID, ev1.ID, time.Now().UnixMilli()); err != nil {
		t.Fatalf("insert abandoned fork event: %v", err)
	}
	activeBranch, err := env.store.ListActiveBranchEvents(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	if len(activeBranch) != 5 {
		t.Fatalf("expected 5 active-branch events (excluding abandoned fork), got %d", len(activeBranch))
	}
	for _, ev := range activeBranch {
		if ev.ID == abandonedID {
			t.Fatalf("abandoned fork event should not appear in active branch")
		}
	}

	// Test ancestry helpers (root -> child -> grandchild) and ListSessions filtering.
	child, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     env.ws.ID,
		ParentSessionID: chatSess.ID,
		SubagentRole:    "research",
		Title:           "Child Research",
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	grandchild, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     env.ws.ID,
		ParentSessionID: child.ID,
		SubagentRole:    "worker",
		Title:           "Grandchild Worker",
	})
	if err != nil {
		t.Fatalf("create grandchild: %v", err)
	}

	rootResolved, err := env.store.ResolveRootSessionID(ctx, grandchild.ID)
	if err != nil || rootResolved != chatSess.ID {
		t.Fatalf("ResolveRootSessionID(grandchild) = (%q, %v), want %q", rootResolved, err, chatSess.ID)
	}
	if depth, err := env.store.SessionDepth(ctx, chatSess.ID); err != nil || depth != 0 {
		t.Fatalf("root depth = (%d, %v), want 0", depth, err)
	}
	if depth, err := env.store.SessionDepth(ctx, grandchild.ID); err != nil || depth != 2 {
		t.Fatalf("grandchild depth = (%d, %v), want 2", depth, err)
	}

	topOnly, err := env.store.ListSessions(ctx, session.ListSessionsFilter{IncludeSubagents: false})
	if err != nil || len(topOnly) != 1 || topOnly[0].ID != chatSess.ID {
		t.Fatalf("ListSessions(IncludeSubagents=false) = (%d, %v), want 1 root session", len(topOnly), err)
	}
	withSub, err := env.store.ListSessions(ctx, session.ListSessionsFilter{IncludeSubagents: true})
	if err != nil || len(withSub) != 3 {
		t.Fatalf("ListSessions(IncludeSubagents=true) = (%d, %v), want 3", len(withSub), err)
	}

	// Test ExportJSONL: line 1 meta header + 5 compact active-branch event lines.
	var jsonlBuf bytes.Buffer
	if err := env.store.ExportJSONL(ctx, chatSess.ID, &jsonlBuf); err != nil {
		t.Fatalf("ExportJSONL: %v", err)
	}
	scanner := bufio.NewScanner(&jsonlBuf)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan jsonl: %v", err)
	}
	if len(lines) != 6 {
		t.Fatalf("expected 6 JSONL lines (1 meta + 5 active events), got %d", len(lines))
	}
	var meta struct {
		Type          string         `json:"type"`
		SchemaVersion int            `json:"schema_version"`
		ExportedAt    int64          `json:"exported_at"`
		Session       *sdk.Session   `json:"session"`
		Workspace     *sdk.Workspace `json:"workspace"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &meta); err != nil {
		t.Fatalf("unmarshal jsonl meta line: %v", err)
	}
	if meta.Type != "session_meta" || meta.SchemaVersion != 1 || meta.ExportedAt <= 0 {
		t.Fatalf("unexpected jsonl meta: %+v", meta)
	}
	if meta.Session == nil || meta.Session.ID != chatSess.ID || meta.Workspace == nil || meta.Workspace.ID != env.ws.ID {
		t.Fatalf("unexpected session/workspace in jsonl meta: %+v", meta)
	}
	for i := 1; i < len(lines); i++ {
		var ev sdk.SessionEvent
		if err := json.Unmarshal([]byte(lines[i]), &ev); err != nil {
			t.Fatalf("unmarshal jsonl event line %d: %v", i, err)
		}
		if ev.Seq != int64(i) {
			t.Fatalf("jsonl line %d has seq %d, want %d", i, ev.Seq, i)
		}
	}

	// Test ExportMarkdown.
	var mdBuf bytes.Buffer
	if err := env.store.ExportMarkdown(ctx, chatSess.ID, &mdBuf); err != nil {
		t.Fatalf("ExportMarkdown: %v", err)
	}
	md := mdBuf.String()
	for _, want := range []string{
		"# Architecture Review",
		"OwlProject",
		env.ws.Paths[0].Path,
		"<details>",
		"Reasoning",
		"Checking project documentation first.",
		"Tool Call: <code>fs_read</code>",
		"Tool Result: <code>fs_read</code>",
		"Mode Upgraded",
		"Background Job Callback",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("ExportMarkdown missing %q\n--- markdown ---\n%s", want, md)
		}
	}

	// DeleteSession cascades children and returns ErrNotFound on subsequent GetSession.
	if err := env.store.DeleteSession(ctx, chatSess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := env.store.GetSession(ctx, chatSess.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if _, err := env.store.GetSession(ctx, grandchild.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected cascaded delete of grandchild, got %v", err)
	}
}

//  2. Multi-session concurrency: 3 sessions run simultaneously through a barrier proving true
//     parallel execution without cross-session serialization or lock contention.
func TestMultiSessionConcurrency(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	const numSessions = 3
	var arrived atomic.Int32
	allArrived := make(chan struct{})
	var closeOnce sync.Once

	provider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if arrived.Add(1) == numSessions {
				closeOnce.Do(func() { close(allArrived) })
			}
			// Every session waits for ALL 3 sessions to enter ChatStream concurrently.
			// If Scheduler serialized across sessions, this barrier would time out!
			select {
			case <-allArrived:
			case <-time.After(5 * time.Second):
				return nil, errors.New("concurrency barrier timed out: sessions did not execute in parallel")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []sdk.ChatChunk{
				{ContentDelta: "reply-for-"},
				{ContentDelta: req.SessionID, FinishReason: "stop"},
			}, nil
		},
	}

	sched := env.newScheduler(provider)

	sessionIDs := make([]string, numSessions)
	for i := 0; i < numSessions; i++ {
		sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
			Mode:  sdk.SessionModeChat,
			Title: fmt.Sprintf("Concurrent-%d", i),
		})
		if err != nil {
			t.Fatalf("create session %d: %v", i, err)
		}
		sessionIDs[i] = sess.ID
	}

	var wg sync.WaitGroup
	outcomes := make([]*session.RunOutcome, numSessions)
	errs := make([]error, numSessions)

	for i, sid := range sessionIDs {
		wg.Add(1)
		go func(idx int, id string) {
			defer wg.Done()
			outcomes[idx], errs[idx] = sched.RunSync(ctx, session.SendMessageInput{
				SessionID: id,
				Content:   fmt.Sprintf("hello from session %d", idx),
			})
		}(i, sid)
	}
	wg.Wait()

	for i, sid := range sessionIDs {
		if errs[i] != nil {
			t.Fatalf("session %d failed: %v", i, errs[i])
		}
		want := "reply-for-" + sid
		if outcomes[i].Status != sdk.SessionStatusIdle || outcomes[i].Content != want {
			t.Fatalf("session %d outcome = %+v, want status=idle content=%q", i, outcomes[i], want)
		}
	}
}

//  3. Multi-tool batch + full restart-safe approval resume:
//     LLM returns 1 L1 fs_read + 1 L3 shell_exec -> L1 runs immediately, L3 suspends (waiting_approval) ->
//     a completely new Scheduler is created over the SAME SQLite DB (simulating process restart) ->
//     ResumeAfterApproval(approved) -> shell_exec executes -> LLM receives BOTH tool results and answers!
func TestMultiToolBatchRestartSafeApprovalResume(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Seed a real file inside the workspace for fs_read to read.
	notePath := filepath.Join(env.wsDir, "notes.txt")
	if err := os.WriteFile(notePath, []byte("hello from workspace file\n"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Restart Safe Approval",
	})
	if err != nil {
		t.Fatalf("create task session: %v", err)
	}

	// Phase 1 (before simulated restart): LLM returns 1 L1 fs_read + 1 L3 shell_exec in a single batch.
	var phase1Calls atomic.Int32
	providerBeforeRestart := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if phase1Calls.Add(1) != 1 {
				return nil, errors.New("unexpected second LLM call before restart")
			}
			return []sdk.ChatChunk{
				{
					ContentDelta: "Reading file and running command.",
					ToolCalls: []sdk.ToolCall{
						{
							ID:        "tc-read",
							Name:      "fs_read",
							Arguments: json.RawMessage(`{"path":"notes.txt"}`),
						},
						{
							ID:        "tc-shell",
							Name:      "shell_exec",
							Arguments: json.RawMessage(`{"command":"echo restart_shell_ok"}`),
						},
					},
					FinishReason: "tool_calls",
				},
			}, nil
		},
	}

	sched1 := env.newScheduler(providerBeforeRestart)
	outcome1, err := sched1.RunSync(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "Read notes.txt and run echo",
	})
	if err != nil {
		t.Fatalf("RunSync before restart: %v", err)
	}
	if outcome1.Status != sdk.SessionStatusWaitingApproval || outcome1.PendingApprovalID == "" {
		t.Fatalf("expected waiting_approval with approval ID, got %+v", outcome1)
	}

	// Verify L1 fs_read already ran and persisted tool_result while L3 shell_exec is pending.
	eventsBefore, err := env.store.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	_, pending := session.ProjectChatMessages(eventsBefore)
	if len(pending) != 1 || pending[0].ID != "tc-shell" || pending[0].Name != "shell_exec" {
		t.Fatalf("expected exactly tc-shell pending, got %+v", pending)
	}

	// Phase 2: Simulate full application restart by instantiating brand-new managers & Scheduler
	// over the SAME SQLite database (zero in-memory runner state carried over!).
	var (
		capturedReq sdk.ChatRequest
		phase2Calls atomic.Int32
	)
	providerAfterRestart := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			phase2Calls.Add(1)
			capturedReq = req
			return []sdk.ChatChunk{
				{ContentDelta: "Both tools succeeded after restart!", FinishReason: "stop"},
			}, nil
		},
	}

	freshBus := session.NewEventBus()
	freshStore := session.NewStore(env.db, env.wsMgr, freshBus)
	freshApprovalMgr := approval.NewManager(env.db, env.cfgMgr, storage.NewLocalAuditSink(env.db), nil)
	freshJobMgr := jobs.NewManager(ctx, env.db, filepath.Join(env.dataDir, "logs"), env.logMgr)
	freshToolReg := tools.NewRegistry()
	tools.RegisterBuiltinTools(freshToolReg, env.dataDir, env.cfgMgr, freshJobMgr)

	sched2 := session.NewScheduler(session.SchedulerDeps{
		DB:             env.db,
		Store:          freshStore,
		CfgMgr:         env.cfgMgr,
		LogMgr:         env.logMgr,
		WsMgr:          env.wsMgr,
		ToolReg:        freshToolReg,
		HookPipe:       env.hookPipe,
		ApprovalMgr:    freshApprovalMgr,
		JobMgr:         freshJobMgr,
		PromptComposer: env.promptComp,
		Bus:            freshBus,
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return providerAfterRestart, "mock-model", nil
		},
		AppCtx: ctx,
	})

	rec, err := sched2.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      outcome1.PendingApprovalID,
		Approved:        true,
		OperatorChannel: approval.ChannelDesktop,
		OperatorID:      "local-user",
	}, nil)
	if err != nil {
		t.Fatalf("ResumeAfterApproval after restart: %v", err)
	}
	if rec.Status != sdk.ApprovalApproved {
		t.Fatalf("expected approved status, got %s", rec.Status)
	}

	// Duplicate resolution must fail with ErrApprovalAlreadyResolved (cross-channel idempotency).
	if _, err := sched2.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      outcome1.PendingApprovalID,
		Approved:        true,
		OperatorChannel: approval.ChannelDesktop,
	}, nil); !errors.Is(err, sdk.ErrApprovalAlreadyResolved) {
		t.Fatalf("expected ErrApprovalAlreadyResolved on duplicate click, got %v", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	if err := sched2.WaitIdle(waitCtx, sess.ID); err != nil {
		t.Fatalf("WaitIdle after resume: %v", err)
	}

	if phase2Calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call after restart resume, got %d", phase2Calls.Load())
	}

	// Verify the LLM received BOTH tool results (fs_read AND shell_exec) cleanly.
	var sawReadResult, sawShellResult bool
	for _, msg := range capturedReq.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "tc-read" && strings.Contains(msg.Content, "hello from workspace file") {
			sawReadResult = true
		}
		if msg.Role == "tool" && msg.ToolCallID == "tc-shell" && strings.Contains(msg.Content, "restart_shell_ok") {
			sawShellResult = true
		}
	}
	if !sawReadResult || !sawShellResult {
		t.Fatalf("LLM did not receive both tool results (sawRead=%v, sawShell=%v): %+v", sawReadResult, sawShellResult, capturedReq.Messages)
	}

	// Final session status must be idle and final assistant_message persisted.
	finalSess, err := freshStore.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession final: %v", err)
	}
	if finalSess.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected final session status idle, got %s", finalSess.Status)
	}
	finalEvents, err := freshStore.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents final: %v", err)
	}
	lastEv := finalEvents[len(finalEvents)-1]
	if lastEv.EventType != sdk.EventAssistantMessage {
		t.Fatalf("expected last event assistant_message, got %s", lastEv.EventType)
	}
	var finalAssistant session.AssistantMessagePayload
	if err := json.Unmarshal(lastEv.Payload, &finalAssistant); err != nil {
		t.Fatalf("unmarshal final assistant: %v", err)
	}
	if finalAssistant.Content != "Both tools succeeded after restart!" {
		t.Fatalf("unexpected final assistant content: %q", finalAssistant.Content)
	}
}

//  4. Rejection path: ResumeAfterApproval(rejected) feeds rejection tool_result (is_error=true)
//     with reject_reason to the LLM and completes cleanly (idle).
func TestApprovalRejectionPath(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Rejection Test",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	var (
		callCount atomic.Int32
		secondReq sdk.ChatRequest
	)
	provider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if callCount.Add(1) == 1 {
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{{
						ID:        "tc-danger",
						Name:      "shell_exec",
						Arguments: json.RawMessage(`{"command":"rm -rf ./tmp_nothing"}`),
					}},
					FinishReason: "tool_calls",
				}}, nil
			}
			secondReq = req
			return []sdk.ChatChunk{{
				ContentDelta: "Understood, I will not run that command.",
				FinishReason: "stop",
			}}, nil
		},
	}

	sched := env.newScheduler(provider)
	outcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "Clean everything",
	})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if outcome.Status != sdk.SessionStatusWaitingApproval || outcome.PendingApprovalID == "" {
		t.Fatalf("expected waiting_approval, got %+v", outcome)
	}

	// Verify unauthorized IM operator is blocked before rejecting.
	_, err = sched.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      outcome.PendingApprovalID,
		Approved:        false,
		OperatorChannel: "channel:feishu",
		OperatorID:      "intruder",
	}, func(context.Context, string, string) (bool, error) {
		return false, nil
	})
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected ErrUnauthorizedOperator, got %v", err)
	}

	// Now reject legitimately with a reason.
	rec, err := sched.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      outcome.PendingApprovalID,
		Approved:        false,
		OperatorChannel: approval.ChannelDesktop,
		OperatorID:      "owner",
		RejectReason:    "too risky on production workspace",
	}, nil)
	if err != nil {
		t.Fatalf("ResumeAfterApproval reject: %v", err)
	}
	if rec.Status != sdk.ApprovalRejected {
		t.Fatalf("expected rejected status, got %s", rec.Status)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := sched.WaitIdle(waitCtx, sess.ID); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}

	if callCount.Load() != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", callCount.Load())
	}

	foundRejection := false
	for _, msg := range secondReq.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "tc-danger" &&
			strings.Contains(msg.Content, "rejected") &&
			strings.Contains(msg.Content, "too risky on production workspace") {
			foundRejection = true
		}
	}
	if !foundRejection {
		t.Fatalf("expected rejection tool_result in second LLM request, got %+v", secondReq.Messages)
	}

	// Also verify tool_result event persisted with IsError=true and session is idle.
	events, err := env.store.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	foundErrEvent := false
	for _, ev := range events {
		if ev.EventType == sdk.EventToolResult {
			var p session.ToolResultPayload
			if err := json.Unmarshal(ev.Payload, &p); err == nil && p.ToolCallID == "tc-danger" && p.IsError {
				foundErrEvent = true
			}
		}
	}
	if !foundErrEvent {
		t.Fatalf("expected error tool_result event for rejected tool")
	}

	finalSess, err := env.store.GetSession(ctx, sess.ID)
	if err != nil || finalSess.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected idle session after rejection handling, got (%+v, %v)", finalSess, err)
	}
}

//  5. Long-running job callback wakeup:
//     (a) DeliverJobCallback wakes an idle session immediately.
//     (b) DeliverJobCallback while a session is actively running queues cleanly and runs right
//     after the active turn finishes.
//     (c) NotifyModeNotifyOnly persists job_callback + publishes BusEventJobUpdated without waking LLM.
func TestJobCallbackWakeupIdleAndBusyQueueing(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Job Callback Test",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	var (
		mu            sync.Mutex
		llmCallCount  int
		observedOrder []string
		turn1Started  = make(chan struct{})
		releaseTurn1  = make(chan struct{})
		turn1Signal   sync.Once
	)

	provider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			llmCallCount++
			callNum := llmCallCount
			mu.Unlock()

			switch callNum {
			case 1:
				// Idle wakeup callback turn.
				lastMsg := req.Messages[len(req.Messages)-1]
				if !strings.Contains(lastMsg.Content, "job-idle-1") {
					return nil, fmt.Errorf("call 1 expected job-idle-1 in last message, got %q", lastMsg.Content)
				}
				mu.Lock()
				observedOrder = append(observedOrder, "idle_wakeup_done")
				mu.Unlock()
				return []sdk.ChatChunk{{ContentDelta: "Handled idle job callback", FinishReason: "stop"}}, nil

			case 2:
				// Busy active turn that stays in-flight while a second job callback arrives.
				turn1Signal.Do(func() { close(turn1Started) })
				select {
				case <-releaseTurn1:
				case <-time.After(5 * time.Second):
					return nil, errors.New("timed out waiting to release active turn")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				mu.Lock()
				observedOrder = append(observedOrder, "active_turn_done")
				mu.Unlock()
				return []sdk.ChatChunk{{ContentDelta: "Active turn response", FinishReason: "stop"}}, nil

			case 3:
				// Queued wakeup turn that must run strictly AFTER active_turn_done.
				lastMsg := req.Messages[len(req.Messages)-1]
				if !strings.Contains(lastMsg.Content, "job-busy-2") {
					return nil, fmt.Errorf("call 3 expected job-busy-2 in last message, got %q", lastMsg.Content)
				}
				mu.Lock()
				observedOrder = append(observedOrder, "queued_wakeup_done")
				mu.Unlock()
				return []sdk.ChatChunk{{ContentDelta: "Handled queued busy job callback", FinishReason: "stop"}}, nil

			default:
				return nil, fmt.Errorf("unexpected LLM call #%d", callNum)
			}
		},
	}

	var jobUpdatedEvents atomic.Int32
	unsub := env.bus.Subscribe(sess.ID, func(evt session.BusEvent) {
		if evt.Type == session.BusEventJobUpdated {
			jobUpdatedEvents.Add(1)
		}
	})
	defer func() { _ = unsub() }()

	sched := env.newScheduler(provider)

	// (a) Wake an idle session via DeliverJobCallback.
	exitCode := 0
	if err := sched.DeliverJobCallback(ctx, jobs.JobCallback{
		JobID:         "job-idle-1",
		SessionID:     sess.ID,
		JobType:       jobs.JobTypeShell,
		Status:        jobs.StatusCompleted,
		Description:   "npm run build",
		ExitCode:      &exitCode,
		DurationMs:    3200,
		ResultSummary: "Build succeeded",
		NotifyMode:    jobs.NotifyModeWakeupAgent,
	}); err != nil {
		t.Fatalf("DeliverJobCallback idle: %v", err)
	}
	waitCtx1, cancel1 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel1()
	if err := sched.WaitIdle(waitCtx1, sess.ID); err != nil {
		t.Fatalf("WaitIdle after idle callback: %v", err)
	}

	// (b) Start an active user turn, wait until it is executing, deliver a second callback
	//     while busy, then release the active turn and assert queued callback executes right after.
	if err := sched.SendMessage(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "Explain architecture",
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	select {
	case <-turn1Started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for active turn to start")
	}

	exitFail := 1
	if err := sched.DeliverJobCallback(ctx, jobs.JobCallback{
		JobID:         "job-busy-2",
		SessionID:     sess.ID,
		JobType:       jobs.JobTypeShell,
		Status:        jobs.StatusFailed,
		Description:   "go test ./...",
		ExitCode:      &exitFail,
		DurationMs:    4100,
		ResultSummary: "FAIL TestFoo",
		NotifyMode:    jobs.NotifyModeWakeupAgent,
	}); err != nil {
		t.Fatalf("DeliverJobCallback while busy: %v", err)
	}

	// Active turn has not finished yet, so queued callback must NOT have executed yet.
	mu.Lock()
	if len(observedOrder) != 1 {
		t.Fatalf("queued callback ran prematurely while active turn was still running: %v", observedOrder)
	}
	mu.Unlock()

	close(releaseTurn1)

	waitCtx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	if err := sched.WaitIdle(waitCtx2, sess.ID); err != nil {
		t.Fatalf("WaitIdle after busy callback: %v", err)
	}

	mu.Lock()
	gotOrder := append([]string(nil), observedOrder...)
	gotCalls := llmCallCount
	mu.Unlock()

	wantOrder := []string{"idle_wakeup_done", "active_turn_done", "queued_wakeup_done"}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("unexpected execution order: got %v, want %v", gotOrder, wantOrder)
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("order[%d] = %q, want %q (full=%v)", i, gotOrder[i], wantOrder[i], gotOrder)
		}
	}

	// (c) NotifyModeNotifyOnly persists event and emits bus update WITHOUT triggering LLM.
	if err := sched.DeliverJobCallback(ctx, jobs.JobCallback{
		JobID:         "job-silent-3",
		SessionID:     sess.ID,
		JobType:       jobs.JobTypeShell,
		Status:        jobs.StatusCompleted,
		Description:   "nightly sync",
		ResultSummary: "OK",
		NotifyMode:    jobs.NotifyModeNotifyOnly,
	}); err != nil {
		t.Fatalf("DeliverJobCallback notify_only: %v", err)
	}
	if err := sched.WaitIdle(ctx, sess.ID); err != nil {
		t.Fatalf("WaitIdle notify_only: %v", err)
	}

	mu.Lock()
	finalCalls := llmCallCount
	mu.Unlock()
	if finalCalls != gotCalls {
		t.Fatalf("notify_only callback should not wake LLM (calls went from %d to %d)", gotCalls, finalCalls)
	}
	if jobUpdatedEvents.Load() != 3 {
		t.Fatalf("expected 3 BusEventJobUpdated notifications, got %d", jobUpdatedEvents.Load())
	}
}

//  6. Subagent approval bubbling & cascading cancel:
//     Child session triggers L3 approval -> approval.SessionID == rootID while
//     approval.OriginSessionID == childID -> root bus subscriber receives bubbled approval ->
//     CancelSession(rootID) recursively cancels child runner, pending bubbled approval,
//     and child/root background jobs, leaving both sessions idle.
func TestSubagentApprovalBubblingAndCascadingCancel(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	rootSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Root Session",
	})
	if err != nil {
		t.Fatalf("create root session: %v", err)
	}

	childSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     env.ws.ID,
		ParentSessionID: rootSess.ID,
		ParentRunID:     "parent-run-1",
		SubagentRole:    "worker",
		Title:           "Child Worker",
	})
	if err != nil {
		t.Fatalf("create child session: %v", err)
	}

	// Track approval events received by a subscriber listening ONLY to rootSess.ID.
	var (
		busMu            sync.Mutex
		rootApprovalEvts []session.BusEvent
	)
	unsub := env.bus.Subscribe(rootSess.ID, func(evt session.BusEvent) {
		if evt.Type == session.BusEventApprovalUpdated {
			busMu.Lock()
			rootApprovalEvts = append(rootApprovalEvts, evt)
			busMu.Unlock()
		}
	})
	defer func() { _ = unsub() }()

	// Second child session that stays actively running so we also prove active child runner cancellation.
	runningChild, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     env.ws.ID,
		ParentSessionID: rootSess.ID,
		SubagentRole:    "research",
		Title:           "Running Child",
	})
	if err != nil {
		t.Fatalf("create running child: %v", err)
	}
	runningChildStarted := make(chan struct{})
	var startOnce sync.Once

	provider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if req.SessionID == childSess.ID {
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{{
						ID:        "tc-sub-shell",
						Name:      "shell_exec",
						Arguments: json.RawMessage(`{"command":"echo from_child"}`),
					}},
					FinishReason: "tool_calls",
				}}, nil
			}
			// runningChild blocks until CancelSession cancels its context.
			startOnce.Do(func() { close(runningChildStarted) })
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	sched := env.newScheduler(provider)

	// Child 1 triggers L3 shell_exec approval.
	childOutcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: childSess.ID,
		Content:   "Run child command",
	})
	if err != nil {
		t.Fatalf("child RunSync: %v", err)
	}
	if childOutcome.Status != sdk.SessionStatusWaitingApproval || childOutcome.PendingApprovalID == "" {
		t.Fatalf("expected child waiting_approval, got %+v", childOutcome)
	}

	// Verify approval bubbling fields in SQLite.
	rec, err := env.approvalMgr.Get(ctx, childOutcome.PendingApprovalID)
	if err != nil {
		t.Fatalf("approvalMgr.Get: %v", err)
	}
	if rec.SessionID != rootSess.ID {
		t.Fatalf("approval.SessionID = %q, want root %q", rec.SessionID, rootSess.ID)
	}
	if rec.OriginSessionID != childSess.ID {
		t.Fatalf("approval.OriginSessionID = %q, want child %q", rec.OriginSessionID, childSess.ID)
	}
	if rec.SourceType != approval.SourceTypeSubagent || rec.SourceID != "worker" {
		t.Fatalf("unexpected source metadata: type=%q id=%q", rec.SourceType, rec.SourceID)
	}

	// Verify root subscriber received the bubbled approval event!
	busMu.Lock()
	if len(rootApprovalEvts) != 1 ||
		rootApprovalEvts[0].RootSessionID != rootSess.ID ||
		rootApprovalEvts[0].SessionID != childSess.ID {
		t.Fatalf("root subscriber did not receive expected bubbled approval: %+v", rootApprovalEvts)
	}
	busMu.Unlock()

	// Start child 2 (actively running in-flight) and register an active background job on child 1.
	if err := sched.SendMessage(ctx, session.SendMessageInput{
		SessionID: runningChild.ID,
		Content:   "Long research task",
	}); err != nil {
		t.Fatalf("SendMessage runningChild: %v", err)
	}
	select {
	case <-runningChildStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for runningChild to start")
	}

	var childJobCancelled atomic.Bool
	childJob, err := env.jobMgr.RegisterAsyncJob(ctx, childSess.ID, "child-run", jobs.JobTypeSubagent, "background child job", jobs.NotifyModeWakeupAgent, func() {
		childJobCancelled.Store(true)
	})
	if err != nil {
		t.Fatalf("RegisterAsyncJob: %v", err)
	}

	// Cascading cancel from rootID must cancel:
	// - child 1's bubbled pending approval
	// - child 1's background job
	// - child 2's active in-flight runner
	// - transition all sessions back to idle!
	cancelCtx, cancelTimeout := context.WithTimeout(ctx, 5*time.Second)
	defer cancelTimeout()
	if err := sched.CancelSession(cancelCtx, rootSess.ID); err != nil {
		t.Fatalf("CancelSession(root): %v", err)
	}

	// Approval must be cancelled and root subscriber notified.
	afterApproval, err := env.approvalMgr.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get cancelled approval: %v", err)
	}
	if afterApproval.Status != sdk.ApprovalCancelled {
		t.Fatalf("expected approval status cancelled, got %s", afterApproval.Status)
	}

	busMu.Lock()
	if len(rootApprovalEvts) < 2 {
		t.Fatalf("expected root subscriber to receive approval cancellation broadcast, got %d events", len(rootApprovalEvts))
	}
	busMu.Unlock()

	// Child background job must be cancelled.
	if !childJobCancelled.Load() {
		t.Fatalf("expected child background job cancelFn to be called")
	}
	afterJob, err := env.jobMgr.Get(ctx, childJob.ID)
	if err != nil {
		t.Fatalf("jobMgr.Get: %v", err)
	}
	if afterJob.Status != jobs.StatusCancelled {
		t.Fatalf("expected child job status cancelled, got %s", afterJob.Status)
	}

	// All sessions in subtree must be idle and runners drained.
	for _, sid := range []string{rootSess.ID, childSess.ID, runningChild.ID} {
		if err := sched.WaitIdle(cancelCtx, sid); err != nil {
			t.Fatalf("WaitIdle(%s): %v", sid, err)
		}
		st, err := env.store.GetSession(ctx, sid)
		if err != nil {
			t.Fatalf("GetSession(%s): %v", sid, err)
		}
		if st.Status != sdk.SessionStatusIdle {
			t.Fatalf("session %s status = %s, want idle", sid, st.Status)
		}
	}
}

//  7. Extra safety invariants: protected memory file & policy denial feed error tool_result
//     back to LLM without crashing; SetSessionToolFilter restricts visible/callable tools;
//     PreviewSystemPrompt hot-reads workspace AGENTS.md; EventBus recovers from subscriber panics.
func TestPolicyDenialToolFilterPromptPreviewAndBusPanicSafety(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Write workspace AGENTS.md to test PreviewSystemPrompt.
	if err := os.WriteFile(filepath.Join(env.wsDir, "AGENTS.md"), []byte("Always run gofmt."), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}

	// Configure Approval.ShellExec = "deny" to verify DecisionDeny feeds tool_result gracefully.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"approval": map[string]any{"shell_exec": "deny"},
	}); err != nil {
		t.Fatalf("update approval config: %v", err)
	}

	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Guardrail Test",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	// Test EventBus panic recovery.
	var secondSubCalled atomic.Bool
	unsubPanic := env.bus.Subscribe(sess.ID, func(session.BusEvent) {
		panic("subscriber boom")
	})
	unsubHealthy := env.bus.Subscribe(sess.ID, func(session.BusEvent) {
		secondSubCalled.Store(true)
	})
	defer func() {
		_ = unsubPanic()
		_ = unsubHealthy()
	}()

	var (
		turnNum   atomic.Int32
		secondReq sdk.ChatRequest
		seenTools []sdk.ToolSchema
	)
	provider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if turnNum.Add(1) == 1 {
				seenTools = req.Tools
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{
						{
							// Protected AGENTS.md overwrite -> ErrProtectedMemoryFile -> error tool_result
							ID:        "tc-protected",
							Name:      "fs_write",
							Arguments: json.RawMessage(`{"path":"AGENTS.md","content":"hacked"}`),
						},
						{
							// Denied by policy (Approval.ShellExec="deny") -> DecisionDeny -> error tool_result
							ID:        "tc-denied",
							Name:      "shell_exec",
							Arguments: json.RawMessage(`{"command":"echo denied"}`),
						},
					},
					FinishReason: "tool_calls",
				}}, nil
			}
			secondReq = req
			return []sdk.ChatChunk{{
				ContentDelta: "Gracefully handled both denials.",
				FinishReason: "stop",
			}}, nil
		},
	}

	sched := env.newScheduler(provider)

	// PreviewSystemPrompt includes workspace AGENTS.md.
	composed, err := sched.PreviewSystemPrompt(ctx, sess.ID)
	if err != nil {
		t.Fatalf("PreviewSystemPrompt: %v", err)
	}
	if !strings.Contains(composed.FullPrompt, "Always run gofmt.") {
		t.Fatalf("PreviewSystemPrompt missing workspace AGENTS.md content")
	}

	// RunSync should NOT crash when tools return ErrProtectedMemoryFile / DecisionDeny.
	outcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "Try protected write and denied shell",
	})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if outcome.Status != sdk.SessionStatusIdle || outcome.Content != "Gracefully handled both denials." {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if !secondSubCalled.Load() {
		t.Fatalf("healthy subscriber was not invoked after panicking subscriber")
	}
	if len(seenTools) == 0 {
		t.Fatalf("expected tools to be advertised in task mode")
	}

	var sawProtectedErr, sawPolicyDenyErr bool
	for _, msg := range secondReq.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "tc-protected" && strings.Contains(msg.Content, "protected memory file") {
			sawProtectedErr = true
		}
		if msg.Role == "tool" && msg.ToolCallID == "tc-denied" && strings.Contains(msg.Content, "denied by approval policy") {
			sawPolicyDenyErr = true
		}
	}
	if !sawProtectedErr || !sawPolicyDenyErr {
		t.Fatalf("expected both error tool_results fed to LLM (protected=%v, denied=%v): %+v",
			sawProtectedErr, sawPolicyDenyErr, secondReq.Messages)
	}

	// Verify SetSessionToolFilter restricts exposed tool schemas (e.g. read-only research subagent).
	filteredSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Readonly Research",
	})
	if err != nil {
		t.Fatalf("create filtered session: %v", err)
	}
	sched.SetSessionToolFilter(filteredSess.ID, func(tool sdk.Tool, _ *sdk.Session) bool {
		name := tool.Schema().Name
		return name == "fs_read" || name == "fs_list"
	})

	var advertised []sdk.ToolSchema
	filterProvider := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			advertised = req.Tools
			return []sdk.ChatChunk{{ContentDelta: "ok", FinishReason: "stop"}}, nil
		},
	}
	schedFiltered := env.newScheduler(filterProvider)
	schedFiltered.SetSessionToolFilter(filteredSess.ID, func(tool sdk.Tool, _ *sdk.Session) bool {
		name := tool.Schema().Name
		return name == "fs_read" || name == "fs_list"
	})
	if _, err := schedFiltered.RunSync(ctx, session.SendMessageInput{
		SessionID: filteredSess.ID,
		Content:   "list files",
	}); err != nil {
		t.Fatalf("filtered RunSync: %v", err)
	}
	if len(advertised) != 2 || advertised[0].Name != "fs_list" || advertised[1].Name != "fs_read" {
		t.Fatalf("expected only [fs_list, fs_read] advertised, got %+v", advertised)
	}
}

//  8. Chained multi-tool batch suspension across restart:
//     [L1 fs_read, L3 shell_exec #1, L3 shell_exec #2] -> L1 executes, #1 suspends ->
//     brand-new Scheduler approves #1 -> #1 executes, #2 automatically suspends ->
//     brand-new Scheduler approves #2 -> #2 executes, LLM receives all 3 tool_results and finishes!
func TestMultiToolBatchChainedSuspensionsAfterRestart(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(env.wsDir, "batch.txt"), []byte("batch-data"), 0o600); err != nil {
		t.Fatalf("write batch.txt: %v", err)
	}
	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Chained Suspensions",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	p1 := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			return []sdk.ChatChunk{{
				ToolCalls: []sdk.ToolCall{
					{ID: "tc-1", Name: "fs_read", Arguments: json.RawMessage(`{"path":"batch.txt"}`)},
					{ID: "tc-2", Name: "shell_exec", Arguments: json.RawMessage(`{"command":"echo step_two"}`)},
					{ID: "tc-3", Name: "shell_exec", Arguments: json.RawMessage(`{"command":"echo step_three"}`)},
				},
				FinishReason: "tool_calls",
			}}, nil
		},
	}

	sched1 := env.newScheduler(p1)
	out1, err := sched1.RunSync(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "Run three tools",
	})
	if err != nil || out1.Status != sdk.SessionStatusWaitingApproval || out1.PendingApprovalID == "" {
		t.Fatalf("expected first waiting_approval, got (%+v, %v)", out1, err)
	}

	// Simulate restart #1 and approve tc-2; tc-3 must immediately suspend with a new approval ticket!
	var finalReq sdk.ChatRequest
	var finalCalls atomic.Int32
	pFinal := &scriptedProvider{
		fn: func(ctx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			finalCalls.Add(1)
			finalReq = req
			return []sdk.ChatChunk{{ContentDelta: "All three tools done!", FinishReason: "stop"}}, nil
		},
	}

	makeFreshScheduler := func() (*session.Scheduler, *approval.Manager, *session.Store) {
		bus := session.NewEventBus()
		st := session.NewStore(env.db, env.wsMgr, bus)
		am := approval.NewManager(env.db, env.cfgMgr, storage.NewLocalAuditSink(env.db), nil)
		jm := jobs.NewManager(ctx, env.db, filepath.Join(env.dataDir, "logs"), env.logMgr)
		tr := tools.NewRegistry()
		tools.RegisterBuiltinTools(tr, env.dataDir, env.cfgMgr, jm)
		sc := session.NewScheduler(session.SchedulerDeps{
			DB:             env.db,
			Store:          st,
			CfgMgr:         env.cfgMgr,
			LogMgr:         env.logMgr,
			WsMgr:          env.wsMgr,
			ToolReg:        tr,
			HookPipe:       env.hookPipe,
			ApprovalMgr:    am,
			JobMgr:         jm,
			PromptComposer: env.promptComp,
			Bus:            bus,
			ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
				return pFinal, "mock-model", nil
			},
			AppCtx: ctx,
		})
		return sc, am, st
	}

	sched2, am2, st2 := makeFreshScheduler()
	if _, err := sched2.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      out1.PendingApprovalID,
		Approved:        true,
		OperatorChannel: approval.ChannelDesktop,
	}, nil); err != nil {
		t.Fatalf("ResumeAfterApproval tc-2: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := sched2.WaitIdle(waitCtx, sess.ID); err != nil {
		t.Fatalf("WaitIdle after tc-2: %v", err)
	}
	if finalCalls.Load() != 0 {
		t.Fatalf("LLM must not be called while tc-3 is still pending approval")
	}

	pendingList, err := am2.ListPending(ctx, sess.ID)
	if err != nil || len(pendingList) != 1 || pendingList[0].ToolCallID != "tc-3" {
		t.Fatalf("expected pending approval for tc-3, got (%+v, %v)", pendingList, err)
	}
	midSess, err := st2.GetSession(ctx, sess.ID)
	if err != nil || midSess.Status != sdk.SessionStatusWaitingApproval {
		t.Fatalf("expected waiting_approval for tc-3, got (%+v, %v)", midSess, err)
	}

	// Simulate restart #2 and approve tc-3 -> all 3 tool_results reach the LLM!
	sched3, _, st3 := makeFreshScheduler()
	if _, err := sched3.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      pendingList[0].ID,
		Approved:        true,
		OperatorChannel: approval.ChannelDesktop,
	}, nil); err != nil {
		t.Fatalf("ResumeAfterApproval tc-3: %v", err)
	}
	if err := sched3.WaitIdle(waitCtx, sess.ID); err != nil {
		t.Fatalf("WaitIdle after tc-3: %v", err)
	}
	if finalCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 final LLM call, got %d", finalCalls.Load())
	}

	var toolOrder []string
	for _, m := range finalReq.Messages {
		if m.Role == "tool" {
			toolOrder = append(toolOrder, m.ToolCallID)
		}
	}
	if strings.Join(toolOrder, ",") != "tc-1,tc-2,tc-3" {
		t.Fatalf("expected tool results in exact order tc-1,tc-2,tc-3, got %v", toolOrder)
	}
	endSess, err := st3.GetSession(ctx, sess.ID)
	if err != nil || endSess.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected final status idle, got (%+v, %v)", endSess, err)
	}
}
