package acp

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
	"testing"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

// TestHelperProcess runs a pure-Go Mock ACP stdio server when invoked with GO_WANT_MOCK_ACP=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MOCK_ACP") != "1" {
		return
	}
	runMockACPServer()
	os.Exit(0)
}

func runMockACPServer() {
	supportsMultiRoot := os.Getenv("MOCK_ACP_MULTI_ROOT") != "0"
	mode := os.Getenv("MOCK_ACP_MODE") // "normal" | "permission_write" | "permission_read" | "permission_readonly" | "slow_cancel" | "inspect_prompt" | "config_options_only" | "strict_mcp"
	targetFile := os.Getenv("MOCK_ACP_TARGET_FILE")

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

	var (
		stateMu          sync.Mutex
		lastAdditional   []string
		currentModel     = "mock-model-v1"
		cancelled        = make(chan struct{}, 1)
		permRespCh       = make(chan rpcEnvelope, 1)
		startupArgs      = os.Args
	)

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 16*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}

		// Response to a server->client request (e.g. session/request_permission).
		if env.Method == "" && len(env.ID) > 0 {
			select {
			case permRespCh <- env:
			default:
			}
			continue
		}

		switch env.Method {
		case MethodInitialize:
			caps := map[string]any{
				"loadSession": true,
				"mcpCapabilities": map[string]any{
					"http": true,
					"sse":  mode != "strict_mcp",
				},
				"promptCapabilities": map[string]any{
					"image": true,
				},
			}
			if os.Getenv("MOCK_ACP_FORK") == "1" {
				caps["sessionCapabilities"] = map[string]any{
					"fork": map[string]any{},
				}
			}
			if supportsMultiRoot {
				caps["additionalDirectories"] = true
			}
			capsRaw, _ := json.Marshal(caps)
			resRaw, _ := json.Marshal(initializeResult{
				ProtocolVersion: ProtocolVersion,
				AgentInfo: implementationInfo{
					Name:    "mock-acp-agent",
					Version: "1.0.0",
				},
				AgentCapabilities: capsRaw,
			})
			writeJSON(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Result:  resRaw,
			})

		case MethodSessionFork:
			var p sessionForkParams
			_ = json.Unmarshal(env.Params, &p)
			if os.Getenv("MOCK_ACP_FORK") != "1" {
				writeJSON(rpcEnvelope{
					JSONRPC: "2.0",
					ID:      env.ID,
					Error:   &rpcError{Code: -32601, Message: "session/fork not supported"},
				})
				continue
			}
			forkedID := "forked-from-" + p.SessionID
			if os.Getenv("MOCK_ACP_FORK_COLLIDE") == "1" {
				forkedID = p.SessionID
			}
			resRaw, _ := json.Marshal(sessionNewResult{
				SessionID: forkedID,
				Models: &sessionModelsState{
					CurrentModelID: currentModel,
					AvailableModels: []sessionModelInfo{
						{ModelID: "mock-model-v1"},
						{ModelID: "mock-model-v2"},
					},
				},
			})
			writeJSON(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Result:  resRaw,
			})

		case MethodSessionNew, MethodSessionLoad, MethodSessionResume:
			if mode == "strict_mcp" {
				var raw struct {
					MCPServers []map[string]any `json:"mcpServers"`
				}
				_ = json.Unmarshal(env.Params, &raw)
				for i, srv := range raw.MCPServers {
					typ, hasType := srv["type"].(string)
					if hasType {
						if typ == "sse" {
							writeJSON(rpcEnvelope{
								JSONRPC: "2.0",
								ID:      env.ID,
								Error:   &rpcError{Code: -32602, Message: "Invalid params", Data: json.RawMessage(`{"mcpServers":"sse unsupported"}`)},
							})
							continue
						}
						if typ == "http" {
							if _, ok := srv["headers"].([]any); !ok {
								writeJSON(rpcEnvelope{
									JSONRPC: "2.0",
									ID:      env.ID,
									Error:   &rpcError{Code: -32602, Message: "Invalid params", Data: json.RawMessage(fmt.Sprintf(`{"mcpServers":{"%d":{"headers":"expected array"}}}`, i))},
								})
								continue
							}
						}
					} else {
						if _, ok := srv["args"].([]any); !ok {
							writeJSON(rpcEnvelope{
								JSONRPC: "2.0",
								ID:      env.ID,
								Error:   &rpcError{Code: -32602, Message: "Invalid params", Data: json.RawMessage(`{"args":"expected array"}`)},
							})
							continue
						}
						if _, ok := srv["env"].([]any); !ok {
							writeJSON(rpcEnvelope{
								JSONRPC: "2.0",
								ID:      env.ID,
								Error:   &rpcError{Code: -32602, Message: "Invalid params", Data: json.RawMessage(`{"env":"expected array"}`)},
							})
							continue
						}
					}
				}
			}

			var p sessionLoadParams
			_ = json.Unmarshal(env.Params, &p)
			stateMu.Lock()
			lastAdditional = append([]string(nil), p.AdditionalDirectories...)
			stateMu.Unlock()
			sid := p.SessionID
			if sid == "" {
				sid = "ext-sess-001"
			}
			var res sessionNewResult
			if mode == "config_options_only" {
				stateMu.Lock()
				currentModel = "opus"
				stateMu.Unlock()
				res = sessionNewResult{
					SessionID: sid,
					ConfigOptions: []sessionConfigOption{
						{
							ID:           "model",
							Name:         "Model",
							Category:     "model",
							Type:         "select",
							CurrentValue: "opus",
							Options: []sessionConfigSelectOption{
								{Value: "default", Name: "Default"},
								{Value: "opus", Name: "Opus"},
								{Value: "sonnet", Name: "Sonnet"},
								{Value: "haiku", Name: "Haiku"},
							},
						},
					},
				}
			} else {
				res = sessionNewResult{
					SessionID: sid,
					Models: &sessionModelsState{
						CurrentModelID: "mock-model-v1",
						AvailableModels: []sessionModelInfo{
							{ModelID: "mock-model-v1"},
							{ModelID: "mock-model-v2"},
						},
					},
				}
			}
			resRaw, _ := json.Marshal(res)
			writeJSON(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Result:  resRaw,
			})
			if mode == "streaming_tools_and_cmds" {
				updRaw, _ := json.Marshal(map[string]any{
					"sessionUpdate": "available_commands_update",
					"availableCommands": []map[string]any{
						{"name": "compact", "description": "Compact agent context", "input": map[string]any{"hint": "[focus]"}},
						{"name": "code-review", "description": "Review current git diff"},
						{"name": "usage", "description": "Show token usage"},
					},
				})
				paramsRaw, _ := json.Marshal(sessionUpdateParams{SessionID: sid, Update: updRaw})
				writeJSON(rpcEnvelope{JSONRPC: "2.0", Method: MethodSessionUpdate, Params: paramsRaw})
			}

		case MethodSessionSetConfigOption:
			var p sessionSetConfigOptionParams
			_ = json.Unmarshal(env.Params, &p)
			stateMu.Lock()
			if p.ConfigID == "model" && strings.TrimSpace(p.Value) != "" {
				currentModel = strings.TrimSpace(p.Value)
			}
			m := currentModel
			stateMu.Unlock()
			resRaw, _ := json.Marshal(sessionSetConfigOptionResult{
				ConfigOptions: []sessionConfigOption{
					{ID: "model", Category: "model", Type: "select", CurrentValue: m},
				},
			})
			writeJSON(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Result:  resRaw,
			})

		case MethodSessionSetModel:
			if mode == "config_options_only" {
				writeJSON(rpcEnvelope{
					JSONRPC: "2.0",
					ID:      env.ID,
					Error:   &rpcError{Code: -32601, Message: "Method not found: session/set_model"},
				})
				continue
			}
			var p sessionSetModelParams
			_ = json.Unmarshal(env.Params, &p)
			stateMu.Lock()
			if strings.TrimSpace(p.ModelID) != "" {
				currentModel = strings.TrimSpace(p.ModelID)
			}
			stateMu.Unlock()
			writeJSON(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Result:  json.RawMessage(`{}`),
			})

		case MethodSessionCancel:
			select {
			case cancelled <- struct{}{}:
			default:
			}

		case MethodSessionPrompt:
			promptID := env.ID
			var p sessionPromptParams
			_ = json.Unmarshal(env.Params, &p)

			go func() {
				sendUpdate := func(update map[string]any) {
					updRaw, _ := json.Marshal(update)
					paramsRaw, _ := json.Marshal(sessionUpdateParams{
						SessionID: p.SessionID,
						Update:    updRaw,
					})
					writeJSON(rpcEnvelope{
						JSONRPC: "2.0",
						Method:  MethodSessionUpdate,
						Params:  paramsRaw,
					})
				}

				if mode == "streaming_tools_and_cmds" {
					// 1. Initial placeholder tool_call (like Claude Code streaming Bash before args finish)
					sendUpdate(map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-stream-1",
						"title":         "Terminal",
						"kind":          "execute",
						"status":        "pending",
						"rawInput":      map[string]any{},
					})
					// 2. Intermediate in_progress update fills in real command input and streaming stdout (like Claude + Codex)
					sendUpdate(map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-stream-1",
						"title":         "Bash",
						"kind":          "execute",
						"status":        "in_progress",
						"rawInput":      map[string]any{"command": "date '+%Y-%m-%d'"},
						"content":       []map[string]any{{"type": "text", "text": "2026-12-23 CST"}},
					})
					// 3. Terminal completed update with empty content (must preserve accumulated stdout, not fallback to "completed")
					sendUpdate(map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-stream-1",
						"status":        "completed",
					})
					// 4. Usage update carrying ACP context window size/used + prompt cache metrics
					sendUpdate(map[string]any{
						"sessionUpdate":    "usage_update",
						"used":             15000,
						"size":             1000000,
						"inputTokens":      13800,
						"cachedReadTokens": 13500,
						"outputTokens":     93,
					})
					sendUpdate(map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "Done"},
					})
					resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "end_turn"})
					writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
					return
				}

				if mode == "inspect_prompt" || mode == "config_options_only" {
					stateMu.Lock()
					m := currentModel
					stateMu.Unlock()
					var textParts []string
					var imgParts []string
					for _, blk := range p.Prompt {
						switch blk.Type {
						case "text":
							textParts = append(textParts, blk.Text)
						case "image":
							imgParts = append(imgParts, fmt.Sprintf("%s:%d", blk.MIMEType, len(blk.Data)))
						}
					}
					summary := fmt.Sprintf("model=%s|imgs=%s|text=%s", m, strings.Join(imgParts, ","), strings.Join(textParts, " "))
					sendUpdate(map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": summary},
					})
					resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "end_turn"})
					writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
					return
				}

				if mode == "slow_cancel" {
					sendUpdate(map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "working..."},
					})
					select {
					case <-cancelled:
						resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "cancelled"})
						writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
					case <-time.After(10 * time.Second):
						resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "end_turn"})
						writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
					}
					return
				}

				if mode == "permission_write" || mode == "permission_read" || mode == "permission_readonly" {
					kind := "edit"
					title := "Write file"
					if mode == "permission_read" {
						kind = "read"
						title = "Read file"
					}
					reqParams, _ := json.Marshal(requestPermissionParams{
						SessionID: p.SessionID,
						ToolCall: permissionToolCall{
							ToolCallID: "perm-tc-1",
							Title:      title,
							Kind:       kind,
							RawInput:   json.RawMessage(fmt.Sprintf(`{"path":%q}`, targetFile)),
							Locations:  []toolLocation{{Path: targetFile}},
						},
						Options: []permissionOption{
							{OptionID: "opt-allow-once", Name: "Allow once", Kind: "allow_once"},
							{OptionID: "opt-allow-always", Name: "Allow always", Kind: "allow_always"},
							{OptionID: "opt-reject-once", Name: "Reject", Kind: "reject_once"},
						},
					})
					writeJSON(rpcEnvelope{
						JSONRPC: "2.0",
						ID:      json.RawMessage(`"perm-1"`),
						Method:  MethodSessionRequestPermission,
						Params:  reqParams,
					})

					var permEnv rpcEnvelope
					select {
					case permEnv = <-permRespCh:
					case <-cancelled:
						resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "cancelled"})
						writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
						return
					case <-time.After(5 * time.Second):
						resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "timeout"})
						writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
						return
					}

					var permRes requestPermissionResult
					_ = json.Unmarshal(permEnv.Result, &permRes)
					summary := fmt.Sprintf("perm=%s:%s", permRes.Outcome.Outcome, permRes.Outcome.OptionID)
					sendUpdate(map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": summary},
					})
					resRaw, _ := json.Marshal(sessionPromptResult{StopReason: "end_turn"})
					writeJSON(rpcEnvelope{JSONRPC: "2.0", ID: promptID, Result: resRaw})
					return
				}

				// Standard streaming + observed tool call + plan + multi-root echo.
				sendUpdate(map[string]any{
					"sessionUpdate": "agent_thought_chunk",
					"content":       map[string]any{"type": "text", "text": "Analyzing workspace..."},
				})
				sendUpdate(map[string]any{
					"sessionUpdate": "plan",
					"entries": []map[string]any{
						{"content": "Inspect files", "status": "completed", "priority": "high"},
						{"content": "Summarize findings", "status": "in_progress", "priority": "medium"},
					},
				})
				sendUpdate(map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "obs-tc-1",
					"title":         "read_file",
					"kind":          "read",
					"status":        "in_progress",
					"rawInput":      map[string]any{"path": "README.md"},
				})
				sendUpdate(map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    "obs-tc-1",
					"status":        "completed",
					"content":       []map[string]any{{"type": "text", "text": "README contents"}},
				})

				stateMu.Lock()
				dirs := append([]string(nil), lastAdditional...)
				stateMu.Unlock()

				var extraAddDirs []string
				for i := 0; i+1 < len(startupArgs); i++ {
					if startupArgs[i] == "--add-dir" {
						extraAddDirs = append(extraAddDirs, startupArgs[i+1])
					}
				}

				reply := fmt.Sprintf("ok|dirs=%s|flags=%s", strings.Join(dirs, ","), strings.Join(extraAddDirs, ","))
				sendUpdate(map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": reply},
				})

				resRaw, _ := json.Marshal(sessionPromptResult{
					StopReason: "end_turn",
					Usage: &usageStats{
						InputTokens:      42,
						OutputTokens:     18,
						CachedReadTokens: 10,
					},
				})
				writeJSON(rpcEnvelope{
					JSONRPC: "2.0",
					ID:      promptID,
					Result:  resRaw,
				})
			}()
		}
	}
}

func mockACPConfig(id string, env map[string]string, addDirFlag string) sdk.AgentRuntimeConfig {
	mergedEnv := map[string]string{
		"GO_WANT_MOCK_ACP": "1",
	}
	for k, v := range env {
		mergedEnv[k] = v
	}
	return sdk.AgentRuntimeConfig{
		ID:         id,
		Name:       "Mock ACP",
		Kind:       sdk.RuntimeKindACP,
		Preset:     "custom",
		Command:    os.Args[0],
		Args:       []string{"-test.run=TestHelperProcess", "--"},
		Env:        mergedEnv,
		AddDirFlag: addDirFlag,
		Enabled:    true,
	}
}

type funcApprovalBridge struct {
	fn func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

func (b funcApprovalBridge) RequestApproval(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	return b.fn(ctx, req)
}

func TestACPProbeAndMultiRootPassthrough(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()
	extra := t.TempDir()

	cfg := mockACPConfig("acp-mock", map[string]string{"MOCK_ACP_MULTI_ROOT": "1"}, "")

	probe := Probe(ctx, cfg, "0.5.0-test", nil)
	if !probe.Available {
		t.Fatalf("expected probe available, got error: %s", probe.Error)
	}
	if !probe.Capabilities.SupportsMultiRoot || !probe.Capabilities.SupportsLoadSession || !probe.Capabilities.SupportsMCPServers {
		t.Fatalf("unexpected capabilities: %+v", probe.Capabilities)
	}
	if probe.Capabilities.AgentName != "mock-acp-agent" {
		t.Fatalf("expected agent name mock-acp-agent, got %q", probe.Capabilities.AgentName)
	}

	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	var (
		mu         sync.Mutex
		events     []sdk.RuntimeEvent
		contentBuf strings.Builder
		thoughtBuf strings.Builder
	)
	sink := sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		mu.Lock()
		events = append(events, ev)
		if ev.Kind == sdk.RuntimeEventContentDelta {
			contentBuf.WriteString(ev.Delta)
		}
		if ev.Kind == sdk.RuntimeEventThinkingDelta {
			thoughtBuf.WriteString(ev.Delta)
		}
		mu.Unlock()
		return nil
	})

	res, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID: "owl-sess-1",
		RunID:     "run-1",
		Prompt:    "hello",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID: "owl-sess-1",
			PrimaryCWD:   primary,
			AdditionalDirs: []sdk.WorkspaceRoot{
				{Path: extra, ReadOnly: false},
			},
		},
	}, sink)
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if res.ExternalSessionID != "ext-sess-001" {
		t.Fatalf("expected ext-sess-001, got %q", res.ExternalSessionID)
	}
	if res.PromptTokens != 42 || res.OutputTokens != 18 || res.CachedPromptTokens != 10 {
		t.Fatalf("unexpected usage: %+v", res)
	}
	if !strings.Contains(contentBuf.String(), "dirs="+extra) {
		t.Fatalf("expected additionalDirectories passthrough of %q, got %q", extra, contentBuf.String())
	}
	if thoughtBuf.String() != "Analyzing workspace..." {
		t.Fatalf("expected thought delta, got %q", thoughtBuf.String())
	}

	var sawObsCall, sawObsResult, sawPlan bool
	for _, ev := range events {
		switch ev.Kind {
		case sdk.RuntimeEventObservedToolCall:
			sawObsCall = ev.Observed && ev.ToolCallID == "obs-tc-1" && ev.ToolName == "read_file"
		case sdk.RuntimeEventObservedToolResult:
			sawObsResult = ev.Observed && ev.ToolCallID == "obs-tc-1" && ev.Content == "README contents"
		case sdk.RuntimeEventPlanUpdate:
			sawPlan = len(ev.Plan) == 2
		}
	}
	if !sawObsCall || !sawObsResult || !sawPlan {
		t.Fatalf("missing observed events: call=%v result=%v plan=%v", sawObsCall, sawObsResult, sawPlan)
	}
}

func TestACPMultiRootDegradationAndAddDirFlag(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()
	extra := t.TempDir()

	// Case 1: Legacy adapter WITHOUT add_dir_flag -> emits degraded warning notice.
	cfgNoFlag := mockACPConfig("acp-legacy-noflag", map[string]string{"MOCK_ACP_MULTI_ROOT": "0"}, "")
	rtNoFlag := New(Options{Config: cfgNoFlag})
	defer rtNoFlag.Shutdown(ctx)

	var notices []sdk.RuntimeEvent
	_, err := rtNoFlag.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID: "s-noflag",
		RunID:     "r-1",
		Prompt:    "check",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID:   "s-noflag",
			PrimaryCWD:     primary,
			AdditionalDirs: []sdk.WorkspaceRoot{{Path: extra, ReadOnly: false}},
		},
	}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		if ev.Kind == sdk.RuntimeEventNotice {
			notices = append(notices, ev)
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("RunTurn legacy noflag: %v", err)
	}
	if len(notices) != 1 || notices[0].Level != "warn" {
		t.Fatalf("expected 1 warning notice for degraded multi-root, got %+v", notices)
	}

	// Case 2: Legacy adapter WITH add_dir_flag="--add-dir" -> restarts with --add-dir flag, no warning notice.
	cfgWithFlag := mockACPConfig("acp-legacy-flag", map[string]string{"MOCK_ACP_MULTI_ROOT": "0"}, "--add-dir")
	rtWithFlag := New(Options{Config: cfgWithFlag})
	defer rtWithFlag.Shutdown(ctx)

	var out strings.Builder
	var flagNotices int
	_, err = rtWithFlag.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID: "s-flag",
		RunID:     "r-2",
		Prompt:    "check",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID:   "s-flag",
			PrimaryCWD:     primary,
			AdditionalDirs: []sdk.WorkspaceRoot{{Path: extra, ReadOnly: false}},
		},
	}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		if ev.Kind == sdk.RuntimeEventContentDelta {
			out.WriteString(ev.Delta)
		}
		if ev.Kind == sdk.RuntimeEventNotice {
			flagNotices++
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("RunTurn legacy with flag: %v", err)
	}
	if flagNotices != 0 {
		t.Fatalf("expected no degraded notice when add_dir_flag succeeded, got %d", flagNotices)
	}
	if !strings.Contains(out.String(), "flags="+extra) {
		t.Fatalf("expected --add-dir %s in subprocess args, got %q", extra, out.String())
	}
}

func TestACPPermissionBridgePoliciesAndReadOnlyGuard(t *testing.T) {
	ctx := context.Background()
	rwDir := t.TempDir()
	roDir := t.TempDir()
	rwFile := filepath.Join(rwDir, "main.go")
	roFile := filepath.Join(roDir, "locked.go")

	// 1. allow_all on writable path -> auto allow without calling ApprovalBridge.
	t.Run("allow_all_writable", func(t *testing.T) {
		bridgeCalled := false
		cfg := mockACPConfig("acp-perm-1", map[string]string{
			"MOCK_ACP_MODE":        "permission_write",
			"MOCK_ACP_TARGET_FILE": rwFile,
		}, "")
		rt := New(Options{
			Config: cfg,
			ApprovalBridge: funcApprovalBridge{fn: func(_ context.Context, _ ApprovalRequest) (ApprovalDecision, error) {
				bridgeCalled = true
				return ApprovalDecision{Status: sdk.ApprovalRejected}, nil
			}},
		})
		defer rt.Shutdown(ctx)

		var out strings.Builder
		_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
			SessionID:      "s1",
			RunID:          "r1",
			Prompt:         "write",
			ApprovalPolicy: sdk.SessionApprovalAllowAll,
			SessionSpec: sdk.RuntimeSessionSpec{
				OwlSessionID:   "s1",
				PrimaryCWD:     rwDir,
				AdditionalDirs: []sdk.WorkspaceRoot{{Path: roDir, ReadOnly: true}},
				ApprovalPolicy: sdk.SessionApprovalAllowAll,
			},
		}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
			if ev.Kind == sdk.RuntimeEventContentDelta {
				out.WriteString(ev.Delta)
			}
			return nil
		}))
		if err != nil {
			t.Fatalf("RunTurn: %v", err)
		}
		if bridgeCalled {
			t.Fatalf("expected allow_all to auto-allow writable path without asking user")
		}
		if out.String() != "perm=selected:opt-allow-once" {
			t.Fatalf("expected opt-allow-once, got %q", out.String())
		}
	})

	// 2. default (ask) mode -> suspends on ApprovalBridge; test both approve & reject.
	t.Run("ask_mode_approve_and_reject", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			decision ApprovalDecision
			want     string
		}{
			{
				name:     "approve_once",
				decision: ApprovalDecision{Status: sdk.ApprovalApproved, AllowSession: false},
				want:     "perm=selected:opt-allow-once",
			},
			{
				name:     "approve_session",
				decision: ApprovalDecision{Status: sdk.ApprovalApproved, AllowSession: true},
				want:     "perm=selected:opt-allow-always",
			},
			{
				name:     "reject",
				decision: ApprovalDecision{Status: sdk.ApprovalRejected, RejectReason: "no"},
				want:     "perm=selected:opt-reject-once",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var captured ApprovalRequest
				cfg := mockACPConfig("acp-perm-ask", map[string]string{
					"MOCK_ACP_MODE":        "permission_write",
					"MOCK_ACP_TARGET_FILE": rwFile,
				}, "")
				rt := New(Options{
					Config: cfg,
					ApprovalBridge: funcApprovalBridge{fn: func(_ context.Context, req ApprovalRequest) (ApprovalDecision, error) {
						captured = req
						return tc.decision, nil
					}},
				})
				defer rt.Shutdown(ctx)

				var out strings.Builder
				_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
					SessionID:      "s-ask",
					RunID:          "r-ask",
					Prompt:         "write",
					ApprovalPolicy: sdk.SessionApprovalDefault,
					SessionSpec: sdk.RuntimeSessionSpec{
						OwlSessionID:   "s-ask",
						PrimaryCWD:     rwDir,
						ApprovalPolicy: sdk.SessionApprovalDefault,
					},
				}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
					if ev.Kind == sdk.RuntimeEventContentDelta {
						out.WriteString(ev.Delta)
					}
					return nil
				}))
				if err != nil {
					t.Fatalf("RunTurn: %v", err)
				}
				if captured.ToolCallID != "perm-tc-1" {
					t.Fatalf("expected approval bridge to receive perm-tc-1, got %+v", captured)
				}
				if out.String() != tc.want {
					t.Fatalf("expected %q, got %q", tc.want, out.String())
				}
			})
		}
	})

	// 3. smart mode on read-only tool within workspace -> auto allow.
	t.Run("smart_mode_read_auto_allows", func(t *testing.T) {
		bridgeCalled := false
		cfg := mockACPConfig("acp-perm-smart-read", map[string]string{
			"MOCK_ACP_MODE":        "permission_read",
			"MOCK_ACP_TARGET_FILE": roFile,
		}, "")
		rt := New(Options{
			Config: cfg,
			ApprovalBridge: funcApprovalBridge{fn: func(_ context.Context, _ ApprovalRequest) (ApprovalDecision, error) {
				bridgeCalled = true
				return ApprovalDecision{Status: sdk.ApprovalRejected}, nil
			}},
		})
		defer rt.Shutdown(ctx)

		var out strings.Builder
		_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
			SessionID:      "s-smart-read",
			RunID:          "r-smart-read",
			Prompt:         "read",
			ApprovalPolicy: sdk.SessionApprovalSmart,
			SessionSpec: sdk.RuntimeSessionSpec{
				OwlSessionID:   "s-smart-read",
				PrimaryCWD:     rwDir,
				AdditionalDirs: []sdk.WorkspaceRoot{{Path: roDir, ReadOnly: true}},
				ApprovalPolicy: sdk.SessionApprovalSmart,
			},
		}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
			if ev.Kind == sdk.RuntimeEventContentDelta {
				out.WriteString(ev.Delta)
			}
			return nil
		}))
		if err != nil {
			t.Fatalf("RunTurn: %v", err)
		}
		if bridgeCalled {
			t.Fatalf("expected smart mode to auto-allow read-only tool in workspace")
		}
		if out.String() != "perm=selected:opt-allow-once" {
			t.Fatalf("expected opt-allow-once, got %q", out.String())
		}
	})

	// 4. Write to readonly workspace root -> FORCE INTERCEPTED even under smart or allow_all!
	t.Run("readonly_path_write_force_intercepted", func(t *testing.T) {
		for _, policy := range []sdk.SessionApprovalPolicy{sdk.SessionApprovalSmart, sdk.SessionApprovalAllowAll} {
			var captured ApprovalRequest
			bridgeCalled := false
			cfg := mockACPConfig("acp-perm-ro", map[string]string{
				"MOCK_ACP_MODE":        "permission_readonly",
				"MOCK_ACP_TARGET_FILE": roFile,
			}, "")
			rt := New(Options{
				Config: cfg,
				ApprovalBridge: funcApprovalBridge{fn: func(_ context.Context, req ApprovalRequest) (ApprovalDecision, error) {
					bridgeCalled = true
					captured = req
					return ApprovalDecision{Status: sdk.ApprovalRejected, RejectReason: "readonly root"}, nil
				}},
			})
			defer rt.Shutdown(ctx)

			var out strings.Builder
			_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
				SessionID:      "s-ro",
				RunID:          "r-ro",
				Prompt:         "write readonly",
				ApprovalPolicy: policy,
				SessionSpec: sdk.RuntimeSessionSpec{
					OwlSessionID:   "s-ro",
					PrimaryCWD:     rwDir,
					AdditionalDirs: []sdk.WorkspaceRoot{{Path: roDir, ReadOnly: true}},
					ApprovalPolicy: policy,
				},
			}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
				if ev.Kind == sdk.RuntimeEventContentDelta {
					out.WriteString(ev.Delta)
				}
				return nil
			}))
			if err != nil {
				t.Fatalf("RunTurn policy=%s: %v", policy, err)
			}
			if !bridgeCalled {
				t.Fatalf("policy=%s: expected readonly write to force manual approval", policy)
			}
			if captured.RiskLevel != sdk.RiskL3Always {
				t.Fatalf("policy=%s: expected L3 risk level, got %s", policy, captured.RiskLevel)
			}
			if !strings.Contains(string(captured.Summary), `"readonly_violation":true`) {
				t.Fatalf("policy=%s: expected readonly_violation in summary, got %s", policy, string(captured.Summary))
			}
			if out.String() != "perm=selected:opt-reject-once" {
				t.Fatalf("policy=%s: expected reject outcome, got %q", policy, out.String())
			}
		}
	})
}

func TestACPCancelAndCleanShutdown(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()
	cfg := mockACPConfig("acp-cancel", map[string]string{
		"MOCK_ACP_MODE": "slow_cancel",
	}, "")
	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	turnCtx, cancel := context.WithCancel(ctx)
	thoughtSeen := make(chan struct{}, 1)

	errCh := make(chan error, 1)
	go func() {
		_, err := rt.RunTurn(turnCtx, sdk.RuntimeTurnRequest{
			SessionID: "s-cancel",
			RunID:     "r-cancel",
			Prompt:    "slow task",
			SessionSpec: sdk.RuntimeSessionSpec{
				OwlSessionID: "s-cancel",
				PrimaryCWD:   primary,
			},
		}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
			if ev.Kind == sdk.RuntimeEventThinkingDelta {
				select {
				case thoughtSeen <- struct{}{}:
				default:
				}
			}
			return nil
		}))
		errCh <- err
	}()

	select {
	case <-thoughtSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mock ACP turn to start")
	}

	cancel()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("expected nil or context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cancelled ACP turn to return")
	}

	// Verify Close cleanly stops and reaps the subprocess.
	rt.mu.Lock()
	h := rt.sessions["s-cancel"]
	rt.mu.Unlock()
	if h == nil || h.client == nil {
		t.Fatal("expected active session handle before Close")
	}
	doneCh := h.client.Done()
	if err := rt.Close(ctx, "s-cancel"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("subprocess did not terminate cleanly on Close")
	}
}

func TestACPModelSwitchingAndImageContentBlocks(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()

	cfg := mockACPConfig("acp-model-img", map[string]string{
		"MOCK_ACP_MODE": "inspect_prompt",
	}, "")

	// 1. Probe should discover image capability, current_model, and available_models.
	probe := Probe(ctx, cfg, "0.5.0-test", nil)
	if !probe.Available {
		t.Fatalf("expected probe available, got error: %s", probe.Error)
	}
	if !probe.Capabilities.SupportsImage {
		t.Fatalf("expected SupportsImage=true, got %+v", probe.Capabilities)
	}
	if probe.Capabilities.CurrentModel != "mock-model-v1" {
		t.Fatalf("expected CurrentModel=mock-model-v1, got %q", probe.Capabilities.CurrentModel)
	}
	if len(probe.Capabilities.AvailableModels) != 2 || probe.Capabilities.AvailableModels[1] != "mock-model-v2" {
		t.Fatalf("expected 2 available models, got %+v", probe.Capabilities.AvailableModels)
	}

	// 2. RunTurn with ModelOverride and Images should send session/set_model + image ContentBlock + strip file path header.
	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	var out strings.Builder
	_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID:     "owl-sess-model-img",
		RunID:         "run-mi-1",
		Prompt:        "[Attached Image: /tmp/secret/screenshot.png]\nDescribe the UI error in this screenshot.",
		ModelOverride: "mock-model-v2",
		Images: []sdk.ImagePart{
			{MIMEType: "image/png", Base64: "iVBORw0KGgoAAAANSUhEUg=="},
		},
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID:  "owl-sess-model-img",
			PrimaryCWD:    primary,
			ModelOverride: "mock-model-v2",
		},
	}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		if ev.Kind == sdk.RuntimeEventContentDelta {
			out.WriteString(ev.Delta)
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}

	got := out.String()
	if !strings.Contains(got, "model=mock-model-v2") {
		t.Fatalf("expected session/set_model to switch to mock-model-v2, got %q", got)
	}
	if !strings.Contains(got, "imgs=image/png:24") {
		t.Fatalf("expected image ContentBlock to be delivered to ACP server, got %q", got)
	}
	if strings.Contains(got, "[Attached Image:") {
		t.Fatalf("expected raw [Attached Image: ...] path line to be stripped from text block, got %q", got)
	}
	if !strings.Contains(got, "Describe the UI error in this screenshot.") {
		t.Fatalf("expected user text preserved, got %q", got)
	}

	// 3. CachedCapabilities should reflect discovered models & image support.
	cached, ok := rt.CachedCapabilities()
	if !ok || !cached.SupportsImage || len(cached.AvailableModels) != 2 {
		t.Fatalf("unexpected CachedCapabilities: ok=%v caps=%+v", ok, cached)
	}
}

func TestACPMCPServerSchemaAndTransportFiltering(t *testing.T) {
	// Unit test strict ACP McpServer JSON serialization (headers/args/env MUST be JSON arrays, never omitted/null).
	converted := convertMCPServers([]sdk.MCPServerSpec{
		{Name: "local-stdio", Type: "stdio", Command: "/bin/echo"},
		{Name: "remote-http", Type: "http", URL: "https://mcp.example.com"},
		{Name: "remote-sse", Type: "sse", URL: "https://sse.example.com"},
	}, mcpTransportCaps{HTTP: true, SSE: false, Stdio: true})

	if len(converted) != 2 {
		t.Fatalf("expected SSE server filtered out when sse=false, got %d items: %+v", len(converted), converted)
	}
	raw, err := json.Marshal(converted)
	if err != nil {
		t.Fatalf("marshal converted MCP servers: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `"args":[]`) || !strings.Contains(s, `"env":[]`) {
		t.Fatalf("stdio MCP server must serialize empty args/env arrays, got: %s", s)
	}
	if strings.Contains(s, `"type":"stdio"`) {
		t.Fatalf("stdio MCP server must omit type field for strict ACP untagged union, got: %s", s)
	}
	if !strings.Contains(s, `"type":"http"`) || !strings.Contains(s, `"headers":[]`) {
		t.Fatalf("http MCP server must serialize type=http and headers:[], got: %s", s)
	}
	if strings.Contains(s, "remote-sse") {
		t.Fatalf("sse MCP server must be omitted when sse=false, got: %s", s)
	}

	// End-to-end strict_mcp session/new verification against Mock ACP server.
	ctx := context.Background()
	primary := t.TempDir()
	cfg := mockACPConfig("acp-strict-mcp", map[string]string{
		"MOCK_ACP_MODE": "strict_mcp",
	}, "")
	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	extID, err := rt.EnsureSession(ctx, sdk.RuntimeSessionSpec{
		OwlSessionID: "s-strict-mcp",
		PrimaryCWD:   primary,
		MCPServers: []sdk.MCPServerSpec{
			{Name: "local-stdio", Type: "stdio", Command: "/bin/echo"},
			{Name: "remote-http", Type: "http", URL: "https://mcp.example.com"},
			{Name: "remote-sse", Type: "sse", URL: "https://sse.example.com"},
		},
	})
	if err != nil {
		t.Fatalf("EnsureSession with strict_mcp failed: %v", err)
	}
	if extID == "" {
		t.Fatal("expected non-empty external session id")
	}
}

func TestACPConfigOptionsModelSwitching(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()

	// Simulates @agentclientprotocol/claude-agent-acp: returns configOptions only and rejects legacy session/set_model.
	cfg := mockACPConfig("acp-config-opts", map[string]string{
		"MOCK_ACP_MODE": "config_options_only",
	}, "")

	probe := Probe(ctx, cfg, "0.5.0-test", nil)
	if !probe.Available {
		t.Fatalf("expected probe available, got error: %s", probe.Error)
	}
	if probe.Capabilities.CurrentModel != "opus" {
		t.Fatalf("expected CurrentModel=opus from configOptions, got %q", probe.Capabilities.CurrentModel)
	}
	if len(probe.Capabilities.AvailableModels) != 4 || probe.Capabilities.AvailableModels[2] != "sonnet" {
		t.Fatalf("expected 4 models from configOptions, got %+v", probe.Capabilities.AvailableModels)
	}

	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	var out strings.Builder
	_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID:     "s-config-opts",
		RunID:         "r-co-1",
		Prompt:        "hello",
		ModelOverride: "sonnet",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID:  "s-config-opts",
			PrimaryCWD:    primary,
			ModelOverride: "sonnet",
		},
	}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		if ev.Kind == sdk.RuntimeEventContentDelta {
			out.WriteString(ev.Delta)
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("RunTurn with configOptions model switch failed: %v", err)
	}
	if !strings.Contains(out.String(), "model=sonnet") {
		t.Fatalf("expected session/set_config_option to switch model to sonnet, got %q", out.String())
	}
}

func TestACPStreamingToolUpdatesUsageAndAvailableCommands(t *testing.T) {
	ctx := context.Background()
	primary := t.TempDir()

	cfg := mockACPConfig("acp-stream-tools", map[string]string{
		"MOCK_ACP_MODE": "streaming_tools_and_cmds",
	}, "")

	// 1. Probe should capture available_commands_update emitted right after session/new.
	probe := Probe(ctx, cfg, "0.5.0-test", nil)
	if !probe.Available {
		t.Fatalf("expected probe available, got error: %s", probe.Error)
	}
	if len(probe.Capabilities.AvailableCommands) != 3 {
		t.Fatalf("expected 3 available commands from probe, got %+v", probe.Capabilities.AvailableCommands)
	}
	if probe.Capabilities.AvailableCommands[0].Name != "compact" || probe.Capabilities.AvailableCommands[0].InputHint != "[focus]" {
		t.Fatalf("unexpected first command: %+v", probe.Capabilities.AvailableCommands[0])
	}

	// 2. RunTurn should emit updated tool_call args, preserve in_progress stdout on completed, and report context window size/used.
	rt := New(Options{Config: cfg})
	defer rt.Shutdown(ctx)

	var (
		mu          sync.Mutex
		toolCalls   []sdk.RuntimeEvent
		toolResults []sdk.RuntimeEvent
		usageEvts   []sdk.RuntimeEvent
	)
	_, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID: "s-stream-tools",
		RunID:     "r-st-1",
		Prompt:    "check date",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID: "s-stream-tools",
			PrimaryCWD:   primary,
		},
	}, sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case sdk.RuntimeEventObservedToolCall:
			toolCalls = append(toolCalls, ev)
		case sdk.RuntimeEventObservedToolResult:
			toolResults = append(toolResults, ev)
		case sdk.RuntimeEventUsage:
			usageEvts = append(usageEvts, ev)
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}

	if len(toolCalls) < 2 {
		t.Fatalf("expected initial placeholder + enriched tool_call update, got %d calls: %+v", len(toolCalls), toolCalls)
	}
	lastCall := toolCalls[len(toolCalls)-1]
	if lastCall.ToolName != "Bash" || !strings.Contains(string(lastCall.Arguments), `"command":"date '+%Y-%m-%d'"`) {
		t.Fatalf("expected enriched tool_call with real command arguments, got name=%q args=%s", lastCall.ToolName, string(lastCall.Arguments))
	}
	if len(toolResults) != 1 || toolResults[0].Content != "2026-12-23 CST" {
		t.Fatalf("expected accumulated stdout preserved on completed tool_result, got %+v", toolResults)
	}
	if len(usageEvts) != 1 || usageEvts[0].ContextMaxTokens != 1000000 || usageEvts[0].ContextUsedTokens != 15000 || usageEvts[0].CachedPromptTokens != 13500 {
		t.Fatalf("expected full ACP context window & cache metrics, got %+v", usageEvts)
	}
}

func TestACPGroupedConfigOptionsAndConfigOptionUpdatePreservesLegacyModels(t *testing.T) {
	// 1. Grouped SessionConfigSelectGroup (as returned by DeepSeek Harness `dsh --profile acp`).
	raw := []byte(`{
		"sessionId": "s-dsh",
		"configOptions": [{
			"id": "model",
			"category": "model",
			"type": "select",
			"currentValue": "[\"deepseek-official\",\"deepseek-v4-flash\"]",
			"options": [
				{
					"group": "deepseek-official",
					"name": "DeepSeek API",
					"options": [{"value": "[\"deepseek-official\",\"deepseek-v4-flash\"]", "name": "deepseek-v4-flash"}]
				},
				{
					"group": "deepseek-account",
					"name": "DeepSeek Account",
					"options": [
						{"value": "[\"deepseek-account\",\"deepseek-flash\"]", "name": "DeepSeek-V4.1-Flash"},
						{"value": "[\"deepseek-account\",\"deepseek-v4-pro\"]", "name": "DeepSeek-V4-Pro"}
					]
				}
			]
		}]
	}`)
	var res sessionNewResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal grouped configOptions: %v", err)
	}
	discovered := extractSessionModels(res)
	if len(discovered.AvailableModels) != 3 {
		t.Fatalf("expected 3 models extracted from grouped configOptions, got %+v", discovered.AvailableModels)
	}
	if discovered.CurrentModel != `["deepseek-official","deepseek-v4-flash"]` {
		t.Fatalf("unexpected currentModel: %q", discovered.CurrentModel)
	}

	// 2. config_option_update must preserve legacy reasoning-effort variants (e.g. Codex [low]/[high]/[xhigh]/[max]).
	rt := New(Options{Config: sdk.AgentRuntimeConfig{ID: "acp-codex", Name: "Codex", Kind: sdk.RuntimeKindACP}})
	handle := &acpSessionHandle{
		owlSessionID: "s-codex",
		currentModel: "deepseek-flash[low]",
		legacyModels: []string{"deepseek-flash[low]", "deepseek-flash[high]", "deepseek-flash[xhigh]", "deepseek-flash[max]"},
		caps: sdk.RuntimeCapabilities{
			CurrentModel:    "deepseek-flash[low]",
			AvailableModels: []string{"deepseek-flash[low]", "deepseek-flash[high]", "deepseek-flash[xhigh]", "deepseek-flash[max]", "deepseek-flash"},
		},
	}
	capsCopy := handle.caps
	rt.cachedCaps = &capsCopy

	updParams, _ := json.Marshal(sessionUpdateParams{
		SessionID: "ext-1",
		Update: json.RawMessage(`{
			"sessionUpdate": "config_option_update",
			"configOptions": [{
				"id": "model",
				"category": "model",
				"type": "select",
				"currentValue": "deepseek-flash",
				"options": [{"value": "deepseek-flash", "name": "DeepSeek Flash"}]
			}]
		}`),
	})
	rt.handleInboundNotification(handle, MethodSessionUpdate, updParams)

	cached, ok := rt.CachedCapabilities()
	if !ok || len(cached.AvailableModels) != 5 {
		t.Fatalf("expected config_option_update to preserve all 5 models, got %+v", cached.AvailableModels)
	}
	if cached.CurrentModel != "deepseek-flash[low]" {
		t.Fatalf("expected current reasoning variant preserved, got %q", cached.CurrentModel)
	}
}

func TestACPMetaTerminalOutputDeltaExtraction(t *testing.T) {
	// Simulates codex-acp shell tool updates where stdout is carried in `_meta.terminal_output_delta.data`
	// and exit code is in `_meta.terminal_exit.exit_code` (with empty `content`/`rawOutput`).
	rt := New(Options{Config: sdk.AgentRuntimeConfig{ID: "acp-codex", Name: "Codex", Kind: sdk.RuntimeKindACP}})

	var gotResults []sdk.RuntimeEvent
	handle := &acpSessionHandle{
		owlSessionID: "s-codex-meta",
		activeTurn: &activeTurnState{
			ctx: context.Background(),
			sink: sdk.RuntimeEventSinkFunc(func(_ context.Context, ev sdk.RuntimeEvent) error {
				if ev.Kind == sdk.RuntimeEventObservedToolResult {
					gotResults = append(gotResults, ev)
				}
				return nil
			}),
			tools: make(map[string]*observedToolState),
		},
	}

	send := func(updateJSON string) {
		params, _ := json.Marshal(sessionUpdateParams{
			SessionID: "ext-codex",
			Update:    json.RawMessage(updateJSON),
		})
		rt.handleInboundNotification(handle, MethodSessionUpdate, params)
	}

	send(`{"sessionUpdate":"tool_call","toolCallId":"exec-1","name":"exec_command","kind":"execute","title":"echo hi","status":"in_progress","rawInput":{"command":"/bin/zsh -lc 'echo hi'"}}`)
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"exec-1","status":"in_progress","_meta":{"terminal_output_delta":{"data":"line1\n","terminal_id":"exec-1"}}}`)
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"exec-1","status":"completed","_meta":{"terminal_output_delta":{"data":"line2\n","terminal_id":"exec-1"},"terminal_exit":{"exit_code":0,"terminal_id":"exec-1"}}}`)

	if len(gotResults) != 1 {
		t.Fatalf("expected 1 observed tool result, got %d", len(gotResults))
	}
	if gotResults[0].Content != "line1\nline2\n" {
		t.Fatalf("expected concatenated _meta terminal output, got %q", gotResults[0].Content)
	}
	if gotResults[0].IsError {
		t.Fatalf("expected IsError=false on exit_code=0")
	}

	// Non-zero exit code with empty output should surface exit code and IsError=true.
	send(`{"sessionUpdate":"tool_call","toolCallId":"exec-2","kind":"execute","title":"false","status":"in_progress"}`)
	send(`{"sessionUpdate":"tool_call_update","toolCallId":"exec-2","status":"completed","_meta":{"terminal_exit":{"exit_code":1,"terminal_id":"exec-2"}}}`)
	if len(gotResults) != 2 || gotResults[1].Content != "exit code 1" || !gotResults[1].IsError {
		t.Fatalf("expected non-zero exit code surfaced as error, got %+v", gotResults)
	}
}

func TestACPNativeSessionFork_SuccessCollisionAndUnsupported(t *testing.T) {
	ctx := context.Background()
	cwd := t.TempDir()

	// 1. Agent advertising sessionCapabilities.fork succeeds and binds live forked handle.
	cfgFork := mockACPConfig("acp-fork-ok", map[string]string{
		"MOCK_ACP_FORK":       "1",
		"MOCK_ACP_MULTI_ROOT": "1",
	}, "")
	probe := Probe(ctx, cfgFork, "0.6.0", nil)
	if !probe.Available || !probe.Capabilities.SupportsForkSession {
		t.Fatalf("expected SupportsForkSession=true from probe, got %+v", probe)
	}

	rt := New(Options{Config: cfgFork})
	defer func() { _ = rt.Shutdown(ctx) }()

	forkedExtID, err := rt.ForkSession(ctx, "owl-src-1", "ext-src-1", sdk.RuntimeSessionSpec{
		OwlSessionID: "owl-fork-1",
		PrimaryCWD:   cwd,
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkedExtID != "forked-from-ext-src-1" {
		t.Fatalf("expected forked external session id 'forked-from-ext-src-1', got %q", forkedExtID)
	}

	// Subsequent RunTurn on owl-fork-1 reuses the forked live handle and returns the forked external ID.
	res, err := rt.RunTurn(ctx, sdk.RuntimeTurnRequest{
		SessionID:         "owl-fork-1",
		ExternalSessionID: forkedExtID,
		RunID:             "run-fork-turn-1",
		Prompt:            "hello forked world",
		SessionSpec: sdk.RuntimeSessionSpec{
			OwlSessionID:      "owl-fork-1",
			ExternalSessionID: forkedExtID,
			PrimaryCWD:        cwd,
		},
	}, nil)
	if err != nil {
		t.Fatalf("RunTurn after native fork: %v", err)
	}
	if res.ExternalSessionID != forkedExtID {
		t.Fatalf("expected RunTurn external_session_id=%q, got %q", forkedExtID, res.ExternalSessionID)
	}

	// 2. Agent returning colliding sessionId equal to source must be rejected.
	cfgCollide := mockACPConfig("acp-fork-collide", map[string]string{
		"MOCK_ACP_FORK":         "1",
		"MOCK_ACP_FORK_COLLIDE": "1",
	}, "")
	rtCollide := New(Options{Config: cfgCollide})
	defer func() { _ = rtCollide.Shutdown(ctx) }()
	if gotID, err := rtCollide.ForkSession(ctx, "owl-src-2", "ext-src-2", sdk.RuntimeSessionSpec{
		OwlSessionID: "owl-fork-2",
		PrimaryCWD:   cwd,
	}); err == nil {
		t.Fatalf("expected colliding session/fork to fail, got id=%q", gotID)
	}

	// 3. Agent without sessionCapabilities.fork returns ErrForkNotSupported.
	cfgNoFork := mockACPConfig("acp-fork-unsupported", map[string]string{}, "")
	rtNoFork := New(Options{Config: cfgNoFork})
	defer func() { _ = rtNoFork.Shutdown(ctx) }()
	if _, err := rtNoFork.ForkSession(ctx, "owl-src-3", "ext-src-3", sdk.RuntimeSessionSpec{
		OwlSessionID: "owl-fork-3",
		PrimaryCWD:   cwd,
	}); !errors.Is(err, ErrForkNotSupported) {
		t.Fatalf("expected ErrForkNotSupported, got %v", err)
	}
}

func TestParseCodexACPv2CapabilitiesIncludesNativeFork(t *testing.T) {
	// Mirrors @agentclientprotocol/codex-acp v2.x initialize result.
	res := initializeResult{
		ProtocolVersion: 1,
		AgentInfo: implementationInfo{
			Name:    "@agentclientprotocol/codex-acp",
			Title:   "Codex",
			Version: "2.17.0",
		},
		AgentCapabilities: json.RawMessage(`{
			"loadSession": true,
			"promptCapabilities": {"embeddedContext": true, "image": true},
			"sessionCapabilities": {
				"resume": {},
				"list": {},
				"close": {},
				"delete": {},
				"fork": {},
				"options": {},
				"title": {},
				"additionalDirectories": {},
				"systemPrompt": {}
			},
			"mcpCapabilities": {"acp": true, "http": true, "sse": false}
		}`),
	}

	caps, mcpCaps := parseAgentCapabilitiesDetailed(res)
	if !caps.SupportsForkSession {
		t.Fatalf("expected Codex ACP v2 SupportsForkSession=true, got %+v", caps)
	}
	if !caps.SupportsLoadSession || !caps.SupportsMultiRoot || !caps.SupportsImage || !caps.SupportsMCPServers {
		t.Fatalf("unexpected Codex ACP v2 capabilities: %+v", caps)
	}
	if !mcpCaps.HTTP || mcpCaps.SSE || !mcpCaps.Stdio {
		t.Fatalf("unexpected Codex ACP v2 mcpCaps: %+v", mcpCaps)
	}
}

type recordingApprovalBridge struct {
	called bool
}

func (b *recordingApprovalBridge) RequestApproval(_ context.Context, _ ApprovalRequest) (ApprovalDecision, error) {
	b.called = true
	return ApprovalDecision{Status: sdk.ApprovalApproved}, nil
}

func TestACPReadOnlySeatHardRejectsMutatingPermissionsEvenUnderAllowAll(t *testing.T) {
	cwd := t.TempDir()
	bridge := &recordingApprovalBridge{}
	rt := New(Options{
		Config:         sdk.AgentRuntimeConfig{ID: "acp-ro-test", Name: "ACP-RO", Kind: sdk.RuntimeKindACP},
		ApprovalBridge: bridge,
	})

	handle := &acpSessionHandle{
		owlSessionID: "s-ro-seat",
		spec: sdk.RuntimeSessionSpec{
			OwlSessionID:   "s-ro-seat",
			PrimaryCWD:     cwd,
			ApprovalPolicy: sdk.SessionApprovalAllowAll,
			ReadOnlySeat:   true,
		},
		activeTurn: &activeTurnState{
			ctx:          context.Background(),
			runID:        "run-ro-1",
			policy:       sdk.SessionApprovalAllowAll,
			readOnlySeat: true,
			tools:        make(map[string]*observedToolState),
		},
	}

	options := []permissionOption{
		{OptionID: "allow-1", Name: "Allow once", Kind: "allow_once"},
		{OptionID: "reject-1", Name: "Reject once", Kind: "reject_once"},
	}

	// 1. Mutating edit permission MUST be hard-rejected even under allow_all and NEVER trigger an approval prompt.
	editParams, _ := json.Marshal(requestPermissionParams{
		SessionID: "ext-ro",
		ToolCall: permissionToolCall{
			ToolCallID: "tc-edit-1",
			Title:      "Edit main.go",
			Kind:       "edit",
			Locations:  []toolLocation{{Path: filepath.Join(cwd, "main.go")}},
		},
		Options: options,
	})
	editRespRaw, err := rt.handleInboundRequest(context.Background(), handle, MethodSessionRequestPermission, editParams)
	if err != nil {
		t.Fatalf("handleInboundRequest(edit) returned error: %v", err)
	}
	editResp, ok := editRespRaw.(requestPermissionResult)
	if !ok {
		t.Fatalf("expected requestPermissionResult, got %T", editRespRaw)
	}
	if editResp.Outcome.OptionID != "reject-1" {
		t.Fatalf("expected hard read-only seat to select reject-1 even under allow_all, got %+v", editResp)
	}
	if bridge.called {
		t.Fatalf("expected hard read-only seat to reject without calling ApprovalBridge")
	}

	// 2. Non-mutating read permission inside workspace MUST still succeed cleanly.
	readParams, _ := json.Marshal(requestPermissionParams{
		SessionID: "ext-ro",
		ToolCall: permissionToolCall{
			ToolCallID: "tc-read-1",
			Title:      "Read main.go",
			Kind:       "read",
			Locations:  []toolLocation{{Path: filepath.Join(cwd, "main.go")}},
		},
		Options: options,
	})
	readRespRaw, err := rt.handleInboundRequest(context.Background(), handle, MethodSessionRequestPermission, readParams)
	if err != nil {
		t.Fatalf("handleInboundRequest(read) returned error: %v", err)
	}
	readResp, ok := readRespRaw.(requestPermissionResult)
	if !ok || readResp.Outcome.OptionID != "allow-1" {
		t.Fatalf("expected read permission to be allowed on read-only seat, got %+v", readRespRaw)
	}
}
