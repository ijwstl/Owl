package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/plugin"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestUnifiedPluginSystem_HTTPAndCSPAndSDKBridge(t *testing.T) {
	ctx := context.Background()
	k, err := New(ctx, Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	// Seed one session so AgentSDK session.list returns real data
	_, err = k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Plugin E2E Chat",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	// Build a minimal self-contained frontend micro-app fixture directory
	const testPluginID = "test.scratchpad-app"
	srcDir := t.TempDir()
	man := plugin.Manifest{
		ID:          testPluginID,
		Name:        "Test Scratchpad App",
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeFrontend,
		Permissions: []string{plugin.PermStorageKV, plugin.PermSessionRead, plugin.PermUIToast},
		UI: &plugin.UIDecl{
			Slots: []plugin.SlotDecl{
				{
					ID:     testPluginID + ".sidebar",
					Slot:   "sidebar.apps",
					Tier:   "iframe",
					Key:    testPluginID + ".sidebar",
					Title:  "Scratchpad",
					Iframe: &plugin.IframeSlotSpec{Title: "Scratchpad", Entry: "index.html", KeepAlive: true},
				},
				{
					ID:     testPluginID + ".details",
					Slot:   "details.tabs",
					Tier:   "iframe",
					Key:    "scratchpad",
					Title:  "Scratchpad",
					Iframe: &plugin.IframeSlotSpec{Title: "Scratchpad", Entry: "index.html", KeepAlive: true},
				},
			},
		},
	}
	rawMan, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), rawMan, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "index.html"), []byte("<!doctype html><html><body>Test Micro-App</body></html>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	ts := httptest.NewServer(NewHTTPMiddleware(k)(nil))
	defer ts.Close()

	// 1. Install frontend micro-app via /api/v1/plugins/install-dir
	installBody, _ := json.Marshal(map[string]string{"path": srcDir})
	resp, err := http.Post(ts.URL+"/api/v1/plugins/install-dir", "application/json", bytes.NewReader(installBody))
	if err != nil {
		t.Fatalf("install-dir: %v", err)
	}
	var installed plugin.PluginRecord
	_ = json.NewDecoder(resp.Body).Decode(&installed)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || installed.Status != plugin.StatusRunning {
		t.Fatalf("expected 201 running plugin, got status=%d rec=%+v", resp.StatusCode, installed)
	}

	// 2. Active slots endpoint returns both sidebar.apps and details.tabs slots
	slotsResp, err := http.Get(ts.URL + "/api/v1/plugins/active-slots")
	if err != nil {
		t.Fatalf("active-slots: %v", err)
	}
	var slots []plugin.ActiveSlot
	_ = json.NewDecoder(slotsResp.Body).Decode(&slots)
	_ = slotsResp.Body.Close()
	if len(slots) != 2 {
		t.Fatalf("expected 2 active slots for test micro-app, got %d: %+v", len(slots), slots)
	}

	// 3. Sandboxed asset serving returns 200 with strict CSP header
	assetResp, err := http.Get(ts.URL + "/plugins/" + testPluginID + "/index.html")
	if err != nil {
		t.Fatalf("get index.html: %v", err)
	}
	_ = assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for enabled plugin asset, got %d", assetResp.StatusCode)
	}
	if csp := assetResp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("expected strict CSP header, got %q", csp)
	}

	// 4. Host-governed AgentSDK RPC: storage.set -> storage.get -> session.list
	sdkCall := func(method string, params map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		r, rerr := http.Post(ts.URL+"/api/v1/plugins/"+testPluginID+"/sdk", "application/json", bytes.NewReader(b))
		if rerr != nil {
			t.Fatalf("sdk %s: %v", method, rerr)
		}
		defer func() { _ = r.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	if code, _ := sdkCall("storage.set", map[string]any{"key": "hello", "value": "你好世界"}); code != http.StatusOK {
		t.Fatalf("expected 200 on storage.set, got %d", code)
	}
	code, getRes := sdkCall("storage.get", map[string]any{"key": "hello"})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on storage.get, got %d", code)
	}
	resMap, _ := getRes["result"].(map[string]any)
	if resMap["value"] != "你好世界" {
		t.Fatalf("unexpected storage.get value: %+v", getRes)
	}
	code, sessRes := sdkCall("session.list", nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 on session.list, got %d", code)
	}
	sessResult, _ := sessRes["result"].(map[string]any)
	sessionsList, _ := sessResult["sessions"].([]any)
	if len(sessionsList) != 1 {
		t.Fatalf("expected 1 session from AgentSDK session.list, got %+v", sessRes)
	}

	// 5. Disabling plugin immediately blocks /plugins/{id}/* with 403 and clears active slots
	disResp, err := http.Post(ts.URL+"/api/v1/plugins/"+testPluginID+"/disable", "application/json", nil)
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	_ = disResp.Body.Close()
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on disable, got %d", disResp.StatusCode)
	}

	blockedResp, err := http.Get(ts.URL + "/plugins/" + testPluginID + "/index.html")
	if err != nil {
		t.Fatalf("get disabled asset: %v", err)
	}
	_ = blockedResp.Body.Close()
	if blockedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disabled plugin asset, got %d", blockedResp.StatusCode)
	}

	slotsResp2, _ := http.Get(ts.URL + "/api/v1/plugins/active-slots")
	var slotsAfter []plugin.ActiveSlot
	_ = json.NewDecoder(slotsResp2.Body).Decode(&slotsAfter)
	_ = slotsResp2.Body.Close()
	if len(slotsAfter) != 0 {
		t.Fatalf("expected 0 active slots after disable, got %+v", slotsAfter)
	}

	// 6. Uninstall removes plugin cleanly
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/plugins/"+testPluginID, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("delete plugin: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on uninstall, got %d", delResp.StatusCode)
	}
}

func TestFileEditorExtensionPoint_BuiltinExcalidrawAndSandboxedThirdParty(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	rwDir := t.TempDir()
	roDir := t.TempDir()
	outsideDir := t.TempDir()

	excalidrawPath := filepath.Join(rwDir, "arch.excalidraw")
	if err := os.WriteFile(excalidrawPath, []byte(`{"type":"excalidraw","version":2,"elements":[]}`), 0o644); err != nil {
		t.Fatalf("write arch.excalidraw: %v", err)
	}
	envPath := filepath.Join(rwDir, ".env")
	if err := os.WriteFile(envPath, []byte("SECRET_KEY=topsecret\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	roDiagramPath := filepath.Join(roDir, "locked.excalidraw")
	if err := os.WriteFile(roDiagramPath, []byte(`{"type":"excalidraw","version":2,"elements":[]}`), 0o644); err != nil {
		t.Fatalf("write locked.excalidraw: %v", err)
	}
	outsideExcalidraw := filepath.Join(outsideDir, "outside.excalidraw")
	if err := os.WriteFile(outsideExcalidraw, []byte(`{"type":"excalidraw","version":2,"elements":[]}`), 0o644); err != nil {
		t.Fatalf("write outside.excalidraw: %v", err)
	}
	customDiagramPath := filepath.Join(rwDir, "flow.diagram")
	if err := os.WriteFile(customDiagramPath, []byte("node A -> B"), 0o644); err != nil {
		t.Fatalf("write flow.diagram: %v", err)
	}

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "editor-ws", "", []string{rwDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := svc.Workspaces.AddPath(ctx, ws.ID, roDir, true); err != nil {
		t.Fatalf("add readonly path: %v", err)
	}

	ts := httptest.NewServer(NewHTTPMiddleware(k)(nil))

	sdkCall := func(pluginID, method string, params map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		r, rerr := http.Post(ts.URL+"/api/v1/plugins/"+pluginID+"/sdk", "application/json", bytes.NewReader(b))
		if rerr != nil {
			t.Fatalf("sdk %s/%s: %v", pluginID, method, rerr)
		}
		defer func() { _ = r.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	// 1. Built-in Excalidraw plugin is automatically mounted and advertised via /api/v1/plugins/file-editors.
	edResp, err := http.Get(ts.URL + "/api/v1/plugins/file-editors")
	if err != nil {
		t.Fatalf("GET file-editors: %v", err)
	}
	var editors []plugin.ActiveFileEditor
	_ = json.NewDecoder(edResp.Body).Decode(&editors)
	_ = edResp.Body.Close()
	if len(editors) != 1 || editors[0].PluginID != "builtin.excalidraw" || editors[0].NativeKey != "excalidraw" || !editors[0].CanEdit {
		t.Fatalf("expected built-in Excalidraw file editor active on boot, got %+v", editors)
	}

	// 2. Built-in Excalidraw reads and saves .excalidraw inside writable workspace root.
	code, readRes := sdkCall("builtin.excalidraw", "file.read", map[string]any{
		"path":         excalidrawPath,
		"workspace_id": ws.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on excalidraw file.read, got %d (%+v)", code, readRes)
	}
	resultMap, _ := readRes["result"].(map[string]any)
	if resultMap["read_only"] != false || !strings.Contains(resultMap["content"].(string), `"excalidraw"`) {
		t.Fatalf("unexpected file.read result: %+v", resultMap)
	}

	updatedScene := `{"type":"excalidraw","version":2,"elements":[{"id":"box-1"}]}`
	code, saveRes := sdkCall("builtin.excalidraw", "file.save", map[string]any{
		"path":         excalidrawPath,
		"workspace_id": ws.ID,
		"content":      updatedScene,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 on excalidraw file.save, got %d (%+v)", code, saveRes)
	}
	diskBytes, err := os.ReadFile(excalidrawPath)
	if err != nil || string(diskBytes) != updatedScene {
		t.Fatalf("expected saved scene on disk, got %q err=%v", string(diskBytes), err)
	}

	// 3. Security checks: extension scope (.env blocked), readonly mount write blocked, outside workspace blocked.
	if code, _ := sdkCall("builtin.excalidraw", "file.read", map[string]any{"path": envPath, "workspace_id": ws.ID}); code != http.StatusForbidden {
		t.Fatalf("expected 403 reading .env via excalidraw plugin, got %d", code)
	}
	if code, _ := sdkCall("builtin.excalidraw", "file.save", map[string]any{"path": roDiagramPath, "workspace_id": ws.ID, "content": "{}"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 writing to readonly workspace mount, got %d", code)
	}
	if code, _ := sdkCall("builtin.excalidraw", "file.read", map[string]any{"path": outsideExcalidraw, "workspace_id": ws.ID}); code != http.StatusForbidden {
		t.Fatalf("expected 403 reading outside workspace root, got %d", code)
	}

	// 4. Third-party frontend plugin declaring file_editors works through the exact same SDK bridge.
	const customID = "test.diagram-editor"
	customSrc := t.TempDir()
	customMan := plugin.Manifest{
		ID:      customID,
		Name:    "Custom Diagram Editor",
		Version: "1.0.0",
		Runtime: plugin.RuntimeFrontend,
		Permissions: []string{
			plugin.PermFileEditorsRegister,
			plugin.PermWorkspaceFileRead,
			plugin.PermWorkspaceFileWrite,
		},
		FileEditors: []plugin.FileEditorDecl{
			{
				ID:         "diagram.viewer",
				Title:      "Diagram Studio",
				Extensions: []string{".diagram"},
				Entry:      "editor.html",
				CanEdit:    true,
				Priority:   50,
			},
		},
	}
	rawCustomMan, _ := json.MarshalIndent(customMan, "", "  ")
	_ = os.WriteFile(filepath.Join(customSrc, "plugin.json"), rawCustomMan, 0o644)
	_ = os.WriteFile(filepath.Join(customSrc, "editor.html"), []byte("<!doctype html><html><body>Custom Editor</body></html>"), 0o644)

	installBody, _ := json.Marshal(map[string]string{"path": customSrc})
	instResp, err := http.Post(ts.URL+"/api/v1/plugins/install-dir", "application/json", bytes.NewReader(installBody))
	if err != nil {
		t.Fatalf("install custom file editor: %v", err)
	}
	_ = instResp.Body.Close()
	if instResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 installing custom file editor, got %d", instResp.StatusCode)
	}

	edResp2, _ := http.Get(ts.URL + "/api/v1/plugins/file-editors")
	var editors2 []plugin.ActiveFileEditor
	_ = json.NewDecoder(edResp2.Body).Decode(&editors2)
	_ = edResp2.Body.Close()
	if len(editors2) != 2 || editors2[1].URL != "/plugins/"+customID+"/editor.html" {
		t.Fatalf("expected 2 active file editors including third-party iframe URL, got %+v", editors2)
	}

	if code, _ := sdkCall(customID, "file.save", map[string]any{
		"path":         customDiagramPath,
		"workspace_id": ws.ID,
		"content":      "node A -> B -> C",
	}); code != http.StatusOK {
		t.Fatalf("expected 200 saving .diagram via custom plugin, got %d", code)
	}
	if code, _ := sdkCall(customID, "file.read", map[string]any{
		"path":         excalidrawPath,
		"workspace_id": ws.ID,
	}); code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-extension read (.excalidraw via .diagram plugin), got %d", code)
	}

	// 5. Built-in plugin cannot be uninstalled, and disabling persists across Kernel restarts.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/plugins/builtin.excalidraw", nil)
	delResp, _ := http.DefaultClient.Do(delReq)
	_ = delResp.Body.Close()
	if delResp.StatusCode == http.StatusOK {
		t.Fatal("expected built-in plugin uninstall to be rejected")
	}

	disResp, _ := http.Post(ts.URL+"/api/v1/plugins/builtin.excalidraw/disable", "application/json", nil)
	_ = disResp.Body.Close()
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 disabling builtin.excalidraw, got %d", disResp.StatusCode)
	}
	if code, _ := sdkCall("builtin.excalidraw", "file.read", map[string]any{"path": excalidrawPath, "workspace_id": ws.ID}); code != http.StatusForbidden {
		t.Fatalf("expected 403 after disabling builtin.excalidraw, got %d", code)
	}

	ts.Close()
	_ = k.Close()

	// Reboot Kernel against same DataDir and verify builtin.excalidraw stays disabled.
	k2, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("reboot kernel: %v", err)
	}
	defer func() { _ = k2.Close() }()
	rec, err := k2.Plugins.Get("builtin.excalidraw")
	if err != nil {
		t.Fatalf("Get builtin.excalidraw after reboot: %v", err)
	}
	if rec.Enabled {
		t.Fatalf("expected builtin.excalidraw enabled=false to persist across kernel restart")
	}
}
