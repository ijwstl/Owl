package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type stubTool struct {
	name       string
	risk       sdk.RiskLevel
	summary    json.RawMessage
	evalErr    error
	evalCalled int
}

func (t *stubTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        t.name,
		Description: "stub tool for approval tests",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
}

func (t *stubTool) AllowedInChat() bool { return false }

func (t *stubTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	t.evalCalled++
	if t.evalErr != nil {
		return "", t.summary, t.evalErr
	}
	return t.risk, t.summary, nil
}

func (t *stubTool) Execute(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.ToolResult, error) {
	return sdk.ToolResult{ToolName: t.name, Content: "ok"}, nil
}

type stubApprovalPolicy struct {
	fn     func(ctx context.Context, call sdk.ToolCall, ws *sdk.Workspace) (sdk.RiskLevel, sdk.Decision, error)
	called int
}

func (p *stubApprovalPolicy) Evaluate(ctx context.Context, call sdk.ToolCall, ws *sdk.Workspace) (sdk.RiskLevel, sdk.Decision, error) {
	p.called++
	return p.fn(ctx, call, ws)
}

type spyAuditSink struct {
	mu     sync.Mutex
	events []sdk.AuditEvent
	next   sdk.AuditSink
}

func (s *spyAuditSink) Record(ctx context.Context, event sdk.AuditEvent) error {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
	if s.next != nil {
		return s.next.Record(ctx, event)
	}
	return nil
}

func (s *spyAuditSink) Events() []sdk.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.AuditEvent, len(s.events))
	copy(out, s.events)
	return out
}

func openTestDB(t *testing.T) (*storage.DB, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "owl-approval.db")
	db, err := storage.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dbPath
}

func insertTestSession(t *testing.T, db *storage.DB, sessionID, parentSessionID string) {
	t.Helper()
	now := time.Now().UnixMilli()
	var parent any
	if parentSessionID != "" {
		parent = parentSessionID
	}
	_, err := db.Writer().ExecContext(context.Background(), `
		INSERT INTO sessions(id, mode, parent_session_id, title, status, created_at, updated_at)
		VALUES (?, 'task', ?, 'test session', 'idle', ?, ?)
	`, sessionID, parent, now, now)
	if err != nil {
		t.Fatalf("insert test session %q: %v", sessionID, err)
	}
}

func newTestConfigManager(t *testing.T) *config.Manager {
	t.Helper()
	cfgMgr := config.NewManager(config.Options{
		LocalPath: filepath.Join(t.TempDir(), "config.json"),
	})
	if _, err := cfgMgr.Load(context.Background()); err != nil {
		t.Fatalf("config.Manager.Load: %v", err)
	}
	return cfgMgr
}

func TestEvaluateToolCallTiersAndShellDenyAndProtectedMemory(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	cfgMgr := newTestConfigManager(t)
	sink := &spyAuditSink{next: storage.NewLocalAuditSink(db)}
	mgr := NewManager(db, cfgMgr, sink, nil)

	sessID := storage.NewID()
	insertTestSession(t, db, sessID, "")
	execCtx := sdk.ToolExecContext{SessionID: sessID, RunID: "run-1", Mode: sdk.SessionModeTask}

	// L1 -> DecisionAllow
	l1Tool := &stubTool{name: "fs_read", risk: sdk.RiskL1Auto, summary: json.RawMessage(`{"path":"a.go"}`)}
	risk, dec, sum, err := mgr.EvaluateToolCall(ctx, execCtx, l1Tool, json.RawMessage(`{"path":"a.go"}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall L1 failed: %v", err)
	}
	if risk != sdk.RiskL1Auto || dec != sdk.DecisionAllow {
		t.Fatalf("expected (L1, allow), got (%s, %s)", risk, dec)
	}
	if string(sum) != `{"path":"a.go"}` {
		t.Fatalf("unexpected summary: %s", string(sum))
	}

	// L2 without grant -> DecisionAsk
	l2Tool := &stubTool{name: "fs_edit", risk: sdk.RiskL2Session, summary: json.RawMessage(`{"path":"main.go","diff":"+1"}`)}
	risk, dec, _, err = mgr.EvaluateToolCall(ctx, execCtx, l2Tool, json.RawMessage(`{"path":"main.go"}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall L2 failed: %v", err)
	}
	if risk != sdk.RiskL2Session || dec != sdk.DecisionAsk {
		t.Fatalf("expected (L2, ask), got (%s, %s)", risk, dec)
	}

	// L3 -> DecisionAsk when shell_exec is default ("always_ask")
	shellTool := &stubTool{name: "shell_exec", risk: sdk.RiskL3Always, summary: json.RawMessage(`{"command":"go test ./..."}`)}
	risk, dec, sum, err = mgr.EvaluateToolCall(ctx, execCtx, shellTool, json.RawMessage(`{"command":"go test ./..."}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall L3 shell_exec failed: %v", err)
	}
	if risk != sdk.RiskL3Always || dec != sdk.DecisionAsk {
		t.Fatalf("expected (L3, ask), got (%s, %s)", risk, dec)
	}
	if string(sum) != `{"command":"go test ./..."}` {
		t.Fatalf("unexpected shell summary: %s", string(sum))
	}

	// Live hot-reload ApprovalConfig.ShellExec == "deny" -> immediate DecisionDeny
	if _, err := cfgMgr.Update(ctx, map[string]any{
		"approval": map[string]any{
			"shell_exec": "deny",
		},
	}); err != nil {
		t.Fatalf("cfgMgr.Update shell_exec=deny: %v", err)
	}
	risk, dec, sum, err = mgr.EvaluateToolCall(ctx, execCtx, shellTool, json.RawMessage(`{"command":"rm -rf /tmp/x"}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall shell_exec deny failed: %v", err)
	}
	if risk != sdk.RiskL3Always || dec != sdk.DecisionDeny {
		t.Fatalf("expected (L3, deny) when approval.shell_exec=deny, got (%s, %s)", risk, dec)
	}
	if string(sum) != `{"command":"go test ./..."}` {
		t.Fatalf("expected summary preserved on shell deny, got %s", string(sum))
	}

	// Protected memory error propagates immediately without calling customPolicy.
	policy := &stubApprovalPolicy{
		fn: func(context.Context, sdk.ToolCall, *sdk.Workspace) (sdk.RiskLevel, sdk.Decision, error) {
			return sdk.RiskL1Auto, sdk.DecisionAllow, nil
		},
	}
	mgrWithPolicy := NewManager(db, cfgMgr, sink, policy)
	protectedTool := &stubTool{
		name:    "fs_write",
		evalErr: fmt.Errorf("fs_write: %w: MEMORY.md", sdk.ErrProtectedMemoryFile),
	}
	_, _, _, err = mgrWithPolicy.EvaluateToolCall(ctx, execCtx, protectedTool, json.RawMessage(`{"path":"MEMORY.md"}`))
	if !errors.Is(err, sdk.ErrProtectedMemoryFile) {
		t.Fatalf("expected sdk.ErrProtectedMemoryFile, got %v", err)
	}
	if policy.called != 0 {
		t.Fatalf("expected customPolicy not called on EvaluateRisk error, called %d times", policy.called)
	}

	// Custom policy override works for non-denied tools (e.g., force L1 tool to L3/deny).
	denyPolicy := &stubApprovalPolicy{
		fn: func(_ context.Context, call sdk.ToolCall, _ *sdk.Workspace) (sdk.RiskLevel, sdk.Decision, error) {
			if call.Name == "fs_read" {
				return sdk.RiskL3Always, sdk.DecisionDeny, nil
			}
			return "", "", nil
		},
	}
	mgrOverride := NewManager(db, cfgMgr, sink, denyPolicy)
	risk, dec, _, err = mgrOverride.EvaluateToolCall(ctx, execCtx, l1Tool, json.RawMessage(`{"path":".env"}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall with custom policy failed: %v", err)
	}
	if risk != sdk.RiskL3Always || dec != sdk.DecisionDeny {
		t.Fatalf("expected custom policy override (L3, deny), got (%s, %s)", risk, dec)
	}
	// Shell deny still wins before customPolicy.
	denyPolicy.called = 0
	risk, dec, _, err = mgrOverride.EvaluateToolCall(ctx, execCtx, shellTool, json.RawMessage(`{"command":"echo hi"}`))
	if err != nil {
		t.Fatalf("EvaluateToolCall shell deny with policy failed: %v", err)
	}
	if risk != sdk.RiskL3Always || dec != sdk.DecisionDeny || denyPolicy.called != 0 {
		t.Fatalf("expected shell_exec deny before customPolicy, got (%s, %s, policyCalls=%d)", risk, dec, denyPolicy.called)
	}
}

func TestL2SessionGrantPersistenceAndScoping(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	cfgMgr := newTestConfigManager(t)
	sink := &spyAuditSink{next: storage.NewLocalAuditSink(db)}
	mgr := NewManager(db, cfgMgr, sink, nil)

	sessA := storage.NewID()
	sessB := storage.NewID()
	insertTestSession(t, db, sessA, "")
	insertTestSession(t, db, sessB, "")

	fsWrite := &stubTool{name: "fs_write", risk: sdk.RiskL2Session, summary: json.RawMessage(`{"path":"foo.go"}`)}
	fsEdit := &stubTool{name: "fs_edit", risk: sdk.RiskL2Session, summary: json.RawMessage(`{"path":"bar.go"}`)}
	fsDelete := &stubTool{name: "fs_delete", risk: sdk.RiskL3Always, summary: json.RawMessage(`{"path":"baz.go"}`)}

	execA := sdk.ToolExecContext{SessionID: sessA, RunID: "r1", Mode: sdk.SessionModeTask}
	execB := sdk.ToolExecContext{SessionID: sessB, RunID: "r2", Mode: sdk.SessionModeTask}

	// Initially Ask.
	_, dec, _, err := mgr.EvaluateToolCall(ctx, execA, fsWrite, json.RawMessage(`{}`))
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("expected initial L2 DecisionAsk, got dec=%s err=%v", dec, err)
	}

	// Create pending L2 approval and approve with AllowSession=true.
	pending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessA,
		RunID:      "r1",
		ToolCallID: "tc-1",
		SourceType: SourceTypeAgent,
		ToolName:   "fs_write",
		RiskLevel:  sdk.RiskL2Session,
		Summary:    json.RawMessage(`{"path":"foo.go"}`),
		Args:       json.RawMessage(`{"path":"foo.go","content":"hi"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}

	resolved, err := mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending.ID,
		Approved:        true,
		AllowSession:    true,
		OperatorChannel: ChannelDesktop,
		OperatorID:      "desktop-owner",
	}, nil)
	if err != nil {
		t.Fatalf("Resolve L2 AllowSession: %v", err)
	}
	if resolved.Status != sdk.ApprovalApproved || !resolved.AllowSession || resolved.ResolvedAt == nil {
		t.Fatalf("unexpected resolved record: %+v", resolved)
	}

	// Subsequent call to fs_write in sessA is automatically DecisionAllow.
	has, err := mgr.HasL2Grant(ctx, sessA, "fs_write")
	if err != nil || !has {
		t.Fatalf("expected HasL2Grant(sessA, fs_write)=true, got (%v, %v)", has, err)
	}
	risk, dec, _, err := mgr.EvaluateToolCall(ctx, execA, fsWrite, json.RawMessage(`{}`))
	if err != nil || risk != sdk.RiskL2Session || dec != sdk.DecisionAllow {
		t.Fatalf("expected (L2, allow) after AllowSession grant, got (%s, %s, %v)", risk, dec, err)
	}

	// Other tool in same session (fs_edit) still asks.
	_, dec, _, err = mgr.EvaluateToolCall(ctx, execA, fsEdit, json.RawMessage(`{}`))
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("expected fs_edit in sessA to still ask, got (%s, %v)", dec, err)
	}

	// Same tool in different session (sessB) still asks.
	_, dec, _, err = mgr.EvaluateToolCall(ctx, execB, fsWrite, json.RawMessage(`{}`))
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("expected fs_write in sessB to still ask, got (%s, %v)", dec, err)
	}

	// L3 approval with AllowSession=true must NOT record AllowSession=true or grant L2 bypass.
	l3Rec, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessA,
		RunID:      "r1",
		ToolCallID: "tc-2",
		SourceType: SourceTypeAgent,
		ToolName:   "fs_delete",
		RiskLevel:  sdk.RiskL3Always,
		Summary:    json.RawMessage(`{"path":"baz.go"}`),
		Args:       json.RawMessage(`{"path":"baz.go"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending L3: %v", err)
	}
	l3Resolved, err := mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      l3Rec.ID,
		Approved:        true,
		AllowSession:    true, // Must be ignored for L3
		OperatorChannel: ChannelDesktop,
		OperatorID:      "desktop-owner",
	}, nil)
	if err != nil {
		t.Fatalf("Resolve L3: %v", err)
	}
	if l3Resolved.AllowSession {
		t.Fatalf("expected AllowSession=false for L3 approval")
	}
	hasL3Grant, err := mgr.HasL2Grant(ctx, sessA, "fs_delete")
	if err != nil || hasL3Grant {
		t.Fatalf("expected no session grant for L3 tool, got (%v, %v)", hasL3Grant, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, execA, fsDelete, json.RawMessage(`{}`))
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("expected L3 fs_delete to still ask, got (%s, %v)", dec, err)
	}
}

func TestRestartSafetyPendingApprovalAndL2Grant(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "restart.db")
	cfgMgr := newTestConfigManager(t)

	// Boot 1: open DB, create pending L2 approval, close DB without resolving.
	db1, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open boot 1: %v", err)
	}
	sessID := storage.NewID()
	insertTestSession(t, db1, sessID, "")

	mgr1 := NewManager(db1, cfgMgr, storage.NewLocalAuditSink(db1), nil)
	created, err := mgr1.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessID,
		RunID:      "run-restart",
		ToolCallID: "tc-restart",
		SourceType: SourceTypeAgent,
		SourceID:   "core",
		ToolName:   "fs_write",
		RiskLevel:  sdk.RiskL2Session,
		Summary:    json.RawMessage(`{"path":"notes.md","added":3}`),
		Args:       json.RawMessage(`{"path":"notes.md","content":"hello\n"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending boot 1: %v", err)
	}
	if err := db1.Close(); err != nil {
		t.Fatalf("Close boot 1: %v", err)
	}

	// Boot 2: reopen DB, verify pending approval survived, resolve with AllowSession=true.
	db2, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open boot 2: %v", err)
	}
	defer func() { _ = db2.Close() }()

	mgr2 := NewManager(db2, cfgMgr, storage.NewLocalAuditSink(db2), nil)

	pendingList, err := mgr2.ListPending(ctx, sessID)
	if err != nil {
		t.Fatalf("ListPending boot 2: %v", err)
	}
	if len(pendingList) != 1 || pendingList[0].ID != created.ID {
		t.Fatalf("expected 1 persisted pending approval %s, got %+v", created.ID, pendingList)
	}

	got, err := mgr2.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get boot 2: %v", err)
	}
	req := got.ToRequest()
	if req.ID != created.ID || req.ToolCallID != "tc-restart" || req.Status != sdk.ApprovalPending ||
		string(req.Summary) != `{"path":"notes.md","added":3}` ||
		string(req.Args) != `{"path":"notes.md","content":"hello\n"}` {
		t.Fatalf("ToRequest mismatch after restart: %+v", req)
	}

	resolved, err := mgr2.Resolve(ctx, ResolveInput{
		ApprovalID:      created.ID,
		Approved:        true,
		AllowSession:    true,
		OperatorChannel: ChannelDesktop,
		OperatorID:      "local-user",
	}, nil)
	if err != nil {
		t.Fatalf("Resolve boot 2: %v", err)
	}
	if resolved.Status != sdk.ApprovalApproved || !resolved.AllowSession {
		t.Fatalf("unexpected resolved state after restart: %+v", resolved)
	}

	// Confirm no pending approvals remain and L2 grant persisted across another restart.
	pendingAfter, err := mgr2.ListPending(ctx, sessID)
	if err != nil || len(pendingAfter) != 0 {
		t.Fatalf("expected 0 pending approvals after resolve, got %d (err=%v)", len(pendingAfter), err)
	}
	if err := db2.Close(); err != nil {
		t.Fatalf("Close boot 2: %v", err)
	}

	db3, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open boot 3: %v", err)
	}
	defer func() { _ = db3.Close() }()

	mgr3 := NewManager(db3, cfgMgr, storage.NewLocalAuditSink(db3), nil)
	hasGrant, err := mgr3.HasL2Grant(ctx, sessID, "fs_write")
	if err != nil || !hasGrant {
		t.Fatalf("expected L2 grant to survive restart, got (%v, %v)", hasGrant, err)
	}
}

func TestConcurrentDoubleResolutionExactlyOneWinner(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	cfgMgr := newTestConfigManager(t)
	sink := &spyAuditSink{next: storage.NewLocalAuditSink(db)}
	mgr := NewManager(db, cfgMgr, sink, nil)

	sessID := storage.NewID()
	insertTestSession(t, db, sessID, "")

	pending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessID,
		RunID:      "run-race",
		ToolCallID: "tc-race",
		SourceType: SourceTypeAgent,
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
		Summary:    json.RawMessage(`{"command":"make deploy"}`),
		Args:       json.RawMessage(`{"command":"make deploy"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}

	const racers = 10
	start := make(chan struct{})
	var wg sync.WaitGroup

	type outcome struct {
		rec *ApprovalRecord
		err error
	}
	results := make([]outcome, racers)

	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			rec, err := mgr.Resolve(ctx, ResolveInput{
				ApprovalID:      pending.ID,
				Approved:        true,
				OperatorChannel: ChannelDesktop,
				OperatorID:      fmt.Sprintf("racer-%d", idx),
			}, nil)
			results[idx] = outcome{rec: rec, err: err}
		}(i)
	}

	close(start)
	wg.Wait()

	successCount := 0
	alreadyResolvedCount := 0
	var winner *ApprovalRecord
	for i, res := range results {
		if res.err == nil {
			successCount++
			winner = res.rec
		} else if errors.Is(res.err, sdk.ErrApprovalAlreadyResolved) {
			alreadyResolvedCount++
		} else {
			t.Errorf("goroutine %d got unexpected error: %v", i, res.err)
		}
	}

	if successCount != 1 {
		t.Fatalf("expected EXACTLY 1 winner, got %d", successCount)
	}
	if alreadyResolvedCount != racers-1 {
		t.Fatalf("expected %d ErrApprovalAlreadyResolved, got %d", racers-1, alreadyResolvedCount)
	}

	stored, err := mgr.Get(ctx, pending.ID)
	if err != nil {
		t.Fatalf("Get after race: %v", err)
	}
	if stored.Status != sdk.ApprovalApproved || stored.OperatorID != winner.OperatorID {
		t.Fatalf("DB state mismatch: stored=%+v winner=%+v", stored, winner)
	}

	// Exactly 1 approval.request + 1 approval.resolve audit event.
	resolveAudits := 0
	for _, ev := range sink.Events() {
		if ev.Action == "approval.resolve" {
			resolveAudits++
		}
	}
	if resolveAudits != 1 {
		t.Fatalf("expected exactly 1 approval.resolve audit event, got %d", resolveAudits)
	}
}

func TestCrossChannelIMOperatorVerificationAndRejection(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	cfgMgr := newTestConfigManager(t)
	sink := &spyAuditSink{next: storage.NewLocalAuditSink(db)}
	mgr := NewManager(db, cfgMgr, sink, nil)

	sessID := storage.NewID()
	insertTestSession(t, db, sessID, "")

	pending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessID,
		RunID:      "run-im",
		ToolCallID: "tc-im-1",
		SourceType: SourceTypeAgent,
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
		Summary:    json.RawMessage(`{"command":"git push"}`),
		Args:       json.RawMessage(`{"command":"git push"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}

	feishuVerifier := func(_ context.Context, channelID, operatorID string) (bool, error) {
		return channelID == "channel:feishu" && operatorID == "ou_owner_001", nil
	}

	// 1. Unauthorized Feishu user is rejected with ErrUnauthorizedOperator + deny audit.
	_, err = mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending.ID,
		Approved:        true,
		OperatorChannel: "channel:feishu",
		OperatorID:      "ou_intruder_999",
	}, feishuVerifier)
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected ErrUnauthorizedOperator for intruder, got %v", err)
	}

	// 2. Missing verifier for non-desktop channel is also rejected with ErrUnauthorizedOperator.
	_, err = mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending.ID,
		Approved:        true,
		OperatorChannel: "channel:feishu",
		OperatorID:      "ou_owner_001",
	}, nil)
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected ErrUnauthorizedOperator when verify==nil, got %v", err)
	}

	// 3. Verifier returning an error is also rejected with ErrUnauthorizedOperator.
	errVerifier := func(context.Context, string, string) (bool, error) {
		return false, errors.New("im backend timeout")
	}
	_, err = mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending.ID,
		Approved:        true,
		OperatorChannel: "channel:feishu",
		OperatorID:      "ou_owner_001",
	}, errVerifier)
	if !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected ErrUnauthorizedOperator on verifier error, got %v", err)
	}

	// Ticket must still be pending after all unauthorized attempts.
	stillPending, err := mgr.Get(ctx, pending.ID)
	if err != nil || stillPending.Status != sdk.ApprovalPending {
		t.Fatalf("expected approval to remain pending after unauthorized attempts, got %+v (err=%v)", stillPending, err)
	}

	// Verify 3 deny audit events were recorded in both spy sink and SQLite audit_logs.
	denyEvents := 0
	for _, ev := range sink.Events() {
		if ev.Action == "approval.resolve" && ev.Decision == "deny" {
			denyEvents++
		}
	}
	if denyEvents != 3 {
		t.Fatalf("expected 3 approval.resolve deny audit events, got %d", denyEvents)
	}

	var dbDenyCount int
	if err := db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM audit_logs WHERE action = 'approval.resolve' AND decision = 'deny'`,
	).Scan(&dbDenyCount); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if dbDenyCount != 3 {
		t.Fatalf("expected 3 deny rows in audit_logs, got %d", dbDenyCount)
	}

	// 4. Authorized Feishu owner succeeds.
	approved, err := mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending.ID,
		Approved:        true,
		OperatorChannel: "channel:feishu",
		OperatorID:      "ou_owner_001",
	}, feishuVerifier)
	if err != nil {
		t.Fatalf("expected authorized Feishu owner to succeed, got %v", err)
	}
	if approved.Status != sdk.ApprovalApproved || approved.OperatorChannel != "channel:feishu" || approved.OperatorID != "ou_owner_001" {
		t.Fatalf("unexpected approved record: %+v", approved)
	}

	// 5. Authorized rejection records status=rejected, reject_reason, and deny audit.
	pending2, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  sessID,
		RunID:      "run-im",
		ToolCallID: "tc-im-2",
		SourceType: SourceTypePlugin,
		SourceID:   "deploy-bot",
		ToolName:   "fs_delete",
		RiskLevel:  sdk.RiskL3Always,
		Summary:    json.RawMessage(`{"path":"/tmp/prod"}`),
		Args:       json.RawMessage(`{"path":"/tmp/prod"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending #2: %v", err)
	}
	rejected, err := mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      pending2.ID,
		Approved:        false,
		OperatorChannel: "channel:feishu",
		OperatorID:      "ou_owner_001",
		RejectReason:    "not ready to delete",
	}, feishuVerifier)
	if err != nil {
		t.Fatalf("Resolve reject: %v", err)
	}
	if rejected.Status != sdk.ApprovalRejected || rejected.RejectReason != "not ready to delete" {
		t.Fatalf("unexpected rejected record: %+v", rejected)
	}

	// Check audit source formatting for plugin approval.
	events := sink.Events()
	last := events[len(events)-1]
	if last.Action != "approval.resolve" || last.Decision != "deny" || last.Source != "plugin:deploy-bot" {
		t.Fatalf("unexpected last audit event: %+v", last)
	}
}

func TestSubagentBubblingAndCancelPendingForSession(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	cfgMgr := newTestConfigManager(t)
	sink := &spyAuditSink{next: storage.NewLocalAuditSink(db)}
	mgr := NewManager(db, cfgMgr, sink, nil)

	rootSess := storage.NewID()
	childSess1 := storage.NewID()
	childSess2 := storage.NewID()
	otherSess := storage.NewID()

	insertTestSession(t, db, rootSess, "")
	insertTestSession(t, db, childSess1, rootSess)
	insertTestSession(t, db, childSess2, rootSess)
	insertTestSession(t, db, otherSess, "")

	// Bubbled L2 approval from childSess1 -> displayed in rootSess.
	subL2, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:       rootSess,
		OriginSessionID: childSess1,
		RunID:           "sub-run-1",
		ToolCallID:      "tc-sub-1",
		SourceType:      SourceTypeSubagent,
		SourceID:        "worker-1",
		ToolName:        "fs_edit",
		RiskLevel:       sdk.RiskL2Session,
		Summary:         json.RawMessage(`{"path":"pkg/a.go"}`),
		Args:            json.RawMessage(`{"path":"pkg/a.go"}`),
	})
	if err != nil {
		t.Fatalf("CreatePending subL2: %v", err)
	}
	if subL2.SessionID != rootSess || subL2.OriginSessionID != childSess1 {
		t.Fatalf("unexpected bubbling IDs: %+v", subL2)
	}

	// Approving bubbled L2 with AllowSession=true grants L2 for BOTH rootSess and childSess1.
	if _, err := mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      subL2.ID,
		Approved:        true,
		AllowSession:    true,
		OperatorChannel: ChannelDesktop,
		OperatorID:      "owner",
	}, nil); err != nil {
		t.Fatalf("Resolve subL2: %v", err)
	}
	rootHas, err := mgr.HasL2Grant(ctx, rootSess, "fs_edit")
	if err != nil || !rootHas {
		t.Fatalf("expected L2 grant on rootSess, got (%v, %v)", rootHas, err)
	}
	childHas, err := mgr.HasL2Grant(ctx, childSess1, "fs_edit")
	if err != nil || !childHas {
		t.Fatalf("expected L2 grant on childSess1, got (%v, %v)", childHas, err)
	}

	// Create 3 new pending tickets: one on rootSess, one bubbled from childSess1, one bubbled from childSess2, plus one on otherSess.
	rootPending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  rootSess,
		RunID:      "root-run",
		ToolCallID: "tc-root",
		SourceType: SourceTypeAgent,
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
	})
	if err != nil {
		t.Fatalf("CreatePending rootPending: %v", err)
	}
	if rootPending.OriginSessionID != rootSess {
		t.Fatalf("expected OriginSessionID to default to SessionID %q, got %q", rootSess, rootPending.OriginSessionID)
	}
	time.Sleep(2 * time.Millisecond)

	child1Pending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:       rootSess,
		OriginSessionID: childSess1,
		RunID:           "child1-run",
		ToolCallID:      "tc-child1",
		SourceType:      SourceTypeSubagent,
		SourceID:        "worker-1",
		ToolName:        "shell_exec",
		RiskLevel:       sdk.RiskL3Always,
	})
	if err != nil {
		t.Fatalf("CreatePending child1Pending: %v", err)
	}
	time.Sleep(2 * time.Millisecond)

	child2Pending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:       rootSess,
		OriginSessionID: childSess2,
		RunID:           "child2-run",
		ToolCallID:      "tc-child2",
		SourceType:      SourceTypeSubagent,
		SourceID:        "worker-2",
		ToolName:        "fs_delete",
		RiskLevel:       sdk.RiskL3Always,
	})
	if err != nil {
		t.Fatalf("CreatePending child2Pending: %v", err)
	}
	time.Sleep(2 * time.Millisecond)

	otherPending, err := mgr.CreatePending(ctx, CreateApprovalInput{
		SessionID:  otherSess,
		RunID:      "other-run",
		ToolCallID: "tc-other",
		SourceType: SourceTypeAgent,
		ToolName:   "shell_exec",
		RiskLevel:  sdk.RiskL3Always,
	})
	if err != nil {
		t.Fatalf("CreatePending otherPending: %v", err)
	}

	// ListPending("") returns all 4 in created_at ASC order.
	allPending, err := mgr.ListPending(ctx, "")
	if err != nil {
		t.Fatalf("ListPending all: %v", err)
	}
	if len(allPending) != 4 ||
		allPending[0].ID != rootPending.ID ||
		allPending[1].ID != child1Pending.ID ||
		allPending[2].ID != child2Pending.ID ||
		allPending[3].ID != otherPending.ID {
		t.Fatalf("unexpected ListPending('') order/count: %+v", allPending)
	}

	// ListPending(childSess1) matches origin_session_id.
	c1Pending, err := mgr.ListPending(ctx, childSess1)
	if err != nil {
		t.Fatalf("ListPending childSess1: %v", err)
	}
	if len(c1Pending) != 1 || c1Pending[0].ID != child1Pending.ID {
		t.Fatalf("expected only child1Pending, got %+v", c1Pending)
	}

	// ListPending(rootSess) returns root + both bubbled child tickets.
	rPending, err := mgr.ListPending(ctx, rootSess)
	if err != nil {
		t.Fatalf("ListPending rootSess: %v", err)
	}
	if len(rPending) != 3 {
		t.Fatalf("expected 3 pending approvals for rootSess, got %d", len(rPending))
	}

	// CancelPendingForSession(childSess1) cancels ONLY child1Pending.
	cancelledChild1, err := mgr.CancelPendingForSession(ctx, childSess1)
	if err != nil {
		t.Fatalf("CancelPendingForSession(childSess1): %v", err)
	}
	if len(cancelledChild1) != 1 || cancelledChild1[0].ID != child1Pending.ID ||
		cancelledChild1[0].Status != sdk.ApprovalCancelled || cancelledChild1[0].ResolvedAt == nil {
		t.Fatalf("unexpected cancelledChild1: %+v", cancelledChild1)
	}

	// Resolving an already-cancelled approval must return sdk.ErrApprovalAlreadyResolved.
	_, err = mgr.Resolve(ctx, ResolveInput{
		ApprovalID:      child1Pending.ID,
		Approved:        true,
		OperatorChannel: ChannelDesktop,
		OperatorID:      "owner",
	}, nil)
	if !errors.Is(err, sdk.ErrApprovalAlreadyResolved) {
		t.Fatalf("expected ErrApprovalAlreadyResolved on cancelled ticket, got %v", err)
	}

	// CancelPendingForSession(rootSess) cancels remaining rootPending + child2Pending, leaving otherPending untouched.
	cancelledRoot, err := mgr.CancelPendingForSession(ctx, rootSess)
	if err != nil {
		t.Fatalf("CancelPendingForSession(rootSess): %v", err)
	}
	if len(cancelledRoot) != 2 || cancelledRoot[0].ID != rootPending.ID || cancelledRoot[1].ID != child2Pending.ID {
		t.Fatalf("unexpected cancelledRoot: %+v", cancelledRoot)
	}

	// Second call is idempotent and returns empty slice.
	cancelledAgain, err := mgr.CancelPendingForSession(ctx, rootSess)
	if err != nil || len(cancelledAgain) != 0 {
		t.Fatalf("expected 0 cancelled on repeat call, got %d (err=%v)", len(cancelledAgain), err)
	}

	// Unrelated session's pending approval remains pending.
	remaining, err := mgr.ListPending(ctx, "")
	if err != nil || len(remaining) != 1 || remaining[0].ID != otherPending.ID {
		t.Fatalf("expected only otherPending remaining, got %+v (err=%v)", remaining, err)
	}
}

func TestGetAndResolveNotFound(t *testing.T) {
	ctx := context.Background()
	db, _ := openTestDB(t)
	mgr := NewManager(db, nil, nil, nil)

	if _, err := mgr.Get(ctx, "nonexistent-id"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound from Get, got %v", err)
	}
	if _, err := mgr.Resolve(ctx, ResolveInput{ApprovalID: "nonexistent-id", Approved: true}, nil); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound from Resolve, got %v", err)
	}
}
