package lanroom

import (
	"bufio"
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
	"github.com/owl-agent/owl/core/runtime"
	"github.com/owl-agent/owl/core/runtime/acp"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestLANMockACPHelper runs a minimal pure-Go ACP stdio server for a Peer node in LAN E2E tests.
func TestLANMockACPHelper(t *testing.T) {
	if os.Getenv("OWL_LAN_MOCK_ACP") != "1" {
		return
	}
	runLANMockACP()
	os.Exit(0)
}

func runLANMockACP() {
	var mu sync.Mutex
	writeJSON := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		b = append(b, '\n')
		mu.Lock()
		_, _ = os.Stdout.Write(b)
		mu.Unlock()
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 16*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		method, _ := env["method"].(string)
		switch method {
		case "initialize":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      env["id"],
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "lan-mock-acp", "version": "1.0"},
					"agentCapabilities": map[string]any{
						"loadSession":           true,
						"additionalDirectories": true,
					},
				},
			})
		case "session/new", "session/load":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      env["id"],
				"result":  map[string]any{"sessionId": "lan-acp-ext-1"},
			})
		case "session/prompt":
			id := env["id"]
			params, _ := env["params"].(map[string]any)
			sid, _ := params["sessionId"].(string)
			promptText := ""
			if arr, ok := params["prompt"].([]any); ok && len(arr) > 0 {
				if blk, ok := arr[0].(map[string]any); ok {
					promptText, _ = blk["text"].(string)
				}
			}
			reply := "ACP peer-c ack"
			if strings.Contains(promptText, "PING_PONG") {
				reply = "PING_PONG back to @peer-b"
			}
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": reply},
					},
				},
			})
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}

type mockModelProvider struct {
	mu       sync.Mutex
	calls    atomic.Int32
	lastReq  sdk.ChatRequest
	replyFn  func(req sdk.ChatRequest) (string, []sdk.ToolCall)
}

func (p *mockModelProvider) ID() string { return "mock" }
func (p *mockModelProvider) ListModels(_ context.Context) ([]sdk.ModelMeta, error) {
	return []sdk.ModelMeta{{ID: "mock-1", ProviderID: "mock", Name: "Mock"}}, nil
}
func (p *mockModelProvider) Embed(_ context.Context, _ []string) ([][]float32, error) {
	return nil, nil
}
func (p *mockModelProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastReq = req
	fn := p.replyFn
	p.mu.Unlock()

	text := "native-ack"
	var tc []sdk.ToolCall
	if fn != nil {
		text, tc = fn(req)
	}
	ch := make(chan sdk.ChatChunk, 2)
	if text != "" {
		ch <- sdk.ChatChunk{ContentDelta: text}
	}
	if len(tc) > 0 {
		ch <- sdk.ChatChunk{ToolCalls: tc, FinishReason: "tool_calls"}
	} else {
		ch <- sdk.ChatChunk{FinishReason: "stop"}
	}
	close(ch)
	return ch, nil
}

func (p *mockModelProvider) LastRequest() sdk.ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastReq
}

type writeDummyTool struct {
	executed atomic.Int32
}

func (w *writeDummyTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_write",
		Description: "mock write tool requiring L3 approval",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
}
func (w *writeDummyTool) AllowedInChat() bool { return false }
func (w *writeDummyTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL3Always, json.RawMessage(`{"path":"api.go"}`), nil
}
func (w *writeDummyTool) Execute(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.ToolResult, error) {
	w.executed.Add(1)
	return sdk.ToolResult{Content: "wrote api.go"}, nil
}

type testOwlNode struct {
	name      string
	db        *storage.DB
	secrets   sdk.SecretStore
	wsMgr     *workspace.Manager
	ws        *sdk.Workspace
	projDir   string
	store     *session.Store
	approvals *approval.Manager
	scheduler *session.Scheduler
	runtimes  *runtime.Registry
	lanMgr    *Manager
	provider  *mockModelProvider
	writeTool *writeDummyTool
	cancel    context.CancelFunc
}

func newTestOwlNode(t *testing.T, userID, userName, displayName, projName string, useACP bool, verifier sdk.IdentityTokenVerifier) *testOwlNode {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	tmpDir := t.TempDir()
	projDir := filepath.Join(tmpDir, projName)
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}

	db, err := storage.Open(ctx, filepath.Join(tmpDir, "owl.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.UpsertLocalUser(ctx, sdk.UserProfile{
		UserID:      userID,
		UserName:    userName,
		DisplayName: displayName,
		Department:  "Engineering",
	}); err != nil {
		t.Fatalf("upsert local user: %v", err)
	}

	secrets := storage.NewMemorySecretStore()
	cfgMgr := config.NewManager(config.Options{
		LocalPath: filepath.Join(tmpDir, "config.json"),
	})
	if _, err := cfgMgr.Load(ctx); err != nil {
		t.Fatalf("config manager load: %v", err)
	}
	wsMgr := workspace.NewManager(db)
	ws, err := wsMgr.Create(ctx, projName, "Project at "+projDir, []string{projDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	bus := session.NewEventBus()
	store := session.NewStore(db, wsMgr, bus)
	approvals := approval.NewManager(db, cfgMgr, storage.NewLocalAuditSink(db), nil)
	toolReg := tools.NewRegistry()
	writeTool := &writeDummyTool{}
	toolReg.Register(writeTool)

	provider := &mockModelProvider{}
	scheduler := session.NewScheduler(session.SchedulerDeps{
		DB:          db,
		Store:       store,
		CfgMgr:      cfgMgr,
		WsMgr:       wsMgr,
		ToolReg:     toolReg,
		ApprovalMgr: approvals,
		Bus:         bus,
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, _ *sdk.Session) (sdk.ModelProvider, string, error) {
			return provider, "mock-1", nil
		},
		DataDir: tmpDir,
		AppCtx:  ctx,
	})

	rtReg := runtime.NewRegistry()
	rtReg.Register(scheduler.NativeRuntime())
	if useACP {
		acpCfg := sdk.AgentRuntimeConfig{
			ID:      "acp-mock-lan",
			Name:    "Mock ACP",
			Kind:    sdk.RuntimeKindACP,
			Preset:  "custom",
			Command: os.Args[0],
			Args:    []string{"-test.run=TestLANMockACPHelper", "--"},
			Env:     map[string]string{"OWL_LAN_MOCK_ACP": "1"},
			Enabled: true,
		}
		if _, err := db.UpsertRuntime(ctx, acpCfg); err != nil {
			t.Fatalf("upsert acp runtime: %v", err)
		}
		rtReg.Register(acp.New(acp.Options{Config: acpCfg}))
	}
	scheduler.SetRuntimeResolver(rtReg.Get)

	lanMgr := NewManager(ManagerDeps{
		AppCtx:        ctx,
		DB:            db,
		Secrets:       secrets,
		Workspaces:    wsMgr,
		Sessions:      store,
		Scheduler:     scheduler,
		Bus:           bus,
		TokenVerifier: verifier,
	})
	scheduler.SetSessionPromptContextProvider(lanMgr.SessionPromptContext)

	node := &testOwlNode{
		name:      userName,
		db:        db,
		secrets:   secrets,
		wsMgr:     wsMgr,
		ws:        ws,
		projDir:   projDir,
		store:     store,
		approvals: approvals,
		scheduler: scheduler,
		runtimes:  rtReg,
		lanMgr:    lanMgr,
		provider:  provider,
		writeTool: writeTool,
		cancel:    cancel,
	}
	t.Cleanup(func() {
		_ = lanMgr.Close()
		rtReg.CloseAll(context.Background())
		cancel()
		_ = db.Close()
	})
	return node
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestLANRoomE2E_HostAndTwoPeers(t *testing.T) {
	ctx := context.Background()

	// Node A (Host, Native), Node B (Peer, Native with write tool), Node C (Peer, Mock ACP Runtime)
	hostA := newTestOwlNode(t, "u_alice", "alice", "张同学", "gateway-service", false, nil)
	peerB := newTestOwlNode(t, "u_bob", "bob", "李同学", "order-service", false, nil)
	peerC := newTestOwlNode(t, "u_carol", "carol", "王同学", "web-frontend", true, nil)

	// Peer B reply behavior:
	// - on "DO_WRITE": invokes fs_write (triggers L3 approval ONLY on Peer B), then replies after approval.
	// - on "PING_PONG": mentions @peer-c to test max_auto_hops circuit breaker.
	peerB.provider.replyFn = func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "tool" {
			return "Order API updated after local approval", nil
		}
		if strings.Contains(last.Content, "DO_WRITE") {
			return "", []sdk.ToolCall{{
				ID:        "tc-write-1",
				Name:      "fs_write",
				Arguments: json.RawMessage(`{"path":"api.go","content":"ok"}`),
			}}
		}
		if strings.Contains(last.Content, "PING_PONG") {
			return "PING_PONG forwarding to @peer-c", nil
		}
		return "Peer B analyzed order-service", nil
	}

	// 1. Host A creates a LAN room bound to its local workspace.
	roomA, err := hostA.lanMgr.CreateRoom(ctx, CreateRoomInput{
		RoomName:       "Cross-Repo Sync",
		WorkspaceID:    hostA.ws.ID,
		AgentHandle:    "peer-a",
		ApprovalPolicy: PolicySmartDeny,
		MaxAutoHops:    2,
		ListenAddr:     "127.0.0.1:0",
		AdvertiseHost:  "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("Host CreateRoom: %v", err)
	}
	if roomA.Room.InviteLink == "" {
		t.Fatal("expected non-empty owl-room:// invite link on Host")
	}

	// 2. Peer B (Native, smart_deny) and Peer C (Mock ACP, allow_all) join via invite link.
	roomB, err := peerB.lanMgr.JoinRoom(ctx, JoinRoomInput{
		InviteLink:     roomA.Room.InviteLink,
		WorkspaceID:    peerB.ws.ID,
		AgentHandle:    "peer-b",
		ApprovalPolicy: PolicySmartDeny,
	})
	if err != nil {
		t.Fatalf("Peer B JoinRoom: %v", err)
	}

	roomC, err := peerC.lanMgr.JoinRoom(ctx, JoinRoomInput{
		InviteLink:     roomA.Room.InviteLink,
		WorkspaceID:    peerC.ws.ID,
		RuntimeID:      "acp-mock-lan",
		AgentHandle:    "peer-c",
		ApprovalPolicy: PolicyAllowAll,
	})
	if err != nil {
		t.Fatalf("Peer C JoinRoom: %v", err)
	}

	// Wait until all 3 nodes are connected and see all 3 peers.
	waitUntil(t, 5*time.Second, "all 3 peers synced", func() bool {
		dA, _ := hostA.lanMgr.GetRoomDetail(ctx, roomA.Room.RoomID)
		dB, _ := peerB.lanMgr.GetRoomDetail(ctx, roomB.Room.RoomID)
		dC, _ := peerC.lanMgr.GetRoomDetail(ctx, roomC.Room.RoomID)
		return dA != nil && dB != nil && dC != nil &&
			dA.Room.Connected && dB.Room.Connected && dC.Room.Connected &&
			len(dA.Peers) == 3 && len(dB.Peers) == 3 && len(dC.Peers) == 3
	})

	// Verify Scenario 3 (Zero local path leakage in PeerCard).
	detailA, _ := hostA.lanMgr.GetRoomDetail(ctx, roomA.Room.RoomID)
	rawPeers, _ := json.Marshal(detailA.Peers)
	for _, forbidden := range []string{hostA.projDir, peerB.projDir, peerC.projDir} {
		if strings.Contains(string(rawPeers), forbidden) {
			t.Fatalf("PeerCard leaked local path %q: %s", forbidden, string(rawPeers))
		}
	}

	// Scenario 2: @peer-b triggers ONLY Peer B; Host A and Peer C stay silent.
	if err := hostA.lanMgr.PostHumanMessage(ctx, roomA.Room.RoomID, "Hi @peer-b please check order schema", nil); err != nil {
		t.Fatalf("PostHumanMessage to @peer-b: %v", err)
	}
	waitUntil(t, 5*time.Second, "Peer B reply broadcast to all 3 nodes", func() bool {
		rA, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
		rB, _ := peerB.lanMgr.GetRoom(ctx, roomB.Room.RoomID)
		rC, _ := peerC.lanMgr.GetRoom(ctx, roomC.Room.RoomID)
		return rA.LastSyncedSeq == 2 && rB.LastSyncedSeq == 2 && rC.LastSyncedSeq == 2
	})
	if hostA.provider.calls.Load() != 0 {
		t.Fatalf("Host A should stay silent when @peer-b is mentioned, got %d calls", hostA.provider.calls.Load())
	}
	if peerB.provider.calls.Load() != 1 {
		t.Fatalf("Peer B should be invoked once, got %d", peerB.provider.calls.Load())
	}

	// Verify Scenario 3 (Perspective projection format includes display_name (user_name) & Human).
	lastReqB := peerB.provider.LastRequest()
	var sawRoster, sawHumanPrefix bool
	for _, m := range lastReqB.Messages {
		if m.Role == "system" && strings.Contains(m.Content, "@peer-c") && strings.Contains(m.Content, "王同学 (carol)") {
			sawRoster = true
		}
		if m.Role == "user" && strings.Contains(m.Content, "[张同学 (alice) · Human]:") {
			sawHumanPrefix = true
		}
	}
	if !sawRoster || !sawHumanPrefix {
		t.Fatalf("perspective projection missing roster=%v or humanPrefix=%v", sawRoster, sawHumanPrefix)
	}

	// Scenario 1 (Disconnect & reconnect catch-up via last_seq without loss or duplication):
	// Temporarily disconnect Peer C, post a message to @peer-b (no mention of C), then reconnect Peer C.
	peerC.lanMgr.mu.RLock()
	clientC := peerC.lanMgr.clients[roomC.Room.RoomID]
	peerC.lanMgr.mu.RUnlock()
	clientC.Close()
	waitUntil(t, 3*time.Second, "Peer C disconnected", func() bool {
		rC, _ := peerC.lanMgr.GetRoom(ctx, roomC.Room.RoomID)
		return !rC.Connected
	})

	if err := hostA.lanMgr.PostHumanMessage(ctx, roomA.Room.RoomID, "Plain human update while C offline", nil); err != nil {
		t.Fatalf("PostHumanMessage while C offline: %v", err)
	}
	waitUntil(t, 3*time.Second, "Host A and Peer B synced seq 3", func() bool {
		rA, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
		rB, _ := peerB.lanMgr.GetRoom(ctx, roomB.Room.RoomID)
		return rA.LastSyncedSeq == 3 && rB.LastSyncedSeq == 3
	})

	// Reconnect Peer C using persisted join_token and last_synced_seq = 2.
	tokC, _ := peerC.secrets.Get(roomC.Room.JoinTokenRef)
	rCRec, _ := peerC.lanMgr.GetRoom(ctx, roomC.Room.RoomID)
	if err := peerC.lanMgr.startClientForRoom(ctx, *rCRec, tokC, ""); err != nil {
		t.Fatalf("reconnect Peer C: %v", err)
	}
	waitUntil(t, 5*time.Second, "Peer C caught up to seq 3", func() bool {
		rC, _ := peerC.lanMgr.GetRoom(ctx, roomC.Room.RoomID)
		return rC.Connected && rC.LastSyncedSeq == 3
	})

	// Scenario 4a: smart_deny write tool triggers approval ONLY on Peer B, then enters draft_pending.
	if err := hostA.lanMgr.PostHumanMessage(ctx, roomA.Room.RoomID, "@peer-b DO_WRITE update endpoint", nil); err != nil {
		t.Fatalf("PostHumanMessage DO_WRITE: %v", err)
	}
	var ticketB *approval.ApprovalRecord
	waitUntil(t, 5*time.Second, "Peer B creates local L3 approval ticket", func() bool {
		list, _ := peerB.approvals.ListPending(ctx, roomB.Room.SessionID)
		if len(list) > 0 {
			cp := list[0]
			ticketB = &cp
			return true
		}
		return false
	})
	// Confirm Host A and Peer C have ZERO pending approvals (local-only HITL!).
	if listA, _ := hostA.approvals.ListPending(ctx, roomA.Room.SessionID); len(listA) != 0 {
		t.Fatalf("Host A must not receive Peer B's approval ticket, got %d", len(listA))
	}
	if listC, _ := peerC.approvals.ListPending(ctx, roomC.Room.SessionID); len(listC) != 0 {
		t.Fatalf("Peer C must not receive Peer B's approval ticket, got %d", len(listC))
	}

	// Approve on Peer B -> fs_write executes -> enters draft_pending because workspace mutated under smart_deny.
	if _, err := peerB.scheduler.ResumeAfterApproval(ctx, approval.ResolveInput{
		ApprovalID:      ticketB.ID,
		Approved:        true,
		OperatorChannel: approval.ChannelDesktop,
		OperatorID:      "u_bob",
	}, nil); err != nil {
		t.Fatalf("Peer B ResumeAfterApproval: %v", err)
	}

	var draftB PendingDraft
	waitUntil(t, 5*time.Second, "Peer B enters draft_pending after local write", func() bool {
		dB, _ := peerB.lanMgr.GetRoomDetail(ctx, roomB.Room.RoomID)
		if dB != nil && len(dB.PendingDrafts) > 0 {
			draftB = dB.PendingDrafts[0]
			return true
		}
		return false
	})
	if err := peerB.lanMgr.SendDraft(ctx, roomB.Room.RoomID, draftB.ID, "Edited: Order API updated safely"); err != nil {
		t.Fatalf("Peer B SendDraft: %v", err)
	}
	waitUntil(t, 5*time.Second, "Peer B confirmed draft broadcast to all peers", func() bool {
		rA, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
		return rA.LastSyncedSeq == 5
	})

	// Scenario 4b: ask mode on Peer C (Mock ACP) intercepts @peer-c as PendingTask, then draft_pending.
	if _, err := peerC.lanMgr.UpdatePolicy(ctx, roomC.Room.RoomID, PolicyAsk, nil); err != nil {
		t.Fatalf("Peer C UpdatePolicy ask: %v", err)
	}
	if err := hostA.lanMgr.PostHumanMessage(ctx, roomA.Room.RoomID, "@peer-c check frontend types", nil); err != nil {
		t.Fatalf("PostHumanMessage to @peer-c in ask mode: %v", err)
	}
	var taskC PendingTask
	waitUntil(t, 5*time.Second, "Peer C creates pending task in ask mode", func() bool {
		dC, _ := peerC.lanMgr.GetRoomDetail(ctx, roomC.Room.RoomID)
		if dC != nil && len(dC.PendingTasks) > 0 {
			taskC = dC.PendingTasks[0]
			return true
		}
		return false
	})
	if err := peerC.lanMgr.DecideTask(ctx, roomC.Room.RoomID, taskC.ID, true); err != nil {
		t.Fatalf("Peer C DecideTask approve: %v", err)
	}
	var draftC PendingDraft
	waitUntil(t, 5*time.Second, "Peer C (Mock ACP) creates outbound draft in ask mode", func() bool {
		dC, _ := peerC.lanMgr.GetRoomDetail(ctx, roomC.Room.RoomID)
		if dC != nil && len(dC.PendingDrafts) > 0 {
			draftC = dC.PendingDrafts[0]
			return true
		}
		return false
	})
	if !strings.Contains(draftC.Content, "ACP peer-c ack") {
		t.Fatalf("expected Mock ACP reply in draft, got %q", draftC.Content)
	}
	if err := peerC.lanMgr.SendDraft(ctx, roomC.Room.RoomID, draftC.ID, ""); err != nil {
		t.Fatalf("Peer C SendDraft: %v", err)
	}
	waitUntil(t, 5*time.Second, "Peer C draft broadcast synced", func() bool {
		rA, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
		return rA.LastSyncedSeq == 7
	})

	// Scenario 5: Mutual @mentions hit max_auto_hops=2 circuit breaker and pause automatically!
	_, _ = peerB.lanMgr.UpdatePolicy(ctx, roomB.Room.RoomID, PolicyAllowAll, nil)
	_, _ = peerC.lanMgr.UpdatePolicy(ctx, roomC.Room.RoomID, PolicyAllowAll, nil)
	if err := hostA.lanMgr.PostHumanMessage(ctx, roomA.Room.RoomID, "@peer-b start PING_PONG loop", nil); err != nil {
		t.Fatalf("PostHumanMessage PING_PONG: %v", err)
	}
	// Human (seq 8, hop 0) -> Peer B (seq 9, hop 1, @peer-c) -> Peer C (seq 10, hop 2, @peer-b) -> Peer B sees hop 2 >= max_auto_hops(2) -> STOPS & appends system_notice!
	waitUntil(t, 8*time.Second, "max_auto_hops circuit breaker notice recorded on Peer B", func() bool {
		evs, _ := peerB.store.ListActiveBranchEvents(ctx, roomB.Room.SessionID)
		for _, ev := range evs {
			if ev.EventType == sdk.EventSystemNotice && strings.Contains(string(ev.Payload), "max_auto_hops") {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond)
	rAAfterLoop, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
	if rAAfterLoop.LastSyncedSeq != 10 {
		t.Fatalf("expected loop to halt cleanly at seq 10, got seq %d", rAAfterLoop.LastSyncedSeq)
	}

	// Scenario 6: Host dissolves room -> all 3 nodes transition to `ended` and preserve 100% of local session history.
	evsBeforeA, _ := hostA.store.ListActiveBranchEvents(ctx, roomA.Room.SessionID)
	evsBeforeB, _ := peerB.store.ListActiveBranchEvents(ctx, roomB.Room.SessionID)
	evsBeforeC, _ := peerC.store.ListActiveBranchEvents(ctx, roomC.Room.SessionID)

	if _, err := hostA.lanMgr.DissolveRoom(ctx, roomA.Room.RoomID, "sprint finished"); err != nil {
		t.Fatalf("Host DissolveRoom: %v", err)
	}
	waitUntil(t, 5*time.Second, "all 3 nodes mark room ended", func() bool {
		rA, _ := hostA.lanMgr.GetRoom(ctx, roomA.Room.RoomID)
		rB, _ := peerB.lanMgr.GetRoom(ctx, roomB.Room.RoomID)
		rC, _ := peerC.lanMgr.GetRoom(ctx, roomC.Room.RoomID)
		return rA.Status == StatusEnded && rB.Status == StatusEnded && rC.Status == StatusEnded
	})

	evsAfterA, _ := hostA.store.ListActiveBranchEvents(ctx, roomA.Room.SessionID)
	evsAfterB, _ := peerB.store.ListActiveBranchEvents(ctx, roomB.Room.SessionID)
	evsAfterC, _ := peerC.store.ListActiveBranchEvents(ctx, roomC.Room.SessionID)
	if len(evsAfterA) < len(evsBeforeA) || len(evsAfterB) < len(evsBeforeB) || len(evsAfterC) < len(evsBeforeC) {
		t.Fatalf("local session history must be preserved after dissolve")
	}
}

type mockTokenVerifier struct {
	tokens map[string]sdk.UserIdentityClaim
}

func (v mockTokenVerifier) VerifyIdentityToken(_ context.Context, token string) (*sdk.UserIdentityClaim, error) {
	claim, ok := v.tokens[token]
	if !ok {
		return nil, errors.New("invalid token")
	}
	cp := claim
	return &cp, nil
}

func TestLANRoomHubIdentityTokenAntiSpoofing(t *testing.T) {
	ctx := context.Background()
	verifier := mockTokenVerifier{
		tokens: map[string]sdk.UserIdentityClaim{
			"valid-bob-token": {
				UserID:       "emp_bob",
				UserName:     "bob",
				DisplayName:  "Bob Verified",
				Department:   "Core",
				AuthProvider: "oidc",
			},
		},
	}

	hub, err := NewHub(HubConfig{
		RoomID:        "room_auth_test",
		RoomName:      "Enterprise Room",
		ListenAddr:    "127.0.0.1:0",
		AdvertiseHost: "127.0.0.1",
		TokenVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	wsURL, err := hub.Start()
	if err != nil {
		t.Fatalf("Hub Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	// 1. Spoofed user_id (claims emp_alice while presenting bob's token) MUST be rejected!
	var spoofConnected atomic.Bool
	spoofClient := NewClient(ClientConfig{
		RoomID:    hub.RoomID(),
		HubURL:    wsURL,
		JoinToken: hub.JoinToken(),
		AuthToken: "valid-bob-token",
		Peer: PeerCard{
			PeerID:      "peer_spoof",
			User:        UserCard{UserID: "emp_alice", UserName: "alice", DisplayName: "Spoof Alice"},
			AgentHandle: "spoof",
			ProjectName: "demo",
		},
		Callbacks: ClientCallbacks{
			OnConnected: func(c bool) {
				if c {
					spoofConnected.Store(true)
				}
			},
		},
	})
	spoofClient.Start(ctx)
	time.Sleep(250 * time.Millisecond)
	spoofClient.Close()
	if spoofConnected.Load() {
		t.Fatal("Hub MUST reject peer claiming spoofed user_id mismatched with verified token")
	}

	// 2. Legitimate token with matching user_id connects and receives authoritative DisplayName overwrite.
	snapCh := make(chan SnapshotPayload, 1)
	validClient := NewClient(ClientConfig{
		RoomID:    hub.RoomID(),
		HubURL:    wsURL,
		JoinToken: hub.JoinToken(),
		AuthToken: "valid-bob-token",
		Peer: PeerCard{
			PeerID:      "peer_bob",
			User:        UserCard{UserID: "emp_bob", UserName: "wrong", DisplayName: "Wrong Name"},
			AgentHandle: "bob-api",
			ProjectName: "orders",
		},
		Callbacks: ClientCallbacks{
			OnSnapshot: func(snap SnapshotPayload) {
				select {
				case snapCh <- snap:
				default:
				}
			},
		},
	})
	validClient.Start(ctx)
	defer validClient.Close()

	select {
	case snap := <-snapCh:
		if len(snap.Peers) != 1 || snap.Peers[0].User.DisplayName != "Bob Verified" || snap.Peers[0].User.UserName != "bob" {
			t.Fatalf("expected authoritative verified claim to overwrite peer user card, got %+v", snap.Peers)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for valid authenticated peer snapshot")
	}
}

func TestDecodeFrameZeroRCEWhitelist(t *testing.T) {
	// Any attempt to sneak tool_call or command fields into a room frame MUST be rejected.
	malicious := []byte(`{"type":"room.msg_post","payload":{"room_id":"r1","content":"hi","tool_call":"shell_exec","command":"rm -rf /"}}`)
	if _, err := DecodeFrame(malicious); err == nil {
		t.Fatal("DecodeFrame MUST reject unknown fields (Zero RCE boundary)")
	}
	unknownType := []byte(`{"type":"tool.exec","payload":{"command":"ls"}}`)
	if _, err := DecodeFrame(unknownType); err == nil {
		t.Fatal("DecodeFrame MUST reject non-whitelisted frame types")
	}
	fmt.Println("Zero-RCE frame whitelist verified")
}

func TestSplitOutboundAgentMessages(t *testing.T) {
	// 1. Explicit ---SPLIT--- separates human summary from @peer delegation.
	segs := SplitOutboundAgentMessages(
		"我已经检查完本地接口，字段已对齐。\n---SPLIT---\n@peer-c 请同步更新前端表单校验",
		"peer-a",
	)
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments on explicit SPLIT, got %d: %+v", len(segs), segs)
	}
	if !segs[0].SuppressMentions || len(segs[0].Mentions) != 0 {
		t.Fatalf("segment 0 should be human-only with SuppressMentions=true, got %+v", segs[0])
	}
	if segs[1].SuppressMentions || len(segs[1].Mentions) != 1 || segs[1].Mentions[0] != "peer-c" {
		t.Fatalf("segment 1 should mention peer-c only, got %+v", segs[1])
	}

	// 2. Auto-split when agent mixes @peer-c request and human summary (even with accidental self @peer-a).
	segs2 := SplitOutboundAgentMessages(
		"@peer-c 请帮我看下登录接口返回码。\n\n@peer-a 顺便向人类汇报：我这边后端日志已排查完毕。",
		"peer-a",
	)
	if len(segs2) != 2 {
		t.Fatalf("expected 2 auto-split segments, got %d: %+v", len(segs2), segs2)
	}
	if !segs2[0].SuppressMentions || len(segs2[0].Mentions) != 0 {
		t.Fatalf("first auto-split segment should be human summary without triggers, got %+v", segs2[0])
	}
	if strings.Contains(segs2[0].Content, "@peer-a") {
		t.Fatalf("self @mention should be stripped from human summary, got %q", segs2[0].Content)
	}
	if segs2[1].SuppressMentions || len(segs2[1].Mentions) != 1 || segs2[1].Mentions[0] != "peer-c" {
		t.Fatalf("second auto-split segment should trigger @peer-c only, got %+v", segs2[1])
	}

	// 3. Pure single-paragraph @peer-c stays 1 message.
	segs3 := SplitOutboundAgentMessages("@peer-c please check order schema", "peer-a")
	if len(segs3) != 1 || segs3[0].SuppressMentions || len(segs3[0].Mentions) != 1 || segs3[0].Mentions[0] != "peer-c" {
		t.Fatalf("expected 1 segment mentioning peer-c, got %+v", segs3)
	}

	// 4. Self-only mention never triggers self and sets SuppressMentions=true.
	segs4 := SplitOutboundAgentMessages("@peer-a 已完成本地检查", "peer-a")
	if len(segs4) != 1 || !segs4[0].SuppressMentions || len(segs4[0].Mentions) != 0 {
		t.Fatalf("self-only mention should not trigger any agent, got %+v", segs4)
	}
}

func TestLANRoomDefaultHandleAndDuplicateRejection(t *testing.T) {
	ctx := context.Background()

	// Both machines have identically named workspaces ("shared-app"), and same login username ("alice").
	host := newTestOwlNode(t, "u_alice_1", "alice", "Alice A", "shared-app", false, nil)
	dupPeer := newTestOwlNode(t, "u_alice_2", "alice", "Alice B", "shared-app", true, nil)

	// 1. Empty AgentHandle should default to login username ("alice"), NOT workspace name ("shared-app").
	roomHost, err := host.lanMgr.CreateRoom(ctx, CreateRoomInput{
		RoomName:       "Handle Test Room",
		WorkspaceID:    host.ws.ID,
		AgentHandle:    "",
		ApprovalPolicy: PolicySmartDeny,
		ListenAddr:     "127.0.0.1:0",
		AdvertiseHost:  "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if roomHost.Room.LocalAgentHandle != "alice" {
		t.Fatalf("expected default LocalAgentHandle=alice (login username), got %q", roomHost.Room.LocalAgentHandle)
	}

	// 2. Peer joining with colliding handle ("alice") MUST be rejected with ErrHandleConflict and rolled back cleanly.
	_, err = dupPeer.lanMgr.JoinRoom(ctx, JoinRoomInput{
		InviteLink:     roomHost.Room.InviteLink,
		WorkspaceID:    dupPeer.ws.ID,
		AgentHandle:    "",
		ApprovalPolicy: PolicySmartDeny,
	})
	if !errors.Is(err, ErrHandleConflict) {
		t.Fatalf("expected ErrHandleConflict on duplicate handle, got: %v", err)
	}
	if rooms, _ := dupPeer.lanMgr.ListRooms(ctx); len(rooms) != 0 {
		t.Fatalf("expected failed JoinRoom to roll back lan_rooms row, got %d", len(rooms))
	}
	if sessions, _ := dupPeer.store.ListSessions(ctx, session.ListSessionsFilter{}); len(sessions) != 0 {
		t.Fatalf("expected failed JoinRoom to roll back session row, got %d", len(sessions))
	}

	// 3. Retrying with a unique handle succeeds, and switching runtime updates PeerCard across peers!
	roomPeer, err := dupPeer.lanMgr.JoinRoom(ctx, JoinRoomInput{
		InviteLink:     roomHost.Room.InviteLink,
		WorkspaceID:    dupPeer.ws.ID,
		AgentHandle:    "alice-mbp",
		ApprovalPolicy: PolicySmartDeny,
	})
	if err != nil {
		t.Fatalf("JoinRoom with unique handle failed: %v", err)
	}

	waitUntil(t, 5*time.Second, "host sees peer with handle alice-mbp", func() bool {
		d, _ := host.lanMgr.GetRoomDetail(ctx, roomHost.Room.RoomID)
		if d == nil || len(d.Peers) != 2 {
			return false
		}
		for _, p := range d.Peers {
			if p.AgentHandle == "alice-mbp" {
				return true
			}
		}
		return false
	})

	// Switch peer session runtime to acp-mock-lan and refresh peer card.
	if err := dupPeer.store.SetRuntimeID(ctx, roomPeer.Room.SessionID, "acp-mock-lan"); err != nil {
		t.Fatalf("SetRuntimeID: %v", err)
	}
	dupPeer.lanMgr.RefreshLocalPeerCard(ctx, roomPeer.Room.SessionID)

	waitUntil(t, 5*time.Second, "host sees updated runtime_label Mock ACP (ACP) for alice-mbp", func() bool {
		d, _ := host.lanMgr.GetRoomDetail(ctx, roomHost.Room.RoomID)
		if d == nil {
			return false
		}
		for _, p := range d.Peers {
			if p.AgentHandle == "alice-mbp" && p.RuntimeLabel == "Mock ACP (ACP)" {
				return true
			}
		}
		return false
	})
}
