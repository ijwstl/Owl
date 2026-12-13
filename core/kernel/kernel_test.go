package kernel

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	channeldesktop "github.com/owl-agent/owl/builtin/channel-desktop"
	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// ---------------------------------------------------------------------------
// OpenAI-Compatible Mock SSE Server
// ---------------------------------------------------------------------------

type capturedToolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

type capturedMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls,omitempty"`
}

type capturedChatReq struct {
	AuthHeader string
	Model      string            `json:"model"`
	Stream     bool              `json:"stream"`
	Messages   []capturedMessage `json:"messages"`
	Tools      []capturedToolDef `json:"tools"`
}

func (r capturedChatReq) systemPrompt() string {
	for _, m := range r.Messages {
		if m.Role == "system" {
			return m.Content
		}
	}
	return ""
}

func (r capturedChatReq) toolNames() map[string]bool {
	out := make(map[string]bool, len(r.Tools))
	for _, td := range r.Tools {
		out[td.Function.Name] = true
	}
	return out
}

func (r capturedChatReq) lastUserMessage() string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "user" {
			return r.Messages[i].Content
		}
	}
	return ""
}

func (r capturedChatReq) lastMessage() capturedMessage {
	if len(r.Messages) == 0 {
		return capturedMessage{}
	}
	return r.Messages[len(r.Messages)-1]
}

type mockToolCall struct {
	ID   string
	Name string
	Args string
}

type mockLLMReply struct {
	Reasoning string
	Content   string
	ToolCalls []mockToolCall
	Delay     time.Duration
}

type mockOpenAIServer struct {
	server *httptest.Server

	mu       sync.Mutex
	handler  func(req capturedChatReq) mockLLMReply
	requests []capturedChatReq
}

func newMockOpenAIServer(t *testing.T) *mockOpenAIServer {
	t.Helper()
	m := &mockOpenAIServer{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`)
			return

		case "/v1/chat/completions":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var req capturedChatReq
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			req.AuthHeader = r.Header.Get("Authorization")

			m.mu.Lock()
			m.requests = append(m.requests, req)
			h := m.handler
			m.mu.Unlock()

			var reply mockLLMReply
			if h != nil {
				reply = h(req)
			} else {
				reply = mockLLMReply{Content: "default mock reply"}
			}
			if reply.Delay > 0 {
				select {
				case <-time.After(reply.Delay):
				case <-r.Context().Done():
					return
				}
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			writeFrame := func(frame any) {
				raw, _ := json.Marshal(frame)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
				if flusher != nil {
					flusher.Flush()
				}
			}

			if reply.Reasoning != "" {
				writeFrame(map[string]any{
					"id": "chatcmpl-mock",
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{"reasoning_content": reply.Reasoning},
					}},
				})
			}

			if reply.Content != "" {
				// Split content across two deltas to exercise SSE assembly.
				mid := len(reply.Content) / 2
				if mid > 0 {
					writeFrame(map[string]any{
						"id": "chatcmpl-mock",
						"choices": []map[string]any{{
							"index": 0,
							"delta": map[string]any{"content": reply.Content[:mid]},
						}},
					})
				}
				writeFrame(map[string]any{
					"id": "chatcmpl-mock",
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{"content": reply.Content[mid:]},
					}},
				})
			}

			if len(reply.ToolCalls) > 0 {
				for idx, tc := range reply.ToolCalls {
					writeFrame(map[string]any{
						"id": "chatcmpl-mock",
						"choices": []map[string]any{{
							"index": 0,
							"delta": map[string]any{
								"tool_calls": []map[string]any{{
									"index": idx,
									"id":    tc.ID,
									"type":  "function",
									"function": map[string]any{
										"name":      tc.Name,
										"arguments": tc.Args,
									},
								}},
							},
						}},
					})
				}
				writeFrame(map[string]any{
					"id": "chatcmpl-mock",
					"choices": []map[string]any{{
						"index":         0,
						"delta":         map[string]any{},
						"finish_reason": "tool_calls",
					}},
					"usage": map[string]any{"prompt_tokens": 50, "completion_tokens": 20},
				})
			} else {
				writeFrame(map[string]any{
					"id": "chatcmpl-mock",
					"choices": []map[string]any{{
						"index":         0,
						"delta":         map[string]any{},
						"finish_reason": "stop",
					}},
					"usage": map[string]any{"prompt_tokens": 40, "completion_tokens": 15},
				})
			}

			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOpenAIServer) BaseURL() string {
	return m.server.URL + "/v1"
}

func (m *mockOpenAIServer) SetHandler(fn func(req capturedChatReq) mockLLMReply) {
	m.mu.Lock()
	m.handler = fn
	m.mu.Unlock()
}

func (m *mockOpenAIServer) Requests() []capturedChatReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]capturedChatReq, len(m.requests))
	copy(cp, m.requests)
	return cp
}

func (m *mockOpenAIServer) ResetRequests() {
	m.mu.Lock()
	m.requests = nil
	m.mu.Unlock()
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
	t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
}

func lastAssistantContent(t *testing.T, svc *SessionService, sessionID string) string {
	t.Helper()
	events, err := svc.ListEvents(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("ListEvents(%s): %v", sessionID, err)
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].EventType == sdk.EventAssistantMessage {
			var p session.AssistantMessagePayload
			if err := json.Unmarshal(events[i].Payload, &p); err == nil && p.Content != "" {
				return p.Content
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Comprehensive M1.5 End-to-End Integration Suite
// ---------------------------------------------------------------------------

func TestKernelEndToEndM15(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	wsRootA := t.TempDir()
	wsRootB := t.TempDir()

	// Seed workspace files for multi-root & research subagent tests.
	if err := os.WriteFile(filepath.Join(wsRootA, "AGENTS.md"), []byte("WorkspaceRule-OMEGA: Follow strict Go purity."), 0o644); err != nil {
		t.Fatalf("write workspace AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsRootA, "notes.txt"), []byte("SECRET_RESEARCH_FINDING_42\n"), 0o644); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	mockLLM := newMockOpenAIServer(t)
	secrets := storage.NewMemorySecretStore()

	k, err := New(ctx, Options{
		DataDir:     dataDir,
		PluginsDir:  pluginsDir,
		SecretStore: secrets,
		AppVersion:  "1.0.0-test",
	})
	if err != nil {
		t.Fatalf("Kernel.New failed: %v", err)
	}

	// Ensure cleanup even on early failure; kernel2 replaces k later during restart test.
	var activeKernel *Kernel = k
	t.Cleanup(func() {
		if activeKernel != nil {
			_ = activeKernel.Close()
		}
	})

	// Register built-in desktop channel adapter on Gateway and verify it works cleanly.
	var (
		desktopMu     sync.Mutex
		desktopFrames []string
	)
	desktopAdapter := channeldesktop.NewAdapter(func(eventType string, _ any) {
		desktopMu.Lock()
		desktopFrames = append(desktopFrames, eventType)
		desktopMu.Unlock()
	})
	if _, err := k.Gateway.RegisterAdapter(ctx, desktopAdapter); err != nil {
		t.Fatalf("RegisterAdapter(channel:desktop): %v", err)
	}

	svc := k.Services()

	// Configure OpenAI-compatible mock provider & Keychain secret via ModelService.
	const rawAPIKey = "sk-live-secret-987654321"
	if _, err := svc.Models.SaveProvider(ctx, config.ModelProviderConfig{
		ID:           "openai-mock",
		Name:         "Mock OpenAI",
		Protocol:     "openai_compatible",
		BaseURL:      mockLLM.BaseURL(),
		DefaultModel: "gpt-4o",
		Enabled:      true,
		Capabilities: sdk.ModelCapabilities{ToolCalling: true, Reasoning: true, MaxContext: 128000},
	}); err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	maskedKey, err := svc.Models.SetProviderAPIKey("openai-mock", rawAPIKey)
	if err != nil {
		t.Fatalf("SetProviderAPIKey: %v", err)
	}
	if maskedKey != "sk-****4321" || strings.Contains(maskedKey, rawAPIKey) {
		t.Fatalf("unexpected masked API key: %q", maskedKey)
	}
	if _, err := svc.Models.UpdateRoles(ctx, config.ModelRoles{
		PrimaryProviderID: "openai-mock",
		PrimaryModel:      "gpt-4o",
		LightProviderID:   "openai-mock",
		LightModel:        "gpt-4o-mini",
	}); err != nil {
		t.Fatalf("UpdateRoles: %v", err)
	}

	providers := svc.Models.ListProviders()
	if len(providers) != 1 || !providers[0].HasAPIKey || providers[0].APIKeyMasked != "sk-****4321" {
		t.Fatalf("ListProviders mismatch: %+v", providers)
	}
	testRes, err := svc.Models.TestProvider(ctx, "openai-mock")
	if err != nil || !testRes.OK || len(testRes.Models) != 2 {
		t.Fatalf("TestProvider failed: res=%+v err=%v", testRes, err)
	}

	// =========================================================================
	// Scenario 1: Live hot-reload of RuntimeConfig & AGENTS.md
	// =========================================================================
	if k.Logging.Level() != "info" {
		t.Fatalf("expected initial log level info, got %q", k.Logging.Level())
	}
	if _, err := svc.App.UpdateConfig(ctx, map[string]any{
		"runtime": map[string]any{
			"log_level":            "debug",
			"llm_timeout_sec":      45,
			"max_retries":          2,
			"custom_system_prompt": "CustomPrompt-V1",
		},
	}); err != nil {
		t.Fatalf("UpdateConfig hot-reload: %v", err)
	}
	if k.Logging.Level() != "debug" {
		t.Fatalf("expected hot-reloaded log level debug, got %q", k.Logging.Level())
	}

	chatSess, err := svc.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "M1.5 E2E Chat",
	})
	if err != nil {
		t.Fatalf("Create chat session: %v", err)
	}

	if err := svc.Memory.SaveGlobalAgents("GlobalAgents-ALPHA"); err != nil {
		t.Fatalf("SaveGlobalAgents ALPHA: %v", err)
	}
	preview1, err := svc.Sessions.PreviewSystemPrompt(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("PreviewSystemPrompt 1: %v", err)
	}
	if !strings.Contains(preview1.FullPrompt, "GlobalAgents-ALPHA") || !strings.Contains(preview1.FullPrompt, "CustomPrompt-V1") {
		t.Fatalf("preview1 missing expected instructions:\n%s", preview1.FullPrompt)
	}

	// Modify AGENTS.md live and send a chat message -> next LLM request reflects it immediately.
	if err := svc.Memory.SaveGlobalAgents("GlobalAgents-BETA"); err != nil {
		t.Fatalf("SaveGlobalAgents BETA: %v", err)
	}
	mockLLM.ResetRequests()
	mockLLM.SetHandler(func(req capturedChatReq) mockLLMReply {
		return mockLLMReply{
			Reasoning: "Thinking about chat greeting.",
			Content:   "Hello from Owl mock!",
		}
	})
	sendRes, err := svc.Sessions.SendMessage(ctx, chatSess.ID, "Hello Owl")
	if err != nil || sendRes.HandledAsCmd {
		t.Fatalf("SendMessage chat failed: res=%+v err=%v", sendRes, err)
	}
	if err := k.Scheduler.WaitIdle(ctx, chatSess.ID); err != nil {
		t.Fatalf("WaitIdle chatSess: %v", err)
	}
	reqs := mockLLM.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 LLM request, got %d", len(reqs))
	}
	if reqs[0].AuthHeader != "Bearer "+rawAPIKey {
		t.Fatalf("expected Authorization Bearer header, got %q", reqs[0].AuthHeader)
	}
	if !strings.Contains(reqs[0].systemPrompt(), "GlobalAgents-BETA") {
		t.Fatalf("hot-reloaded AGENTS.md not present in LLM system prompt:\n%s", reqs[0].systemPrompt())
	}
	chatTools := reqs[0].toolNames()
	if chatTools["fs_write"] || chatTools["shell_exec"] {
		t.Fatalf("chat mode must exclude fs_write and shell_exec, got tools=%v", chatTools)
	}
	if !chatTools["memory_search"] || !chatTools["memory_propose"] || !chatTools["spawn_subagent"] {
		t.Fatalf("chat mode missing expected safe tools, got tools=%v", chatTools)
	}

	// =========================================================================
	// Scenario 2: Pure Chat -> /bind <workspace> in-place upgrade to Multi-root Task
	// =========================================================================
	ws, err := svc.Workspaces.Create(ctx, "OwlProject", "Multi-root workspace", []string{wsRootA})
	if err != nil {
		t.Fatalf("Create workspace: %v", err)
	}
	if _, err := svc.Workspaces.AddPath(ctx, ws.ID, wsRootB, true); err != nil {
		t.Fatalf("AddPath readonly rootB: %v", err)
	}

	bindRes, err := svc.Sessions.SendMessage(ctx, chatSess.ID, "/bind OwlProject")
	if err != nil || !bindRes.HandledAsCmd || bindRes.SessionID != chatSess.ID {
		t.Fatalf("slash /bind failed: res=%+v err=%v", bindRes, err)
	}
	upgradedSess, err := svc.Sessions.Get(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("Get upgraded session: %v", err)
	}
	if upgradedSess.Mode != sdk.SessionModeTask || upgradedSess.WorkspaceID != ws.ID {
		t.Fatalf("session not upgraded in-place: mode=%s ws=%s", upgradedSess.Mode, upgradedSess.WorkspaceID)
	}
	previewUpgraded, err := svc.Sessions.PreviewSystemPrompt(ctx, chatSess.ID)
	if err != nil {
		t.Fatalf("PreviewSystemPrompt upgraded: %v", err)
	}
	if !strings.Contains(previewUpgraded.FullPrompt, "WorkspaceRule-OMEGA") {
		t.Fatalf("upgraded task prompt missing workspace AGENTS.md:\n%s", previewUpgraded.FullPrompt)
	}

	// =========================================================================
	// Scenario 3: Concurrent 2 sessions + research subagent spawn
	// =========================================================================
	sessB, err := svc.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       "Concurrent Session B",
	})
	if err != nil {
		t.Fatalf("Create sessB: %v", err)
	}

	var (
		subagentSawLightModel bool
		subagentToolsOK       bool
		subagentMu            sync.Mutex
		concStarted           = make(chan string, 2)
		concRelease           = make(chan struct{})
		releaseOnce           sync.Once
	)
	mockLLM.ResetRequests()
	mockLLM.SetHandler(func(req capturedChatReq) mockLLMReply {
		last := req.lastMessage()
		lastUser := req.lastUserMessage()

		// Child research subagent turn (identified by light model or prompt prefix).
		if strings.Contains(lastUser, "You are a read-only research subagent") {
			subagentMu.Lock()
			if req.Model == "gpt-4o-mini" {
				subagentSawLightModel = true
			}
			tn := req.toolNames()
			if tn["fs_read"] && tn["fs_search"] && !tn["fs_write"] && !tn["shell_exec"] {
				subagentToolsOK = true
			}
			subagentMu.Unlock()

			if last.Role == "tool" && last.ToolCallID == "tc-sub-read" {
				return mockLLMReply{Content: "Research finding: " + strings.TrimSpace(last.Content)}
			}
			return mockLLMReply{
				ToolCalls: []mockToolCall{{
					ID:   "tc-sub-read",
					Name: "fs_read",
					Args: `{"path":"notes.txt"}`,
				}},
			}
		}

		// Session B concurrent turn.
		if strings.Contains(lastUser, "CONCURRENT_B") {
			select {
			case concStarted <- "B":
			default:
			}
			select {
			case <-concRelease:
			case <-time.After(5 * time.Second):
			}
			return mockLLMReply{Content: "Session B done concurrently"}
		}

		// Session A main turn: spawn research subagent.
		if strings.Contains(lastUser, "CONCURRENT_A") {
			if last.Role == "tool" && last.ToolCallID == "tc-spawn" {
				return mockLLMReply{Content: "Main A received subagent result: " + last.Content}
			}
			select {
			case concStarted <- "A":
			default:
			}
			select {
			case <-concRelease:
			case <-time.After(5 * time.Second):
			}
			return mockLLMReply{
				ToolCalls: []mockToolCall{{
					ID:   "tc-spawn",
					Name: "spawn_subagent",
					Args: `{"role":"research","task":"Read notes.txt and report secret"}`,
				}},
			}
		}

		return mockLLMReply{Content: "fallback"}
	})

	if _, err := svc.Sessions.SendMessage(ctx, chatSess.ID, "CONCURRENT_A"); err != nil {
		t.Fatalf("SendMessage A: %v", err)
	}
	if _, err := svc.Sessions.SendMessage(ctx, sessB.ID, "CONCURRENT_B"); err != nil {
		t.Fatalf("SendMessage B: %v", err)
	}

	// Verify both sessions reach the mock LLM concurrently before releasing the barrier!
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case who := <-concStarted:
			seen[who] = true
		case <-time.After(5 * time.Second):
			releaseOnce.Do(func() { close(concRelease) })
			t.Fatalf("sessions did not execute concurrently; seen=%v", seen)
		}
	}
	releaseOnce.Do(func() { close(concRelease) })

	if err := k.Scheduler.WaitIdle(ctx, chatSess.ID); err != nil {
		t.Fatalf("WaitIdle A: %v", err)
	}
	if err := k.Scheduler.WaitIdle(ctx, sessB.ID); err != nil {
		t.Fatalf("WaitIdle B: %v", err)
	}

	subagentMu.Lock()
	gotLight := subagentSawLightModel
	gotTools := subagentToolsOK
	subagentMu.Unlock()
	if !gotLight {
		t.Fatalf("expected research subagent to route to light model gpt-4o-mini")
	}
	if !gotTools {
		t.Fatalf("expected research subagent to be restricted to read-only tools")
	}
	children, err := svc.Sessions.ListChildSessions(ctx, chatSess.ID)
	if err != nil || len(children) != 1 || children[0].SubagentRole != "research" {
		t.Fatalf("expected 1 research child session, got %+v err=%v", children, err)
	}
	if got := lastAssistantContent(t, svc.Sessions, chatSess.ID); !strings.Contains(got, "SECRET_RESEARCH_FINDING_42") {
		t.Fatalf("expected Session A final answer to contain subagent finding, got %q", got)
	}
	if got := lastAssistantContent(t, svc.Sessions, sessB.ID); !strings.Contains(got, "Session B done concurrently") {
		t.Fatalf("unexpected Session B final answer: %q", got)
	}

	// =========================================================================
	// Scenario 4: Long-running shell_exec exceeding shell_sync_wait_sec=1
	// auto-promoting to background_jobs and waking up Agent via callback
	// =========================================================================
	if _, err := svc.App.UpdateConfig(ctx, map[string]any{
		"runtime": map[string]any{
			"shell_sync_wait_sec": 1,
		},
	}); err != nil {
		t.Fatalf("UpdateConfig shell_sync_wait_sec: %v", err)
	}

	jobSess, err := svc.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       "Long Shell Job Session",
	})
	if err != nil {
		t.Fatalf("Create jobSess: %v", err)
	}

	mockLLM.SetHandler(func(req capturedChatReq) mockLLMReply {
		last := req.lastMessage()
		if last.Role == "user" && strings.Contains(last.Content, "[Background Job Callback]") {
			return mockLLMReply{Content: "Callback wakeup handled: " + last.Content}
		}
		if last.Role == "tool" && last.ToolCallID == "tc-long-shell" {
			return mockLLMReply{Content: "Shell command moved to background, awaiting completion."}
		}
		return mockLLMReply{
			ToolCalls: []mockToolCall{{
				ID:   "tc-long-shell",
				Name: "shell_exec",
				Args: `{"command":"sleep 2 && echo LONG_JOB_CALLBACK_OK"}`,
			}},
		}
	})

	if _, err := svc.Sessions.SendMessage(ctx, jobSess.ID, "Run slow build"); err != nil {
		t.Fatalf("SendMessage jobSess: %v", err)
	}
	waitForCondition(t, 5*time.Second, "L3 approval for long shell", func() bool {
		list, err := svc.Approvals.ListPending(ctx, jobSess.ID)
		return err == nil && len(list) == 1
	})
	pendingLong, _ := svc.Approvals.ListPending(ctx, jobSess.ID)
	if pendingLong[0].RiskLevel != sdk.RiskL3Always || pendingLong[0].ToolName != "shell_exec" {
		t.Fatalf("unexpected L3 approval record: %+v", pendingLong[0])
	}

	if _, err := svc.Approvals.Resolve(ctx, approval.ResolveInput{
		ApprovalID: pendingLong[0].ID,
		Approved:   true,
	}); err != nil {
		t.Fatalf("Resolve long shell approval: %v", err)
	}

	// Wait for promotion to background_jobs AND automatic completion wakeup callback.
	waitForCondition(t, 10*time.Second, "background job callback wakeup reply", func() bool {
		return strings.Contains(lastAssistantContent(t, svc.Sessions, jobSess.ID), "LONG_JOB_CALLBACK_OK")
	})
	jobList, err := svc.Jobs.ListBySession(ctx, jobSess.ID)
	if err != nil || len(jobList) != 1 || jobList[0].JobType != jobs.JobTypeShell || jobList[0].Status != jobs.StatusCompleted {
		t.Fatalf("expected 1 completed background shell job, got %+v err=%v", jobList, err)
	}
	logTail, err := svc.Jobs.ReadLogTail(ctx, jobList[0].ID, 4096)
	if err != nil || !strings.Contains(logTail, "LONG_JOB_CALLBACK_OK") {
		t.Fatalf("expected job log tail to contain LONG_JOB_CALLBACK_OK, got %q err=%v", logTail, err)
	}

	// Restore shell_sync_wait_sec so fast commands finish synchronously.
	if _, err := svc.App.UpdateConfig(ctx, map[string]any{
		"runtime": map[string]any{
			"shell_sync_wait_sec": 10,
		},
	}); err != nil {
		t.Fatalf("restore shell_sync_wait_sec: %v", err)
	}

	// =========================================================================
	// Scenario 5: L2 Diff approval (allow_session=true) + L3 Shell approval ->
	// FULL Kernel.Close() + brand-new Kernel.New() restart -> Resolve & finish!
	// =========================================================================
	restartSess, err := svc.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       "Restart Approval Session",
	})
	if err != nil {
		t.Fatalf("Create restartSess: %v", err)
	}

	mockLLM.SetHandler(func(req capturedChatReq) mockLLMReply {
		last := req.lastMessage()
		switch {
		case last.Role == "user" && strings.Contains(last.Content, "STEP1_WRITE"):
			return mockLLMReply{
				ToolCalls: []mockToolCall{{
					ID:   "tc-write-1",
					Name: "fs_write",
					Args: `{"path":"hello.txt","content":"line1\n"}`,
				}},
			}
		case last.Role == "tool" && last.ToolCallID == "tc-write-1":
			return mockLLMReply{Content: "Wrote hello.txt cleanly."}

		case last.Role == "user" && strings.Contains(last.Content, "STEP2_SECOND_WRITE_AND_SHELL"):
			// Batch: fs_write (must auto-allow due to allow_session=true!) + shell_exec (L3 pause!).
			return mockLLMReply{
				ToolCalls: []mockToolCall{
					{
						ID:   "tc-write-2",
						Name: "fs_write",
						Args: `{"path":"second.txt","content":"auto-granted\n"}`,
					},
					{
						ID:   "tc-shell-restart",
						Name: "shell_exec",
						Args: `{"command":"echo RESTART_SURVIVED > restart_proof.txt && cat restart_proof.txt"}`,
					},
				},
			}
		case last.Role == "tool" && last.ToolCallID == "tc-shell-restart":
			return mockLLMReply{Content: "Post-restart shell finished: " + strings.TrimSpace(last.Content)}
		default:
			return mockLLMReply{Content: "unexpected turn"}
		}
	})

	// Step 5a: Trigger L2 fs_write Diff approval and approve with allow_session=true.
	if _, err := svc.Sessions.SendMessage(ctx, restartSess.ID, "STEP1_WRITE"); err != nil {
		t.Fatalf("SendMessage STEP1_WRITE: %v", err)
	}
	waitForCondition(t, 5*time.Second, "L2 fs_write approval", func() bool {
		list, err := svc.Approvals.ListPending(ctx, restartSess.ID)
		return err == nil && len(list) == 1
	})
	l2List, _ := svc.Approvals.ListPending(ctx, restartSess.ID)
	if l2List[0].RiskLevel != sdk.RiskL2Session || l2List[0].ToolName != "fs_write" || !strings.Contains(string(l2List[0].Summary), "+line1") {
		t.Fatalf("expected L2 fs_write approval with unified diff summary, got %+v summary=%s", l2List[0], string(l2List[0].Summary))
	}
	if _, err := svc.Approvals.Resolve(ctx, approval.ResolveInput{
		ApprovalID:   l2List[0].ID,
		Approved:     true,
		AllowSession: true,
	}); err != nil {
		t.Fatalf("Resolve L2 approval: %v", err)
	}
	if err := k.Scheduler.WaitIdle(ctx, restartSess.ID); err != nil {
		t.Fatalf("WaitIdle after L2: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(wsRootA, "hello.txt")); err != nil || string(data) != "line1\n" {
		t.Fatalf("expected hello.txt written, got %q err=%v", string(data), err)
	}

	// Step 5b: Second fs_write auto-runs without approval, then shell_exec pauses on L3!
	if _, err := svc.Sessions.SendMessage(ctx, restartSess.ID, "STEP2_SECOND_WRITE_AND_SHELL"); err != nil {
		t.Fatalf("SendMessage STEP2: %v", err)
	}
	waitForCondition(t, 5*time.Second, "L3 shell approval before restart", func() bool {
		list, err := svc.Approvals.ListPending(ctx, restartSess.ID)
		return err == nil && len(list) == 1
	})
	// Verify second.txt was already written via session L2 grant before pausing at L3!
	if data, err := os.ReadFile(filepath.Join(wsRootA, "second.txt")); err != nil || string(data) != "auto-granted\n" {
		t.Fatalf("expected second.txt auto-granted via L2 allow_session, got %q err=%v", string(data), err)
	}
	l3Pending, _ := svc.Approvals.ListPending(ctx, restartSess.ID)
	if l3Pending[0].RiskLevel != sdk.RiskL3Always || l3Pending[0].ToolName != "shell_exec" {
		t.Fatalf("expected L3 shell_exec pending before restart, got %+v", l3Pending[0])
	}
	l3ApprovalID := l3Pending[0].ID

	// *** FULL KERNEL SHUTDOWN & BRAND-NEW KERNEL RESTART ON SAME DATA DIR ***
	if err := k.Close(); err != nil {
		t.Fatalf("Kernel.Close before restart: %v", err)
	}
	activeKernel = nil

	k2, err := New(ctx, Options{
		DataDir:     dataDir,
		PluginsDir:  pluginsDir,
		SecretStore: secrets,
		AppVersion:  "1.0.0-test",
	})
	if err != nil {
		t.Fatalf("Kernel.New after restart failed: %v", err)
	}
	activeKernel = k2
	svc2 := k2.Services()

	// Verify persisted pending approval survived full process restart.
	afterRestartPending, err := svc2.Approvals.ListPending(ctx, restartSess.ID)
	if err != nil || len(afterRestartPending) != 1 || afterRestartPending[0].ID != l3ApprovalID {
		t.Fatalf("pending L3 approval lost across restart: %+v err=%v", afterRestartPending, err)
	}

	// Approve on the brand-new Kernel and verify shell runs & LLM completes turn!
	if _, err := svc2.Approvals.Resolve(ctx, approval.ResolveInput{
		ApprovalID: l3ApprovalID,
		Approved:   true,
	}); err != nil {
		t.Fatalf("Resolve L3 after restart failed: %v", err)
	}
	waitForCondition(t, 5*time.Second, "post-restart turn completion", func() bool {
		s, err := svc2.Sessions.Get(ctx, restartSess.ID)
		return err == nil && s.Status == sdk.SessionStatusIdle &&
			strings.Contains(lastAssistantContent(t, svc2.Sessions, restartSess.ID), "RESTART_SURVIVED")
	})
	if data, err := os.ReadFile(filepath.Join(wsRootA, "restart_proof.txt")); err != nil || strings.TrimSpace(string(data)) != "RESTART_SURVIVED" {
		t.Fatalf("restart_proof.txt not created cleanly: got %q err=%v", string(data), err)
	}

	// =========================================================================
	// Scenario 6: Memory Staging Inbox accept + MEMORY.md visual edit + Incognito
	// =========================================================================
	memSess, err := svc2.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Memory Staging Test",
	})
	if err != nil {
		t.Fatalf("Create memSess: %v", err)
	}

	mockLLM.SetHandler(func(req capturedChatReq) mockLLMReply {
		last := req.lastMessage()
		if last.Role == "tool" {
			return mockLLMReply{Content: "Memory tool completed: " + last.Content}
		}
		if strings.Contains(req.lastUserMessage(), "PROPOSE_MEM") {
			return mockLLMReply{
				ToolCalls: []mockToolCall{{
					ID:   "tc-mem-propose",
					Name: "memory_propose",
					Args: `{"content":"User prefers pure Go microkernel architecture","scope":"global","target_tier":"L1_core"}`,
				}},
			}
		}
		return mockLLMReply{Content: "ok"}
	})

	if _, err := svc2.Sessions.SendMessage(ctx, memSess.ID, "PROPOSE_MEM"); err != nil {
		t.Fatalf("SendMessage PROPOSE_MEM: %v", err)
	}
	if err := k2.Scheduler.WaitIdle(ctx, memSess.ID); err != nil {
		t.Fatalf("WaitIdle memSess: %v", err)
	}

	cands, err := svc2.Memory.ListCandidates(ctx, "pending")
	if err != nil || len(cands) != 1 {
		t.Fatalf("expected 1 pending memory candidate, got %+v err=%v", cands, err)
	}
	if err := svc2.Memory.AcceptCandidate(ctx, cands[0].ID, "User prefers pure Go microkernel (verified)"); err != nil {
		t.Fatalf("AcceptCandidate: %v", err)
	}
	coreMem, err := svc2.Memory.ReadCoreMemory(ctx, "global", "")
	if err != nil || !strings.Contains(coreMem, "pure Go microkernel (verified)") {
		t.Fatalf("accepted memory missing from MEMORY.md: %q err=%v", coreMem, err)
	}

	// Visual edit of MEMORY.md must re-index and appear in non-incognito prompt.
	if err := svc2.Memory.SaveCoreMemory(ctx, "global", "", "- Visual edit: keep diffs crisp and minimal\n"); err != nil {
		t.Fatalf("SaveCoreMemory visual edit: %v", err)
	}
	hits, err := svc2.Memory.Search(ctx, sdk.SearchQuery{Query: "crisp minimal", Scopes: []string{"global"}, TopK: 5})
	if err != nil || len(hits) == 0 {
		t.Fatalf("expected BM25 search hit after MEMORY.md visual edit, got %+v err=%v", hits, err)
	}
	nonIncogPrompt, err := svc2.Sessions.PreviewSystemPrompt(ctx, memSess.ID)
	if err != nil || !strings.Contains(nonIncogPrompt.FullPrompt, "keep diffs crisp and minimal") {
		t.Fatalf("expected MEMORY.md injected into non-incognito prompt, got %v\n%s", err, nonIncogPrompt.FullPrompt)
	}

	// Incognito session must skip reading MEMORY.md and skip writing memory_propose.
	if err := svc2.Sessions.SetIncognito(ctx, memSess.ID, true); err != nil {
		t.Fatalf("SetIncognito(true): %v", err)
	}
	incogPrompt, err := svc2.Sessions.PreviewSystemPrompt(ctx, memSess.ID)
	if err != nil {
		t.Fatalf("PreviewSystemPrompt incognito: %v", err)
	}
	if strings.Contains(incogPrompt.FullPrompt, "keep diffs crisp and minimal") {
		t.Fatalf("incognito session MUST NOT inject MEMORY.md into prompt")
	}
	if _, err := svc2.Sessions.SendMessage(ctx, memSess.ID, "PROPOSE_MEM in incognito"); err != nil {
		t.Fatalf("SendMessage incognito: %v", err)
	}
	if err := k2.Scheduler.WaitIdle(ctx, memSess.ID); err != nil {
		t.Fatalf("WaitIdle incognito: %v", err)
	}
	pendingAfterIncog, err := svc2.Memory.ListCandidates(ctx, "pending")
	if err != nil || len(pendingAfterIncog) != 0 {
		t.Fatalf("incognito mode must not stage new candidates, got %+v err=%v", pendingAfterIncog, err)
	}

	// =========================================================================
	// Scenario 7: Export JSONL, Markdown, redacted ConfigBundle, diagnostics.zip,
	// audit logs, AND HTTP/SSE/Plugin-CSP middleware verification
	// =========================================================================
	jsonlOut, err := svc2.Sessions.ExportJSONL(ctx, restartSess.ID)
	if err != nil {
		t.Fatalf("ExportJSONL: %v", err)
	}
	jsonlLines := strings.Split(strings.TrimSpace(jsonlOut), "\n")
	if len(jsonlLines) < 3 {
		t.Fatalf("expected >= 3 JSONL lines, got %d", len(jsonlLines))
	}
	var metaHeader map[string]any
	if err := json.Unmarshal([]byte(jsonlLines[0]), &metaHeader); err != nil || metaHeader["type"] != "session_meta" {
		t.Fatalf("invalid JSONL header line: %q err=%v", jsonlLines[0], err)
	}

	mdOut, err := svc2.Sessions.ExportMarkdown(ctx, restartSess.ID)
	if err != nil {
		t.Fatalf("ExportMarkdown: %v", err)
	}
	if !strings.Contains(mdOut, "# Restart Approval Session") || !strings.Contains(mdOut, "<details>") {
		t.Fatalf("unexpected Markdown export:\n%s", mdOut)
	}

	bundleStr, err := svc2.Diagnostics.ExportConfigBundle(config.ExportOptions{IncludeSecrets: false})
	if err != nil {
		t.Fatalf("ExportConfigBundle: %v", err)
	}
	if strings.Contains(bundleStr, rawAPIKey) {
		t.Fatalf("plaintext API key leaked into redacted ConfigBundle!")
	}
	if !strings.Contains(bundleStr, config.SecretPlaceholder) {
		t.Fatalf("expected %s placeholder in redacted ConfigBundle", config.SecretPlaceholder)
	}

	zipPath, err := svc2.Diagnostics.ExportDiagnosticsZip("")
	if err != nil {
		t.Fatalf("ExportDiagnosticsZip: %v", err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open diagnostics zip: %v", err)
	}
	zipFiles := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		if strings.Contains(string(data), rawAPIKey) {
			t.Fatalf("plaintext API key leaked in diagnostics zip entry %s!", f.Name)
		}
		zipFiles[f.Name] = string(data)
	}
	_ = zr.Close()
	for _, required := range []string{"env.json", "config_redacted.json", "logs/owl.log"} {
		if _, ok := zipFiles[required]; !ok {
			t.Fatalf("diagnostics zip missing %s; found keys=%v", required, zipFiles)
		}
	}

	auditLogs, err := svc2.Diagnostics.ListAuditLogs(200)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	seenActions := map[string]bool{}
	for _, a := range auditLogs {
		seenActions[a.Action] = true
	}
	for _, wantAction := range []string{"llm.chat", "tool.exec", "approval.request", "approval.resolve"} {
		if !seenActions[wantAction] {
			t.Fatalf("expected audit action %q in audit_logs, got actions=%v", wantAction, seenActions)
		}
	}

	// Verify PluginService slot directory & built-in plugins.
	if slots := svc2.Plugins.ListSlotSpecs(); len(slots) < 7 {
		t.Fatalf("expected >= 7 preset UI slots, got %d", len(slots))
	}
	if builtins := svc2.Plugins.ListBuiltinPlugins(); len(builtins) == 0 {
		t.Fatalf("expected builtin plugins list non-empty")
	}

	// ---- HTTP Middleware Verification (REST, SSE, Plugin CSP & Path Traversal) ----
	demoDir := filepath.Join(pluginsDir, "demo")
	if err := os.MkdirAll(demoDir, 0o700); err != nil {
		t.Fatalf("mkdir demo plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "index.html"), []byte("<h1>Demo Plugin</h1>"), 0o600); err != nil {
		t.Fatalf("write demo index.html: %v", err)
	}
	secretOutside := filepath.Join(dataDir, "secret.txt")
	if err := os.WriteFile(secretOutside, []byte("TOP_SECRET_OUTSIDE_PLUGIN"), 0o600); err != nil {
		t.Fatalf("write outside secret: %v", err)
	}
	// Also test symlink escaping plugin dir.
	_ = os.Symlink(secretOutside, filepath.Join(demoDir, "escape.txt"))

	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "SPA_FALLBACK:"+r.URL.Path)
	})
	mw := NewHTTPMiddleware(k2)(nextHandler)
	httpSrv := httptest.NewServer(mw)
	t.Cleanup(httpSrv.Close)

	// 1. GET /api/v1/app/info
	resp, err := http.Get(httpSrv.URL + "/api/v1/app/info")
	if err != nil {
		t.Fatalf("GET /api/v1/app/info: %v", err)
	}
	var appInfo AppInfo
	if err := json.NewDecoder(resp.Body).Decode(&appInfo); err != nil {
		t.Fatalf("decode app info: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || appInfo.AppName != "Owl" || appInfo.AppVersion != "1.0.0-test" || !appInfo.DBHealth.Healthy {
		t.Fatalf("unexpected /api/v1/app/info response: status=%d info=%+v", resp.StatusCode, appInfo)
	}

	// 2. POST & GET /api/v1/sessions
	createResp, err := http.Post(httpSrv.URL+"/api/v1/sessions", "application/json", strings.NewReader(`{"mode":"chat","title":"HTTP Created"}`))
	if err != nil {
		t.Fatalf("POST /api/v1/sessions: %v", err)
	}
	var createdHTTP sdk.Session
	if err := json.NewDecoder(createResp.Body).Decode(&createdHTTP); err != nil {
		t.Fatalf("decode created session: %v", err)
	}
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated || createdHTTP.Title != "HTTP Created" {
		t.Fatalf("unexpected POST /api/v1/sessions: status=%d sess=%+v", createResp.StatusCode, createdHTTP)
	}

	listResp, err := http.Get(httpSrv.URL + "/api/v1/sessions")
	if err != nil {
		t.Fatalf("GET /api/v1/sessions: %v", err)
	}
	var listedHTTP []sdk.Session
	if err := json.NewDecoder(listResp.Body).Decode(&listedHTTP); err != nil {
		t.Fatalf("decode listed sessions: %v", err)
	}
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listedHTTP) < 4 {
		t.Fatalf("unexpected GET /api/v1/sessions: status=%d count=%d", listResp.StatusCode, len(listedHTTP))
	}

	// 3. Error status mapping: 404 for ErrNotFound, 409 for ErrApprovalAlreadyResolved.
	notFoundResp, err := http.Get(httpSrv.URL + "/api/v1/sessions/non-existent-session")
	if err != nil {
		t.Fatalf("GET missing session: %v", err)
	}
	_ = notFoundResp.Body.Close()
	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing session, got %d", notFoundResp.StatusCode)
	}

	conflictResp, err := http.Post(httpSrv.URL+"/api/v1/approvals/"+l3ApprovalID+"/resolve", "application/json", strings.NewReader(`{"approved":true}`))
	if err != nil {
		t.Fatalf("POST double resolve approval: %v", err)
	}
	_ = conflictResp.Body.Close()
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for already resolved approval, got %d", conflictResp.StatusCode)
	}

	// 4. GET /plugins/demo/index.html -> 200 + strict CSP header.
	plugResp, err := http.Get(httpSrv.URL + "/plugins/demo/index.html")
	if err != nil {
		t.Fatalf("GET /plugins/demo/index.html: %v", err)
	}
	plugBody, _ := io.ReadAll(plugResp.Body)
	_ = plugResp.Body.Close()
	if plugResp.StatusCode != http.StatusOK || string(plugBody) != "<h1>Demo Plugin</h1>" {
		t.Fatalf("unexpected plugin asset response: status=%d body=%q", plugResp.StatusCode, string(plugBody))
	}
	if gotCSP := plugResp.Header.Get("Content-Security-Policy"); gotCSP != PluginCSPHeader {
		t.Fatalf("unexpected CSP header:\ngot:  %q\nwant: %q", gotCSP, PluginCSPHeader)
	}

	// 5. Path traversal & symlink escape rejection on /plugins/* (direct handler calls to preserve raw ..).
	traversalTargets := []string{
		"/plugins/demo/../../secret.txt",
		"/plugins/../secret.txt",
		"/plugins/demo/%2e%2e/%2e%2e/secret.txt",
		"/plugins/demo/escape.txt",
	}
	for _, target := range traversalTargets {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for traversal %q, got %d body=%q", target, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "TOP_SECRET_OUTSIDE_PLUGIN") {
			t.Fatalf("traversal %q leaked outside secret!", target)
		}
	}

	missingPlugRec := httptest.NewRecorder()
	mw.ServeHTTP(missingPlugRec, httptest.NewRequest(http.MethodGet, "/plugins/demo/does-not-exist.js", nil))
	if missingPlugRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing plugin file, got %d", missingPlugRec.Code)
	}

	// 6. Pass-through to next handler (Wails frontend SPA).
	spaResp, err := http.Get(httpSrv.URL + "/index.html")
	if err != nil {
		t.Fatalf("GET /index.html: %v", err)
	}
	spaBody, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || string(spaBody) != "SPA_FALLBACK:/index.html" {
		t.Fatalf("unexpected SPA pass-through: status=%d body=%q", spaResp.StatusCode, string(spaBody))
	}

	// 7. Live SSE stream (/api/v1/events) receives BusEvent frames in real time.
	sseCtx, sseCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, httpSrv.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("build SSE request: %v", err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE Content-Type: %q", sseResp.Header.Get("Content-Type"))
	}

	sseScanner := bufio.NewScanner(sseResp.Body)
	// Read initial ": connected" comment.
	if !sseScanner.Scan() || !strings.Contains(sseScanner.Text(), "connected") {
		t.Fatalf("expected initial SSE connected comment, got %q err=%v", sseScanner.Text(), sseScanner.Err())
	}

	k2.Bus.Publish(session.BusEvent{
		Type:      session.BusEventStatusChanged,
		SessionID: createdHTTP.ID,
		Payload: session.StatusChangedPayload{
			SessionID: createdHTTP.ID,
			Status:    sdk.SessionStatusRunning,
		},
	})

	var gotEventLine, gotDataLine string
	for sseScanner.Scan() {
		line := sseScanner.Text()
		if strings.HasPrefix(line, "event:") {
			gotEventLine = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			gotDataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			break
		}
	}
	if gotEventLine != session.BusEventStatusChanged || !strings.Contains(gotDataLine, createdHTTP.ID) {
		t.Fatalf("unexpected SSE frame: event=%q data=%q", gotEventLine, gotDataLine)
	}
	sseCancel()

	// Verify desktop channel adapter received events during earlier session activity.
	desktopMu.Lock()
	gotDesktopCount := len(desktopFrames)
	desktopMu.Unlock()
	if gotDesktopCount == 0 {
		t.Fatalf("expected desktop channel adapter to receive outbound frames")
	}
}

func TestKernelLockedConfigHTTP403AndStartupOrphanRecovery(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	lockedBrand := []byte(`{
		"appName": "CorpOwl",
		"appId": "com.corp.owl",
		"auth": {"provider": "oidc", "issuerUrl": "https://sso.corp.local", "locked": true},
		"models": {"defaultBaseUrl": "https://ai.corp.local/v1", "allowCustomProviders": false, "locked": true},
		"approval": {"shellExec": "always_ask", "locked": true},
		"builtinPlugins": ["builtin/channel-desktop"]
	}`)

	// Boot kernel #1, create a session, and seed a stale running background job in SQLite.
	k1, err := New(ctx, Options{
		DataDir:         dataDir,
		BrandConfigJSON: lockedBrand,
		SecretStore:     storage.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("Kernel.New k1: %v", err)
	}
	sess, err := k1.Sessions.CreateSession(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "Orphan Host"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	// Insert a stale running subagent job directly so Close() won't kill it? No, close k1 first,
	// then open raw DB to simulate an abrupt crash leaving a running row behind!
	if err := k1.Close(); err != nil {
		t.Fatalf("k1.Close: %v", err)
	}

	rawDB, err := storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		t.Fatalf("open raw DB: %v", err)
	}
	orphanID := storage.NewID()
	_, err = rawDB.Writer().ExecContext(ctx, `
		INSERT INTO background_jobs(id, session_id, run_id, job_type, status, description, pid, log_path, notify_mode, started_at)
		VALUES (?, ?, 'run-crash', 'subagent', 'running', 'crashed research task', 0, '', 'wakeup_agent', ?)
	`, orphanID, sess.ID, time.Now().UnixMilli()-5000)
	if err != nil {
		t.Fatalf("seed orphan job: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw DB: %v", err)
	}

	// Boot kernel #2: startup must recover the orphan job and append a system_notice to sess.
	k2, err := New(ctx, Options{
		DataDir:         dataDir,
		BrandConfigJSON: lockedBrand,
		SecretStore:     storage.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("Kernel.New k2: %v", err)
	}
	defer func() { _ = k2.Close() }()

	svc := k2.Services()
	recoveredJob, err := svc.Jobs.Get(ctx, orphanID)
	if err != nil || recoveredJob.Status != jobs.StatusInterrupted {
		t.Fatalf("expected orphan job status=interrupted, got %+v err=%v", recoveredJob, err)
	}
	events, err := svc.Sessions.ListEvents(ctx, sess.ID)
	if err != nil || len(events) != 1 || events[0].EventType != sdk.EventSystemNotice {
		t.Fatalf("expected 1 system_notice event from orphan recovery, got %+v err=%v", events, err)
	}
	if !strings.Contains(string(events[0].Payload), orphanID) {
		t.Fatalf("expected orphan job ID %s in system_notice payload, got %s", orphanID, string(events[0].Payload))
	}

	// Verify locked config update returns 403 Forbidden via HTTP middleware.
	mw := NewHTTPMiddleware(k2)(nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/config", bytes.NewBufferString(`{"approval":{"shell_exec":"allow"}}`))
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for locked config patch, got %d body=%q", rec.Code, rec.Body.String())
	}

	// Verify adding a custom provider when allowCustomProviders=false returns sdk.ErrConfigLocked (403).
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/models/providers", bytes.NewBufferString(`{"id":"rogue","base_url":"https://rogue.example/v1","enabled":true}`))
	mw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for blocked custom provider, got %d body=%q", rec2.Code, rec2.Body.String())
	}
	if _, err := svc.Models.SaveProvider(ctx, config.ModelProviderConfig{ID: "rogue", BaseURL: "https://rogue.example/v1"}); !errors.Is(err, sdk.ErrConfigLocked) {
		t.Fatalf("expected sdk.ErrConfigLocked, got %v", err)
	}
}

func TestKernelTelemetryPickerAndModelsFetch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Mock OpenAI server with cached_tokens + /models endpoint
	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("Authorization") != "Bearer sk-unsaved-test-key" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"deepseek-reasoner"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"Hello telemetry\"}}]}\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = w.Write([]byte("data: {\"id\":\"c1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":250,\"prompt_tokens_details\":{\"cached_tokens\":650}}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer mockSrv.Close()

	k, err := New(ctx, Options{
		DataDir:     t.TempDir(),
		SecretStore: storage.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("Kernel.New: %v", err)
	}
	defer func() { _ = k.Close() }()

	// 1. Native DirectoryPicker HTTP hook
	k.SetDirectoryPicker(func(_ context.Context, _ string, _ bool) ([]string, error) {
		return []string{"/tmp/project-a", "/tmp/project-b"}, nil
	})
	mw := NewHTTPMiddleware(k)(nil)
	recPick := httptest.NewRecorder()
	reqPick := httptest.NewRequest(http.MethodPost, "/api/v1/system/pick-directories", bytes.NewBufferString(`{"title":"Pick","multiple":true}`))
	mw.ServeHTTP(recPick, reqPick)
	if recPick.Code != http.StatusOK || !strings.Contains(recPick.Body.String(), "/tmp/project-a") {
		t.Fatalf("pick-directories failed: code=%d body=%s", recPick.Code, recPick.Body.String())
	}

	// 2. Unsaved API Key /models discovery via POST /api/v1/models/fetch
	fetchPayload := fmt.Sprintf(`{"base_url":%q,"api_key":"sk-unsaved-test-key"}`, mockSrv.URL+"/v1")
	recFetch := httptest.NewRecorder()
	reqFetch := httptest.NewRequest(http.MethodPost, "/api/v1/models/fetch", bytes.NewBufferString(fetchPayload))
	mw.ServeHTTP(recFetch, reqFetch)
	if recFetch.Code != http.StatusOK || !strings.Contains(recFetch.Body.String(), "deepseek-reasoner") {
		t.Fatalf("models/fetch failed: code=%d body=%s", recFetch.Code, recFetch.Body.String())
	}

	// 3. Default context size + UI prefs hot-reload + SessionStats telemetry
	svc := k.Services()
	eff, err := svc.App.UpdateConfig(ctx, map[string]any{
		"runtime": map[string]any{
			"default_max_context_tokens": 200000,
			"ui_language":                "en-US",
			"ui_font_scale":              "large",
		},
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if eff.Runtime.DefaultMaxContextTokens != 200000 || eff.Runtime.UILanguage != "en-US" || eff.Runtime.UIFontScale != "large" {
		t.Fatalf("unexpected runtime config: %+v", eff.Runtime)
	}

	if _, err := svc.Models.SaveProvider(ctx, config.ModelProviderConfig{
		ID:           "telemetry-mock",
		Name:         "Telemetry Mock",
		Protocol:     "openai_compatible",
		BaseURL:      mockSrv.URL + "/v1",
		DefaultModel: "gpt-4o",
		Enabled:      true,
	}); err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if _, err := svc.Models.SetProviderAPIKey("telemetry-mock", "sk-unsaved-test-key"); err != nil {
		t.Fatalf("SetProviderAPIKey: %v", err)
	}
	if _, err := svc.Models.UpdateRoles(ctx, config.ModelRoles{
		PrimaryProviderID: "telemetry-mock",
		PrimaryModel:      "gpt-4o",
	}); err != nil {
		t.Fatalf("UpdateRoles: %v", err)
	}

	sess, err := svc.Sessions.Create(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "Telemetry"})
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	if _, err := svc.Sessions.SendMessage(ctx, sess.ID, "Measure my cache hit rate and speed"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	// Wait for assistant_message event to land
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := svc.Sessions.GetStats(ctx, sess.ID)
		if err == nil && st.AssistantTurnCount > 0 {
			if st.ContextMaxTokens != 200000 {
				t.Fatalf("expected inherited ContextMaxTokens=200000, got %d", st.ContextMaxTokens)
			}
			if st.LastPromptTokens != 1000 || st.LastCachedTokens != 650 || st.LastOutputTokens != 250 {
				t.Fatalf("unexpected token counts: %+v", st)
			}
			if st.CacheHitRate < 0.64 || st.CacheHitRate > 0.66 {
				t.Fatalf("expected CacheHitRate ~0.65, got %v", st.CacheHitRate)
			}
			if st.LastTokensPerSec <= 0 {
				t.Fatalf("expected positive LastTokensPerSec, got %v", st.LastTokensPerSec)
			}
			// Verify HTTP GET /api/v1/sessions/{id}/stats
			recStats := httptest.NewRecorder()
			reqStats := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+sess.ID+"/stats", nil)
			mw.ServeHTTP(recStats, reqStats)
			if recStats.Code != http.StatusOK || !strings.Contains(recStats.Body.String(), `"cache_hit_rate":0.65`) {
				t.Fatalf("GET stats failed: code=%d body=%s", recStats.Code, recStats.Body.String())
			}

			// 4. Verify POST /api/v1/workspaces accepts object paths [{path, readonly}] without empty-string corruption
			wsDir := t.TempDir()
			wsPayload := fmt.Sprintf(`{"name":"TestObjPaths","description":"desc","paths":[{"path":%q,"readonly":true}],"memory_enabled":true,"memory_storage_mode":"app_data"}`, wsDir)
			recWS := httptest.NewRecorder()
			reqWS := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces", bytes.NewBufferString(wsPayload))
			mw.ServeHTTP(recWS, reqWS)
			if recWS.Code != http.StatusCreated {
				t.Fatalf("POST /api/v1/workspaces with object paths failed: code=%d body=%s", recWS.Code, recWS.Body.String())
			}
			var createdWS sdk.Workspace
			if err := json.Unmarshal(recWS.Body.Bytes(), &createdWS); err != nil {
				t.Fatalf("unmarshal created workspace: %v", err)
			}
			if len(createdWS.Paths) != 1 || !createdWS.Paths[0].Readonly {
				t.Fatalf("expected 1 readonly workspace path, got %+v", createdWS.Paths)
			}

			// 5. Verify PATCH /api/v1/sessions/{id}/model switches per-session model override cleanly
			recModel := httptest.NewRecorder()
			reqModel := httptest.NewRequest(http.MethodPatch, "/api/v1/sessions/"+sess.ID+"/model", bytes.NewBufferString(`{"model_override":"telemetry-mock/deepseek-reasoner"}`))
			mw.ServeHTTP(recModel, reqModel)
			if recModel.Code != http.StatusOK || !strings.Contains(recModel.Body.String(), "telemetry-mock/deepseek-reasoner") {
				t.Fatalf("PATCH /api/v1/sessions/{id}/model failed: code=%d body=%s", recModel.Code, recModel.Body.String())
			}

			// 6. Verify partial PATCH /api/v1/workspaces/{id}/memory preserves existing memory_storage_mode
			recWsMem := httptest.NewRecorder()
			reqWsMem := httptest.NewRequest(http.MethodPatch, "/api/v1/workspaces/"+createdWS.ID+"/memory", bytes.NewBufferString(`{"memory_enabled":false}`))
			mw.ServeHTTP(recWsMem, reqWsMem)
			if recWsMem.Code != http.StatusOK || !strings.Contains(recWsMem.Body.String(), `"memory_storage_mode":"app_data"`) {
				t.Fatalf("PATCH /api/v1/workspaces/{id}/memory partial update failed: code=%d body=%s", recWsMem.Code, recWsMem.Body.String())
			}

			// 7. Verify PATCH /api/v1/sessions/{id}/approval-policy switches smart / allow_all / default
			for _, pol := range []string{"smart", "allow_all", "default"} {
				recPol := httptest.NewRecorder()
				reqPol := httptest.NewRequest(http.MethodPatch, "/api/v1/sessions/"+sess.ID+"/approval-policy", bytes.NewBufferString(`{"approval_policy":"`+pol+`"}`))
				mw.ServeHTTP(recPol, reqPol)
				if recPol.Code != http.StatusOK || !strings.Contains(recPol.Body.String(), `"approval_policy":"`+pol+`"`) {
					t.Fatalf("PATCH approval-policy %s failed: code=%d body=%s", pol, recPol.Code, recPol.Body.String())
				}
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for assistant telemetry")
}
