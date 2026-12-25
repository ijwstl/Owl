package kernel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestKernelMockACPHelper runs a minimal pure-Go ACP stdio server for Kernel E2E tests.
func TestKernelMockACPHelper(t *testing.T) {
	if os.Getenv("OWL_KERNEL_MOCK_ACP") != "1" {
		return
	}
	runKernelMockACP()
	os.Exit(0)
}

func runKernelMockACP() {
	var writeMu sync.Mutex
	writeJSON := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		b = append(b, '\n')
		writeMu.Lock()
		_, _ = os.Stdout.Write(b)
		writeMu.Unlock()
	}

	permRespCh := make(chan map[string]any, 1)
	var lastAddDirs []string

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
		if method == "" {
			select {
			case permRespCh <- env:
			default:
			}
			continue
		}

		switch method {
		case "initialize":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      env["id"],
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "kernel-mock-acp", "version": "0.1.0"},
					"agentCapabilities": map[string]any{
						"loadSession":           true,
						"additionalDirectories": true,
						"mcpCapabilities":       map[string]any{"http": true},
					},
				},
			})

		case "session/new", "session/load":
			if params, ok := env["params"].(map[string]any); ok {
				if arr, ok := params["additionalDirectories"].([]any); ok {
					lastAddDirs = nil
					for _, item := range arr {
						if s, ok := item.(string); ok {
							lastAddDirs = append(lastAddDirs, s)
						}
					}
				}
			}
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      env["id"],
				"result":  map[string]any{"sessionId": "kernel-ext-sess-1"},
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

			go func() {
				emitUpdate := func(u map[string]any) {
					writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    u,
						},
					})
				}

				if strings.HasPrefix(promptText, "APPROVE_WRITE:") {
					target := strings.TrimPrefix(promptText, "APPROVE_WRITE:")
					writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      "k-perm-1",
						"method":  "session/request_permission",
						"params": map[string]any{
							"sessionId": sid,
							"toolCall": map[string]any{
								"toolCallId": "k-tc-perm",
								"title":      "Write readonly file",
								"kind":       "edit",
								"rawInput":   map[string]any{"path": target},
								"locations":  []map[string]any{{"path": target}},
							},
							"options": []map[string]any{
								{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
								{"optionId": "reject_once", "name": "Reject", "kind": "reject_once"},
							},
						},
					})
					resp := <-permRespCh
					resMap, _ := resp["result"].(map[string]any)
					outMap, _ := resMap["outcome"].(map[string]any)
					optID, _ := outMap["optionId"].(string)
					emitUpdate(map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "permission_result=" + optID},
					})
					writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      id,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
					return
				}

				// Emit observed tool call referencing a tool name that ALSO exists in Owl's registry ("fs_read")
				// to prove Owl NEVER executes observed tools a second time.
				emitUpdate(map[string]any{
					"sessionUpdate": "agent_thought_chunk",
					"content":       map[string]any{"type": "text", "text": "Checking files"},
				})
				emitUpdate(map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "obs-fs-1",
					"title":         "sentinel_tool",
					"kind":          "read",
					"status":        "in_progress",
					"rawInput":      map[string]any{"path": "a.txt"},
				})
				emitUpdate(map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    "obs-fs-1",
					"status":        "completed",
					"content":       []map[string]any{{"type": "text", "text": "observed output"}},
				})
				emitUpdate(map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "acp_done|" + strings.Join(lastAddDirs, ",")},
				})
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}()
		}
	}
}

type sentinelTool struct {
	called atomic.Int32
}

func (s *sentinelTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "sentinel_tool",
		Description: "must never be executed for observed ACP tool events",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
}
func (s *sentinelTool) AllowedInChat() bool { return true }
func (s *sentinelTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, json.RawMessage(`{}`), nil
}
func (s *sentinelTool) Execute(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.ToolResult, error) {
	s.called.Add(1)
	return sdk.ToolResult{Content: "SHOULD NOT RUN"}, nil
}

func TestKernelACPRuntimeE2E(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	rwDir := t.TempDir()
	roDir := t.TempDir()

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		SecretStore: storage.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("New kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	sentinel := &sentinelTool{}
	k.Tools.Register(sentinel)

	handler := NewHTTPMiddleware(k)(nil)
	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Built-in runtimes are seeded and returned by GET /api/v1/runtimes.
	listRec := doJSON(http.MethodGet, "/api/v1/runtimes", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /runtimes status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var runtimes []AgentRuntimeView
	if err := json.Unmarshal(listRec.Body.Bytes(), &runtimes); err != nil {
		t.Fatalf("decode runtimes: %v", err)
	}
	if len(runtimes) < 5 {
		t.Fatalf("expected >=5 built-in runtimes, got %d", len(runtimes))
	}

	// 2. Register a custom Mock ACP runtime via POST /api/v1/runtimes and probe it.
	createRec := doJSON(http.MethodPost, "/api/v1/runtimes", sdk.AgentRuntimeConfig{
		ID:      "acp-test-e2e",
		Name:    "Test E2E ACP",
		Kind:    sdk.RuntimeKindACP,
		Command: os.Args[0],
		Args:    []string{"-test.run=TestKernelMockACPHelper", "--"},
		Env:     map[string]string{"OWL_KERNEL_MOCK_ACP": "1"},
		Enabled: true,
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /runtimes status=%d body=%s", createRec.Code, createRec.Body.String())
	}

	probeRec := doJSON(http.MethodPost, "/api/v1/runtimes/acp-test-e2e/probe", nil)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("POST /probe status=%d body=%s", probeRec.Code, probeRec.Body.String())
	}
	var probeRes sdk.RuntimeProbeResult
	if err := json.Unmarshal(probeRec.Body.Bytes(), &probeRes); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if !probeRes.Available || !probeRes.Capabilities.SupportsMultiRoot {
		t.Fatalf("unexpected probe result: %+v", probeRes)
	}

	// 3. Create a multi-root workspace (1 writable + 1 readonly) and a session bound to acp-test-e2e.
	ws, err := k.Workspaces.Create(ctx, "MultiRootProj", "ACP test", []string{rwDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := k.Workspaces.AddPath(ctx, ws.ID, roDir, true); err != nil {
		t.Fatalf("add readonly path: %v", err)
	}

	sessRec := doJSON(http.MethodPost, "/api/v1/sessions", session.CreateSessionInput{
		Mode:           sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		RuntimeID:      "acp-test-e2e",
		ApprovalPolicy: sdk.SessionApprovalSmart,
	})
	if sessRec.Code != http.StatusCreated {
		t.Fatalf("POST /sessions status=%d body=%s", sessRec.Code, sessRec.Body.String())
	}
	var sess sdk.Session
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if sess.RuntimeID != "acp-test-e2e" {
		t.Fatalf("expected runtime_id acp-test-e2e, got %q", sess.RuntimeID)
	}

	// 4. Execute a turn: verify observed tool events are stored and Owl does NOT double-execute sentinel_tool.
	outcome, err := k.Scheduler.RunSync(ctx, session.SendMessageInput{
		SessionID: sess.ID,
		Content:   "inspect project",
	})
	if err != nil {
		t.Fatalf("RunSync ACP turn: %v", err)
	}
	if outcome.Status != sdk.SessionStatusIdle {
		t.Fatalf("expected idle outcome, got %+v", outcome)
	}
	if !strings.Contains(outcome.Content, "acp_done|") || !strings.Contains(outcome.Content, filepath.Base(roDir)) {
		t.Fatalf("expected multi-root dir in response, got %q", outcome.Content)
	}
	if sentinel.called.Load() != 0 {
		t.Fatalf("Owl MUST NOT execute observed ACP tools locally, sentinel called %d times", sentinel.called.Load())
	}

	events, err := k.Sessions.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListActiveBranchEvents: %v", err)
	}
	var sawObservedCall, sawObservedResult bool
	for _, ev := range events {
		if ev.EventType == sdk.EventToolCall {
			var p session.ToolCallPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.Observed && p.RuntimeID == "acp-test-e2e" && p.ToolName == "sentinel_tool" {
				sawObservedCall = true
			}
		}
		if ev.EventType == sdk.EventToolResult {
			var p session.ToolResultPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.Observed && p.RuntimeID == "acp-test-e2e" && p.Content == "observed output" {
				sawObservedResult = true
			}
		}
	}
	if !sawObservedCall || !sawObservedResult {
		t.Fatalf("expected observed tool_call & tool_result persisted: call=%v result=%v", sawObservedCall, sawObservedResult)
	}

	// Verify external_session_id was persisted on the session.
	updatedSess, err := k.Sessions.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if updatedSess.ExternalSessionID != "kernel-ext-sess-1" {
		t.Fatalf("expected persisted external_session_id kernel-ext-sess-1, got %q", updatedSess.ExternalSessionID)
	}

	// 5. Trigger a readonly-path permission request in smart mode: must suspend and wait for approval!
	roTarget := filepath.Join(roDir, "secret.go")
	turnDone := make(chan *session.RunOutcome, 1)
	go func() {
		res, _ := k.Scheduler.RunSync(ctx, session.SendMessageInput{
			SessionID: sess.ID,
			Content:   "APPROVE_WRITE:" + roTarget,
		})
		turnDone <- res
	}()

	var pendingTicket *approval.ApprovalRecord
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := k.Approvals.ListPending(ctx, sess.ID)
		if len(list) > 0 {
			cp := list[0]
			pendingTicket = &cp
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if pendingTicket == nil {
		t.Fatal("expected pending approval ticket for readonly-path write under smart mode")
	}
	if pendingTicket.RiskLevel != sdk.RiskL3Always || !strings.Contains(string(pendingTicket.Summary), `"readonly_violation":true`) {
		t.Fatalf("expected L3 readonly_violation ticket, got %+v summary=%s", pendingTicket, string(pendingTicket.Summary))
	}

	// Approve via HTTP REST endpoint and verify the ACP turn completes with allow_once!
	resolveRec := doJSON(http.MethodPost, fmt.Sprintf("/api/v1/approvals/%s/resolve", pendingTicket.ID), map[string]any{
		"approved": true,
	})
	if resolveRec.Code != http.StatusOK {
		t.Fatalf("POST /approvals/resolve status=%d body=%s", resolveRec.Code, resolveRec.Body.String())
	}

	select {
	case out := <-turnDone:
		if out == nil || out.Content != "permission_result=allow_once" {
			t.Fatalf("expected permission_result=allow_once after approval, got %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approved ACP turn to finish")
	}
}

type stubForkableRuntime struct {
	id         string
	forkCalls  int
	collide    bool
	forkedPref string
}

func (s *stubForkableRuntime) ID() string   { return s.id }
func (s *stubForkableRuntime) Kind() string { return sdk.RuntimeKindACP }
func (s *stubForkableRuntime) Capabilities(_ context.Context) (sdk.RuntimeCapabilities, error) {
	return sdk.RuntimeCapabilities{SupportsLoadSession: true, SupportsForkSession: true}, nil
}
func (s *stubForkableRuntime) CachedCapabilities() (sdk.RuntimeCapabilities, bool) {
	return sdk.RuntimeCapabilities{SupportsLoadSession: true, SupportsForkSession: true}, true
}
func (s *stubForkableRuntime) EnsureSession(_ context.Context, spec sdk.RuntimeSessionSpec) (string, error) {
	if spec.ExternalSessionID != "" {
		return spec.ExternalSessionID, nil
	}
	return "ext-new", nil
}
func (s *stubForkableRuntime) RunTurn(_ context.Context, req sdk.RuntimeTurnRequest, _ sdk.RuntimeEventSink) (*sdk.RuntimeTurnResult, error) {
	return &sdk.RuntimeTurnResult{Status: sdk.SessionStatusIdle, ExternalSessionID: req.ExternalSessionID, Content: "ok"}, nil
}
func (s *stubForkableRuntime) Cancel(_ context.Context, _, _ string) error { return nil }
func (s *stubForkableRuntime) Close(_ context.Context, _ string) error     { return nil }
func (s *stubForkableRuntime) ForkSession(_ context.Context, _, sourceExtID string, _ sdk.RuntimeSessionSpec) (string, error) {
	s.forkCalls++
	if s.collide {
		return sourceExtID, nil
	}
	return fmt.Sprintf("%s-%d", s.forkedPref, s.forkCalls), nil
}

func TestSessionServiceFork_NativeACPTailMidpointAndCollision(t *testing.T) {
	ctx := context.Background()
	k, err := New(ctx, Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	rt := &stubForkableRuntime{id: "acp-fork-stub", forkedPref: "ext-native-fork"}
	k.Runtimes.Register(rt)

	src, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:      sdk.SessionModeChat,
		Title:     "Native Fork Source",
		RuntimeID: rt.id,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := k.Sessions.SetExternalSessionID(ctx, src.ID, "ext-src-root"); err != nil {
		t.Fatalf("SetExternalSessionID: %v", err)
	}
	ev1, _ := k.Sessions.AppendEvent(ctx, src.ID, "run-1", "channel:desktop", sdk.EventUserMessage, session.UserMessagePayload{Content: "turn 1"})
	ev2, _ := k.Sessions.AppendEvent(ctx, src.ID, "run-1", "channel:desktop", sdk.EventAssistantMessage, session.AssistantMessagePayload{Content: "reply 1"})
	_, _ = k.Sessions.AppendEvent(ctx, src.ID, "run-2", "channel:desktop", sdk.EventUserMessage, session.UserMessagePayload{Content: "turn 2"})
	ev4, _ := k.Sessions.AppendEvent(ctx, src.ID, "run-2", "channel:desktop", sdk.EventAssistantMessage, session.AssistantMessagePayload{Content: "reply 2"})
	_ = ev1

	svc := k.Services()

	// 1. Tail fork triggers native session/fork and persists a brand-new external_session_id.
	tailFork, err := svc.Sessions.Fork(ctx, src.ID, ev4.ID, "Tail Fork")
	if err != nil {
		t.Fatalf("tail Fork: %v", err)
	}
	if rt.forkCalls != 1 || tailFork.ExternalSessionID != "ext-native-fork-1" {
		t.Fatalf("expected native fork ext-native-fork-1 (calls=1), got id=%q calls=%d", tailFork.ExternalSessionID, rt.forkCalls)
	}

	// 2. Midpoint fork (at ev2, before turn 2) MUST skip native session/fork and leave external_session_id empty.
	midFork, err := svc.Sessions.Fork(ctx, src.ID, ev2.ID, "Midpoint Fork")
	if err != nil {
		t.Fatalf("midpoint Fork: %v", err)
	}
	if rt.forkCalls != 1 || midFork.ExternalSessionID != "" {
		t.Fatalf("expected midpoint fork to skip native session/fork and keep external_session_id='', got id=%q calls=%d", midFork.ExternalSessionID, rt.forkCalls)
	}

	// 3. Colliding native session/fork returning source's ID is rejected and falls back cleanly to "".
	rt.collide = true
	collideFork, err := svc.Sessions.Fork(ctx, src.ID, "", "Collide Fork")
	if err != nil {
		t.Fatalf("collide Fork: %v", err)
	}
	if rt.forkCalls != 2 || collideFork.ExternalSessionID != "" {
		t.Fatalf("expected colliding native fork to fall back to '', got id=%q calls=%d", collideFork.ExternalSessionID, rt.forkCalls)
	}
}
