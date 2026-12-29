package lanroom_test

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
	"github.com/owl-agent/owl/core/lanroom"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

type memSecretStore struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemSecretStore() *memSecretStore {
	return &memSecretStore{data: make(map[string]string)}
}

func (s *memSecretStore) Get(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return "", sdk.ErrSecretNotFound
	}
	return v, nil
}

func (s *memSecretStore) Set(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = value
	return nil
}

func (s *memSecretStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

type scriptedModelProvider struct {
	mu      sync.Mutex
	handler func(req sdk.ChatRequest) (string, []sdk.ToolCall)
	calls   int
	lastReq sdk.ChatRequest
}

func (p *scriptedModelProvider) ID() string   { return "mock-provider" }
func (p *scriptedModelProvider) Name() string { return "Mock Provider" }
func (p *scriptedModelProvider) Capabilities() sdk.ModelCapabilities {
	return sdk.ModelCapabilities{ToolCalling: true}
}

func (p *scriptedModelProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	p.mu.Lock()
	p.calls++
	p.lastReq = req
	fn := p.handler
	p.mu.Unlock()

	ch := make(chan sdk.ChatChunk, 4)
	go func() {
		defer close(ch)
		text, tcs := "ok", []sdk.ToolCall(nil)
		if fn != nil {
			text, tcs = fn(req)
		}
		if len(tcs) > 0 {
			ch <- sdk.ChatChunk{ToolCalls: tcs, FinishReason: "tool_calls"}
			return
		}
		ch <- sdk.ChatChunk{ContentDelta: text, FinishReason: "stop"}
	}()
	return ch, nil
}

func (p *scriptedModelProvider) Embed(_ context.Context, _ []string) ([][]float32, error) {
	return nil, nil
}

func (p *scriptedModelProvider) ListModels(_ context.Context) ([]sdk.ModelMeta, error) {
	return nil, nil
}

func systemPromptOf(req sdk.ChatRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role == "system" {
			b.WriteString(m.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

type testNode struct {
	db        *storage.DB
	ws        *sdk.Workspace
	store     *session.Store
	scheduler *session.Scheduler
	bus       *session.EventBus
	mgr       *lanroom.Manager
	provider  *scriptedModelProvider
	user      *sdk.UserProfile
}

func newTestNode(t *testing.T, userName, displayName, wsName string, handler func(req sdk.ChatRequest) (string, []sdk.ToolCall)) *testNode {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	user, err := db.UpsertLocalUser(ctx, sdk.UserProfile{
		UserID:      "user_" + userName,
		UserName:    userName,
		DisplayName: displayName,
	})
	if err != nil {
		t.Fatalf("UpsertLocalUser: %v", err)
	}

	wsDir := filepath.Join(dir, wsName)
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace dir: %v", err)
	}
	wsMgr := workspace.NewManager(db)
	ws, err := wsMgr.Create(ctx, wsName, wsName+" repository", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cfgMgr := config.NewManager(config.Options{LocalPath: filepath.Join(dir, "config.json")})
	_, _ = cfgMgr.Load(ctx)

	toolReg := tools.NewRegistry()
	toolReg.Register(tools.NewFSReadTool())
	toolReg.Register(tools.NewFSWriteTool(dir))
	toolReg.Register(tools.NewShellExecTool(cfgMgr, nil))

	appMgr := approval.NewManager(db, cfgMgr, nil, nil)
	bus := session.NewEventBus()
	sessStore := session.NewStore(db, wsMgr, bus)
	prov := &scriptedModelProvider{handler: handler}

	sched := session.NewScheduler(session.SchedulerDeps{
		DB:          db,
		Store:       sessStore,
		CfgMgr:      cfgMgr,
		WsMgr:       wsMgr,
		ToolReg:     toolReg,
		ApprovalMgr: appMgr,
		Bus:         bus,
		DataDir:     dir,
		AppCtx:      ctx,
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, _ *sdk.Session) (sdk.ModelProvider, string, error) {
			return prov, "mock-model", nil
		},
	})

	mgr := lanroom.NewManager(lanroom.ManagerDeps{
		AppCtx:     ctx,
		DB:         db,
		Secrets:    newMemSecretStore(),
		Workspaces: wsMgr,
		Sessions:   sessStore,
		Scheduler:  sched,
		Bus:        bus,
		DataDir:    dir,
	})
	sched.SetSessionPromptContextProvider(mgr.SessionPromptContext)
	t.Cleanup(func() { _ = mgr.Close() })

	return &testNode{
		db:        db,
		ws:        ws,
		store:     sessStore,
		scheduler: sched,
		bus:       bus,
		mgr:       mgr,
		provider:  prov,
		user:      user,
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestLocalMultiSeatHighLowModelsAndHardReadOnlyAndHiddenSessions(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		writeToolTried bool
		writeToolErr   string
	)

	node := newTestNode(t, "wangqi", "王工", "owl-core", func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		sys := systemPromptOf(req)
		// If @arch (readonly) tries fs_write, it must be blocked by the hard kernel read-only guard!
		if strings.Contains(sys, "Your Seat: @arch") {
			hasToolErr := false
			for _, m := range req.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "blocked") {
					mu.Lock()
					writeToolErr = m.Content
					mu.Unlock()
					hasToolErr = true
				}
			}
			if !hasToolErr {
				mu.Lock()
				writeToolTried = true
				mu.Unlock()
				return "", []sdk.ToolCall{{
					ID:        "tc_ro_1",
					Name:      "fs_write",
					Arguments: json.RawMessage(`{"path":"hack.txt","content":"forbidden"}`),
				}}
			}
			return "架构设计完成：金额统一用 int64 分。", nil
		}
		if strings.Contains(sys, "Your Seat: @coder") {
			// Verify Pinned Board SSOT was injected into @coder's SystemPrompt!
			if strings.Contains(sys, "金额统一用 int64 分") {
				return "已严格按置顶黑板实现 int64 分字段。", nil
			}
			return "[[OWL_SIGNAL:NOOP]]", nil
		}
		return "ok", nil
	})

	// 1. Attempting 2 local readwrite seats must fail!
	_, err := node.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "双写拒绝测试",
		Scope:       lanroom.ScopeLocal,
		WorkspaceID: node.ws.ID,
		Seats: []lanroom.SeatCreateSpec{
			{AgentHandle: "w1", AccessMode: lanroom.AccessReadWrite},
			{AgentHandle: "w2", AccessMode: lanroom.AccessReadWrite},
		},
	})
	if err == nil {
		t.Fatalf("expected error when configuring 2 local readwrite seats in same project")
	}

	// 2. Create local room (scope='local', zero TCP ports) with @arch (readonly) + @coder (readwrite).
	detail, err := node.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "高低模型搭配群",
		Scope:       lanroom.ScopeLocal,
		WorkspaceID: node.ws.ID,
		Seats: []lanroom.SeatCreateSpec{
			{AgentHandle: "arch", AccessMode: lanroom.AccessReadOnly, RoleHint: "强模型架构设计与审核", ApprovalPolicy: lanroom.PolicyAllowAll},
			{AgentHandle: "coder", AccessMode: lanroom.AccessReadWrite, RoleHint: "高性价比编码实现", ApprovalPolicy: lanroom.PolicyAllowAll},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoom local: %v", err)
	}
	if detail.Room.Scope != lanroom.ScopeLocal || detail.Room.HubURL != "" {
		t.Fatalf("expected local scope with empty hub_url, got scope=%q hub=%q", detail.Room.Scope, detail.Room.HubURL)
	}

	// 3. Verify hidden child exec sessions do NOT pollute root ListSessions!
	rootSessions, err := node.store.ListSessions(ctx, session.ListSessionsFilter{WorkspaceID: node.ws.ID})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(rootSessions) != 1 || rootSessions[0].ID != detail.Room.AnchorSessionID {
		t.Fatalf("expected exactly 1 visible anchor session in sidebar, got %d", len(rootSessions))
	}

	// 4. Mention @arch -> tries fs_write under allow_all -> MUST be blocked by hard read-only seat guard!
	if err := node.mgr.PostHumanMessage(ctx, detail.Room.RoomID, "@arch 请设计订单金额方案", nil); err != nil {
		t.Fatalf("PostHumanMessage @arch: %v", err)
	}
	waitForCondition(t, 5*time.Second, "@arch reply", func() bool {
		d, _ := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "arch" && strings.Contains(m.Content, "int64") {
				return true
			}
		}
		return false
	})
	mu.Lock()
	tried, errMsg := writeToolTried, writeToolErr
	mu.Unlock()
	if !tried || !strings.Contains(errMsg, "read-only") {
		t.Fatalf("expected @arch fs_write to be blocked by hard read-only guard, tried=%v errMsg=%q", tried, errMsg)
	}

	// 5. Pin @arch's reply to the Pinned Board (SSOT), verify board_notice & optimistic lock conflict.
	d1, _ := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
	var archSeq int64
	for _, m := range d1.Messages {
		if m.SenderAgentHandle == "arch" {
			archSeq = m.Seq
		}
	}
	syncRes, err := node.mgr.PinMessageToBoard(ctx, detail.Room.RoomID, archSeq, lanroom.BoardCatArchitecture, "金额字段规范", 1)
	if err != nil || syncRes.BoardRev != 2 {
		t.Fatalf("PinMessageToBoard failed: res=%+v err=%v", syncRes, err)
	}
	// Stale expected_board_rev=1 must fail with ErrBoardRevConflict!
	_, conflictErr := node.mgr.MutateBoard(ctx, detail.Room.RoomID, lanroom.BoardMutatePayload{
		ExpectedBoardRev: 1,
		Action:           "create",
		Item:             lanroom.BoardItem{Category: lanroom.BoardCatContract, Title: "冲突测试", Content: "stale"},
	})
	if !errors.Is(conflictErr, lanroom.ErrBoardRevConflict) {
		t.Fatalf("expected ErrBoardRevConflict on stale board_rev, got %v", conflictErr)
	}

	// 6. Mention @coder -> must receive Pinned Board SSOT in SystemPrompt and reply accordingly!
	if err := node.mgr.PostHumanMessage(ctx, detail.Room.RoomID, "@coder 请按黑板实现", nil); err != nil {
		t.Fatalf("PostHumanMessage @coder: %v", err)
	}
	waitForCondition(t, 5*time.Second, "@coder reply with board SSOT", func() bool {
		d, _ := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "coder" && strings.Contains(m.Content, "置顶黑板") {
				return true
			}
		}
		return false
	})

	// 7. Test Reversible Topic Switching: Create Topic #2 -> new clean exec_session_id -> Restore Topic #1 -> exact original exec_session_id restored!
	beforeSeats, _ := node.mgr.ListSeats(ctx, detail.Room.RoomID)
	origCoderExec := ""
	origTopicID := detail.Room.ActiveTopicID
	for _, s := range beforeSeats {
		if s.AgentHandle == "coder" {
			origCoderExec = s.ExecSessionID
		}
	}

	afterNewTopic, err := node.mgr.CreateTopic(ctx, detail.Room.RoomID, "支付回调接口")
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if afterNewTopic.Room.ActiveTopicID == origTopicID {
		t.Fatalf("expected active topic to change")
	}
	newCoderExec := ""
	for _, s := range afterNewTopic.Seats {
		if s.AgentHandle == "coder" {
			newCoderExec = s.ExecSessionID
		}
	}
	if newCoderExec == "" || newCoderExec == origCoderExec {
		t.Fatalf("expected fresh exec_session_id for new topic, orig=%q new=%q", origCoderExec, newCoderExec)
	}

	// Undo / Restore previous topic -> exact original exec_session_id must come back!
	restored, err := node.mgr.RestoreTopic(ctx, detail.Room.RoomID, "")
	if err != nil {
		t.Fatalf("RestoreTopic: %v", err)
	}
	if restored.Room.ActiveTopicID != origTopicID {
		t.Fatalf("expected restored active_topic_id=%q, got %q", origTopicID, restored.Room.ActiveTopicID)
	}
	restoredCoderExec := ""
	for _, s := range restored.Seats {
		if s.AgentHandle == "coder" {
			restoredCoderExec = s.ExecSessionID
		}
	}
	if restoredCoderExec != origCoderExec {
		t.Fatalf("expected lossless restore of exec_session_id %q, got %q", origCoderExec, restoredCoderExec)
	}
}

func TestMultiHumanLANRoomPureHumanZeroSeatsAutoHopsFreezeAndNOOP(t *testing.T) {
	ctx := context.Background()

	host := newTestNode(t, "alice", "Alice", "order-api", func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		return "订单接口就绪\n---SPLIT---\n请同步前端类型\n[[OWL_WAKE:@web-fe]]", nil
	})
	peer := newTestNode(t, "bob", "Bob", "web-fe", func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		if strings.Contains(req.Messages[len(req.Messages)-1].Content, "silent-check") {
			return "[[OWL_SIGNAL:NOOP]]", nil
		}
		return "@order-api 收到，已同步", nil
	})
	pm := newTestNode(t, "carol", "Carol PM", "pm-docs", nil)

	// Host creates LAN room on loopback.
	hostDetail, err := host.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "跨人联调群",
		Scope:       lanroom.ScopeLAN,
		WorkspaceID: host.ws.ID,
		ListenAddr:  "127.0.0.1:0",
		Seats: []lanroom.SeatCreateSpec{
			{AgentHandle: "order-api", AccessMode: lanroom.AccessReadWrite, ApprovalPolicy: lanroom.PolicyAllowAll},
		},
		MaxAutoHops: 3,
	})
	if err != nil {
		t.Fatalf("host CreateRoom: %v", err)
	}

	// Bob joins with 1 seat.
	_, err = peer.mgr.JoinRoom(ctx, lanroom.JoinRoomInput{
		InviteLink:  hostDetail.Room.InviteLink,
		WorkspaceID: peer.ws.ID,
		Seats: []lanroom.SeatCreateSpec{
			{AgentHandle: "web-fe", AccessMode: lanroom.AccessReadWrite, ApprovalPolicy: lanroom.PolicyAllowAll},
		},
	})
	if err != nil {
		t.Fatalf("peer JoinRoom: %v", err)
	}

	// Carol joins as Pure Human (0 Agent seats, mandatory project directory).
	pmDetail, err := pm.mgr.JoinRoom(ctx, lanroom.JoinRoomInput{
		InviteLink:  hostDetail.Room.InviteLink,
		WorkspaceID: pm.ws.ID,
		PureHuman:   true,
	})
	if err != nil {
		t.Fatalf("pure-human PM JoinRoom: %v", err)
	}
	if pmDetail.Room.LocalSeatCount != 0 {
		t.Fatalf("expected 0 local seats for pure-human PM, got %d", pmDetail.Room.LocalSeatCount)
	}

	// Verify Iron Law 3: Non-host PM cannot dissolve room!
	if _, err := pm.mgr.DissolveRoom(ctx, hostDetail.Room.RoomID, "unauthorized"); err == nil {
		t.Fatalf("expected non-host dissolve to be rejected")
	}

	// Verify Iron Law 4: Pure-human PM can toggle global Pause Auto-Hops freeze!
	if _, err := pm.mgr.SetAutoHopsPaused(ctx, hostDetail.Room.RoomID, true); err != nil {
		t.Fatalf("PM SetAutoHopsPaused(true): %v", err)
	}
	waitForCondition(t, 3*time.Second, "host sees auto_hops_paused=true", func() bool {
		r, _ := host.mgr.GetRoom(ctx, hostDetail.Room.RoomID)
		return r != nil && r.AutoHopsPaused
	})

	// While auto-hops are paused, Carol mentions @order-api; @order-api replies and @web-fe,
	// but @web-fe MUST NOT auto-trigger because agent->agent hops are frozen!
	if err := pm.mgr.PostHumanMessage(ctx, hostDetail.Room.RoomID, "@order-api 检查一下订单接口", nil); err != nil {
		t.Fatalf("PM PostHumanMessage: %v", err)
	}
	waitForCondition(t, 4*time.Second, "@order-api reply broadcast", func() bool {
		d, _ := peer.mgr.GetRoomDetail(ctx, hostDetail.Room.RoomID)
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "order-api" {
				return true
			}
		}
		return false
	})
	time.Sleep(250 * time.Millisecond)
	peer.provider.mu.Lock()
	bobCallsWhilePaused := peer.provider.calls
	peer.provider.mu.Unlock()
	if bobCallsWhilePaused != 0 {
		t.Fatalf("expected @web-fe NOT to trigger while auto_hops_paused=true, got %d calls", bobCallsWhilePaused)
	}

	// Test NOOP silence suppression: direct human mention triggering [[OWL_SIGNAL:NOOP]] must NOT leak to group_messages!
	if err := host.mgr.PostHumanMessage(ctx, hostDetail.Room.RoomID, "@web-fe silent-check", nil); err != nil {
		t.Fatalf("PostHumanMessage silent-check: %v", err)
	}
	waitForCondition(t, 3*time.Second, "bob invoked for silent-check", func() bool {
		peer.provider.mu.Lock()
		defer peer.provider.mu.Unlock()
		return peer.provider.calls == 1
	})
	time.Sleep(200 * time.Millisecond)
	afterNoop, _ := host.mgr.GetRoomDetail(ctx, hostDetail.Room.RoomID)
	for _, m := range afterNoop.Messages {
		if strings.Contains(m.Content, "NOOP") || strings.Contains(m.Content, "NO_REPLY") || m.SenderAgentHandle == "web-fe" {
			t.Fatalf("NOOP signal leaked into group_messages: %+v", m)
		}
	}

	// Strict Zero-RCE frame whitelist verification.
	if _, err := lanroom.DecodeFrame([]byte(`{"type":"tool_exec","payload":{"cmd":"rm -rf /"}}`)); err == nil {
		t.Fatalf("expected unsupported RCE frame type to be rejected")
	}
	if _, err := lanroom.DecodeFrame([]byte(`{"type":"room.msg_post","payload":{"room_id":"r1","content":"hi","exec":"whoami"}}`)); err == nil {
		t.Fatalf("expected unknown field in payload to be rejected")
	}
}

func TestSplitOutboundAgentMessagesAndParseMentions(t *testing.T) {
	// 1. Multi-paragraph reply mentioning @arch in prose (WITHOUT [[OWL_WAKE:...]]) MUST stay ONE message,
	//    preserve mid-sentence @coder, AND NOT auto-wake @arch (0% false positive wakes!).
	single := "王祺，我是群里的 @coder 席位，具体能做的事：\n\n- 功能开发\n- 评审辅助：配合 @arch 的架构意见落地\n\n我在工作区有读写权限。"
	segs := lanroom.SplitOutboundAgentMessages(single, "coder")
	if len(segs) != 1 {
		t.Fatalf("expected 1 cohesive message without ---SPLIT---, got %d: %+v", len(segs), segs)
	}
	if !strings.Contains(segs[0].Content, "@coder 席位") {
		t.Fatalf("expected mid-sentence @coder to be preserved intact, got: %q", segs[0].Content)
	}
	if strings.Index(segs[0].Content, "功能开发") > strings.Index(segs[0].Content, "读写权限") {
		t.Fatalf("expected original paragraph order preserved, got: %q", segs[0].Content)
	}
	if len(segs[0].Mentions) != 0 || !segs[0].SuppressMentions {
		t.Fatalf("prose @arch without [[OWL_WAKE:...]] must NOT auto-wake, got mentions=%+v suppress=%v", segs[0].Mentions, segs[0].SuppressMentions)
	}

	// 2. Explicit [[OWL_WAKE:...]] (even wrapped in backticks or spaces) deterministically wakes target and strips cleanly.
	wakeMsg := "设计稿已完成，请按上述接口落地。\n`[[OWL_WAKE: @coder, @qa]]`"
	wakeSegs := lanroom.SplitOutboundAgentMessages(wakeMsg, "arch")
	if len(wakeSegs) != 1 {
		t.Fatalf("expected 1 segment for explicit wake directive, got %d: %+v", len(wakeSegs), wakeSegs)
	}
	if strings.Contains(wakeSegs[0].Content, "OWL_WAKE") {
		t.Fatalf("expected [[OWL_WAKE:...]] stripped from visible text, got: %q", wakeSegs[0].Content)
	}
	if len(wakeSegs[0].Mentions) != 2 || wakeSegs[0].Mentions[0] != "coder" || wakeSegs[0].Mentions[1] != "qa" || wakeSegs[0].SuppressMentions {
		t.Fatalf("expected deterministic wake targets [coder qa], got %+v", wakeSegs[0])
	}

	// 3. Explicit ---SPLIT--- + [[OWL_WAKE:@arch]] splits cleanly into human summary + wake segment.
	split := "@coder: 结论已总结完毕\n---SPLIT---\n请评审这段改动\n[[OWL_WAKE:@arch]]"
	splitSegs := lanroom.SplitOutboundAgentMessages(split, "coder")
	if len(splitSegs) != 2 {
		t.Fatalf("expected 2 segments on explicit ---SPLIT---, got %d: %+v", len(splitSegs), splitSegs)
	}
	if splitSegs[0].Content != "结论已总结完毕" || !splitSegs[0].SuppressMentions {
		t.Fatalf("unexpected first split segment: %+v", splitSegs[0])
	}
	if len(splitSegs[1].Mentions) != 1 || splitSegs[1].Mentions[0] != "arch" || strings.Contains(splitSegs[1].Content, "OWL_WAKE") {
		t.Fatalf("expected second segment to wake arch with stripped directive, got: %+v", splitSegs[1])
	}

	// 4. ParseMentions (for human messages) ignores handles inside inline backticks and fenced code blocks.
	codeText := "配合 `@arch` 角色说明，代码里有：\n```java\n@Override\n@Component\n```\n真正需要唤醒的是 @reviewer"
	mentions := lanroom.ParseMentions(codeText)
	if len(mentions) != 1 || mentions[0] != "reviewer" {
		t.Fatalf("expected only bare @reviewer parsed outside code/backticks, got %+v", mentions)
	}
}

func TestGroupChatImageAttachmentDeliveredToAgentVision(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		receivedImages []sdk.ImagePart
	)
	node := newTestNode(t, "alice", "Alice", "vision-app", func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		mu.Lock()
		for _, m := range req.Messages {
			if m.Role == "user" && len(m.Images) > 0 {
				receivedImages = append(receivedImages, m.Images...)
			}
		}
		mu.Unlock()
		return "已收到截图并识别完成。", nil
	})

	detail, err := node.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "Vision Room",
		WorkspaceID: node.ws.ID,
		Scope:       lanroom.ScopeLocal,
		Seats: []lanroom.SeatCreateSpec{
			{
				AgentHandle:    "vision",
				AccessMode:     lanroom.AccessReadOnly,
				ApprovalPolicy: lanroom.PolicyAllowAll,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// Valid 1x1 transparent PNG base64.
	const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
	err = node.mgr.PostHumanMessage(ctx, detail.Room.RoomID, "@vision 看下这张图", []lanroom.RoomAttachment{
		{
			Kind:     "image",
			Name:     "ui_bug.png",
			MIMEType: "image/png",
			Content:  tinyPNG,
		},
	})
	if err != nil {
		t.Fatalf("PostHumanMessage with image: %v", err)
	}

	waitForCondition(t, 4*time.Second, "vision seat receives image and replies", func() bool {
		d, err := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
		if err != nil {
			return false
		}
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "vision" {
				return true
			}
		}
		return false
	})

	mu.Lock()
	defer mu.Unlock()
	if len(receivedImages) != 1 || receivedImages[0].MIMEType != "image/png" || receivedImages[0].Base64 != tinyPNG {
		t.Fatalf("expected agent LLM turn to receive materialized PNG ImagePart, got %+v", receivedImages)
	}
}

func TestGroupChatWorkspaceFileAndFolderAttachments(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		capturedPrompt string
	)
	node := newTestNode(t, "alice", "Alice", "files-app", func(req sdk.ChatRequest) (string, []sdk.ToolCall) {
		mu.Lock()
		for _, m := range req.Messages {
			if m.Role == "user" {
				capturedPrompt = m.Content
			}
		}
		mu.Unlock()
		return "已读取引用的文件与目录。", nil
	})

	wsRoot := node.ws.Paths[0].Path
	subDir := filepath.Join(wsRoot, "src", "api")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subDir: %v", err)
	}
	targetFile := filepath.Join(subDir, "orders.go")
	if err := os.WriteFile(targetFile, []byte("package api\n"), 0o644); err != nil {
		t.Fatalf("write targetFile: %v", err)
	}

	detail, err := node.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "File Ref Room",
		WorkspaceID: node.ws.ID,
		Scope:       lanroom.ScopeLocal,
		Seats: []lanroom.SeatCreateSpec{
			{
				AgentHandle:    "reviewer",
				AccessMode:     lanroom.AccessReadOnly,
				ApprovalPolicy: lanroom.PolicyAllowAll,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// Send local_path references (identical to what GroupChatComposer submits from file/folder picker & @files).
	err = node.mgr.PostHumanMessage(ctx, detail.Room.RoomID, "@reviewer 请看这个文件和目录", []lanroom.RoomAttachment{
		{Kind: "file", Name: "orders.go", LocalPath: targetFile},
		{Kind: "folder", Name: "api", LocalPath: subDir, IsDir: true},
	})
	if err != nil {
		t.Fatalf("PostHumanMessage with file/folder: %v", err)
	}

	waitForCondition(t, 4*time.Second, "reviewer replies to file/folder message", func() bool {
		d, err := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
		if err != nil {
			return false
		}
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "reviewer" {
				return true
			}
		}
		return false
	})

	// Verify persisted message stores safe portable rel_path and strips LocalPath (zero path disclosure!).
	after, err := node.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
	if err != nil {
		t.Fatalf("GetRoomDetail: %v", err)
	}
	var humanMsg *lanroom.RoomMessage
	for i := range after.Messages {
		if after.Messages[i].SenderKind == lanroom.SenderKindHuman {
			humanMsg = &after.Messages[i]
			break
		}
	}
	if humanMsg == nil || len(humanMsg.Attachments) != 2 {
		t.Fatalf("expected 2 persisted attachments on human message, got %+v", humanMsg)
	}
	if humanMsg.Attachments[0].RelPath != "src/api/orders.go" || humanMsg.Attachments[0].LocalPath != "" {
		t.Fatalf("expected portable rel_path without LocalPath for workspace file, got %+v", humanMsg.Attachments[0])
	}
	if humanMsg.Attachments[1].RelPath != "src/api" || !humanMsg.Attachments[1].IsDir || humanMsg.Attachments[1].LocalPath != "" {
		t.Fatalf("expected portable rel_path without LocalPath for workspace folder, got %+v", humanMsg.Attachments[1])
	}

	// Verify agent received standard `[Attached File: ...]` and `[Attached Folder: ...]` headers!
	mu.Lock()
	got := capturedPrompt
	mu.Unlock()
	if !strings.Contains(got, "[Attached File:") || !strings.Contains(got, "orders.go]") {
		t.Fatalf("expected [Attached File: ...orders.go] in agent prompt, got:\n%s", got)
	}
	if !strings.Contains(got, "[Attached Folder:") || !strings.Contains(got, "api]") {
		t.Fatalf("expected [Attached Folder: ...api] in agent prompt, got:\n%s", got)
	}
}

func TestGroupRoomOpenAndCloseLANRoundTrip(t *testing.T) {
	ctx := context.Background()
	host := newTestNode(t, "alice", "Alice", "demo-app", func(_ sdk.ChatRequest) (string, []sdk.ToolCall) {
		return "local seat still works", nil
	})

	detail, err := host.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "LAN Toggle Test",
		Scope:       lanroom.ScopeLocal,
		WorkspaceID: host.ws.ID,
		Seats: []lanroom.SeatCreateSpec{
			{
				AgentHandle:    "coder",
				RuntimeID:      sdk.DefaultRuntimeID,
				AccessMode:     lanroom.AccessReadWrite,
				ApprovalPolicy: lanroom.PolicyAllowAll,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if detail.Room.Scope != lanroom.ScopeLocal || detail.Room.HubURL != "" {
		t.Fatalf("expected initial local scope with empty hub_url, got scope=%q url=%q", detail.Room.Scope, detail.Room.HubURL)
	}
	if detail.Room.BusySeatCount != 0 || detail.Room.WaitingApprovalSeatCount != 0 {
		t.Fatalf("expected zero busy/waiting seats when idle, got busy=%d waiting=%d", detail.Room.BusySeatCount, detail.Room.WaitingApprovalSeatCount)
	}

	// 1. Upgrade local -> LAN
	opened, err := host.mgr.UpgradeRoomToLAN(ctx, detail.Room.RoomID, "127.0.0.1:0", "127.0.0.1")
	if err != nil {
		t.Fatalf("UpgradeRoomToLAN: %v", err)
	}
	if opened.Room.Scope != lanroom.ScopeLAN || opened.Room.HubURL == "" || opened.Room.InviteLink == "" {
		t.Fatalf("expected LAN scope with hub_url and invite_link, got %+v", opened.Room)
	}

	// 2. Downgrade LAN -> local (close TCP listener, clear hub_url/invite_link, record system notice)
	closed, err := host.mgr.DowngradeRoomToLocal(ctx, detail.Room.RoomID)
	if err != nil {
		t.Fatalf("DowngradeRoomToLocal: %v", err)
	}
	if closed.Room.Scope != lanroom.ScopeLocal || closed.Room.HubURL != "" || closed.Room.InviteLink != "" {
		t.Fatalf("expected local scope with cleared hub_url/invite_link, got scope=%q url=%q inv=%q",
			closed.Room.Scope, closed.Room.HubURL, closed.Room.InviteLink)
	}

	// Verify local seat still replies after closing LAN sharing.
	if err := host.mgr.PostHumanMessage(ctx, detail.Room.RoomID, "@coder still alive?", nil); err != nil {
		t.Fatalf("PostHumanMessage after DowngradeRoomToLocal: %v", err)
	}
	waitForCondition(t, 4*time.Second, "local coder replies after LAN closed", func() bool {
		d, dErr := host.mgr.GetRoomDetail(ctx, detail.Room.RoomID)
		if dErr != nil {
			return false
		}
		for _, m := range d.Messages {
			if m.SenderAgentHandle == "coder" && strings.Contains(m.Content, "local seat still works") {
				return true
			}
		}
		return false
	})

	// 3. Re-open LAN sharing again on demand
	reopened, err := host.mgr.UpgradeRoomToLAN(ctx, detail.Room.RoomID, "127.0.0.1:0", "127.0.0.1")
	if err != nil {
		t.Fatalf("re-open UpgradeRoomToLAN: %v", err)
	}
	if reopened.Room.Scope != lanroom.ScopeLAN || reopened.Room.HubURL == "" || reopened.Room.InviteLink == "" {
		t.Fatalf("expected re-opened LAN scope with fresh url/invite, got %+v", reopened.Room)
	}
}

func TestListRoomsNoReaderPoolDeadlockUnderSingleConnAndConcurrency(t *testing.T) {
	ctx := context.Background()
	host := newTestNode(t, "alice", "Alice", "deadlock-app", func(_ sdk.ChatRequest) (string, []sdk.ToolCall) {
		return "ok", nil
	})

	// Create multiple rooms (both local and LAN) with seats so ListRooms hydrates workspaces, seat counts & invites.
	for i := 0; i < 3; i++ {
		scope := lanroom.ScopeLocal
		if i == 0 {
			scope = lanroom.ScopeLAN
		}
		if _, err := host.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
			RoomName:      "Room " + string(rune('A'+i)),
			Scope:         scope,
			WorkspaceID:   host.ws.ID,
			ListenAddr:    "127.0.0.1:0",
			AdvertiseHost: "127.0.0.1",
			Seats: []lanroom.SeatCreateSpec{
				{
					AgentHandle: "agent-" + string(rune('a'+i)),
					AccessMode:  lanroom.AccessReadWrite,
				},
			},
		}); err != nil {
			t.Fatalf("CreateRoom %d: %v", i, err)
		}
	}

	// Force worst-case single-connection SQLite reader pool: ANY nested Reader() query while holding
	// an open *sql.Rows cursor will immediately deadlock under concurrent callers.
	host.db.Reader().SetMaxOpenConns(1)

	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 5; iter++ {
				rooms, err := host.mgr.ListRooms(callCtx)
				if err != nil {
					errCh <- err
					return
				}
				if len(rooms) != 3 {
					errCh <- errors.New("unexpected room count")
					return
				}
				for _, r := range rooms {
					if r.WorkspaceName != "deadlock-app" || r.SeatCount != 1 {
						errCh <- errors.New("room hydration incomplete")
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent ListRooms failed/deadlocked: %v", err)
	}
}

func TestUpdateMaxAutoHopsRuntimeAndDefaultAllowAllPolicy(t *testing.T) {
	ctx := context.Background()
	host := newTestNode(t, "alice", "Alice", "hops-app", func(_ sdk.ChatRequest) (string, []sdk.ToolCall) {
		return "ok", nil
	})

	// 1. Omitting ApprovalPolicy must default to PolicyAllowAll ("allow_all").
	detail, err := host.mgr.CreateRoom(ctx, lanroom.CreateRoomInput{
		RoomName:    "Hops Runtime Room",
		Scope:       lanroom.ScopeLocal,
		WorkspaceID: host.ws.ID,
		MaxAutoHops: 3,
		Seats: []lanroom.SeatCreateSpec{
			{AgentHandle: "coder", AccessMode: lanroom.AccessReadWrite},
			{AgentHandle: "arch", AccessMode: lanroom.AccessReadOnly, ApprovalPolicy: lanroom.PolicyAsk},
		},
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	for _, s := range detail.Seats {
		if s.AgentHandle == "coder" && s.ApprovalPolicy != lanroom.PolicyAllowAll {
			t.Fatalf("expected default seat policy %q, got %q", lanroom.PolicyAllowAll, s.ApprovalPolicy)
		}
		if s.AgentHandle == "arch" && s.ApprovalPolicy != lanroom.PolicyAsk {
			t.Fatalf("expected explicit seat policy %q, got %q", lanroom.PolicyAsk, s.ApprovalPolicy)
		}
	}

	// 2. Host updates max_auto_hops at runtime without overwriting existing seat policies.
	nextHops := 7
	updated, err := host.mgr.UpdatePolicy(ctx, detail.Room.RoomID, "", &nextHops)
	if err != nil {
		t.Fatalf("UpdatePolicy(max_auto_hops=7): %v", err)
	}
	if updated.Room.MaxAutoHops != 7 {
		t.Fatalf("expected updated max_auto_hops=7, got %d", updated.Room.MaxAutoHops)
	}
	for _, s := range updated.Seats {
		if s.AgentHandle == "arch" && s.ApprovalPolicy != lanroom.PolicyAsk {
			t.Fatalf("updating max_auto_hops should not overwrite seat policy, got %q", s.ApprovalPolicy)
		}
	}

	// Verify audit system_notice recorded in message stream.
	foundNotice := false
	for _, m := range updated.Messages {
		if m.MsgKind == lanroom.MsgKindSystemNotice && strings.Contains(m.Content, "7") {
			foundNotice = true
			break
		}
	}
	if !foundNotice {
		t.Fatalf("expected system_notice for max_auto_hops update in room messages")
	}
}
