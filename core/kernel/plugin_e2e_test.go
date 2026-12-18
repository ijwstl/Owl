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
