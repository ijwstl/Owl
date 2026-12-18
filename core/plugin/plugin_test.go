package plugin

import (
	"archive/zip"
	"bufio"
	"bytes"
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
	"unicode"

	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/market"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestHelperPluginWorker lets tests spawn a genuine external subprocess using the compiled test binary.
func TestHelperPluginWorker(t *testing.T) {
	if os.Getenv("OWL_TEST_HELPER_PLUGIN_WORKER") != "1" {
		return
	}
	os.Exit(runTestInspectorWorker())
}

// TestHelperMarketPluginWorker runs a minimal test-only market:provide subprocess worker inside the test binary.
func TestHelperMarketPluginWorker(t *testing.T) {
	if os.Getenv("OWL_TEST_HELPER_MARKET_WORKER") != "1" {
		return
	}
	os.Exit(runTestMarketWorker())
}

func runTestInspectorWorker() int {
	var writeMu sync.Mutex
	sendRaw := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var outSeq int
	callHost := func(method string, params any) {
		outSeq++
		sendRaw(map[string]any{
			"jsonrpc": "2.0",
			"id":      fmt.Sprintf("w-%d", outSeq),
			"method":  method,
			"params":  params,
		})
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "plugin.init":
			callHost("host.ui.registerSlot", SlotDecl{
				ID:    "test.subproc.status",
				Slot:  "statusbar.items",
				Tier:  "declarative",
				Title: "Test Status",
				Declarative: &DeclarativeSlotSpec{
					Kind:  "status",
					Label: "OK",
				},
			})
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "tool.execute":
			var p struct {
				Arguments struct {
					Text string `json:"text"`
				} `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			cjk := 0
			for _, r := range p.Arguments.Text {
				if unicode.Is(unicode.Han, r) {
					cjk++
				}
			}
			payload, _ := json.MarshalIndent(map[string]any{"cjk_chars": cjk}, "", "  ")
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"content": string(payload)}})
		case "hook.invoke":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"block": false}})
		case "ui.command":
			callHost("host.kv.set", map[string]any{"key": "last_check", "value": time.Now().UnixMilli()})
			callHost("host.ui.toast", map[string]any{"level": "success", "title": "Self check passed"})
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "plugin.shutdown":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
			return 0
		default:
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
	return 0
}

func runTestMarketWorker() int {
	catalog := make([]sdk.MarketItem, 0, 8)
	for i := 1; i <= 8; i++ {
		slug := fmt.Sprintf("test-skill-%d", i)
		catalog = append(catalog, sdk.MarketItem{
			ID:          fmt.Sprintf("ext.skillhub-test:skill:%s", slug),
			Kind:        "skill",
			Name:        slug,
			DisplayName: fmt.Sprintf("Test Skill %d", i),
			Description: "Unit test marketplace skill",
			Version:     "1.0.0",
			Tags:        []string{"test"},
			SkillTemplate: &sdk.MarketSkillTemplate{
				Slug:    slug,
				Content: "---\nname: " + slug + "\ndescription: test\n---\n# Test\nBody",
			},
		})
	}

	sendRaw := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "plugin.init":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "market.search":
			var q struct {
				Kind     string `json:"kind"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			_ = json.Unmarshal(msg.Params, &q)
			if q.Page <= 0 {
				q.Page = 1
			}
			if q.PageSize <= 0 {
				q.PageSize = 12
			}
			matched := make([]sdk.MarketItem, 0, len(catalog))
			for _, it := range catalog {
				if q.Kind != "" && it.Kind != q.Kind {
					continue
				}
				summary := it
				summary.SkillTemplate = nil
				matched = append(matched, summary)
			}
			start := (q.Page - 1) * q.PageSize
			if start > len(matched) {
				start = len(matched)
			}
			end := start + q.PageSize
			if end > len(matched) {
				end = len(matched)
			}
			sendRaw(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": sdk.MarketSearchResult{
					Items:    matched[start:end],
					Total:    len(matched),
					Page:     q.Page,
					PageSize: q.PageSize,
					HasMore:  end < len(matched),
				},
			})
		case "market.get_item":
			var p struct {
				ItemID string `json:"item_id"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			var found *sdk.MarketItem
			for i := range catalog {
				if catalog[i].ID == p.ItemID {
					cp := catalog[i]
					found = &cp
					break
				}
			}
			if found == nil {
				sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32004, "message": "not found"}})
			} else {
				sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"item": found}})
			}
		case "plugin.shutdown":
			sendRaw(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
			return 0
		}
	}
	return 0
}

func newTestPluginManager(t *testing.T) (*Manager, *tools.Registry, *hook.Pipeline, *storage.DB) {
	t.Helper()
	tmp := t.TempDir()
	db, err := storage.Open(context.Background(), filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	toolReg := tools.NewRegistry()
	hookPipe := hook.NewPipeline()
	auditSink := storage.NewLocalAuditSink(db)

	mgr := NewManager(Deps{
		AppCtx:     context.Background(),
		DB:         db,
		PluginsDir: filepath.Join(tmp, "plugins"),
		DataDir:    tmp,
		ToolReg:    toolReg,
		HookPipe:   hookPipe,
		AuditSink:  auditSink,
	})
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr, toolReg, hookPipe, db
}

func TestManifestValidationAndScopeLIFO(t *testing.T) {
	// 1. Invalid ID
	badID := &Manifest{ID: "../escape", Name: "Bad", Runtime: RuntimeFrontend}
	if err := badID.Validate(); err == nil {
		t.Fatalf("expected error for traversal plugin id")
	}

	// 2. Tools declared without tools:register permission
	noPerm := &Manifest{
		ID:      "demo.noperm",
		Name:    "NoPerm",
		Runtime: RuntimeSubprocess,
		Entry:   &EntrySpec{Command: "echo"},
		Tools:   []ToolDecl{{Name: "foo", Description: "bar"}},
	}
	if err := noPerm.Validate(); err == nil {
		t.Fatalf("expected error when declaring tools without tools:register permission")
	}

	// 3. Unsafe iframe entry path
	badIframe := &Manifest{
		ID:      "demo.badframe",
		Name:    "BadFrame",
		Runtime: RuntimeFrontend,
		UI: &UIDecl{
			Slots: []SlotDecl{{
				Slot:   "sidebar.apps",
				Tier:   "iframe",
				Iframe: &IframeSlotSpec{Title: "Bad", Entry: "../../etc/passwd"},
			}},
		},
	}
	if err := badIframe.Validate(); err == nil {
		t.Fatalf("expected error for unsafe iframe entry path")
	}

	// 4. PluginScope strict LIFO rollback & idempotency
	scope := NewScope("demo.scope")
	var order []int
	scope.OnDispose(func() error { order = append(order, 1); return nil })
	scope.OnDispose(func() error { order = append(order, 2); return nil })
	scope.OnDispose(func() error { order = append(order, 3); return nil })
	if err := scope.Dispose(); err != nil {
		t.Fatalf("Dispose error: %v", err)
	}
	// Second Dispose must be no-op
	if err := scope.Dispose(); err != nil {
		t.Fatalf("second Dispose error: %v", err)
	}
	if len(order) != 3 || order[0] != 3 || order[1] != 2 || order[2] != 1 {
		t.Fatalf("expected LIFO [3 2 1], got %v", order)
	}
}

func TestInstallFromZip_AndZipSlipProtection(t *testing.T) {
	mgr, _, _, _ := newTestPluginManager(t)
	ctx := context.Background()

	// 1. Malicious zip-slip archive must be rejected
	var evilBuf bytes.Buffer
	zw := zip.NewWriter(&evilBuf)
	f, _ := zw.Create("../outside.txt")
	_, _ = f.Write([]byte("pwned"))
	_ = zw.Close()

	if _, err := mgr.InstallFromZip(ctx, evilBuf.Bytes()); err == nil {
		t.Fatalf("expected zip-slip archive to be rejected")
	}

	// 2. Valid frontend micro-app zip installs cleanly
	var okBuf bytes.Buffer
	zw2 := zip.NewWriter(&okBuf)
	manJSON, _ := json.Marshal(Manifest{
		ID:          "demo.zip-app",
		Name:        "Zip App",
		Version:     "0.2.0",
		Runtime:     RuntimeFrontend,
		Permissions: []string{PermStorageKV, PermUIToast},
		UI: &UIDecl{
			Slots: []SlotDecl{{
				ID:     "demo.zip-app.tab",
				Slot:   "details.tabs",
				Tier:   "iframe",
				Key:    "zipapp",
				Title:  "ZipApp",
				Iframe: &IframeSlotSpec{Title: "ZipApp", Entry: "index.html", KeepAlive: true},
			}},
		},
	})
	mf, _ := zw2.Create("demo-zip/plugin.json")
	_, _ = mf.Write(manJSON)
	hf, _ := zw2.Create("demo-zip/index.html")
	_, _ = hf.Write([]byte("<!doctype html><html><body>OK</body></html>"))
	_ = zw2.Close()

	rec, err := mgr.InstallFromZip(ctx, okBuf.Bytes())
	if err != nil {
		t.Fatalf("InstallFromZip valid failed: %v", err)
	}
	if rec.Status != StatusRunning || !mgr.IsEnabled("demo.zip-app") || len(rec.ActiveSlots) != 1 {
		t.Fatalf("unexpected zip plugin record: %+v", rec)
	}
	if rec.ActiveSlots[0].Iframe.URL != "/plugins/demo.zip-app/index.html" {
		t.Fatalf("unexpected iframe URL: %q", rec.ActiveSlots[0].Iframe.URL)
	}
}

func TestSubprocessPlugin_FullBidirectionalLifecycleAndRollback(t *testing.T) {
	mgr, toolReg, hookPipe, db := newTestPluginManager(t)
	ctx := context.Background()

	var (
		toastMu sync.Mutex
		toasts  []ToastEvent
	)
	mgr.SetEventHandlers(nil, nil, func(ev ToastEvent) {
		toastMu.Lock()
		toasts = append(toasts, ev)
		toastMu.Unlock()
	})

	// Prepare subprocess plugin directory pointing to the compiled test binary helper.
	srcDir := t.TempDir()
	man := Manifest{
		ID:          "demo.subproc-test",
		Name:        "Subprocess Inspector",
		Version:     "1.0.0",
		Runtime:     RuntimeSubprocess,
		Entry: &EntrySpec{
			Command: "$OWL_SELF",
			Args:    []string{"-test.run=TestHelperPluginWorker"},
			Env:     map[string]string{"OWL_TEST_HELPER_PLUGIN_WORKER": "1"},
		},
		Permissions: []string{PermStorageKV, PermUIToast, PermUISlots, PermToolsRegister, PermHooksRegister},
		Tools: []ToolDecl{{
			Name:          "plugin_text_metrics",
			Description:   "Inspect text",
			AllowedInChat: true,
			RiskLevel:     sdk.RiskL1Auto,
		}},
		Hooks: []HookDecl{{
			Name:     "tool-counter",
			Priority: 200,
			Events:   []string{"after_tool_call"},
		}},
		UI: &UIDecl{
			Slots: []SlotDecl{{
				ID:    "demo.subproc-test.btn",
				Slot:  "conversation.header.actions",
				Tier:  "declarative",
				Title: "Self Check",
				Declarative: &DeclarativeSlotSpec{
					Kind:    "button",
					Label:   "Self Check",
					Command: "inspector.selfcheck",
				},
			}},
		},
	}
	rawMan, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), rawMan, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}

	rec, err := mgr.InstallFromDirectory(ctx, srcDir)
	if err != nil {
		t.Fatalf("InstallFromDirectory subprocess failed: %v", err)
	}
	if rec.Status != StatusRunning || rec.PID <= 0 {
		t.Fatalf("expected running subprocess with PID > 0, got %+v", rec)
	}

	// 1. Wait briefly for dynamic statusbar slot registered via host.ui.registerSlot during plugin.init
	deadline := time.Now().Add(3 * time.Second)
	hasDynamicSlot := false
	for time.Now().Before(deadline) {
		for _, sl := range mgr.ActiveSlots() {
			if sl.PluginID == "demo.subproc-test" && sl.Slot == "statusbar.items" {
				hasDynamicSlot = true
				break
			}
		}
		if hasDynamicSlot {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !hasDynamicSlot {
		t.Fatalf("expected dynamic statusbar.items slot registered via bidirectional JSON-RPC, got %+v", mgr.ActiveSlots())
	}

	// 2. Execute registered plugin tool through tools.Registry
	tool, ok := toolReg.Get("plugin_text_metrics")
	if !ok {
		t.Fatalf("expected plugin_text_metrics tool to be registered in ToolRegistry")
	}
	toolRes, err := tool.Execute(ctx, sdk.ToolExecContext{SessionID: "sess-1"}, json.RawMessage(`{"text":"你好 Owl\nsecond line"}`))
	if err != nil || toolRes.IsError {
		t.Fatalf("plugin tool execution failed: err=%v res=%+v", err, toolRes)
	}
	if !strings.Contains(toolRes.Content, `"cjk_chars": 2`) {
		t.Fatalf("unexpected tool output: %s", toolRes.Content)
	}

	// 3. Verify LifecycleHook is registered and executes without error
	if len(hookPipe.Hooks()) != 1 {
		t.Fatalf("expected 1 hook registered, got %d", len(hookPipe.Hooks()))
	}
	if err := hookPipe.AfterToolCall(ctx, &toolRes); err != nil {
		t.Fatalf("AfterToolCall hook failed: %v", err)
	}

	// 4. Invoke UI command -> verifies bidirectional host.ui.toast + host.kv.set
	cmdRes, err := mgr.InvokeCommand(ctx, "demo.subproc-test", "inspector.selfcheck", nil)
	if err != nil {
		t.Fatalf("InvokeCommand failed: %v", err)
	}
	if cmdRes == nil {
		t.Fatalf("expected non-nil command result")
	}

	// Wait for async host.ui.toast and host.kv.set callbacks
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		toastMu.Lock()
		nToasts := len(toasts)
		toastMu.Unlock()
		_, foundKV, _ := mgr.KV().Get(ctx, "demo.subproc-test", "last_check")
		if nToasts > 0 && foundKV {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	toastMu.Lock()
	if len(toasts) == 0 {
		t.Fatalf("expected host.ui.toast callback from subprocess plugin")
	}
	toastMu.Unlock()

	// 5. Verify AgentSDK permission gate (storage:kv allowed, session:read denied!)
	if _, err := mgr.HandleAgentSDKCall(ctx, "demo.subproc-test", "storage.list", nil); err != nil {
		t.Fatalf("expected storage.list to be permitted: %v", err)
	}
	if _, err := mgr.HandleAgentSDKCall(ctx, "demo.subproc-test", "session.list", nil); !errors.Is(err, sdk.ErrUnauthorizedOperator) {
		t.Fatalf("expected session.list to be denied without session:read permission, got %v", err)
	}

	// 6. Verify audit_logs recorded plugin actions
	var auditCount int
	if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE source = 'plugin:demo.subproc-test'`).Scan(&auditCount); err != nil || auditCount < 2 {
		t.Fatalf("expected >= 2 audit log entries for plugin, got count=%d err=%v", auditCount, err)
	}

	// 7. Disable plugin -> PluginScope.Dispose() must remove tools, hooks, dynamic slots, and stop subprocess cleanly!
	disabledRec, err := mgr.Disable(ctx, "demo.subproc-test")
	if err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if disabledRec.Enabled || disabledRec.Status != StatusStopped || mgr.IsEnabled("demo.subproc-test") {
		t.Fatalf("expected disabled stopped plugin, got %+v", disabledRec)
	}
	if _, exists := toolReg.Get("plugin_text_metrics"); exists {
		t.Fatalf("tool leaked after plugin Disable()")
	}
	if len(hookPipe.Hooks()) != 0 {
		t.Fatalf("hook leaked after plugin Disable()")
	}
	if len(mgr.ActiveSlots()) != 0 {
		t.Fatalf("UI slots leaked after plugin Disable(): %+v", mgr.ActiveSlots())
	}

	// 8. Uninstall purges plugin_kv and removes directory
	if err := mgr.Uninstall(ctx, "demo.subproc-test"); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if kvEntries, _ := mgr.KV().List(ctx, "demo.subproc-test"); len(kvEntries) != 0 {
		t.Fatalf("plugin_kv leaked after Uninstall(): %+v", kvEntries)
	}
}

func TestThemePackPlugin_InstallLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	mgr, _, _, _ := newTestPluginManager(t)

	// 1. Validate manifest rejects theme declarations without ui:themes permission
	badManifest := Manifest{
		ID:      "bad.theme-noperm",
		Name:    "No Perm Theme",
		Version: "1.0.0",
		Runtime: RuntimeFrontend,
		Themes: []ThemeDecl{{
			ID:   "ocean",
			Name: "Ocean",
			Base: "dark",
		}},
	}
	if err := badManifest.Validate(); err == nil {
		t.Fatalf("expected manifest validation error when ui:themes permission is missing")
	}

	// 2. Install a test Theme Pack plugin from a local directory
	themeSrc := t.TempDir()
	const testThemePluginID = "test.theme-pack"
	themeMan := Manifest{
		ID:          testThemePluginID,
		Name:        "Test Theme Pack",
		Version:     "1.0.0",
		Runtime:     RuntimeFrontend,
		Permissions: []string{PermThemeRegister},
		Themes: []ThemeDecl{
			{ID: "obsidian", Name: "Obsidian", Base: "dark", Tokens: map[string]string{"--owl-bg-canvas": "#101114"}},
			{ID: "nord", Name: "Nord", Base: "dark", Tokens: map[string]string{"--owl-bg-canvas": "#14181f"}},
			{ID: "paper", Name: "Paper", Base: "light", Tokens: map[string]string{"--owl-bg-canvas": "#f7f7f5"}},
		},
	}
	rawThemeMan, _ := json.MarshalIndent(themeMan, "", "  ")
	if err := os.WriteFile(filepath.Join(themeSrc, "plugin.json"), rawThemeMan, 0o644); err != nil {
		t.Fatalf("write theme plugin.json: %v", err)
	}
	rec, err := mgr.InstallFromDirectory(ctx, themeSrc)
	if err != nil {
		t.Fatalf("InstallFromDirectory(theme-pack) failed: %v", err)
	}
	if !rec.Enabled || len(rec.RegisteredThemes) != 3 {
		t.Fatalf("expected enabled theme pack with 3 themes, got %+v", rec)
	}

	themes := mgr.ActiveThemes()
	if len(themes) != 3 {
		t.Fatalf("expected 3 ActiveThemes(), got %d", len(themes))
	}
	if themes[0].FullID == "" || len(themes[0].Tokens) == 0 {
		t.Fatalf("expected populated FullID and Tokens on ActiveTheme, got %+v", themes[0])
	}

	// 3. Disabling theme plugin immediately removes its active themes
	if _, err := mgr.Disable(ctx, testThemePluginID); err != nil {
		t.Fatalf("Disable theme-pack failed: %v", err)
	}
	if got := mgr.ActiveThemes(); len(got) != 0 {
		t.Fatalf("expected 0 ActiveThemes() after Disable, got %d", len(got))
	}

	// 4. Re-enabling restores all 3 themes
	if _, err := mgr.Enable(ctx, testThemePluginID); err != nil {
		t.Fatalf("Enable theme-pack failed: %v", err)
	}
	if got := mgr.ActiveThemes(); len(got) != 3 {
		t.Fatalf("expected 3 ActiveThemes() after re-Enable, got %d", len(got))
	}
}

func TestSubprocessMarketPluginSearchPaginateGetAndDispose(t *testing.T) {
	ctx := context.Background()

	// 1. Manifest rejects market declaration without market:provide permission.
	badManifest := Manifest{
		ID:      "bad.market-noperm",
		Name:    "No Perm Market",
		Runtime: RuntimeSubprocess,
		Entry:   &EntrySpec{Command: "echo"},
		Market:  &MarketDecl{ID: "bad-market", Name: "Bad Market"},
	}
	if err := badManifest.Validate(); err == nil {
		t.Fatalf("expected manifest validation error when market:provide permission is missing")
	}

	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	reg := market.NewRegistry(nil)
	mgr := NewManager(Deps{
		AppCtx:          ctx,
		DB:              db,
		PluginsDir:      filepath.Join(tmp, "plugins"),
		DataDir:         tmp,
		ToolReg:         tools.NewRegistry(),
		HookPipe:        hook.NewPipeline(),
		MarketRegistrar: reg.RegisterProvider,
		AuditSink:       storage.NewLocalAuditSink(db),
	})
	t.Cleanup(func() { _ = mgr.Close() })

	// 2. Build a real subprocess market plugin using the test binary worker.
	pluginSrc := filepath.Join(tmp, "src-market-hub")
	if err := os.MkdirAll(pluginSrc, 0o755); err != nil {
		t.Fatalf("mkdir plugin src: %v", err)
	}
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	man := Manifest{
		ID:      "ext.skillhub-test",
		Name:    "External SkillHub Test",
		Version: "1.0.0",
		Runtime: RuntimeSubprocess,
		Entry: &EntrySpec{
			Command: exePath,
			Args:    []string{"-test.run=^TestHelperMarketPluginWorker$"},
			Env:     map[string]string{"OWL_TEST_HELPER_MARKET_WORKER": "1"},
		},
		Permissions: []string{PermMarketProvide},
		Market: &MarketDecl{
			ID:   "ext.skillhub-test",
			Name: "SkillHub 外部测试源",
		},
	}
	rawMan, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(pluginSrc, "plugin.json"), rawMan, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}

	rec, err := mgr.InstallFromDirectory(ctx, pluginSrc)
	if err != nil {
		t.Fatalf("InstallFromDirectory market plugin: %v", err)
	}
	if rec.Status != StatusRunning || rec.RegisteredMarket != "ext.skillhub-test" {
		t.Fatalf("expected running market plugin, got %+v", rec)
	}

	// 3. Source appears in MarketRegistry.ListSources.
	sources, err := reg.ListSources(ctx)
	if err != nil || len(sources) != 1 || sources[0].ID != "ext.skillhub-test" || sources[0].Kind != "plugin" {
		t.Fatalf("unexpected market sources: %+v err=%v", sources, err)
	}

	// 4. Paginated search over subprocess JSON-RPC (`market.search`).
	page1, err := reg.SearchPage(ctx, sdk.MarketQuery{
		SourceID: "ext.skillhub-test",
		Kind:     "skill",
		Page:     1,
		PageSize: 3,
	})
	if err != nil {
		t.Fatalf("SearchPage p1: %v", err)
	}
	if page1.Total < 6 || len(page1.Items) != 3 || !page1.HasMore {
		t.Fatalf("unexpected page1: total=%d len=%d hasMore=%v", page1.Total, len(page1.Items), page1.HasMore)
	}
	// Verify search response stripped heavy SKILL.md body (lazy loading).
	if page1.Items[0].SkillTemplate != nil && page1.Items[0].SkillTemplate.Content != "" {
		t.Fatalf("expected lazy search result without full SKILL.md content")
	}

	// 5. GetItem lazily fetches full SKILL.md template (`market.get_item`).
	fullItem, err := reg.GetItem(ctx, page1.Items[0].ID)
	if err != nil {
		t.Fatalf("GetItem(%s): %v", page1.Items[0].ID, err)
	}
	if fullItem.SkillTemplate == nil || strings.TrimSpace(fullItem.SkillTemplate.Content) == "" {
		t.Fatalf("expected full SKILL.md content from GetItem, got %+v", fullItem)
	}

	// 6. Disabling plugin cleanly disposes its market source via PluginScope LIFO!
	if _, err := mgr.Disable(ctx, "ext.skillhub-test"); err != nil {
		t.Fatalf("Disable market plugin: %v", err)
	}
	sourcesAfter, _ := reg.ListSources(ctx)
	if len(sourcesAfter) != 0 {
		t.Fatalf("expected 0 sources after disabling market plugin, got %+v", sourcesAfter)
	}
}
