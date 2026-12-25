package mcp

import (
	"bufio"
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

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestHelperMCPStdioServer is invoked as a subprocess by stdio transport tests when
// GO_WANT_MCP_HELPER_PROCESS=1 is set in the environment.
func TestHelperMCPStdioServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER_PROCESS") != "1" {
		return
	}

	if os.Getenv("MCP_TEST_CRASH") == "1" {
		_, _ = fmt.Fprintln(os.Stderr, "helper fatal startup error: simulated crash")
		os.Exit(2)
	}

	_, _ = fmt.Fprintln(os.Stderr, "helper stdio mcp server ready")
	toolPrefix := os.Getenv("MCP_TEST_TOOL_PREFIX")

	scanner := bufio.NewReaderSize(os.Stdin, 64*1024)
	enc := json.NewEncoder(os.Stdout)

	for {
		line, err := scanner.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id,omitempty"`
				Method  string          `json:"method"`
				Params  json.RawMessage `json:"params,omitempty"`
			}
			if jerr := json.Unmarshal(line, &req); jerr == nil {
				switch req.Method {
				case "initialize":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"protocolVersion": ProtocolVersion,
							"capabilities":    map[string]any{"tools": map[string]any{}},
							"serverInfo": map[string]any{
								"name":    "helper-stdio-mcp",
								"version": "1.0.0",
							},
						},
					})
				case "notifications/initialized":
					// Notification; no response.
				case "tools/list":
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"tools": []map[string]any{
								{
									"name":        toolPrefix + "echo",
									"description": "Echo input message and working directory",
									"inputSchema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"msg": map[string]any{"type": "string"},
										},
										"required": []string{"msg"},
									},
								},
								{
									"name":        toolPrefix + "get_env",
									"description": "Read an environment variable from the server process",
									"inputSchema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"key": map[string]any{"type": "string"},
										},
									},
								},
								{
									"name":        toolPrefix + "slow_op",
									"description": "Sleep for delay_ms milliseconds before responding",
									"inputSchema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"delay_ms": map[string]any{"type": "integer"},
										},
									},
								},
								{
									"name":        toolPrefix + "fail_tool",
									"description": "Return an MCP tool-level isError result",
								},
							},
						},
					})
				case "tools/call":
					var params struct {
						Name      string         `json:"name"`
						Arguments map[string]any `json:"arguments"`
					}
					_ = json.Unmarshal(req.Params, &params)
					name := strings.TrimPrefix(params.Name, toolPrefix)
					switch name {
					case "echo":
						cwd, _ := os.Getwd()
						msg, _ := params.Arguments["msg"].(string)
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]any{
								"content": []map[string]any{
									{"type": "text", "text": fmt.Sprintf("echo:%s|cwd:%s", msg, cwd)},
								},
							},
						})
					case "get_env":
						key, _ := params.Arguments["key"].(string)
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]any{
								"content": []map[string]any{
									{"type": "text", "text": os.Getenv(key)},
								},
							},
						})
					case "slow_op":
						delayMs := 200
						if v, ok := params.Arguments["delay_ms"].(float64); ok && v > 0 {
							delayMs = int(v)
						}
						time.Sleep(time.Duration(delayMs) * time.Millisecond)
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]any{
								"content": []map[string]any{
									{"type": "text", "text": "slow_done"},
								},
							},
						})
					case "fail_tool":
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]any{
								"isError": true,
								"content": []map[string]any{
									{"type": "text", "text": "simulated tool error"},
								},
							},
						})
					default:
						_ = enc.Encode(map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"error": map[string]any{
								"code":    -32601,
								"message": "unknown tool: " + params.Name,
							},
						})
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				os.Exit(0)
			}
			os.Exit(1)
		}
	}
}

func helperStdioArgs() []string {
	return []string{"-test.run=^TestHelperMCPStdioServer$"}
}

func TestStdioClientEndToEnd(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	workDir := t.TempDir()
	canonWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		canonWorkDir = workDir
	}

	client, err := NewStdioClient(StdioOptions{
		Command: exe,
		Args:    helperStdioArgs(),
		Env: map[string]string{
			"GO_WANT_MCP_HELPER_PROCESS": "1",
			"MCP_CUSTOM_TOKEN":           "owl-token-99",
		},
		WorkDir: canonWorkDir,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	toolDefs, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolDefs) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(toolDefs))
	}

	// Verify echo + working directory.
	out, isErr, err := client.CallTool(ctx, "echo", json.RawMessage(`{"msg":"hello"}`))
	if err != nil || isErr {
		t.Fatalf("CallTool echo failed: out=%q isErr=%v err=%v", out, isErr, err)
	}
	if !strings.Contains(out, "echo:hello|cwd:") || !strings.Contains(out, canonWorkDir) {
		t.Fatalf("unexpected echo output %q (expected cwd %q)", out, canonWorkDir)
	}

	// Verify merged custom environment variable.
	envVal, isErr, err := client.CallTool(ctx, "get_env", json.RawMessage(`{"key":"MCP_CUSTOM_TOKEN"}`))
	if err != nil || isErr || envVal != "owl-token-99" {
		t.Fatalf("CallTool get_env: val=%q isErr=%v err=%v", envVal, isErr, err)
	}

	// Verify MCP tool-level isError handling.
	errText, isErr, err := client.CallTool(ctx, "fail_tool", nil)
	if err != nil || !isErr || !strings.Contains(errText, "simulated tool error") {
		t.Fatalf("CallTool fail_tool: text=%q isErr=%v err=%v", errText, isErr, err)
	}

	// Verify thread-safe concurrent request multiplexing.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("worker-%d", idx)
			res, resErrFlag, callErr := client.CallTool(ctx, "echo", json.RawMessage(fmt.Sprintf(`{"msg":%q}`, msg)))
			if callErr != nil || resErrFlag || !strings.Contains(res, "echo:"+msg) {
				errs <- fmt.Errorf("worker %d unexpected result: res=%q isErr=%v err=%v", idx, res, resErrFlag, callErr)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// Verify context timeout cancellation.
	shortCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	_, _, err = client.CallTool(shortCtx, "slow_op", json.RawMessage(`{"delay_ms":500}`))
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on slow_op, got %v", err)
	}

	// Verify stderr capture.
	if !strings.Contains(client.Stderr(), "helper stdio mcp server ready") {
		t.Fatalf("expected stderr ring capture, got %q", client.Stderr())
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestStdioClientCrashDiagnosticStderr(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}

	client, err := NewStdioClient(StdioOptions{
		Command: exe,
		Args:    helperStdioArgs(),
		Env: map[string]string{
			"GO_WANT_MCP_HELPER_PROCESS": "1",
			"MCP_TEST_CRASH":             "1",
		},
		Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	defer func() { _ = client.Close() }()

	err = client.Initialize(context.Background())
	if err == nil {
		t.Fatal("expected error from crashing subprocess")
	}
	if !strings.Contains(err.Error(), "simulated crash") {
		t.Fatalf("expected stderr diagnostic in error, got: %v", err)
	}
}

func TestHTTPClientStreamableJSONAndSSE(t *testing.T) {
	t.Run("StreamableHTTP_JSON_WithSessionID", func(t *testing.T) {
		var (
			mu              sync.Mutex
			seenSessionIDs  []string
			seenAuthHeaders []string
			sawDelete       bool
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seenAuthHeaders = append(seenAuthHeaders, r.Header.Get("Authorization"))
			if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
				seenSessionIDs = append(seenSessionIDs, sid)
			}
			if r.Method == http.MethodDelete {
				sawDelete = true
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
				return
			}
			mu.Unlock()

			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				w.Header().Set("Mcp-Session-Id", "sess-json-123")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"protocolVersion": ProtocolVersion,
						"serverInfo":      map[string]any{"name": "http-json-srv", "version": "1.0"},
					},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{
								"name":        "ping_http",
								"description": "Ping over HTTP JSON",
								"inputSchema": map[string]any{
									"type":       "object",
									"properties": map[string]any{"who": map[string]any{"type": "string"}},
								},
							},
						},
					},
				})
			case "tools/call":
				var p struct {
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				}
				_ = json.Unmarshal(req.Params, &p)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": fmt.Sprintf("pong:%v", p.Arguments["who"])},
						},
					},
				})
			}
		}))
		defer srv.Close()

		client, err := NewHTTPClient(HTTPOptions{
			URL:       srv.URL,
			Transport: TransportHTTP,
			Headers:   map[string]string{"Authorization": "Bearer test-secret"},
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewHTTPClient: %v", err)
		}

		ctx := context.Background()
		if err := client.Initialize(ctx); err != nil {
			t.Fatalf("Initialize: %v", err)
		}
		if client.SessionID() != "sess-json-123" {
			t.Fatalf("expected Mcp-Session-Id sess-json-123, got %q", client.SessionID())
		}

		defs, err := client.ListTools(ctx)
		if err != nil || len(defs) != 1 || defs[0].Name != "ping_http" {
			t.Fatalf("ListTools unexpected: defs=%+v err=%v", defs, err)
		}

		out, isErr, err := client.CallTool(ctx, "ping_http", json.RawMessage(`{"who":"owl"}`))
		if err != nil || isErr || out != "pong:owl" {
			t.Fatalf("CallTool unexpected: out=%q isErr=%v err=%v", out, isErr, err)
		}

		if err := client.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		mu.Lock()
		defer mu.Unlock()
		if !sawDelete {
			t.Fatal("expected DELETE session teardown request on Close")
		}
		// notifications/initialized + tools/list + tools/call + DELETE = 4 requests with Mcp-Session-Id.
		if len(seenSessionIDs) < 4 {
			t.Fatalf("expected Mcp-Session-Id forwarded on subsequent requests, got %v", seenSessionIDs)
		}
		for _, auth := range seenAuthHeaders {
			if auth != "Bearer test-secret" {
				t.Fatalf("expected Authorization header on every request, got %q", auth)
			}
		}
	})

	t.Run("StreamableHTTP_SSE_ResponseBody", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			if req.Method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}

			w.Header().Set("Content-Type", "text/event-stream")
			if req.Method == "initialize" {
				w.Header().Set("Mcp-Session-Id", "sess-sse-456")
			}

			// Emit a server notification first, then the matching JSON-RPC response frame.
			_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":50}}\n\n")

			var respObj map[string]any
			switch req.Method {
			case "initialize":
				respObj = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"protocolVersion": ProtocolVersion,
						"serverInfo":      map[string]any{"name": "sse-streamable-srv"},
					},
				}
			case "tools/list":
				respObj = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "sse_echo", "description": "SSE stream tool"},
						},
					},
				}
			case "tools/call":
				respObj = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "sse-streamable-ok"},
						},
					},
				}
			}
			raw, _ := json.Marshal(respObj)
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", string(raw))
		}))
		defer srv.Close()

		client, err := NewHTTPClient(HTTPOptions{
			URL:       srv.URL,
			Transport: TransportHTTP,
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewHTTPClient: %v", err)
		}
		defer func() { _ = client.Close() }()

		ctx := context.Background()
		if err := client.Initialize(ctx); err != nil {
			t.Fatalf("Initialize SSE: %v", err)
		}
		if client.SessionID() != "sess-sse-456" {
			t.Fatalf("expected Mcp-Session-Id sess-sse-456, got %q", client.SessionID())
		}

		defs, err := client.ListTools(ctx)
		if err != nil || len(defs) != 1 || defs[0].Name != "sse_echo" {
			t.Fatalf("ListTools SSE failed: defs=%+v err=%v", defs, err)
		}

		out, isErr, err := client.CallTool(ctx, "sse_echo", json.RawMessage(`{}`))
		if err != nil || isErr || out != "sse-streamable-ok" {
			t.Fatalf("CallTool SSE failed: out=%q isErr=%v err=%v", out, isErr, err)
		}
	})

	t.Run("LegacySSE_GetEndpointAndPostMessages", func(t *testing.T) {
		msgCh := make(chan string, 16)
		mux := http.NewServeMux()
		mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "streaming unsupported", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /messages?sid=legacy1\n\n")
			flusher.Flush()

			for {
				select {
				case <-r.Context().Done():
					return
				case data := <-msgCh:
					_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
					flusher.Flush()
				}
			}
		})
		mux.HandleFunc("/messages", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			if req.Method == "notifications/initialized" {
				return
			}
			var resp map[string]any
			switch req.Method {
			case "initialize":
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": "2024-11-05"},
				}
			case "tools/list":
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{{"name": "legacy_ping", "description": "Legacy SSE ping"}},
					},
				}
			case "tools/call":
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "legacy-ok"}},
					},
				}
			}
			raw, _ := json.Marshal(resp)
			msgCh <- string(raw)
		})

		srv := httptest.NewServer(mux)
		defer srv.Close()

		client, err := NewHTTPClient(HTTPOptions{
			URL:       srv.URL + "/sse",
			Transport: TransportSSE,
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewHTTPClient legacy SSE: %v", err)
		}
		defer func() { _ = client.Close() }()

		ctx := context.Background()
		if err := client.Initialize(ctx); err != nil {
			t.Fatalf("Initialize legacy SSE: %v", err)
		}
		defs, err := client.ListTools(ctx)
		if err != nil || len(defs) != 1 || defs[0].Name != "legacy_ping" {
			t.Fatalf("ListTools legacy SSE: defs=%+v err=%v", defs, err)
		}
		out, isErr, err := client.CallTool(ctx, "legacy_ping", nil)
		if err != nil || isErr || out != "legacy-ok" {
			t.Fatalf("CallTool legacy SSE: out=%q isErr=%v err=%v", out, isErr, err)
		}
	})
}

type spyAuditSink struct {
	mu     sync.Mutex
	events []sdk.AuditEvent
}

func (s *spyAuditSink) Record(_ context.Context, evt sdk.AuditEvent) error {
	s.mu.Lock()
	s.events = append(s.events, evt)
	s.mu.Unlock()
	return nil
}

func (s *spyAuditSink) Events() []sdk.AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.AuditEvent, len(s.events))
	copy(out, s.events)
	return out
}

func newTestHTTPMCPServer(t *testing.T, toolName, reply string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": ProtocolVersion},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        toolName,
							"description": "Test tool " + toolName,
							"inputSchema": map[string]any{
								"type":       "object",
								"properties": map[string]any{"q": map[string]any{"type": "string"}},
							},
						},
					},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": reply}},
				},
			})
		}
	}))
}

func schemaNames(schemas []sdk.ToolSchema) map[string]bool {
	m := make(map[string]bool, len(schemas))
	for _, s := range schemas {
		m[s.Name] = true
	}
	return m
}

func TestManagerScopeIsolationAndLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "owl_mcp_test.db")
	db, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	wsMgr := workspace.NewManager(db)
	dirA := t.TempDir()
	dirB := t.TempDir()
	wsA, err := wsMgr.Create(ctx, "Workspace A", "First project", []string{dirA})
	if err != nil {
		t.Fatalf("create wsA: %v", err)
	}
	wsB, err := wsMgr.Create(ctx, "Workspace B", "Second project", []string{dirB})
	if err != nil {
		t.Fatalf("create wsB: %v", err)
	}

	toolReg := tools.NewRegistry()
	if err := toolReg.AttachDB(ctx, db); err != nil {
		t.Fatalf("toolReg.AttachDB: %v", err)
	}
	auditSpy := &spyAuditSink{}

	mgr := NewManager(db, wsMgr, toolReg, auditSpy)
	defer func() { _ = mgr.Close() }()

	// Launch real HTTP MCP servers for Global + Workspace B (.owl/mcp.json).
	globalChatSrv := newTestHTTPMCPServer(t, "web_fetch", "fetched-global-chat")
	defer globalChatSrv.Close()

	globalTaskOnlySrv := newTestHTTPMCPServer(t, "global_ops", "global-task-only")
	defer globalTaskOnlySrv.Close()

	wsBDotOwlSrv := newTestHTTPMCPServer(t, "wsb_query", "wsb-dotowl-reply")
	defer wsBDotOwlSrv.Close()

	// Write <dirB>/.owl/mcp.json for read-only workspace discovery.
	dotOwlDir := filepath.Join(dirB, ".owl")
	if err := os.MkdirAll(dotOwlDir, 0o755); err != nil {
		t.Fatalf("mkdir .owl: %v", err)
	}
	dotOwlJSON := fmt.Sprintf(`{
		"mcpServers": {
			"Project B Feed": {
				"url": %q,
				"description": "Discovered from .owl/mcp.json"
			}
		}
	}`, wsBDotOwlSrv.URL)
	if err := os.WriteFile(filepath.Join(dotOwlDir, "mcp.json"), []byte(dotOwlJSON), 0o644); err != nil {
		t.Fatalf("write .owl/mcp.json: %v", err)
	}

	// Create Global server G1 (AllowedInChat=true, RiskL1Auto).
	g1, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:         ScopeGlobal,
		Name:          "Global Fetch",
		Description:   "Chat-safe global server",
		Transport:     TransportHTTP,
		URL:           globalChatSrv.URL,
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("CreateServer g1: %v", err)
	}

	// Create Global server G2 (AllowedInChat=false, RiskL2Session).
	g2, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:         ScopeGlobal,
		Name:          "Global Ops",
		Transport:     TransportHTTP,
		URL:           globalTaskOnlySrv.URL,
		RiskLevel:     sdk.RiskL2Session,
		AllowedInChat: false,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("CreateServer g2: %v", err)
	}

	// Create Workspace A server WA using real StdioClient helper subprocess (RiskL3Always).
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	wa, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:       ScopeWorkspace,
		WorkspaceID: wsA.ID,
		Name:        "Repo A Stdio",
		Transport:   TransportStdio,
		Command:     exe,
		Args:        helperStdioArgs(),
		Env:         map[string]string{"GO_WANT_MCP_HELPER_PROCESS": "1"},
		RiskLevel:   sdk.RiskL3Always,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateServer wa: %v", err)
	}

	// Verify ListServers discovers .owl/mcp.json in Workspace B.
	wsBServers, err := mgr.ListServers(ctx, ScopeWorkspace, wsB.ID)
	if err != nil {
		t.Fatalf("ListServers wsB: %v", err)
	}
	if len(wsBServers) != 1 || wsBServers[0].SourceKind != SourceKindWorkspaceDotOwl || wsBServers[0].Name != "Project B Feed" {
		t.Fatalf("expected 1 .owl/mcp.json server in wsB, got %+v", wsBServers)
	}
	wbID := wsBServers[0].ID

	// Connect all 4 servers.
	if v, err := mgr.ConnectServer(ctx, g1.ID); err != nil || v.Status != StatusConnected || v.ToolCount != 1 {
		t.Fatalf("ConnectServer g1: view=%+v err=%v", v, err)
	}
	if v, err := mgr.ConnectServer(ctx, g2.ID); err != nil || v.Status != StatusConnected || v.ToolCount != 1 {
		t.Fatalf("ConnectServer g2: view=%+v err=%v", v, err)
	}
	if v, err := mgr.ConnectServer(ctx, wa.ID); err != nil || v.Status != StatusConnected || v.ToolCount != 4 {
		t.Fatalf("ConnectServer wa: view=%+v err=%v", v, err)
	}
	if v, err := mgr.ConnectServer(ctx, wbID); err != nil || v.Status != StatusConnected || v.ToolCount != 1 {
		t.Fatalf("ConnectServer wb (.owl/mcp.json): view=%+v err=%v", v, err)
	}

	// ---- Strict Global vs Workspace Scope Isolation in tools.Registry ----
	chatTools := schemaNames(toolReg.SchemasForSession(sdk.SessionModeChat, ""))
	if !chatTools["mcp__global_fetch__web_fetch"] {
		t.Fatalf("expected g1 tool in Chat mode, got %v", chatTools)
	}
	if chatTools["mcp__global_ops__global_ops"] || chatTools["mcp__repo_a_stdio__echo"] || chatTools["mcp__project_b_feed__wsb_query"] {
		t.Fatalf("unexpected non-chat or workspace tool leaked into Chat mode: %v", chatTools)
	}

	wsATools := schemaNames(toolReg.SchemasForSession(sdk.SessionModeTask, wsA.ID))
	if !wsATools["mcp__global_fetch__web_fetch"] || !wsATools["mcp__global_ops__global_ops"] || !wsATools["mcp__repo_a_stdio__echo"] {
		t.Fatalf("expected global + wsA tools in wsA Task session, got %v", wsATools)
	}
	if wsATools["mcp__project_b_feed__wsb_query"] {
		t.Fatalf("CRITICAL: wsB MCP tool leaked into wsA session: %v", wsATools)
	}

	wsBTools := schemaNames(toolReg.SchemasForSession(sdk.SessionModeTask, wsB.ID))
	if !wsBTools["mcp__global_fetch__web_fetch"] || !wsBTools["mcp__global_ops__global_ops"] || !wsBTools["mcp__project_b_feed__wsb_query"] {
		t.Fatalf("expected global + wsB tools in wsB Task session, got %v", wsBTools)
	}
	if wsBTools["mcp__repo_a_stdio__echo"] {
		t.Fatalf("CRITICAL: wsA MCP tool leaked into wsB session: %v", wsBTools)
	}

	// ---- ActiveServersForSession ----
	chatActive := mgr.ActiveServersForSession(ctx, sdk.SessionModeChat, nil)
	if len(chatActive) != 1 || chatActive[0].ID != g1.ID {
		t.Fatalf("expected only g1 active in Chat, got %+v", chatActive)
	}
	wsAActive := mgr.ActiveServersForSession(ctx, sdk.SessionModeTask, wsA)
	if len(wsAActive) != 3 {
		t.Fatalf("expected 3 active servers in wsA (g1, g2, wa), got %d: %+v", len(wsAActive), wsAActive)
	}
	wsBActive := mgr.ActiveServersForSession(ctx, sdk.SessionModeTask, wsB)
	if len(wsBActive) != 3 {
		t.Fatalf("expected 3 active servers in wsB (g1, g2, wb), got %d: %+v", len(wsBActive), wsBActive)
	}

	// ---- EvaluateRisk, Execute, Audit Logging & Workspace Working Directory ----
	waEchoTool, ok := toolReg.GetForSession("mcp__repo_a_stdio__echo", sdk.SessionModeTask, wsA.ID)
	if !ok {
		t.Fatal("expected mcp__repo_a_stdio__echo to be retrievable in wsA session")
	}
	risk, summaryRaw, err := waEchoTool.EvaluateRisk(ctx, sdk.ToolExecContext{SessionID: "sess-1", Mode: sdk.SessionModeTask, Workspace: wsA}, json.RawMessage(`{"msg":"scoped"}`))
	if err != nil {
		t.Fatalf("EvaluateRisk: %v", err)
	}
	if risk != sdk.RiskL3Always {
		t.Fatalf("expected RiskL3Always, got %q", risk)
	}
	var summaryMap map[string]any
	if err := json.Unmarshal(summaryRaw, &summaryMap); err != nil {
		t.Fatalf("unmarshal risk summary: %v", err)
	}
	if summaryMap["server_name"] != "Repo A Stdio" || summaryMap["tool_name"] != "echo" {
		t.Fatalf("unexpected risk summary: %v", summaryMap)
	}

	execRes, err := waEchoTool.Execute(ctx, sdk.ToolExecContext{
		SessionID:     "sess-1",
		SourceChannel: "channel:desktop",
		Mode:          sdk.SessionModeTask,
		Workspace:     wsA,
	}, json.RawMessage(`{"msg":"scoped"}`))
	if err != nil || execRes.IsError {
		t.Fatalf("Execute wa echo failed: res=%+v err=%v", execRes, err)
	}
	canonDirA, _ := filepath.EvalSymlinks(dirA)
	if !strings.Contains(execRes.Content, "echo:scoped") || !strings.Contains(execRes.Content, canonDirA) {
		t.Fatalf("expected workspace A cwd %q in echo output, got %q", canonDirA, execRes.Content)
	}

	auditEvents := auditSpy.Events()
	if len(auditEvents) != 1 {
		t.Fatalf("expected 1 audit event, got %d", len(auditEvents))
	}
	if auditEvents[0].Source != "mcp:"+wa.ID || !strings.Contains(string(auditEvents[0].PayloadSummary), `"source_type":"mcp"`) || !strings.Contains(string(auditEvents[0].PayloadSummary), wa.ID) {
		t.Fatalf("unexpected audit event: %+v payload=%s", auditEvents[0], string(auditEvents[0].PayloadSummary))
	}

	// ---- TestServer (ephemeral, no DB or toolReg mutation) ----
	ephemeralSrv := newTestHTTPMCPServer(t, "probe_only", "ok")
	defer ephemeralSrv.Close()
	testView, err := mgr.TestServer(ctx, ServerConfig{
		Name:      "Ephemeral Probe",
		Transport: TransportHTTP,
		URL:       ephemeralSrv.URL,
	})
	if err != nil || testView.Status != StatusConnected || testView.ToolCount != 1 {
		t.Fatalf("TestServer failed: view=%+v err=%v", testView, err)
	}
	if _, exists := toolReg.Get("mcp__ephemeral_probe__probe_only"); exists {
		t.Fatal("TestServer must not register tools into tools.Registry")
	}

	// ---- Tool Rollback on Disconnect / SetServerEnabled(false) / Delete ----
	if err := mgr.DisconnectServer(wa.ID); err != nil {
		t.Fatalf("DisconnectServer wa: %v", err)
	}
	if _, exists := toolReg.Get("mcp__repo_a_stdio__echo"); exists {
		t.Fatal("expected wa tools to be disposed on DisconnectServer")
	}

	if _, err := mgr.SetServerEnabled(ctx, g2.ID, false); err != nil {
		t.Fatalf("SetServerEnabled false: %v", err)
	}
	if _, exists := toolReg.Get("mcp__global_ops__global_ops"); exists {
		t.Fatal("expected g2 tools to be disposed when disabled")
	}

	// Update g1 name and verify old tool name rolls back and new tool name is registered.
	g1Updated, err := mgr.UpdateServer(ctx, ServerConfig{
		ID:            g1.ID,
		Scope:         ScopeGlobal,
		Name:          "Global Fetch Renamed",
		Transport:     TransportHTTP,
		URL:           globalChatSrv.URL,
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       true,
	})
	if err != nil || g1Updated.Status != StatusConnected {
		t.Fatalf("UpdateServer g1: view=%+v err=%v", g1Updated, err)
	}
	if _, exists := toolReg.Get("mcp__global_fetch__web_fetch"); exists {
		t.Fatal("expected old canonical tool name to be disposed after UpdateServer")
	}
	if _, exists := toolReg.Get("mcp__global_fetch_renamed__web_fetch"); !exists {
		t.Fatal("expected renamed canonical tool to be registered after UpdateServer")
	}

	// Delete g1 and verify rollback + persistence removal.
	if err := mgr.DeleteServer(ctx, g1.ID); err != nil {
		t.Fatalf("DeleteServer g1: %v", err)
	}
	if _, exists := toolReg.Get("mcp__global_fetch_renamed__web_fetch"); exists {
		t.Fatal("expected deleted server tools to be disposed")
	}

	// Verify SQLite persistence across Manager restart + StartAll non-blocking failure handling.
	broken, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:     ScopeGlobal,
		Name:      "Broken Endpoint",
		Transport: TransportHTTP,
		URL:       "http://127.0.0.1:1/unreachable",
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("CreateServer broken: %v", err)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("mgr.Close: %v", err)
	}
	if _, exists := toolReg.Get("mcp__project_b_feed__wsb_query"); exists {
		t.Fatal("expected Close() to dispose all remaining MCP tools")
	}

	mgr2 := NewManager(db, wsMgr, toolReg, auditSpy)
	defer func() { _ = mgr2.Close() }()

	persisted, err := mgr2.ListServers(ctx, "", "")
	if err != nil {
		t.Fatalf("mgr2.ListServers: %v", err)
	}
	// Remaining servers: g2 (disabled), wa (enabled), broken (enabled), wb (.owl/mcp.json enabled) = 4.
	if len(persisted) != 4 {
		t.Fatalf("expected 4 persisted+discovered servers after restart, got %d: %+v", len(persisted), persisted)
	}

	start := time.Now()
	mgr2.StartAll(ctx)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("StartAll should return asynchronously without blocking, took %v", elapsed)
	}

	// Poll briefly for async StartAll to connect wa and mark broken as error.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		waView, _ := mgr2.GetServer(ctx, wa.ID)
		brokenView, _ := mgr2.GetServer(ctx, broken.ID)
		if waView != nil && waView.Status == StatusConnected && brokenView != nil && brokenView.Status == StatusError {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	waView, err := mgr2.GetServer(ctx, wa.ID)
	if err != nil || waView.Status != StatusConnected {
		t.Fatalf("expected StartAll to connect wa, got view=%+v err=%v", waView, err)
	}
	brokenView, err := mgr2.GetServer(ctx, broken.ID)
	if err != nil || brokenView.Status != StatusError || brokenView.LastError == "" {
		t.Fatalf("expected StartAll to gracefully mark broken server as error, got view=%+v err=%v", brokenView, err)
	}
}

func TestManagerSameNameServerAcrossWorkspacesNoCollision(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "collision_test.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	wsMgr := workspace.NewManager(db)
	wsA, err := wsMgr.Create(ctx, "Alpha", "", []string{t.TempDir()})
	if err != nil {
		t.Fatalf("create wsA: %v", err)
	}
	wsB, err := wsMgr.Create(ctx, "Beta", "", []string{t.TempDir()})
	if err != nil {
		t.Fatalf("create wsB: %v", err)
	}

	toolReg := tools.NewRegistry()
	mgr := NewManager(db, wsMgr, toolReg, nil)
	defer func() { _ = mgr.Close() }()

	srvA := newTestHTTPMCPServer(t, "list_issues", "alpha-issues")
	defer srvA.Close()
	srvB := newTestHTTPMCPServer(t, "list_issues", "beta-issues")
	defer srvB.Close()

	// Both workspaces register a server with identical name "github" and identical tool "list_issues".
	cfgA, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:       ScopeWorkspace,
		WorkspaceID: wsA.ID,
		Name:        "github",
		Transport:   TransportHTTP,
		URL:         srvA.URL,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateServer A: %v", err)
	}
	cfgB, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:       ScopeWorkspace,
		WorkspaceID: wsB.ID,
		Name:        "github",
		Transport:   TransportHTTP,
		URL:         srvB.URL,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateServer B: %v", err)
	}

	// Workspace scope without WorkspaceID must fail validation.
	if _, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:     ScopeWorkspace,
		Name:      "invalid",
		Transport: TransportHTTP,
		URL:       srvA.URL,
	}); err == nil {
		t.Fatal("expected validation error for workspace scope with empty workspace_id")
	}

	vA, err := mgr.ConnectServer(ctx, cfgA.ID)
	if err != nil || vA.ToolCount != 1 {
		t.Fatalf("ConnectServer A: view=%+v err=%v", vA, err)
	}
	vB, err := mgr.ConnectServer(ctx, cfgB.ID)
	if err != nil || vB.ToolCount != 1 {
		t.Fatalf("ConnectServer B: view=%+v err=%v", vB, err)
	}

	// Verify wsA sees ONLY Alpha's tool and wsB sees ONLY Beta's tool, and Chat sees NEITHER.
	chatSchemas := toolReg.SchemasForSession(sdk.SessionModeChat, "")
	if len(chatSchemas) != 0 {
		t.Fatalf("expected 0 tools in Chat, got %+v", chatSchemas)
	}

	schemasA := toolReg.SchemasForSession(sdk.SessionModeTask, wsA.ID)
	schemasB := toolReg.SchemasForSession(sdk.SessionModeTask, wsB.ID)
	if len(schemasA) != 1 || len(schemasB) != 1 {
		t.Fatalf("expected 1 isolated tool per workspace, got A=%d B=%d", len(schemasA), len(schemasB))
	}

	toolA, ok := toolReg.GetForSession(schemasA[0].Name, sdk.SessionModeTask, wsA.ID)
	if !ok {
		t.Fatal("expected toolA retrievable in wsA")
	}
	resA, err := toolA.Execute(ctx, sdk.ToolExecContext{Mode: sdk.SessionModeTask, Workspace: wsA}, json.RawMessage(`{}`))
	if err != nil || resA.Content != "alpha-issues" {
		t.Fatalf("expected alpha-issues from wsA, got res=%+v err=%v", resA, err)
	}

	toolB, ok := toolReg.GetForSession(schemasB[0].Name, sdk.SessionModeTask, wsB.ID)
	if !ok {
		t.Fatal("expected toolB retrievable in wsB")
	}
	resB, err := toolB.Execute(ctx, sdk.ToolExecContext{Mode: sdk.SessionModeTask, Workspace: wsB}, json.RawMessage(`{}`))
	if err != nil || resB.Content != "beta-issues" {
		t.Fatalf("expected beta-issues from wsB, got res=%+v err=%v", resB, err)
	}
}

func TestProbeEnvironment(t *testing.T) {
	statuses := ProbeEnvironment(context.Background())
	expected := []string{"node", "npm", "npx", "python3", "uv", "uvx", "git", "docker"}
	if len(statuses) != len(expected) {
		t.Fatalf("expected %d probed binaries, got %d", len(expected), len(statuses))
	}
	for i, name := range expected {
		st := statuses[i]
		if st.Name != name {
			t.Fatalf("index %d: expected %q, got %q", i, name, st.Name)
		}
		if st.Available {
			if st.Path == "" {
				t.Fatalf("binary %q marked available with empty Path", name)
			}
		} else {
			if st.InstallHint == "" {
				t.Fatalf("missing binary %q should include a helpful InstallHint", name)
			}
		}
	}
}

func TestConnectDisabledServerDoesNotInjectTools(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	toolReg := tools.NewRegistry()
	mgr := NewManager(db, nil, toolReg, nil)
	defer func() { _ = mgr.Close() }()

	srv := newTestHTTPMCPServer(t, "secret_tool", "ok")
	defer srv.Close()

	created, err := mgr.CreateServer(ctx, ServerConfig{
		Scope:         ScopeGlobal,
		Name:          "disabled-srv",
		Transport:     TransportHTTP,
		URL:           srv.URL,
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	// Attempting to Connect/Reconnect while disabled must fail and inject 0 tools.
	view, err := mgr.ConnectServer(ctx, created.ID)
	if err == nil {
		t.Fatalf("expected error connecting disabled server, got view=%+v", view)
	}
	if schemas := toolReg.SchemasForSession(sdk.SessionModeChat, ""); len(schemas) != 0 {
		t.Fatalf("expected 0 tools registered for disabled server, got %+v", schemas)
	}

	// Enabling the server connects and injects its tool.
	enabledView, err := mgr.SetServerEnabled(ctx, created.ID, true)
	if err != nil || enabledView.Status != StatusConnected || enabledView.ToolCount != 1 {
		t.Fatalf("SetServerEnabled(true): view=%+v err=%v", enabledView, err)
	}
	if schemas := toolReg.SchemasForSession(sdk.SessionModeChat, ""); len(schemas) != 1 {
		t.Fatalf("expected 1 tool registered after enabling, got %+v", schemas)
	}

	// Disabling removes the tool immediately, and calling ConnectServer again still keeps 0 tools.
	if _, err := mgr.SetServerEnabled(ctx, created.ID, false); err != nil {
		t.Fatalf("SetServerEnabled(false): %v", err)
	}
	if _, err := mgr.ConnectServer(ctx, created.ID); err == nil {
		t.Fatal("expected error connecting after disabling")
	}
	if schemas := toolReg.SchemasForSession(sdk.SessionModeChat, ""); len(schemas) != 0 {
		t.Fatalf("expected 0 tools after disabling, got %+v", schemas)
	}
}
