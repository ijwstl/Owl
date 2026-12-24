package subagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	"github.com/owl-agent/owl/core/subagent"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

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
	return []sdk.ModelMeta{{ID: "primary-model", ProviderID: p.ID(), Name: "Primary Model"}}, nil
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
	ws, err := wsMgr.Create(ctx, "OwlProject", "Subagent test workspace", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	auditSink := storage.NewLocalAuditSink(db)
	hookPipe := hook.NewPipeline(hook.NewAuditLifecycleHook(auditSink))
	approvalMgr := approval.NewManager(db, cfgMgr, auditSink, nil)
	jobMgr := jobs.NewManager(ctx, db, filepath.Join(dataDir, "logs"), logMgr)

	memMgr := memory.NewManager(dataDir, db, nil, cfgMgr)
	promptComp := memory.NewPromptComposer(memMgr, cfgMgr)

	toolReg := tools.NewRegistry()
	tools.RegisterBuiltinTools(toolReg, dataDir, cfgMgr, jobMgr)
	toolReg.Register(memory.NewSearchTool(memMgr))
	toolReg.Register(memory.NewProposeTool(memMgr))
	toolReg.Register(jobs.NewStatusTool(jobMgr))
	toolReg.Register(jobs.NewKillTool(jobMgr))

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

func (e *testEnv) newSchedulerAndOrchestrator(provider sdk.ModelProvider) (*session.Scheduler, *subagent.Orchestrator) {
	sched := session.NewScheduler(session.SchedulerDeps{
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
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error) {
			if sess != nil && strings.TrimSpace(sess.ModelOverride) != "" {
				return provider, strings.TrimSpace(sess.ModelOverride), nil
			}
			return provider, "primary-model", nil
		},
		AppCtx: context.Background(),
	})
	orch := subagent.NewOrchestrator(sched, e.jobMgr, e.cfgMgr)
	e.toolReg.Register(subagent.NewSpawnTool(orch))
	return sched, orch
}

func toolNames(schemas []sdk.ToolSchema) map[string]bool {
	m := make(map[string]bool, len(schemas))
	for _, s := range schemas {
		m[s.Name] = true
	}
	return m
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
}

func TestProfilesRegisterGetListAndDispose(t *testing.T) {
	env := newTestEnv(t)
	_, orch := env.newSchedulerAndOrchestrator(&scriptedProvider{
		fn: func(context.Context, sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			return []sdk.ChatChunk{{ContentDelta: "ok", FinishReason: "stop"}}, nil
		},
	})

	profiles := orch.ListProfiles()
	if len(profiles) != 2 {
		t.Fatalf("expected 2 built-in profiles, got %d", len(profiles))
	}
	if profiles[0].Name != subagent.RoleResearch || profiles[1].Name != subagent.RoleWorker {
		t.Fatalf("unexpected sorted built-in profiles: %+v", profiles)
	}

	research, ok := orch.GetProfile(subagent.RoleResearch)
	if !ok {
		t.Fatalf("expected research profile to exist")
	}
	if !research.ReadonlyOnly || !research.UseLightModel {
		t.Fatalf("unexpected research flags: %+v", research)
	}
	wantTools := map[string]bool{"fs_read": true, "fs_list": true, "fs_search": true, "memory_search": true, "web_search": true}
	if len(research.AllowedTools) != len(wantTools) {
		t.Fatalf("unexpected research allowed tools: %v", research.AllowedTools)
	}
	for _, name := range research.AllowedTools {
		if !wantTools[name] {
			t.Fatalf("unexpected tool %q in research profile", name)
		}
	}
	// Mutating returned slice must not corrupt stored profile.
	research.AllowedTools[0] = "shell_exec"
	researchAgain, _ := orch.GetProfile(subagent.RoleResearch)
	if researchAgain.AllowedTools[0] == "shell_exec" {
		t.Fatalf("GetProfile did not clone AllowedTools slice")
	}

	worker, ok := orch.GetProfile(subagent.RoleWorker)
	if !ok {
		t.Fatalf("expected worker profile to exist")
	}
	if worker.ReadonlyOnly || worker.UseLightModel || len(worker.AllowedTools) != 0 {
		t.Fatalf("unexpected worker profile: %+v", worker)
	}

	// Custom profile registration and reversible disposal (including superseding safety).
	dispose1 := orch.RegisterProfile(subagent.Profile{
		Name:         "reviewer",
		Description:  "v1 reviewer",
		AllowedTools: []string{"fs_read"},
		ReadonlyOnly: true,
	})
	p, ok := orch.GetProfile("reviewer")
	if !ok || p.Description != "v1 reviewer" {
		t.Fatalf("expected custom reviewer v1, got %+v (%v)", p, ok)
	}

	dispose2 := orch.RegisterProfile(subagent.Profile{
		Name:         "reviewer",
		Description:  "v2 reviewer",
		AllowedTools: []string{"fs_read", "fs_search"},
		ReadonlyOnly: true,
	})
	_ = dispose1() // Stale disposer must NOT remove v2.
	p, ok = orch.GetProfile("reviewer")
	if !ok || p.Description != "v2 reviewer" {
		t.Fatalf("stale dispose should not remove superseded profile, got %+v (%v)", p, ok)
	}

	_ = dispose2()
	if _, ok := orch.GetProfile("reviewer"); ok {
		t.Fatalf("expected reviewer profile to be removed after dispose2")
	}
}

func TestSyncResearchSubagentIsolationAndToolFilter(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Configure a live light_model to verify research profile picks it up.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"roles": map[string]any{
				"light_model": "gpt-4o-mini-light",
			},
		},
	}); err != nil {
		t.Fatalf("update light_model: %v", err)
	}

	// Seed a workspace file that the research subagent will read.
	notePath := filepath.Join(env.wsDir, "notes.txt")
	if err := os.WriteFile(notePath, []byte("secret-architecture-fact=owl-microkernel\n"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	var (
		mu             sync.Mutex
		childTurn      int
		observedModel  string
		observedTools  map[string]bool
		toolErrResults []string
		readContent    string
	)

	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			defer mu.Unlock()
			childTurn++
			observedModel = req.Model
			observedTools = toolNames(req.Tools)

			if childTurn == 1 {
				// Attempt a valid fs_read plus disallowed fs_write & shell_exec calls.
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{
						{
							ID:        "tc-read",
							Name:      "fs_read",
							Arguments: json.RawMessage(`{"path":"notes.txt"}`),
						},
						{
							ID:        "tc-write",
							Name:      "fs_write",
							Arguments: json.RawMessage(`{"path":"hacked.txt","content":"should-never-exist"}`),
						},
						{
							ID:        "tc-shell",
							Name:      "shell_exec",
							Arguments: json.RawMessage(`{"command":"echo pwned"}`),
						},
					},
					FinishReason: "tool_calls",
				}}, nil
			}

			// Turn 2: inspect tool results returned to the child LLM.
			for _, m := range req.Messages {
				if m.Role != "tool" {
					continue
				}
				switch m.ToolCallID {
				case "tc-read":
					readContent = m.Content
				case "tc-write", "tc-shell":
					toolErrResults = append(toolErrResults, m.ToolName+": "+m.Content)
				}
			}

			return []sdk.ChatChunk{{
				ContentDelta: "Research summary: notes.txt confirms owl-microkernel architecture.",
				FinishReason: "stop",
			}}, nil
		},
	}

	_, orch := env.newSchedulerAndOrchestrator(provider)

	parent, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Incognito:   true,
		Title:       "Main Task",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	res, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: parent.ID,
		ParentRunID:     "run-parent-1",
		SourceChannel:   session.DefaultChannelDesktop,
		Role:            subagent.RoleResearch,
		Task:            "Read notes.txt and summarize architecture facts.",
		Async:           false,
	})
	if err != nil {
		t.Fatalf("Spawn sync research: %v", err)
	}

	if res.ChildSessionID == "" || res.ChildSessionID == parent.ID {
		t.Fatalf("expected isolated child session ID, got %+v", res)
	}
	if res.Role != subagent.RoleResearch || res.Async || res.Status != sdk.SessionStatusIdle {
		t.Fatalf("unexpected sync SpawnResult: %+v", res)
	}
	if !strings.Contains(res.Summary, "owl-microkernel") {
		t.Fatalf("expected summary to include research finding, got %q", res.Summary)
	}
	if orch.ActiveCount(parent.ID) != 0 {
		t.Fatalf("expected active subagent count 0 after sync completion, got %d", orch.ActiveCount(parent.ID))
	}

	// Verify child session metadata inheritance.
	childSess, err := env.store.GetSession(ctx, res.ChildSessionID)
	if err != nil {
		t.Fatalf("get child session: %v", err)
	}
	if childSess.Mode != sdk.SessionModeTask ||
		childSess.WorkspaceID != env.ws.ID ||
		childSess.ParentSessionID != parent.ID ||
		childSess.ParentRunID != "run-parent-1" ||
		childSess.SubagentRole != subagent.RoleResearch ||
		!childSess.Incognito ||
		childSess.ModelOverride != "gpt-4o-mini-light" {
		t.Fatalf("unexpected child session metadata: %+v", childSess)
	}

	// Verify tool filter visibility and runtime enforcement.
	mu.Lock()
	if observedModel != "gpt-4o-mini-light" {
		t.Fatalf("expected child model gpt-4o-mini-light, got %q", observedModel)
	}
	for _, allowed := range []string{"fs_read", "fs_list", "fs_search", "memory_search"} {
		if !observedTools[allowed] {
			t.Fatalf("expected research child to see tool %q, got %v", allowed, observedTools)
		}
	}
	for _, forbidden := range []string{"fs_write", "fs_edit", "fs_delete", "shell_exec", "spawn_subagent", "memory_propose", "job_kill"} {
		if observedTools[forbidden] {
			t.Fatalf("research child must NOT see tool %q, got %v", forbidden, observedTools)
		}
	}
	if !strings.Contains(readContent, "owl-microkernel") {
		t.Fatalf("expected fs_read inside research child to succeed, got %q", readContent)
	}
	if len(toolErrResults) != 2 {
		t.Fatalf("expected fs_write and shell_exec to be blocked, got %v", toolErrResults)
	}
	for _, msg := range toolErrResults {
		if !strings.Contains(msg, "not permitted") {
			t.Fatalf("expected permission denial message, got %q", msg)
		}
	}
	mu.Unlock()

	// Ensure fs_write never created hacked.txt.
	if _, statErr := os.Stat(filepath.Join(env.wsDir, "hacked.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("forbidden fs_write unexpectedly created hacked.txt")
	}

	// Verify parent events contain ONLY subagent_spawned and subagent_completed (context isolated!).
	parentEvents, err := env.store.ListEvents(ctx, parent.ID)
	if err != nil {
		t.Fatalf("list parent events: %v", err)
	}
	if len(parentEvents) != 2 {
		t.Fatalf("expected exactly 2 events on parent (spawned + completed), got %d", len(parentEvents))
	}
	if parentEvents[0].EventType != sdk.EventSubagentSpawned {
		t.Fatalf("expected first parent event subagent_spawned, got %s", parentEvents[0].EventType)
	}
	if parentEvents[1].EventType != sdk.EventSubagentCompleted {
		t.Fatalf("expected second parent event subagent_completed, got %s", parentEvents[1].EventType)
	}

	var completed subagent.SubagentCompletedPayload
	if err := json.Unmarshal(parentEvents[1].Payload, &completed); err != nil {
		t.Fatalf("unmarshal subagent_completed payload: %v", err)
	}
	if completed.ChildSessionID != res.ChildSessionID || !strings.Contains(completed.Summary, "owl-microkernel") {
		t.Fatalf("unexpected subagent_completed payload: %+v", completed)
	}

	// Verify child session kept its own full tool trail privately.
	childEvents, err := env.store.ListEvents(ctx, res.ChildSessionID)
	if err != nil {
		t.Fatalf("list child events: %v", err)
	}
	if len(childEvents) < 5 {
		t.Fatalf("expected rich isolated events in child session, got %d", len(childEvents))
	}
}

func TestAsyncWorkerSubagentJobAndParentWakeup(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	parent, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Async Parent",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	workerStarted := make(chan struct{})
	releaseWorker := make(chan struct{})
	parentWakeupDone := make(chan string, 1)

	var (
		mu                sync.Mutex
		workerToolsSeen   map[string]bool
		parentCallbackMsg string
	)

	provider := &scriptedProvider{
		fn: func(callCtx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if req.SessionID == parent.ID {
				// Wakeup turn triggered by JobManager callback.
				var lastUser string
				for _, m := range req.Messages {
					if m.Role == "user" {
						lastUser = m.Content
					}
				}
				mu.Lock()
				parentCallbackMsg = lastUser
				mu.Unlock()
				reply := "Parent acknowledged async worker completion."
				select {
				case parentWakeupDone <- reply:
				default:
				}
				return []sdk.ChatChunk{{ContentDelta: reply, FinishReason: "stop"}}, nil
			}

			// Child worker turn.
			mu.Lock()
			workerToolsSeen = toolNames(req.Tools)
			mu.Unlock()

			select {
			case <-workerStarted:
			default:
				close(workerStarted)
			}

			select {
			case <-releaseWorker:
			case <-callCtx.Done():
				return nil, callCtx.Err()
			}
			return []sdk.ChatChunk{{
				ContentDelta: "Worker completed refactoring successfully.",
				FinishReason: "stop",
			}}, nil
		},
	}

	sched, orch := env.newSchedulerAndOrchestrator(provider)

	res, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: parent.ID,
		ParentRunID:     "run-async-1",
		Role:            subagent.RoleWorker,
		Task:            "Refactor module X in background",
		Async:           true,
	})
	if err != nil {
		t.Fatalf("Spawn async worker: %v", err)
	}
	if !res.Async || res.JobID == "" || res.Status != sdk.SessionStatusRunning {
		t.Fatalf("unexpected async SpawnResult: %+v", res)
	}

	// Wait for worker goroutine to start running.
	select {
	case <-workerStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for async worker to start")
	}

	// Verify background_jobs row is persisted with job_type='subagent' and running status.
	job, err := env.jobMgr.Get(ctx, res.JobID)
	if err != nil {
		t.Fatalf("get background job: %v", err)
	}
	if job.JobType != jobs.JobTypeSubagent ||
		job.Status != jobs.StatusRunning ||
		job.SessionID != parent.ID ||
		job.NotifyMode != jobs.NotifyModeWakeupAgent ||
		!strings.HasPrefix(job.Description, "[worker] ") {
		t.Fatalf("unexpected running background job: %+v", job)
	}
	if orch.ActiveCount(parent.ID) != 1 {
		t.Fatalf("expected active count 1 while async worker runs, got %d", orch.ActiveCount(parent.ID))
	}

	// Verify worker sees full workspace tools (including fs_write, shell_exec, spawn_subagent).
	mu.Lock()
	for _, want := range []string{"fs_read", "fs_write", "fs_edit", "fs_delete", "shell_exec", "spawn_subagent"} {
		if !workerToolsSeen[want] {
			t.Fatalf("expected worker to see tool %q, got %v", want, workerToolsSeen)
		}
	}
	mu.Unlock()

	// Release worker and wait for parent wakeup turn!
	close(releaseWorker)

	select {
	case reply := <-parentWakeupDone:
		if !strings.Contains(reply, "acknowledged") {
			t.Fatalf("unexpected parent wakeup reply: %q", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for parent wakeup turn after async worker completion")
	}

	if err := sched.WaitIdle(ctx, parent.ID); err != nil {
		t.Fatalf("wait parent idle: %v", err)
	}
	if err := sched.WaitIdle(ctx, res.ChildSessionID); err != nil {
		t.Fatalf("wait child idle: %v", err)
	}

	// Verify background job transitioned to completed with summary.
	finalJob, err := env.jobMgr.Get(ctx, res.JobID)
	if err != nil {
		t.Fatalf("get finalized job: %v", err)
	}
	if finalJob.Status != jobs.StatusCompleted || !strings.Contains(finalJob.ResultSummary, "Worker completed refactoring") {
		t.Fatalf("unexpected finalized job: %+v", finalJob)
	}
	if orch.ActiveCount(parent.ID) != 0 {
		t.Fatalf("expected active count 0 after async completion, got %d", orch.ActiveCount(parent.ID))
	}

	// Verify parent wakeup LLM received the job callback with worker summary.
	mu.Lock()
	cbMsg := parentCallbackMsg
	mu.Unlock()
	if !strings.Contains(cbMsg, "[Background Job Callback]") || !strings.Contains(cbMsg, "Worker completed refactoring") {
		t.Fatalf("expected parent wakeup prompt to contain worker callback summary, got %q", cbMsg)
	}

	// Verify parent session events include subagent_spawned, subagent_completed, job_callback, assistant_message.
	events, err := env.store.ListEvents(ctx, parent.ID)
	if err != nil {
		t.Fatalf("list parent events: %v", err)
	}
	seen := map[sdk.EventType]bool{}
	for _, ev := range events {
		seen[ev.EventType] = true
	}
	for _, want := range []sdk.EventType{
		sdk.EventSubagentSpawned,
		sdk.EventSubagentCompleted,
		sdk.EventJobCallback,
		sdk.EventAssistantMessage,
	} {
		if !seen[want] {
			t.Fatalf("expected parent event %s, got events: %+v", want, seen)
		}
	}
}

func TestAsyncWorkerSubagentApprovalBubbling(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	parent, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Bubbling Parent",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	parentWakeup := make(chan struct{}, 1)
	var (
		mu        sync.Mutex
		childTurn int
	)
	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if req.SessionID == parent.ID {
				select {
				case parentWakeup <- struct{}{}:
				default:
				}
				return []sdk.ChatChunk{{ContentDelta: "Parent received bubbled worker result.", FinishReason: "stop"}}, nil
			}

			mu.Lock()
			childTurn++
			turn := childTurn
			mu.Unlock()

			if turn == 1 {
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{{
						ID:        "tc-write-1",
						Name:      "fs_write",
						Arguments: json.RawMessage(`{"path":"created.txt","content":"hello from worker"}`),
					}},
					FinishReason: "tool_calls",
				}}, nil
			}
			return []sdk.ChatChunk{{ContentDelta: "Created created.txt after approval.", FinishReason: "stop"}}, nil
		},
	}

	sched, orch := env.newSchedulerAndOrchestrator(provider)

	res, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: parent.ID,
		Role:            subagent.RoleWorker,
		Task:            "Create created.txt",
		Async:           true,
	})
	if err != nil {
		t.Fatalf("Spawn async worker: %v", err)
	}

	// Wait until bubbled pending approval appears on the root (parent) session.
	var pendingRec *approval.ApprovalRecord
	waitUntil(t, 5*time.Second, "bubbled pending approval on parent", func() bool {
		list, listErr := env.approvalMgr.ListPending(ctx, parent.ID)
		if listErr != nil || len(list) == 0 {
			return false
		}
		rec := list[0]
		pendingRec = &rec
		return true
	})

	if pendingRec.SessionID != parent.ID ||
		pendingRec.OriginSessionID != res.ChildSessionID ||
		pendingRec.SourceType != approval.SourceTypeSubagent ||
		pendingRec.SourceID != subagent.RoleWorker {
		t.Fatalf("unexpected bubbled approval record: %+v", pendingRec)
	}

	// While waiting for approval, job must remain running and slot remains held.
	job, err := env.jobMgr.Get(ctx, res.JobID)
	if err != nil {
		t.Fatalf("get job while waiting approval: %v", err)
	}
	if job.Status != jobs.StatusRunning {
		t.Fatalf("expected async job to stay running during approval wait, got %q", job.Status)
	}
	if orch.ActiveCount(parent.ID) != 1 {
		t.Fatalf("expected active count 1 during approval wait, got %d", orch.ActiveCount(parent.ID))
	}

	// Approve the bubbled ticket; child resumes, writes the file, completes, and wakes parent!
	if _, err := sched.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      pendingRec.ID,
		Approved:        true,
		OperatorChannel: session.DefaultChannelDesktop,
		OperatorID:      "local",
	}, nil); err != nil {
		t.Fatalf("ResumeAfterApproval: %v", err)
	}

	select {
	case <-parentWakeup:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for parent wakeup after approval resume")
	}

	if err := sched.WaitIdle(ctx, parent.ID); err != nil {
		t.Fatalf("wait parent idle: %v", err)
	}
	if err := sched.WaitIdle(ctx, res.ChildSessionID); err != nil {
		t.Fatalf("wait child idle: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(env.wsDir, "created.txt"))
	if err != nil {
		t.Fatalf("read created.txt: %v", err)
	}
	if string(data) != "hello from worker" {
		t.Fatalf("unexpected file content %q", string(data))
	}

	finalJob, err := env.jobMgr.Get(ctx, res.JobID)
	if err != nil {
		t.Fatalf("get finalized job: %v", err)
	}
	if finalJob.Status != jobs.StatusCompleted || !strings.Contains(finalJob.ResultSummary, "Created created.txt") {
		t.Fatalf("unexpected finalized job: %+v", finalJob)
	}
	if orch.ActiveCount(parent.ID) != 0 {
		t.Fatalf("expected active count 0 after completion, got %d", orch.ActiveCount(parent.ID))
	}
}

func TestMaxSubagentDepthEnforcement(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Explicitly set live MaxSubagentDepth = 2.
	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"max_subagent_depth": 2,
		},
	}); err != nil {
		t.Fatalf("update max_subagent_depth: %v", err)
	}

	var (
		mu          sync.Mutex
		toolsBySess = make(map[string]map[string]bool)
	)
	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			toolsBySess[req.SessionID] = toolNames(req.Tools)
			mu.Unlock()
			return []sdk.ChatChunk{{ContentDelta: "done", FinishReason: "stop"}}, nil
		},
	}

	_, orch := env.newSchedulerAndOrchestrator(provider)

	root, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Depth Root",
	})
	if err != nil {
		t.Fatalf("create root: %v", err)
	}

	// Depth 0 -> Depth 1: allowed; depth-1 worker should still see spawn_subagent.
	d1, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: root.ID,
		Role:            subagent.RoleWorker,
		Task:            "depth 1 task",
	})
	if err != nil {
		t.Fatalf("depth 1 spawn failed: %v", err)
	}
	mu.Lock()
	d1HasSpawn := toolsBySess[d1.ChildSessionID][subagent.ToolNameSpawnSubagent]
	mu.Unlock()
	if !d1HasSpawn {
		t.Fatalf("expected depth-1 worker (maxDepth=2) to see spawn_subagent")
	}

	// Depth 1 -> Depth 2: allowed; depth-2 worker reaches maxDepth, so spawn_subagent MUST be hidden!
	d2, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: d1.ChildSessionID,
		Role:            subagent.RoleWorker,
		Task:            "depth 2 task",
	})
	if err != nil {
		t.Fatalf("depth 2 spawn failed: %v", err)
	}
	mu.Lock()
	d2HasSpawn := toolsBySess[d2.ChildSessionID][subagent.ToolNameSpawnSubagent]
	mu.Unlock()
	if d2HasSpawn {
		t.Fatalf("expected depth-2 grandchild (maxDepth=2) to have spawn_subagent hidden")
	}

	// Depth 2 -> Depth 3: MUST fail with ErrMaxSubagentDepth.
	_, err = orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: d2.ChildSessionID,
		Role:            subagent.RoleResearch,
		Task:            "depth 3 task should fail",
	})
	if !errors.Is(err, subagent.ErrMaxSubagentDepth) {
		t.Fatalf("expected ErrMaxSubagentDepth at depth 3, got %v", err)
	}
}

func TestMaxConcurrentSubagentsEnforcementAndRelease(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if _, err := env.cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"max_concurrent_subagents": 2,
		},
	}); err != nil {
		t.Fatalf("update max_concurrent_subagents: %v", err)
	}

	releaseAll := make(chan struct{})
	provider := &scriptedProvider{
		fn: func(callCtx context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			select {
			case <-releaseAll:
				return []sdk.ChatChunk{{ContentDelta: "completed", FinishReason: "stop"}}, nil
			case <-callCtx.Done():
				return nil, callCtx.Err()
			}
		},
	}

	sched, orch := env.newSchedulerAndOrchestrator(provider)

	rootA, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Root A",
	})
	if err != nil {
		t.Fatalf("create rootA: %v", err)
	}
	rootB, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Root B",
	})
	if err != nil {
		t.Fatalf("create rootB: %v", err)
	}

	// Spawn 2 concurrent async subagents on rootA (fills limit=2).
	r1, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootA.ID,
		Role:            subagent.RoleWorker,
		Task:            "concurrent job 1",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	})
	if err != nil {
		t.Fatalf("spawn 1: %v", err)
	}
	r2, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootA.ID,
		Role:            subagent.RoleWorker,
		Task:            "concurrent job 2",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	})
	if err != nil {
		t.Fatalf("spawn 2: %v", err)
	}
	if orch.ActiveCount(rootA.ID) != 2 {
		t.Fatalf("expected active count 2 on rootA, got %d", orch.ActiveCount(rootA.ID))
	}

	// 3rd spawn under rootA MUST fail with ErrMaxConcurrentSubagents.
	if _, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootA.ID,
		Role:            subagent.RoleResearch,
		Task:            "concurrent job 3 should fail",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	}); !errors.Is(err, subagent.ErrMaxConcurrentSubagents) {
		t.Fatalf("expected ErrMaxConcurrentSubagents on rootA, got %v", err)
	}

	// Nested spawn from r1 (same rootA) MUST also be counted against rootA's limit!
	if _, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: r1.ChildSessionID,
		Role:            subagent.RoleResearch,
		Task:            "nested job under rootA should fail",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	}); !errors.Is(err, subagent.ErrMaxConcurrentSubagents) {
		t.Fatalf("expected ErrMaxConcurrentSubagents for nested spawn under rootA, got %v", err)
	}

	// Separate root session rootB MUST NOT be blocked by rootA's slots.
	rB, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootB.ID,
		Role:            subagent.RoleResearch,
		Task:            "rootB independent job",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	})
	if err != nil {
		t.Fatalf("expected rootB to have independent concurrency limit, got %v", err)
	}
	if orch.ActiveCount(rootB.ID) != 1 {
		t.Fatalf("expected active count 1 on rootB, got %d", orch.ActiveCount(rootB.ID))
	}

	// Cancel r1 via JobManager.Kill and verify slot is released cleanly!
	if err := env.jobMgr.Kill(ctx, r1.JobID); err != nil {
		t.Fatalf("kill r1 job: %v", err)
	}
	waitUntil(t, 5*time.Second, "rootA active count decrements to 1 after cancel", func() bool {
		return orch.ActiveCount(rootA.ID) == 1
	})

	// Now a new spawn on rootA MUST succeed!
	r3, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: rootA.ID,
		Role:            subagent.RoleResearch,
		Task:            "replacement job after cancel",
		Async:           true,
		NotifyMode:      jobs.NotifyModeNotifyOnly,
	})
	if err != nil {
		t.Fatalf("expected spawn after slot release to succeed, got %v", err)
	}
	if orch.ActiveCount(rootA.ID) != 2 {
		t.Fatalf("expected active count 2 on rootA after replacement, got %d", orch.ActiveCount(rootA.ID))
	}

	// Unblock all remaining subagents and verify every slot releases cleanly back to 0.
	close(releaseAll)
	waitUntil(t, 5*time.Second, "all slots released on rootA and rootB", func() bool {
		return orch.ActiveCount(rootA.ID) == 0 && orch.ActiveCount(rootB.ID) == 0
	})

	for _, id := range []string{r1.ChildSessionID, r2.ChildSessionID, r3.ChildSessionID, rB.ChildSessionID} {
		_ = sched.WaitIdle(ctx, id)
	}
}

func TestChatModeReadonlyEnforcement(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	var (
		mu            sync.Mutex
		chatChildTool map[string]bool
	)
	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			chatChildTool = toolNames(req.Tools)
			mu.Unlock()
			return []sdk.ChatChunk{{ContentDelta: "Chat research complete.", FinishReason: "stop"}}, nil
		},
	}

	_, orch := env.newSchedulerAndOrchestrator(provider)
	spawnTool := subagent.NewSpawnTool(orch)

	chatSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Pure Chat",
	})
	if err != nil {
		t.Fatalf("create chat session: %v", err)
	}

	// 1. Research role is allowed in Chat mode and keeps child in Chat mode without workspace.
	res, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: chatSess.ID,
		Role:            subagent.RoleResearch,
		Task:            "Search memory for user preferences",
	})
	if err != nil {
		t.Fatalf("expected research role allowed in chat mode, got %v", err)
	}
	child, err := env.store.GetSession(ctx, res.ChildSessionID)
	if err != nil {
		t.Fatalf("get chat research child: %v", err)
	}
	if child.Mode != sdk.SessionModeChat || child.WorkspaceID != "" {
		t.Fatalf("expected chat mode child without workspace, got %+v", child)
	}

	mu.Lock()
	if !chatChildTool["memory_search"] {
		t.Fatalf("expected chat research child to see memory_search, got %v", chatChildTool)
	}
	for _, nonChat := range []string{"fs_read", "fs_list", "fs_search", "fs_write", "shell_exec"} {
		if chatChildTool[nonChat] {
			t.Fatalf("chat research child must NOT see non-chat tool %q, got %v", nonChat, chatChildTool)
		}
	}
	mu.Unlock()

	// 2. Worker role is rejected in Chat mode by Orchestrator.Spawn.
	if _, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: chatSess.ID,
		Role:            subagent.RoleWorker,
		Task:            "Write code in workspace",
	}); !errors.Is(err, subagent.ErrChatModeRestricted) {
		t.Fatalf("expected ErrChatModeRestricted for worker in chat mode, got %v", err)
	}

	// 3. SpawnTool enforces the same restriction in both EvaluateRisk and Execute.
	chatExecCtx := sdk.ToolExecContext{
		SessionID: chatSess.ID,
		RunID:     "run-chat-1",
		Mode:      sdk.SessionModeChat,
	}
	workerArgs := json.RawMessage(`{"role":"worker","task":"edit files"}`)
	if _, _, err := spawnTool.EvaluateRisk(ctx, chatExecCtx, workerArgs); !errors.Is(err, subagent.ErrChatModeRestricted) {
		t.Fatalf("expected EvaluateRisk to reject worker in chat mode with ErrChatModeRestricted, got %v", err)
	}
	toolRes, err := spawnTool.Execute(ctx, chatExecCtx, workerArgs)
	if !errors.Is(err, subagent.ErrChatModeRestricted) || !toolRes.IsError {
		t.Fatalf("expected Execute to reject worker in chat mode, got res=%+v err=%v", toolRes, err)
	}

	// Research role evaluates as L1 Auto in Chat mode.
	risk, _, err := spawnTool.EvaluateRisk(ctx, chatExecCtx, json.RawMessage(`{"task":"look up preference"}`))
	if err != nil || risk != sdk.RiskL1Auto {
		t.Fatalf("expected RiskL1Auto for default research role in chat mode, got risk=%q err=%v", risk, err)
	}
}

func TestSpawnToolEndToEndViaRegistry(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	readmePath := filepath.Join(env.wsDir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Owl\nPure Go desktop agent.\n"), 0o600); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	var (
		mu          sync.Mutex
		parentTurns int
		childTurns  int
	)

	var parentTaskID string
	var parentChatID string

	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			mu.Lock()
			defer mu.Unlock()

			switch req.SessionID {
			case parentTaskID:
				parentTurns++
				if parentTurns == 1 {
					// Omit "role" to verify SpawnTool defaults to "research".
					return []sdk.ChatChunk{{
						ToolCalls: []sdk.ToolCall{{
							ID:        "tc-spawn-1",
							Name:      subagent.ToolNameSpawnSubagent,
							Arguments: json.RawMessage(`{"task":"Summarize README.md"}`),
						}},
						FinishReason: "tool_calls",
					}}, nil
				}
				var spawnJSON string
				for _, m := range req.Messages {
					if m.Role == "tool" && m.ToolCallID == "tc-spawn-1" {
						spawnJSON = m.Content
					}
				}
				var parsed subagent.SpawnResult
				if err := json.Unmarshal([]byte(spawnJSON), &parsed); err != nil {
					return nil, fmt.Errorf("invalid spawn_subagent tool result JSON %q: %w", spawnJSON, err)
				}
				return []sdk.ChatChunk{{
					ContentDelta: fmt.Sprintf("Subagent (%s) reported: %s", parsed.Role, parsed.Summary),
					FinishReason: "stop",
				}}, nil

			case parentChatID:
				// Chat session tries to spawn a non-readonly worker via spawn_subagent.
				var gotToolError string
				for _, m := range req.Messages {
					if m.Role == "tool" && m.ToolCallID == "tc-chat-worker" {
						gotToolError = m.Content
					}
				}
				if gotToolError == "" {
					return []sdk.ChatChunk{{
						ToolCalls: []sdk.ToolCall{{
							ID:        "tc-chat-worker",
							Name:      subagent.ToolNameSpawnSubagent,
							Arguments: json.RawMessage(`{"role":"worker","task":"modify repo"}`),
						}},
						FinishReason: "tool_calls",
					}}, nil
				}
				return []sdk.ChatChunk{{
					ContentDelta: "Blocked as expected: " + gotToolError,
					FinishReason: "stop",
				}}, nil

			default:
				// Child research subagent turn.
				childTurns++
				if childTurns == 1 {
					return []sdk.ChatChunk{{
						ToolCalls: []sdk.ToolCall{{
							ID:        "tc-child-read",
							Name:      "fs_read",
							Arguments: json.RawMessage(`{"path":"README.md"}`),
						}},
						FinishReason: "tool_calls",
					}}, nil
				}
				var readmeContent string
				for _, m := range req.Messages {
					if m.Role == "tool" && m.ToolCallID == "tc-child-read" {
						readmeContent = m.Content
					}
				}
				if !strings.Contains(readmeContent, "Pure Go desktop agent") {
					return nil, fmt.Errorf("expected child fs_read to return README content, got %q", readmeContent)
				}
				return []sdk.ChatChunk{{
					ContentDelta: "README describes Owl as a Pure Go desktop agent.",
					FinishReason: "stop",
				}}, nil
			}
		},
	}

	sched, _ := env.newSchedulerAndOrchestrator(provider)

	// Verify SpawnTool is registered and exposed in Chat mode schema list.
	registeredTool, ok := env.toolReg.Get(subagent.ToolNameSpawnSubagent)
	if !ok || !registeredTool.AllowedInChat() {
		t.Fatalf("expected spawn_subagent registered with AllowedInChat=true")
	}
	chatSchemas := toolNames(env.toolReg.SchemasForMode(sdk.SessionModeChat))
	if !chatSchemas[subagent.ToolNameSpawnSubagent] {
		t.Fatalf("expected spawn_subagent in Chat mode schemas, got %v", chatSchemas)
	}

	// End-to-end Task turn invoking spawn_subagent through Registry + ApprovalMgr + Scheduler.
	taskSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "E2E Task",
	})
	if err != nil {
		t.Fatalf("create task session: %v", err)
	}
	parentTaskID = taskSess.ID

	outcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: taskSess.ID,
		Content:   "Delegate reading README.md to a research subagent.",
	})
	if err != nil {
		t.Fatalf("RunSync task session: %v", err)
	}
	if outcome.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected idle outcome, got %+v", outcome)
	}
	if !strings.Contains(outcome.Content, "Subagent (research) reported: README describes Owl as a Pure Go desktop agent.") {
		t.Fatalf("unexpected parent final response: %q", outcome.Content)
	}

	// End-to-end Chat turn attempting worker role via spawn_subagent -> cleanly denied and fed back to LLM.
	chatSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "E2E Chat",
	})
	if err != nil {
		t.Fatalf("create chat session: %v", err)
	}
	parentChatID = chatSess.ID

	chatOutcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: chatSess.ID,
		Content:   "Spawn a worker to edit files.",
	})
	if err != nil {
		t.Fatalf("RunSync chat session: %v", err)
	}
	if chatOutcome.Status != sdk.SessionStatusIdle || !strings.Contains(chatOutcome.Content, "Blocked as expected:") {
		t.Fatalf("expected clean denial in chat session, got %+v", chatOutcome)
	}
}

func TestSyncWorkerSubagentApprovalBubblingAndCancelCascade(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	parent, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Sync Bubble Parent",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	asyncStarted := make(chan struct{})
	provider := &scriptedProvider{
		fn: func(callCtx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			// Distinguish sync approval task vs async cancel task by prompt text.
			for _, m := range req.Messages {
				if m.Role == "user" && strings.Contains(m.Content, "block until cancelled") {
					select {
					case <-asyncStarted:
					default:
						close(asyncStarted)
					}
					<-callCtx.Done()
					return nil, callCtx.Err()
				}
				if m.Role == "tool" && m.ToolCallID == "tc-sync-write" {
					return []sdk.ChatChunk{{
						ContentDelta: "sync_bubble.txt written after approval",
						FinishReason: "stop",
					}}, nil
				}
			}
			return []sdk.ChatChunk{{
				ToolCalls: []sdk.ToolCall{{
					ID:        "tc-sync-write",
					Name:      "fs_write",
					Arguments: json.RawMessage(`{"path":"sync_bubble.txt","content":"needs approval"}`),
				}},
				FinishReason: "tool_calls",
			}}, nil
		},
	}

	sched, orch := env.newSchedulerAndOrchestrator(provider)

	// 1. Sync worker hitting L2 fs_write MUST stay blocked waiting for the bubbled approval
	// instead of returning prematurely to the parent agent.
	type syncOut struct {
		res *subagent.SpawnResult
		err error
	}
	syncDone := make(chan syncOut, 1)
	go func() {
		res, err := orch.Spawn(ctx, subagent.SpawnRequest{
			ParentSessionID: parent.ID,
			Role:            subagent.RoleWorker,
			Task:            "Write sync_bubble.txt",
			Async:           false,
		})
		syncDone <- syncOut{res: res, err: err}
	}()

	var pendingTicket *approval.ApprovalRecord
	waitUntil(t, 5*time.Second, "bubbled approval ticket for sync worker", func() bool {
		list, err := env.approvalMgr.ListPending(ctx, parent.ID)
		if err != nil || len(list) == 0 {
			return false
		}
		rec := list[0]
		pendingTicket = &rec
		return true
	})

	// Confirm Spawn has NOT returned prematurely while approval is still pending.
	select {
	case early := <-syncDone:
		t.Fatalf("sync spawn returned prematurely while waiting for approval: res=%+v err=%v", early.res, early.err)
	case <-time.After(150 * time.Millisecond):
	}

	// Approve the bubbled ticket; child resumes, writes sync_bubble.txt, and finishes.
	if _, err := sched.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      pendingTicket.ID,
		Approved:        true,
		OperatorChannel: session.DefaultChannelDesktop,
		OperatorID:      "desktop-user",
	}, nil); err != nil {
		t.Fatalf("ResumeAfterApproval: %v", err)
	}

	var syncRes *subagent.SpawnResult
	select {
	case out := <-syncDone:
		if out.err != nil {
			t.Fatalf("sync spawn returned unexpected error after approval: %v", out.err)
		}
		syncRes = out.res
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for sync spawn to finish after approval")
	}

	if syncRes.Status != sdk.SessionStatusIdle || !strings.Contains(syncRes.Summary, "sync_bubble.txt written after approval") {
		t.Fatalf("expected completed idle syncRes with final summary, got %+v", syncRes)
	}
	written, err := os.ReadFile(filepath.Join(env.wsDir, "sync_bubble.txt"))
	if err != nil || string(written) != "needs approval" {
		t.Fatalf("expected sync_bubble.txt written to workspace, got %q err=%v", string(written), err)
	}
	if orch.ActiveCount(parent.ID) != 0 {
		t.Fatalf("expected sync spawn slot released after completion, got %d", orch.ActiveCount(parent.ID))
	}

	// 2. Async worker cancelled via parent scheduler.CancelSession cascades cleanly and frees slot.
	asyncRes, err := orch.Spawn(ctx, subagent.SpawnRequest{
		ParentSessionID: parent.ID,
		Role:            subagent.RoleWorker,
		Task:            "block until cancelled",
		Async:           true,
	})
	if err != nil {
		t.Fatalf("async spawn: %v", err)
	}

	select {
	case <-asyncStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for async worker to start")
	}

	if err := sched.CancelSession(ctx, parent.ID); err != nil {
		t.Fatalf("CancelSession parent: %v", err)
	}

	waitUntil(t, 5*time.Second, "async worker slot released after parent cancel", func() bool {
		return orch.ActiveCount(parent.ID) == 0
	})

	job, err := env.jobMgr.Get(ctx, asyncRes.JobID)
	if err != nil {
		t.Fatalf("get cancelled job: %v", err)
	}
	if job.Status != jobs.StatusCancelled {
		t.Fatalf("expected async job status cancelled after parent CancelSession, got %q", job.Status)
	}
}

func TestSpawnToolAsyncEndToEndViaRegistry(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	parentSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "Async Tool E2E",
	})
	if err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	releaseWorker := make(chan struct{})
	parentWakeupCh := make(chan string, 1)

	var (
		mu          sync.Mutex
		parentTurns int
		spawnedJob  string
	)
	provider := &scriptedProvider{
		fn: func(callCtx context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			if req.SessionID == parentSess.ID {
				mu.Lock()
				parentTurns++
				turn := parentTurns
				mu.Unlock()

				switch turn {
				case 1:
					return []sdk.ChatChunk{{
						ToolCalls: []sdk.ToolCall{{
							ID:        "tc-spawn-async",
							Name:      subagent.ToolNameSpawnSubagent,
							Arguments: json.RawMessage(`{"role":"worker","task":"Run async background work","async":true}`),
						}},
						FinishReason: "tool_calls",
					}}, nil
				case 2:
					for _, m := range req.Messages {
						if m.Role == "tool" && m.ToolCallID == "tc-spawn-async" {
							var parsed subagent.SpawnResult
							if err := json.Unmarshal([]byte(m.Content), &parsed); err != nil {
								return nil, err
							}
							mu.Lock()
							spawnedJob = parsed.JobID
							mu.Unlock()
						}
					}
					return []sdk.ChatChunk{{
						ContentDelta: "Dispatched async worker.",
						FinishReason: "stop",
					}}, nil
				default:
					var lastUser string
					for _, m := range req.Messages {
						if m.Role == "user" {
							lastUser = m.Content
						}
					}
					reply := "Async wakeup handled: " + lastUser
					select {
					case parentWakeupCh <- reply:
					default:
					}
					return []sdk.ChatChunk{{
						ContentDelta: reply,
						FinishReason: "stop",
					}}, nil
				}
			}

			// Async child worker.
			select {
			case <-releaseWorker:
			case <-callCtx.Done():
				return nil, callCtx.Err()
			}
			return []sdk.ChatChunk{{
				ContentDelta: "Async worker finished task Z.",
				FinishReason: "stop",
			}}, nil
		},
	}

	sched, orch := env.newSchedulerAndOrchestrator(provider)

	outcome, err := sched.RunSync(ctx, session.SendMessageInput{
		SessionID: parentSess.ID,
		Content:   "Run a worker asynchronously.",
	})
	if err != nil {
		t.Fatalf("RunSync parent: %v", err)
	}
	if outcome.Status != sdk.SessionStatusIdle || outcome.Content != "Dispatched async worker." {
		t.Fatalf("unexpected initial parent outcome: %+v", outcome)
	}

	mu.Lock()
	jobID := spawnedJob
	mu.Unlock()
	if jobID == "" {
		t.Fatalf("expected non-empty JobID from async spawn_subagent tool result")
	}

	close(releaseWorker)

	select {
	case wakeupReply := <-parentWakeupCh:
		if !strings.Contains(wakeupReply, "Async worker finished task Z.") {
			t.Fatalf("expected parent wakeup reply to include worker summary, got %q", wakeupReply)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for async tool parent wakeup")
	}

	if err := sched.WaitIdle(ctx, parentSess.ID); err != nil {
		t.Fatalf("wait parent idle: %v", err)
	}
	if orch.ActiveCount(parentSess.ID) != 0 {
		t.Fatalf("expected active count 0 after async tool completion, got %d", orch.ActiveCount(parentSess.ID))
	}
}
