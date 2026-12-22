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
	mode := os.Getenv("MOCK_ACP_MODE") // "normal" | "permission_write" | "permission_read" | "permission_readonly" | "slow_cancel"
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
					"sse":  true,
				},
				"promptCapabilities": map[string]any{
					"image": true,
				},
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

		case MethodSessionNew, MethodSessionLoad, MethodSessionResume:
			var p sessionLoadParams
			_ = json.Unmarshal(env.Params, &p)
			stateMu.Lock()
			lastAdditional = append([]string(nil), p.AdditionalDirectories...)
			stateMu.Unlock()
			sid := p.SessionID
			if sid == "" {
				sid = "ext-sess-001"
			}
			resRaw, _ := json.Marshal(sessionNewResult{
				SessionID: sid,
				Models: &sessionModelsState{
					CurrentModelID: "mock-model-v1",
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

		case MethodSessionSetModel:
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

				if mode == "inspect_prompt" {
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
