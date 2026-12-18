package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/pkg/sdk"
)

// TestHelperPluginWorker lets tests spawn a genuine external subprocess using the compiled test binary.
func TestHelperPluginWorker(t *testing.T) {
	if os.Getenv("OWL_TEST_HELPER_PLUGIN_WORKER") != "1" {
		return
	}
	os.Exit(RunDemoInspectorWorker())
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

	// 2. Install built-in Studio Theme Pack demo plugin
	rec, err := mgr.InstallDemo(ctx, DemoThemePackID)
	if err != nil {
		t.Fatalf("InstallDemo(theme-pack) failed: %v", err)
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
	if _, err := mgr.Disable(ctx, DemoThemePackID); err != nil {
		t.Fatalf("Disable theme-pack failed: %v", err)
	}
	if got := mgr.ActiveThemes(); len(got) != 0 {
		t.Fatalf("expected 0 ActiveThemes() after Disable, got %d", len(got))
	}

	// 4. Re-enabling restores all 3 themes
	if _, err := mgr.Enable(ctx, DemoThemePackID); err != nil {
		t.Fatalf("Enable theme-pack failed: %v", err)
	}
	if got := mgr.ActiveThemes(); len(got) != 3 {
		t.Fatalf("expected 3 ActiveThemes() after re-Enable, got %d", len(got))
	}
}
