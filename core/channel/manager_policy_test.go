package channel_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

type memSecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{data: make(map[string]string)}
}

func (s *memSecretStore) Get(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.data[key]
	if !ok {
		return "", sdk.ErrNotFound
	}
	return v, nil
}

func (s *memSecretStore) Set(key, val string) error {
	s.mu.Lock()
	s.data[key] = val
	s.mu.Unlock()
	return nil
}

func (s *memSecretStore) Delete(key string) error {
	s.mu.Lock()
	delete(s.data, key)
	s.mu.Unlock()
	return nil
}

type richMockAdapter struct {
	*mockChannelAdapter
	streamChunks []sdk.ChannelStreamChunk
	resolutions  []sdk.ApprovalResolution
	typings      []sdk.ChannelTarget
	testDetails  map[string]any
	testErr      error
}

func (a *richMockAdapter) SendStreamChunk(_ context.Context, chunk sdk.ChannelStreamChunk) error {
	a.mu.Lock()
	a.streamChunks = append(a.streamChunks, chunk)
	a.mu.Unlock()
	return nil
}

func (a *richMockAdapter) ResolveApprovalCard(_ context.Context, _ sdk.ApprovalRequest, res sdk.ApprovalResolution) error {
	a.mu.Lock()
	a.resolutions = append(a.resolutions, res)
	a.mu.Unlock()
	return nil
}

func (a *richMockAdapter) SendTyping(_ context.Context, target sdk.ChannelTarget) error {
	a.mu.Lock()
	a.typings = append(a.typings, target)
	a.mu.Unlock()
	return nil
}

func (a *richMockAdapter) TestConnection(context.Context) (map[string]any, error) {
	return a.testDetails, a.testErr
}

func TestEvaluateAccessPolicyMatrix(t *testing.T) {
	basePolicy := sdk.ChannelPolicy{
		DMPolicy:       "allowlist",
		GroupPolicy:    "open",
		RequireMention: true,
		AllowFrom:      []string{"user-allowed"},
		DenyMessage:    "Unauthorized user",
	}

	// 1. Desktop always allowed.
	if dec := channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{ChannelID: "channel:desktop", SenderID: "anyone"}); !dec.Allowed {
		t.Fatalf("desktop must bypass IM ACL: %+v", dec)
	}

	// 2. DM allowlist rejects unknown sender with DenyMessage.
	dec := channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{
		ChannelID: "channel:telegram",
		ChatType:  "dm",
		SenderID:  "stranger",
		Text:      "hi",
	})
	if dec.Allowed || dec.SilentIgnore || dec.DenyMessage != "Unauthorized user" {
		t.Fatalf("expected non-silent deny for DM stranger, got %+v", dec)
	}

	// 3. DM allowlist accepts allowed sender.
	if dec := channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{
		ChannelID: "channel:telegram",
		ChatType:  "dm",
		SenderID:  "user-allowed",
		Text:      "hi",
	}); !dec.Allowed {
		t.Fatalf("expected allowed DM sender, got %+v", dec)
	}

	// 4. Group requires mention -> silent ignore when not mentioned.
	dec = channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{
		ChannelID: "channel:feishu",
		ChatType:  "group",
		SenderID:  "anyone",
		Mentioned: false,
		Text:      "casual chat",
	})
	if dec.Allowed || !dec.SilentIgnore || dec.Reason != "mention_required" {
		t.Fatalf("expected silent ignore for unmentioned group message, got %+v", dec)
	}

	// 5. Group allows slash commands even without mention, and allows mentioned messages.
	if dec := channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{
		ChannelID: "channel:feishu",
		ChatType:  "group",
		SenderID:  "anyone",
		Mentioned: false,
		Text:      "/whoami",
	}); !dec.Allowed {
		t.Fatalf("expected group slash command allowed, got %+v", dec)
	}
	if dec := channel.EvaluateAccess(basePolicy, sdk.ChannelEvent{
		ChannelID: "channel:feishu",
		ChatType:  "group",
		SenderID:  "anyone",
		Mentioned: true,
		Text:      "hello",
	}); !dec.Allowed {
		t.Fatalf("expected mentioned group message allowed, got %+v", dec)
	}
}

func TestGatewayDeduperWhoamiApproveCommandStreamingAndResolution(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	provider := &scriptedProvider{
		fn: func(_ context.Context, _ sdk.ChatRequest) ([]sdk.ChatChunk, error) {
			return []sdk.ChatChunk{
				{ContentDelta: "Hello "},
				{ContentDelta: "streaming world!"},
				{FinishReason: "stop"},
			}, nil
		},
	}

	sched := session.NewScheduler(session.SchedulerDeps{
		DB:             env.db,
		Store:          env.store,
		CfgMgr:         env.cfgMgr,
		LogMgr:         env.logMgr,
		WsMgr:          env.wsMgr,
		ToolReg:        env.toolReg,
		HookPipe:       env.hookPipe,
		ApprovalMgr:    env.approvalMgr,
		JobMgr:         env.jobMgr,
		PromptComposer: env.promptComp,
		Bus:            env.bus,
		DataDir:        env.dataDir,
		AppCtx:         ctx,
		ModelResolver: func(context.Context, *config.EffectiveConfig, *sdk.Session) (sdk.ModelProvider, string, error) {
			return provider, "mock-model", nil
		},
	})
	gw := channel.NewGateway(channel.GatewayDeps{
		DB:          env.db,
		Scheduler:   sched,
		Store:       env.store,
		WsMgr:       env.wsMgr,
		ApprovalMgr: env.approvalMgr,
		JobMgr:      env.jobMgr,
		CfgMgr:      env.cfgMgr,
		Bus:         env.bus,
		LogMgr:      env.logMgr,
	})
	t.Cleanup(func() { _ = gw.Close() })

	adp := &richMockAdapter{
		mockChannelAdapter: newMockAdapter("channel:feishu", func(_ context.Context, uid string) (bool, error) {
			return uid == "op-1", nil
		}),
	}
	gw.SetChannelDisplay("channel:feishu", sdk.ChannelDisplayOptions{StreamingEnabled: true})
	dispose, err := gw.RegisterAdapter(ctx, adp)
	if err != nil {
		t.Fatalf("RegisterAdapter failed: %v", err)
	}
	defer func() { _ = dispose() }()

	// 1. /whoami returns identity details without starting an LLM run.
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-whoami",
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-1",
		ChatType:       "dm",
		SenderID:       "op-1",
		Kind:           channel.EventKindMessage,
		Text:           "/whoami",
	})
	// Duplicate EventID should be deduplicated silently!
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-whoami",
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-1",
		ChatType:       "dm",
		SenderID:       "op-1",
		Kind:           channel.EventKindMessage,
		Text:           "/whoami",
	})

	adp.mu.Lock()
	whoamiCount := len(adp.messages)
	whoamiText := ""
	if whoamiCount > 0 {
		whoamiText = adp.messages[0].Text
	}
	adp.mu.Unlock()
	if whoamiCount != 1 || !strings.Contains(whoamiText, "op-1") || !strings.Contains(whoamiText, "chat-1") {
		t.Fatalf("expected exactly 1 /whoami reply containing sender & chat ID, got count=%d text=%q", whoamiCount, whoamiText)
	}

	// 2. Normal user message triggers typing + streaming chunks!
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-msg-1",
		MessageID:      "m-in-1",
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-1",
		ChatType:       "dm",
		SenderID:       "op-1",
		Kind:           channel.EventKindMessage,
		Text:           "say hello",
	})

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		adp.mu.Lock()
		chunks := len(adp.streamChunks)
		hasEnd := false
		for _, c := range adp.streamChunks {
			if c.Phase == "end" {
				hasEnd = true
			}
		}
		adp.mu.Unlock()
		if chunks >= 2 && hasEnd {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	adp.mu.Lock()
	gotChunks := append([]sdk.ChannelStreamChunk(nil), adp.streamChunks...)
	gotTypings := len(adp.typings)
	adp.mu.Unlock()
	if len(gotChunks) == 0 || gotChunks[len(gotChunks)-1].Phase != "end" {
		t.Fatalf("expected streaming chunks ending with phase=end, got %+v", gotChunks)
	}
	if gotTypings == 0 {
		t.Fatalf("expected typing indicator sent during running state")
	}

	// 3. Pending approval broadcast -> per-binding enriched card + /approve command -> ResolveApprovalCard in-place!
	b, err := gw.Bindings().Get(ctx, "channel:feishu", "chat-1")
	if err != nil || b == nil {
		t.Fatalf("expected persisted binding for chat-1, got err=%v", err)
	}
	req, err := env.approvalMgr.CreatePending(ctx, approval.CreateApprovalInput{
		SessionID:  b.SessionID,
		RunID:      "run-apr-1",
		ToolCallID: "tc-1",
		SourceType: approval.SourceTypeAgent,
		SourceID:   "agent",
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
		Args:       json.RawMessage(`{"cmd":"echo hi"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending failed: %v", err)
	}
	env.bus.Publish(session.BusEvent{
		Type:      session.BusEventApprovalUpdated,
		SessionID: b.SessionID,
		Payload:   *req,
	})

	// Wait for approval card delivery with ExternalChatID populated from binding.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		adp.mu.Lock()
		n := len(adp.approvals)
		adp.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	adp.mu.Lock()
	approvals := append([]sdk.ApprovalRequest(nil), adp.approvals...)
	adp.mu.Unlock()
	if len(approvals) != 1 || approvals[0].ExternalChatID != "chat-1" {
		t.Fatalf("expected approval card routed to chat-1, got %+v", approvals)
	}

	// Approve via /approve command from authorized operator — Gateway automatically
	// publishes BusEventApprovalUpdated and invokes ResolveApprovalCard in-place!
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-apr-cmd",
		ChannelID:      "channel:feishu",
		ExternalChatID: "chat-1",
		ChatType:       "dm",
		SenderID:       "op-1",
		Kind:           channel.EventKindMessage,
		Text:           "/approve " + req.ID[:8],
	})

	resolvedRec, err := env.approvalMgr.Get(ctx, req.ID)
	if err != nil || resolvedRec.Status != sdk.ApprovalApproved {
		t.Fatalf("expected /approve command to approve ticket %s, got rec=%+v err=%v", req.ID, resolvedRec, err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		adp.mu.Lock()
		n := len(adp.resolutions)
		adp.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	adp.mu.Lock()
	resolutions := append([]sdk.ApprovalResolution(nil), adp.resolutions...)
	adp.mu.Unlock()
	if len(resolutions) != 1 || resolutions[0].ApprovalID != req.ID || resolutions[0].Status != sdk.ApprovalApproved {
		t.Fatalf("expected 1 ResolveApprovalCard call for %s, got %+v", req.ID, resolutions)
	}
}

func TestChannelManagerSecretIsolationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	secrets := newMemSecretStore()

	gw := channel.NewGateway(channel.GatewayDeps{
		DB:     env.db,
		Store:  env.store,
		WsMgr:  env.wsMgr,
		CfgMgr: env.cfgMgr,
		Bus:    env.bus,
		LogMgr: env.logMgr,
	})
	t.Cleanup(func() { _ = gw.Close() })

	mgr := channel.NewManager(channel.ManagerDeps{
		AppCtx:  ctx,
		Gateway: gw,
		Config:  env.cfgMgr,
		Secrets: secrets,
		Store:   env.store,
		Bus:     env.bus,
		LogMgr:  env.logMgr,
		DataDir: env.dataDir,
	})
	t.Cleanup(func() { _ = mgr.Close() })

	var lastSecretSeen string
	if err := mgr.RegisterBuiltinDriver(channel.ChannelDescriptor{
		Key:          "demo",
		Name:         "Demo IM",
		SecretFields: []string{"api_secret"},
		DefaultOptions: map[string]any{
			"app_id": "",
		},
	}, func(_ channel.DriverDeps, cfg config.ChannelConfig, secs map[string]string) (sdk.ChannelAdapter, error) {
		lastSecretSeen = secs["api_secret"]
		return &richMockAdapter{
			mockChannelAdapter: newMockAdapter("channel:demo", nil),
			testDetails: map[string]any{
				"app_id":     cfg.Options["app_id"],
				"has_secret": secs["api_secret"] != "",
			},
		}, nil
	}); err != nil {
		t.Fatalf("RegisterBuiltinDriver failed: %v", err)
	}

	enabled := true
	view, err := mgr.UpdateChannel(ctx, "demo", channel.UpdateChannelInput{
		Enabled: &enabled,
		Options: map[string]any{
			"app_id":     "app-123",
			"api_secret": "SHOULD_BE_STRIPPED_FROM_OPTIONS",
		},
		Secrets: map[string]string{
			"api_secret": "SUPER_TOP_SECRET_999",
		},
	})
	if err != nil {
		t.Fatalf("UpdateChannel failed: %v", err)
	}
	if !view.Enabled || !view.SecretsSet["api_secret"] || view.Status.State != sdk.ChannelStateConnected {
		t.Fatalf("unexpected ChannelView after update: %+v", view)
	}
	if lastSecretSeen != "SUPER_TOP_SECRET_999" {
		t.Fatalf("driver did not receive Keychain secret: got %q", lastSecretSeen)
	}

	// Verify secret NEVER landed in config.json or ChannelView JSON!
	cfgRaw, err := os.ReadFile(filepath.Join(env.dataDir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(cfgRaw), "SUPER_TOP_SECRET_999") || strings.Contains(string(cfgRaw), "SHOULD_BE_STRIPPED") {
		t.Fatalf("secret leaked into config.json: %s", string(cfgRaw))
	}
	viewJSON, _ := json.Marshal(view)
	if strings.Contains(string(viewJSON), "SUPER_TOP_SECRET_999") {
		t.Fatalf("secret leaked into ChannelView JSON: %s", string(viewJSON))
	}

	// TestChannel with unsaved override works cleanly.
	testRes, err := mgr.TestChannel(ctx, "demo", channel.TestChannelInput{
		Options: map[string]any{"app_id": "probe-app"},
	})
	if err != nil || !testRes.OK || testRes.Details["app_id"] != "probe-app" || testRes.Details["has_secret"] != true {
		t.Fatalf("unexpected TestChannel result: res=%+v err=%v", testRes, err)
	}

	// Plugin channel registration + dispose removes channel cleanly.
	plugAdp := newMockAdapter("channel:slack", nil)
	dispose, err := mgr.RegisterPluginChannel(channel.ChannelDescriptor{
		Key:      "slack",
		Name:     "Slack Plugin",
		PluginID: "com.acme.slack",
	}, plugAdp)
	if err != nil {
		t.Fatalf("RegisterPluginChannel failed: %v", err)
	}
	list, _ := mgr.ListChannels(ctx)
	if len(list) != 2 {
		t.Fatalf("expected 2 channels (demo + slack), got %d", len(list))
	}
	if err := dispose(); err != nil {
		t.Fatalf("dispose plugin channel failed: %v", err)
	}
	list, _ = mgr.ListChannels(ctx)
	if len(list) != 1 {
		t.Fatalf("expected plugin channel removed after dispose, got %d", len(list))
	}
}

func TestGatewayDisplayOptionsToolAndThinkingAndSessionUpdatedEvent(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	sessUpdatedCh := make(chan sdk.Session, 4)
	unsub := env.bus.Subscribe("", func(evt session.BusEvent) {
		if evt.Type == session.BusEventSessionUpdated {
			if s, ok := evt.Payload.(sdk.Session); ok {
				sessUpdatedCh <- s
			}
		}
	})
	defer func() { _ = unsub() }()

	gw := channel.NewGateway(channel.GatewayDeps{
		DB:     env.db,
		Store:  env.store,
		WsMgr:  env.wsMgr,
		CfgMgr: env.cfgMgr,
		Bus:    env.bus,
		LogMgr: env.logMgr,
	})
	t.Cleanup(func() { _ = gw.Close() })

	adp := &richMockAdapter{
		mockChannelAdapter: newMockAdapter("channel:telegram", nil),
	}
	gw.SetChannelDisplay("channel:telegram", sdk.ChannelDisplayOptions{
		StreamingEnabled:    true,
		ShowThinking:        true,
		ShowToolCalls:       true,
		ShowToolResults:     true,
		ToolCallMaxLength:   200,
		ToolResultMaxLength: 500,
	})
	dispose, err := gw.RegisterAdapter(ctx, adp)
	if err != nil {
		t.Fatalf("RegisterAdapter failed: %v", err)
	}
	defer func() { _ = dispose() }()

	// 1. Creating a root session publishes BusEventSessionUpdated so desktop sidebar sees IM sessions immediately.
	sess, err := env.store.CreateSession(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "TG Chat"})
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	select {
	case got := <-sessUpdatedCh:
		if got.ID != sess.ID {
			t.Fatalf("expected session.updated for %s, got %s", sess.ID, got.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for BusEventSessionUpdated on CreateSession")
	}

	if err := gw.BindChannel(ctx, "channel:telegram", "tg-chat-99", sess.ID, "u-tg-1"); err != nil {
		t.Fatalf("BindChannel failed: %v", err)
	}

	// 2. Emit tool_call + tool_result + assistant_message (with reasoning) events on EventBus.
	if _, err := env.store.AppendEvent(ctx, sess.ID, "run-disp-1", "channel:telegram", sdk.EventToolCall, session.ToolCallPayload{
		ToolCallID: "tc-1",
		ToolName:   "fs_read",
		Arguments:  json.RawMessage(`{"path":"README.md"}`),
	}); err != nil {
		t.Fatalf("AppendEvent(tool_call): %v", err)
	}
	if _, err := env.store.AppendEvent(ctx, sess.ID, "run-disp-1", "channel:telegram", sdk.EventToolResult, session.ToolResultPayload{
		ToolCallID: "tc-1",
		ToolName:   "fs_read",
		Content:    "Owl README content",
	}); err != nil {
		t.Fatalf("AppendEvent(tool_result): %v", err)
	}
	if _, err := env.store.AppendEvent(ctx, sess.ID, "run-disp-1", "channel:telegram", sdk.EventAssistantMessage, session.AssistantMessagePayload{
		Reasoning: "Analyzed README successfully.",
		Content:   "Here is your summary.",
	}); err != nil {
		t.Fatalf("AppendEvent(assistant_message): %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		adp.mu.Lock()
		n := len(adp.messages)
		adp.mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	adp.mu.Lock()
	msgs := append([]sdk.OutboundMessage(nil), adp.messages...)
	adp.mu.Unlock()
	if len(msgs) != 3 {
		t.Fatalf("expected 3 outbound messages (tool_call + tool_result + assistant w/ thinking), got %d: %+v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0].Text, "fs_read") || !strings.Contains(msgs[0].Text, "README.md") {
		t.Fatalf("expected tool_call message, got %q", msgs[0].Text)
	}
	if !strings.Contains(msgs[1].Text, "Owl README content") {
		t.Fatalf("expected tool_result message, got %q", msgs[1].Text)
	}
	if !strings.Contains(msgs[2].Text, "Analyzed README successfully.") || !strings.Contains(msgs[2].Text, "Here is your summary.") {
		t.Fatalf("expected thinking + assistant content, got %q", msgs[2].Text)
	}
}

func TestWorkspacesCommandAndInteractiveSessionButtons(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	gw := channel.NewGateway(channel.GatewayDeps{
		DB:     env.db,
		Store:  env.store,
		WsMgr:  env.wsMgr,
		CfgMgr: env.cfgMgr,
		Bus:    env.bus,
		LogMgr: env.logMgr,
	})
	t.Cleanup(func() { _ = gw.Close() })

	adp := &richMockAdapter{
		mockChannelAdapter: newMockAdapter("channel:telegram", nil),
	}
	dispose, err := gw.RegisterAdapter(ctx, adp)
	if err != nil {
		t.Fatalf("RegisterAdapter failed: %v", err)
	}
	defer func() { _ = dispose() }()

	// 1. /workspaces lists OwlProject and attaches New/Bind interactive buttons.
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-ws-list",
		ChannelID:      "channel:telegram",
		ExternalChatID: "tg-cmd-1",
		ChatType:       "dm",
		SenderID:       "u-1",
		Kind:           channel.EventKindMessage,
		Text:           "/workspaces",
	})

	adp.mu.Lock()
	wsReply := adp.messages[len(adp.messages)-1]
	adp.mu.Unlock()
	if !strings.Contains(wsReply.Text, "OwlProject") {
		t.Fatalf("expected /workspaces reply to include OwlProject, got %q", wsReply.Text)
	}
	var wsPayload channel.CommandReplyPayload
	if err := json.Unmarshal(wsReply.Payload, &wsPayload); err != nil {
		t.Fatalf("unmarshal /workspaces payload failed: %v", err)
	}
	if len(wsPayload.Buttons) < 2 || wsPayload.Buttons[0][0].Command != "/new task "+env.ws.ID {
		t.Fatalf("expected interactive /new task button for OwlProject, got %+v", wsPayload.Buttons)
	}

	// 2. /new task 1 resolves workspace by 1-based index!
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-new-task-1",
		ChannelID:      "channel:telegram",
		ExternalChatID: "tg-cmd-1",
		ChatType:       "dm",
		SenderID:       "u-1",
		Kind:           channel.EventKindMessage,
		Text:           "/new task 1",
	})
	adp.mu.Lock()
	newReply := adp.messages[len(adp.messages)-1]
	adp.mu.Unlock()
	if !strings.Contains(newReply.Text, "OwlProject") || newReply.SessionID == "" {
		t.Fatalf("expected /new task 1 to create workspace-bound task session, got %+v", newReply)
	}

	// 3. /sessions returns quick-switch buttons pointing to /switch <session_id>.
	adp.Emit(sdk.ChannelEvent{
		EventID:        "evt-sessions-btn",
		ChannelID:      "channel:telegram",
		ExternalChatID: "tg-cmd-1",
		ChatType:       "dm",
		SenderID:       "u-1",
		Kind:           channel.EventKindMessage,
		Text:           "/sessions",
	})
	adp.mu.Lock()
	sessReply := adp.messages[len(adp.messages)-1]
	adp.mu.Unlock()
	var sessPayload channel.CommandReplyPayload
	if err := json.Unmarshal(sessReply.Payload, &sessPayload); err != nil {
		t.Fatalf("unmarshal /sessions payload failed: %v", err)
	}
	if len(sessPayload.Buttons) < 2 || sessPayload.Buttons[0][0].Command != "/switch "+newReply.SessionID {
		t.Fatalf("expected /switch button for current session %s, got %+v", newReply.SessionID, sessPayload.Buttons)
	}
}
