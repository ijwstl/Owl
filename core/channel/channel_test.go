package channel_test

import (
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
	"github.com/owl-agent/owl/core/channel"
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

type mockChannelAdapter struct {
	id string

	mu        sync.Mutex
	started   bool
	stopped   int
	onEvent   func(sdk.ChannelEvent)
	messages  []sdk.OutboundMessage
	approvals []sdk.ApprovalRequest
	verifyFn  func(ctx context.Context, channelUserID string) (bool, error)
}

func newMockAdapter(id string, verifyFn func(ctx context.Context, channelUserID string) (bool, error)) *mockChannelAdapter {
	return &mockChannelAdapter{
		id:       id,
		verifyFn: verifyFn,
	}
}

func (a *mockChannelAdapter) ID() string { return a.id }

func (a *mockChannelAdapter) Start(_ context.Context, onEvent func(sdk.ChannelEvent)) error {
	a.mu.Lock()
	a.started = true
	a.onEvent = onEvent
	a.mu.Unlock()
	return nil
}

func (a *mockChannelAdapter) Stop(context.Context) error {
	a.mu.Lock()
	a.stopped++
	a.mu.Unlock()
	return nil
}

func (a *mockChannelAdapter) SendMessage(_ context.Context, msg sdk.OutboundMessage) error {
	a.mu.Lock()
	a.messages = append(a.messages, msg)
	a.mu.Unlock()
	return nil
}

func (a *mockChannelAdapter) SendApprovalCard(_ context.Context, req sdk.ApprovalRequest) error {
	a.mu.Lock()
	a.approvals = append(a.approvals, req)
	a.mu.Unlock()
	return nil
}

func (a *mockChannelAdapter) VerifyOperator(ctx context.Context, channelUserID string) (bool, error) {
	a.mu.Lock()
	fn := a.verifyFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, channelUserID)
	}
	return true, nil
}

func (a *mockChannelAdapter) SetVerifyFn(fn func(ctx context.Context, channelUserID string) (bool, error)) {
	a.mu.Lock()
	a.verifyFn = fn
	a.mu.Unlock()
}

func (a *mockChannelAdapter) Messages() []sdk.OutboundMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]sdk.OutboundMessage, len(a.messages))
	copy(out, a.messages)
	return out
}

func (a *mockChannelAdapter) ApprovalCards() []sdk.ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]sdk.ApprovalRequest, len(a.approvals))
	copy(out, a.approvals)
	return out
}

func (a *mockChannelAdapter) StopCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

func (a *mockChannelAdapter) Emit(evt sdk.ChannelEvent) {
	a.mu.Lock()
	fn := a.onEvent
	a.mu.Unlock()
	if fn != nil {
		fn(evt)
	}
}

type testEnv struct {
	t           *testing.T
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
	if _, err := cfgMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"roles": map[string]any{
				"primary_provider_id": "openai",
				"primary_model":       "gpt-4o-mini",
			},
		},
	}); err != nil {
		t.Fatalf("update config roles: %v", err)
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
		promptComp:  promptComp,
		bus:         bus,
		store:       store,
	}
}

func (e *testEnv) newGateway(provider sdk.ModelProvider) (*channel.Gateway, *session.Scheduler) {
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
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return provider, "gpt-4o-mini", nil
		},
		AppCtx: context.Background(),
	})

	gw := channel.NewGateway(channel.GatewayDeps{
		DB:          e.db,
		Scheduler:   sched,
		Store:       e.store,
		WsMgr:       e.wsMgr,
		ApprovalMgr: e.approvalMgr,
		JobMgr:      e.jobMgr,
		CfgMgr:      e.cfgMgr,
		Bus:         e.bus,
		LogMgr:      e.logMgr,
	})
	e.t.Cleanup(func() { _ = gw.Close() })
	return gw, sched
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
	t.Fatalf("timed out waiting for %s", desc)
}

func TestBindingStoreCRUDAndOwnerPreservation(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	bs := channel.NewBindingStore(env.db)

	s1, err := env.store.CreateSession(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "S1"})
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	s2, err := env.store.CreateSession(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "S2"})
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}

	// Missing binding returns sdk.ErrNotFound.
	if _, err := bs.Get(ctx, "channel:feishu", "chat-1"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound, got %v", err)
	}

	// Initial insert sets owner.
	if err := bs.Upsert(ctx, channel.Binding{
		ChannelID:          "channel:feishu",
		ExternalChatID:     "chat-1",
		SessionID:          s1.ID,
		OwnerChannelUserID: "feishu-owner-1",
	}); err != nil {
		t.Fatalf("upsert initial: %v", err)
	}

	b, err := bs.Get(ctx, "channel:feishu", "chat-1")
	if err != nil {
		t.Fatalf("get initial: %v", err)
	}
	if b.SessionID != s1.ID || b.OwnerChannelUserID != "feishu-owner-1" || b.CreatedAt == 0 || b.UpdatedAt == 0 {
		t.Fatalf("unexpected initial binding: %+v", b)
	}

	// Upsert with empty owner preserves previous owner_channel_user_id and updates session_id.
	time.Sleep(5 * time.Millisecond)
	if err := bs.Upsert(ctx, channel.Binding{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-1",
		SessionID:      s2.ID,
	}); err != nil {
		t.Fatalf("upsert update: %v", err)
	}

	b2, err := bs.Get(ctx, "channel:feishu", "chat-1")
	if err != nil {
		t.Fatalf("get updated: %v", err)
	}
	if b2.SessionID != s2.ID {
		t.Fatalf("expected session_id %s, got %s", s2.ID, b2.SessionID)
	}
	if b2.OwnerChannelUserID != "feishu-owner-1" {
		t.Fatalf("expected owner preserved as feishu-owner-1, got %q", b2.OwnerChannelUserID)
	}
	if b2.UpdatedAt < b.UpdatedAt {
		t.Fatalf("expected updated_at >= %d, got %d", b.UpdatedAt, b2.UpdatedAt)
	}

	// SetOwner updates owner explicitly.
	if err := bs.SetOwner(ctx, "channel:feishu", "chat-1", "feishu-owner-2"); err != nil {
		t.Fatalf("SetOwner: %v", err)
	}
	b3, err := bs.Get(ctx, "channel:feishu", "chat-1")
	if err != nil || b3.OwnerChannelUserID != "feishu-owner-2" {
		t.Fatalf("expected owner feishu-owner-2, got %+v (err=%v)", b3, err)
	}

	// ListForSession returns all channels bound to s2.
	if err := bs.Upsert(ctx, channel.Binding{
		ChannelID:      "channel:desktop",
		ExternalChatID: "win-main",
		SessionID:      s2.ID,
	}); err != nil {
		t.Fatalf("upsert desktop: %v", err)
	}
	list, err := bs.ListForSession(ctx, s2.ID)
	if err != nil {
		t.Fatalf("ListForSession: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 bindings for s2, got %d", len(list))
	}

	// Delete removes binding; second delete returns sdk.ErrNotFound.
	if err := bs.Delete(ctx, "channel:feishu", "chat-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := bs.Delete(ctx, "channel:feishu", "chat-1"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound on second delete, got %v", err)
	}
}

func TestSlashCommandsAcrossChannels(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	runStarted := make(chan struct{}, 1)
	releaseRun := make(chan struct{})
	provider := &scriptedProvider{
		fn: func(runCtx context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			select {
			case runStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseRun:
				return []sdk.ChatChunk{{ContentDelta: "completed response", FinishReason: "stop"}}, nil
			case <-runCtx.Done():
				return nil, runCtx.Err()
			}
		},
	}

	gw, sched := env.newGateway(provider)
	desktop := newMockAdapter("channel:desktop", nil)
	feishu := newMockAdapter("channel:feishu", nil)

	disposeDesktop, err := gw.RegisterAdapter(ctx, desktop)
	if err != nil {
		t.Fatalf("register desktop: %v", err)
	}
	defer func() { _ = disposeDesktop() }()

	disposeFeishu, err := gw.RegisterAdapter(ctx, feishu)
	if err != nil {
		t.Fatalf("register feishu: %v", err)
	}
	defer func() { _ = disposeFeishu() }()

	// Non-slash text and Unix paths are not handled by CommandRouter.
	if res, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "hello normal message",
	}); err != nil || res.Handled {
		t.Fatalf("expected normal text unhandled, got res=%+v err=%v", res, err)
	}
	if res, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/etc/hosts is a path",
	}); err != nil || res.Handled {
		t.Fatalf("expected unix path unhandled, got res=%+v err=%v", res, err)
	}

	// 1. /help via Gateway.HandleEvent sends help reply back to originating channel.
	if err := gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		SenderID:       "user-1",
		Kind:           "message",
		Text:           "/help",
	}); err != nil {
		t.Fatalf("/help HandleEvent: %v", err)
	}
	fMsgs := feishu.Messages()
	if len(fMsgs) != 1 || !strings.Contains(fMsgs[0].Text, "/new") || !strings.Contains(fMsgs[0].Text, "/bind") || !strings.Contains(fMsgs[0].Text, "/export") {
		t.Fatalf("unexpected /help reply: %+v", fMsgs)
	}

	// 2. /new chat on Feishu.
	resNewChat, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		SenderID:       "user-1",
		Text:           "/new chat",
	})
	if err != nil || !resNewChat.Handled || resNewChat.SessionID == "" {
		t.Fatalf("/new chat failed: res=%+v err=%v", resNewChat, err)
	}
	chatSessionID := resNewChat.SessionID
	if !strings.Contains(resNewChat.ReplyText, chatSessionID) {
		t.Fatalf("expected /new chat reply to contain session ID %s, got %q", chatSessionID, resNewChat.ReplyText)
	}
	chatSess, err := env.store.GetSession(ctx, chatSessionID)
	if err != nil || chatSess.Mode != sdk.SessionModeChat {
		t.Fatalf("expected persisted chat session, got %+v err=%v", chatSess, err)
	}

	// Ensure distinct updated_at timestamps for deterministic ordering in /sessions.
	time.Sleep(5 * time.Millisecond)

	// 3. /new task <wsName> (case-insensitive name lookup).
	resNewTask, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		SenderID:       "user-1",
		Text:           "/new task owlproject",
	})
	if err != nil || !resNewTask.Handled || resNewTask.SessionID == "" {
		t.Fatalf("/new task failed: res=%+v err=%v", resNewTask, err)
	}
	taskSessionID := resNewTask.SessionID
	taskSess, err := env.store.GetSession(ctx, taskSessionID)
	if err != nil || taskSess.Mode != sdk.SessionModeTask || taskSess.WorkspaceID != env.ws.ID {
		t.Fatalf("expected task session bound to workspace %s, got %+v err=%v", env.ws.ID, taskSess, err)
	}
	if !strings.Contains(resNewTask.ReplyText, env.ws.Paths[0].Path) {
		t.Fatalf("expected workspace path in /new task reply, got %q", resNewTask.ReplyText)
	}

	// 4. /sessions lists recent root sessions with 1-based index, short ID, mode, status, title, and current mark.
	resSessions, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/sessions",
	})
	if err != nil || !resSessions.Handled {
		t.Fatalf("/sessions failed: res=%+v err=%v", resSessions, err)
	}
	if !strings.Contains(resSessions.ReplyText, "1. * ["+taskSessionID[:18]+"]") ||
		!strings.Contains(resSessions.ReplyText, "2.   ["+chatSessionID[:18]+"]") ||
		!strings.Contains(resSessions.ReplyText, "[current]") {
		t.Fatalf("unexpected /sessions output:\n%s", resSessions.ReplyText)
	}

	// 5. /switch 2 (1-based index), /switch 1, /switch by unique prefix, /switch ambiguous prefix, and /switch full ID.
	resSwitch2, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/switch 2",
	})
	if err != nil || !resSwitch2.Handled || resSwitch2.SessionID != chatSessionID {
		t.Fatalf("/switch 2 failed: res=%+v err=%v", resSwitch2, err)
	}
	resSwitch1, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/switch 1",
	})
	if err != nil || !resSwitch1.Handled || resSwitch1.SessionID != taskSessionID {
		t.Fatalf("/switch 1 failed: res=%+v err=%v", resSwitch1, err)
	}
	resSwitchPrefix, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/switch " + chatSessionID[:18],
	})
	if err != nil || !resSwitchPrefix.Handled || resSwitchPrefix.SessionID != chatSessionID {
		t.Fatalf("/switch prefix failed: res=%+v err=%v", resSwitchPrefix, err)
	}
	resSwitchFull, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/switch " + taskSessionID,
	})
	if err != nil || !resSwitchFull.Handled || resSwitchFull.SessionID != taskSessionID {
		t.Fatalf("/switch full ID failed: res=%+v err=%v", resSwitchFull, err)
	}
	// Switch back to chatSessionID before testing /bind Chat -> Task upgrade.
	resSwitchBack, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/switch " + chatSessionID,
	})
	if err != nil || !resSwitchBack.Handled || resSwitchBack.SessionID != chatSessionID {
		t.Fatalf("/switch back failed: res=%+v err=%v", resSwitchBack, err)
	}

	// 6. /bind <wsName> upgrades currently bound chat session in-place to task mode!
	resBind, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/bind OwlProject",
	})
	if err != nil || !resBind.Handled || resBind.SessionID != chatSessionID {
		t.Fatalf("/bind failed: res=%+v err=%v", resBind, err)
	}
	if !strings.Contains(resBind.ReplyText, env.ws.Paths[0].Path) {
		t.Fatalf("expected /bind reply to list bound workspace path %q, got:\n%s", env.ws.Paths[0].Path, resBind.ReplyText)
	}
	upgraded, err := env.store.GetSession(ctx, chatSessionID)
	if err != nil || upgraded.Mode != sdk.SessionModeTask || upgraded.WorkspaceID != env.ws.ID {
		t.Fatalf("expected session %s upgraded to task with ws %s, got %+v err=%v", chatSessionID, env.ws.ID, upgraded, err)
	}

	// Append a sample message event so exports have rich content.
	if _, err := env.store.AppendEvent(ctx, chatSessionID, "run-exp", "channel:feishu", sdk.EventUserMessage, session.UserMessagePayload{
		Content: "Export test hello",
	}); err != nil {
		t.Fatalf("append event for export: %v", err)
	}

	// 7. /export jsonl and /export md.
	resJSONL, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/export jsonl",
	})
	if err != nil || !resJSONL.Handled || resJSONL.ExportFormat != "jsonl" {
		t.Fatalf("/export jsonl failed: res=%+v err=%v", resJSONL, err)
	}
	if !strings.Contains(resJSONL.ExportContent, `"type":"session_meta"`) || !strings.Contains(resJSONL.ExportContent, "Export test hello") {
		t.Fatalf("unexpected jsonl export content:\n%s", resJSONL.ExportContent)
	}
	if !strings.Contains(resJSONL.ReplyText, "jsonl") {
		t.Fatalf("expected summary in /export jsonl ReplyText, got %q", resJSONL.ReplyText)
	}

	resMD, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/export md",
	})
	if err != nil || !resMD.Handled || resMD.ExportFormat != "md" {
		t.Fatalf("/export md failed: res=%+v err=%v", resMD, err)
	}
	if !strings.Contains(resMD.ExportContent, "Export test hello") || !strings.Contains(resMD.ExportContent, env.ws.Paths[0].Path) {
		t.Fatalf("unexpected md export content:\n%s", resMD.ExportContent)
	}

	// 8. /status reports mode, status, incognito, workspace paths, active model, pending approvals, running jobs.
	if err := env.store.SetIncognito(ctx, chatSessionID, true); err != nil {
		t.Fatalf("SetIncognito: %v", err)
	}
	if _, err := env.approvalMgr.CreatePending(ctx, approval.CreateApprovalInput{
		SessionID:       chatSessionID,
		OriginSessionID: chatSessionID,
		RunID:           "run-status",
		ToolCallID:      "tc-status",
		SourceType:      approval.SourceTypeAgent,
		ToolName:        "shell_exec",
		RiskLevel:       sdk.RiskL3Always,
		Summary:         json.RawMessage(`{"command":"echo hi"}`),
		Args:            json.RawMessage(`{"command":"echo hi"}`),
	}); err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	jobCtx, jobCancel := context.WithCancel(ctx)
	defer jobCancel()
	if _, err := env.jobMgr.RegisterAsyncJob(jobCtx, chatSessionID, "run-status", jobs.JobTypeSubagent, "background check", jobs.NotifyModeNotifyOnly, jobCancel); err != nil {
		t.Fatalf("RegisterAsyncJob: %v", err)
	}

	resStatus, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/status",
	})
	if err != nil || !resStatus.Handled {
		t.Fatalf("/status failed: res=%+v err=%v", resStatus, err)
	}
	for _, want := range []string{
		"Mode: task",
		"Status: idle",
		"Incognito: true",
		env.ws.Paths[0].Path,
		"openai / gpt-4o-mini",
		"Pending Approvals: 1",
		"Running Background Jobs: 1",
	} {
		if !strings.Contains(resStatus.ReplyText, want) {
			t.Fatalf("/status missing %q in:\n%s", want, resStatus.ReplyText)
		}
	}

	// 9. /cancel aborts an active run, cancels pending approvals and running jobs, and leaves session idle.
	if err := sched.SendMessage(ctx, session.SendMessageInput{
		SessionID:     chatSessionID,
		Content:       "long running request",
		SourceChannel: "channel:feishu",
	}); err != nil {
		t.Fatalf("SendMessage before /cancel: %v", err)
	}
	select {
	case <-runStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for provider run to start")
	}

	resCancel, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-cmd",
		Text:           "/cancel",
	})
	if err != nil || !resCancel.Handled {
		t.Fatalf("/cancel failed: res=%+v err=%v", resCancel, err)
	}
	close(releaseRun)

	if err := sched.WaitIdle(ctx, chatSessionID); err != nil {
		t.Fatalf("WaitIdle after /cancel: %v", err)
	}
	afterCancel, err := env.store.GetSession(ctx, chatSessionID)
	if err != nil || afterCancel.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected session idle after /cancel, got %+v err=%v", afterCancel, err)
	}
	pendingAfter, err := env.approvalMgr.ListPending(ctx, chatSessionID)
	if err != nil || len(pendingAfter) != 0 {
		t.Fatalf("expected 0 pending approvals after /cancel, got %d (err=%v)", len(pendingAfter), err)
	}

	// Verify /bind on an unbound chat creates and binds a new task session.
	resBindUnbound, err := gw.Router().Handle(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:desktop",
		ExternalChatID: "win-new",
		SenderID:       "local",
		Text:           "/bind " + env.ws.ID,
	})
	if err != nil || !resBindUnbound.Handled || resBindUnbound.SessionID == "" {
		t.Fatalf("/bind on unbound chat failed: res=%+v err=%v", resBindUnbound, err)
	}
	if _, err := gw.Bindings().Get(ctx, "channel:desktop", "win-new"); err != nil {
		t.Fatalf("expected new desktop binding after /bind: %v", err)
	}
}

func TestBidirectionalMultiChannelSync(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			lastUser := ""
			for i := len(req.Messages) - 1; i >= 0; i-- {
				if req.Messages[i].Role == "user" {
					lastUser = req.Messages[i].Content
					break
				}
			}
			return []sdk.ChatChunk{
				{ContentDelta: "Echo reply to: " + lastUser, FinishReason: "stop"},
			}, nil
		},
	}

	gw, sched := env.newGateway(provider)
	desktop := newMockAdapter("channel:desktop", nil)
	feishu := newMockAdapter("channel:feishu", nil)

	disposeDesktop, err := gw.RegisterAdapter(ctx, desktop)
	if err != nil {
		t.Fatalf("register desktop: %v", err)
	}
	disposeFeishu, err := gw.RegisterAdapter(ctx, feishu)
	if err != nil {
		t.Fatalf("register feishu: %v", err)
	}

	// Create session_A and bind both Desktop and Feishu to it.
	sessA, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Shared Sync Session",
	})
	if err != nil {
		t.Fatalf("create session_A: %v", err)
	}
	if err := gw.BindChannel(ctx, "channel:desktop", "tab-A", sessA.ID, "desktop-user"); err != nil {
		t.Fatalf("bind desktop: %v", err)
	}
	if err := gw.BindChannel(ctx, "channel:feishu", "oc_group_A", sessA.ID, "feishu-owner"); err != nil {
		t.Fatalf("bind feishu: %v", err)
	}

	// Turn 1: User sends message from Feishu via adapter callback.
	feishu.Emit(sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "oc_group_A",
		SenderID:       "feishu-owner",
		Kind:           "message",
		Text:           "Hello from Feishu",
	})
	if err := sched.WaitIdle(ctx, sessA.ID); err != nil {
		t.Fatalf("WaitIdle after feishu turn: %v", err)
	}

	// Desktop MUST receive BOTH the Feishu user_message (with source_channel metadata) AND assistant_message!
	waitForCondition(t, 2*time.Second, "desktop sync after feishu turn", func() bool {
		return len(desktop.Messages()) >= 2
	})
	dMsgs := desktop.Messages()
	var sawFeishuUserOnDesktop, sawFeishuAssistantOnDesktop bool
	for _, m := range dMsgs {
		if m.EventType == string(sdk.EventUserMessage) && m.Text == "Hello from Feishu" {
			var meta channel.SyncEventPayload
			if err := json.Unmarshal(m.Payload, &meta); err == nil && meta.SourceChannel == "channel:feishu" {
				sawFeishuUserOnDesktop = true
			}
		}
		if m.EventType == string(sdk.EventAssistantMessage) && m.Text == "Echo reply to: Hello from Feishu" {
			sawFeishuAssistantOnDesktop = true
		}
	}
	if !sawFeishuUserOnDesktop || !sawFeishuAssistantOnDesktop {
		t.Fatalf("desktop missing synced feishu messages: user=%v assistant=%v msgs=%+v",
			sawFeishuUserOnDesktop, sawFeishuAssistantOnDesktop, dMsgs)
	}

	// Feishu MUST receive the assistant reply, and should NOT receive a raw echo of its own user_message.
	fMsgs := feishu.Messages()
	var sawFeishuAssistantOnFeishu, sawEchoOnFeishu bool
	for _, m := range fMsgs {
		if m.EventType == string(sdk.EventUserMessage) && m.Text == "Hello from Feishu" {
			sawEchoOnFeishu = true
		}
		if m.EventType == string(sdk.EventAssistantMessage) && m.Text == "Echo reply to: Hello from Feishu" {
			sawFeishuAssistantOnFeishu = true
		}
	}
	if sawEchoOnFeishu {
		t.Fatalf("expected no raw echo of feishu user_message back to feishu, got %+v", fMsgs)
	}
	if !sawFeishuAssistantOnFeishu {
		t.Fatalf("expected feishu to receive assistant reply, got %+v", fMsgs)
	}

	// Turn 2: User sends message from Desktop.
	if err := gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:desktop",
		ExternalChatID: "tab-A",
		SenderID:       "desktop-user",
		Kind:           "message",
		Text:           "Hello from Desktop",
	}); err != nil {
		t.Fatalf("HandleEvent from desktop: %v", err)
	}
	if err := sched.WaitIdle(ctx, sessA.ID); err != nil {
		t.Fatalf("WaitIdle after desktop turn: %v", err)
	}

	// Feishu MUST receive BOTH the Desktop user_message (with source_channel=channel:desktop) AND assistant_message!
	waitForCondition(t, 2*time.Second, "feishu sync after desktop turn", func() bool {
		return len(feishu.Messages()) >= 3
	})
	fMsgs = feishu.Messages()
	var sawDesktopUserOnFeishu, sawDesktopAssistantOnFeishu bool
	for _, m := range fMsgs {
		if m.EventType == string(sdk.EventUserMessage) && m.Text == "Hello from Desktop" {
			var meta channel.SyncEventPayload
			if err := json.Unmarshal(m.Payload, &meta); err == nil && meta.SourceChannel == "channel:desktop" {
				sawDesktopUserOnFeishu = true
			}
		}
		if m.EventType == string(sdk.EventAssistantMessage) && m.Text == "Echo reply to: Hello from Desktop" {
			sawDesktopAssistantOnFeishu = true
		}
	}
	if !sawDesktopUserOnFeishu || !sawDesktopAssistantOnFeishu {
		t.Fatalf("feishu missing synced desktop messages: user=%v assistant=%v msgs=%+v",
			sawDesktopUserOnFeishu, sawDesktopAssistantOnFeishu, fMsgs)
	}

	// Bonus: unbound chat auto-creates a fresh chat session and binds OwnerChannelUserID = SenderID.
	if err := gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "oc_fresh_chat",
		SenderID:       "feishu-auto-owner",
		Kind:           "message",
		Text:           "Auto-create chat please",
	}); err != nil {
		t.Fatalf("HandleEvent auto-create: %v", err)
	}
	autoBinding, err := gw.Bindings().Get(ctx, "channel:feishu", "oc_fresh_chat")
	if err != nil {
		t.Fatalf("expected auto-created binding: %v", err)
	}
	if autoBinding.OwnerChannelUserID != "feishu-auto-owner" {
		t.Fatalf("expected auto-created owner feishu-auto-owner, got %q", autoBinding.OwnerChannelUserID)
	}
	if err := sched.WaitIdle(ctx, autoBinding.SessionID); err != nil {
		t.Fatalf("WaitIdle auto-created session: %v", err)
	}

	// Verify idempotent dispose and Close lifecycle.
	if err := disposeDesktop(); err != nil {
		t.Fatalf("dispose desktop: %v", err)
	}
	if err := disposeDesktop(); err != nil {
		t.Fatalf("second dispose desktop: %v", err)
	}
	if desktop.StopCount() != 1 {
		t.Fatalf("expected desktop StopCount == 1, got %d", desktop.StopCount())
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gateway Close: %v", err)
	}
	if desktop.StopCount() != 1 {
		t.Fatalf("expected desktop not stopped again on Close, got %d", desktop.StopCount())
	}
	if feishu.StopCount() != 1 {
		t.Fatalf("expected feishu StopCount == 1 after Close, got %d", feishu.StopCount())
	}
	if err := disposeFeishu(); err != nil {
		t.Fatalf("dispose feishu after Close: %v", err)
	}
	if feishu.StopCount() != 1 {
		t.Fatalf("expected feishu StopCount still 1 after post-Close dispose, got %d", feishu.StopCount())
	}
}

func TestCrossChannelApprovalAndOperatorVerification(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	var llmCalls atomic.Int32
	provider := &scriptedProvider{
		fn: func(_ context.Context, req sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			n := llmCalls.Add(1)
			if n == 1 {
				return []sdk.ChatChunk{{
					ToolCalls: []sdk.ToolCall{{
						ID:        "tc-shell-1",
						Name:      "shell_exec",
						Arguments: json.RawMessage(`{"command":"echo owl-cross-channel-approved"}`),
					}},
					FinishReason: "tool_calls",
				}}, nil
			}
			// Second turn receives the executed tool_result and replies with final answer.
			toolOut := ""
			for i := len(req.Messages) - 1; i >= 0; i-- {
				if req.Messages[i].Role == "tool" {
					toolOut = req.Messages[i].Content
					break
				}
			}
			return []sdk.ChatChunk{{
				ContentDelta: fmt.Sprintf("Command succeeded with output: %s", strings.TrimSpace(toolOut)),
				FinishReason: "stop",
			}}, nil
		},
	}

	gw, sched := env.newGateway(provider)
	desktop := newMockAdapter("channel:desktop", nil)
	// Simulate an IM adapter whose VerifyOperator allows members of the tenant (returns true),
	// proving that Gateway's binding owner check ALSO protects against rogue group members!
	feishu := newMockAdapter("channel:feishu", func(_ context.Context, userID string) (bool, error) {
		return userID != "feishu-blocked-by-adapter", nil
	})

	if _, err := gw.RegisterAdapter(ctx, desktop); err != nil {
		t.Fatalf("register desktop: %v", err)
	}
	if _, err := gw.RegisterAdapter(ctx, feishu); err != nil {
		t.Fatalf("register feishu: %v", err)
	}

	// Create task session bound to workspace and attach both Desktop and Feishu (with explicit owner).
	taskSess, err := env.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: env.ws.ID,
		Title:       "L3 Approval Task",
	})
	if err != nil {
		t.Fatalf("create task session: %v", err)
	}
	if err := gw.BindChannel(ctx, "channel:desktop", "tab-task", taskSess.ID, "desktop-owner"); err != nil {
		t.Fatalf("bind desktop: %v", err)
	}
	if err := gw.BindChannel(ctx, "channel:feishu", "oc_group_task", taskSess.ID, "feishu-owner-1"); err != nil {
		t.Fatalf("bind feishu: %v", err)
	}

	// Trigger L3 shell_exec from Desktop.
	if err := gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:desktop",
		ExternalChatID: "tab-task",
		SenderID:       "desktop-owner",
		Kind:           "message",
		Text:           "Please run the verification command",
	}); err != nil {
		t.Fatalf("HandleEvent start task: %v", err)
	}
	if err := sched.WaitIdle(ctx, taskSess.ID); err != nil {
		t.Fatalf("WaitIdle waiting approval: %v", err)
	}

	// Both Desktop and Feishu MUST receive SendApprovalCard for the pending L3 approval!
	waitForCondition(t, 2*time.Second, "approval cards on both channels", func() bool {
		return len(desktop.ApprovalCards()) == 1 && len(feishu.ApprovalCards()) == 1
	})
	dCard := desktop.ApprovalCards()[0]
	fCard := feishu.ApprovalCards()[0]
	if dCard.ID == "" || dCard.ID != fCard.ID {
		t.Fatalf("expected matching approval cards, desktop=%+v feishu=%+v", dCard, fCard)
	}
	if dCard.ToolName != "shell_exec" || dCard.RiskLevel != sdk.RiskL3Always || dCard.Status != sdk.ApprovalPending {
		t.Fatalf("unexpected approval card fields: %+v", dCard)
	}

	approvePayload, _ := json.Marshal(channel.ApprovalActionPayload{
		ApprovalID: dCard.ID,
		Approved:   true,
	})

	// 1) Rogue group member clicks approve in Feishu -> MUST be rejected with sdk.ErrUnauthorizedOperator
	//    via binding OwnerChannelUserID mismatch even though adapter.VerifyOperator returned true.
	err = gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "oc_group_task",
		SenderID:       "feishu-rogue-member",
		Kind:           "approval_action",
		Payload:        approvePayload,
	})
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected sdk.ErrUnauthorizedOperator for rogue group member, got %v", err)
	}

	// 2) Adapter-level VerifyOperator rejection also blocks with sdk.ErrUnauthorizedOperator.
	err = gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "oc_group_task",
		SenderID:       "feishu-blocked-by-adapter",
		Kind:           "approval_action",
		Payload:        approvePayload,
	})
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected sdk.ErrUnauthorizedOperator when adapter denies operator, got %v", err)
	}

	// Approval MUST still be pending in SQLite!
	recBefore, err := env.approvalMgr.Get(ctx, dCard.ID)
	if err != nil || recBefore.Status != sdk.ApprovalPending {
		t.Fatalf("expected approval still pending after unauthorized attempts, got %+v err=%v", recBefore, err)
	}

	// 3) Bound owner clicks approve in Feishu -> MUST succeed, run shell_exec, update both channels, and deliver final answer!
	err = gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:feishu",
		ExternalChatID: "oc_group_task",
		SenderID:       "feishu-owner-1",
		Kind:           "approval_action",
		Payload:        approvePayload,
	})
	if err != nil {
		t.Fatalf("expected bound owner approval to succeed, got %v", err)
	}

	if err := sched.WaitIdle(ctx, taskSess.ID); err != nil {
		t.Fatalf("WaitIdle after approval resume: %v", err)
	}

	// Verify both Desktop and Feishu received both approval_updated AND final assistant_message!
	checkChannel := func(name string, adapter *mockChannelAdapter) {
		t.Helper()
		var sawApprovalUpdated, sawFinalAnswer bool
		for _, m := range adapter.Messages() {
			if m.EventType == channel.OutboundEventApprovalUpdated {
				var rec approval.ApprovalRecord
				if err := json.Unmarshal(m.Payload, &rec); err == nil &&
					rec.ID == dCard.ID &&
					rec.Status == sdk.ApprovalApproved &&
					rec.OperatorChannel == "channel:feishu" &&
					rec.OperatorID == "feishu-owner-1" {
					sawApprovalUpdated = true
				}
			}
			if m.EventType == string(sdk.EventAssistantMessage) &&
				strings.Contains(m.Text, "owl-cross-channel-approved") {
				sawFinalAnswer = true
			}
		}
		if !sawApprovalUpdated || !sawFinalAnswer {
			t.Fatalf("%s missing expected approval update or final answer: approvalUpdated=%v finalAnswer=%v msgs=%+v",
				name, sawApprovalUpdated, sawFinalAnswer, adapter.Messages())
		}
	}

	checkChannel("desktop", desktop)
	checkChannel("feishu", feishu)

	// Verify a duplicate click from Desktop is rejected idempotently with sdk.ErrApprovalAlreadyResolved.
	err = gw.HandleEvent(ctx, sdk.ChannelEvent{
		ChannelID:      "channel:desktop",
		ExternalChatID: "tab-task",
		SenderID:       "desktop-owner",
		Kind:           "approval_action",
		Payload:        approvePayload,
	})
	if !errors.Is(err, sdk.ErrApprovalAlreadyResolved) {
		t.Fatalf("expected sdk.ErrApprovalAlreadyResolved on duplicate click, got %v", err)
	}
}
