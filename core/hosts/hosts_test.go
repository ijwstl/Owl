package hosts

import (
	"context"
	"encoding/json"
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
)

func TestPairingURIRoundTrip(t *testing.T) {
	uri, err := EncodePairingURI(PairingPayload{
		Name:  "Office-Mac",
		URL:   "http://192.168.1.50:18422/",
		Token: "deadbeef0123456789abcdef01234567",
	})
	if err != nil {
		t.Fatalf("EncodePairingURI failed: %v", err)
	}
	if !strings.HasPrefix(uri, PairingSchemePrefix) {
		t.Fatalf("expected prefix %q, got %q", PairingSchemePrefix, uri)
	}

	parsed, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("ParsePairingURI failed: %v", err)
	}
	if parsed.Version != 1 || parsed.Name != "Office-Mac" || parsed.URL != "http://192.168.1.50:18422" || parsed.Token != "deadbeef0123456789abcdef01234567" {
		t.Fatalf("unexpected parsed payload: %+v", parsed)
	}

	if _, err := ParsePairingURI("http://not-owl-host"); err == nil {
		t.Fatalf("expected error for invalid scheme")
	}
	if _, err := EncodePairingURI(PairingPayload{URL: "http://127.0.0.1:18422", Token: ""}); err == nil {
		t.Fatalf("expected error for empty token")
	}
}

func TestBrowseDirectories(t *testing.T) {
	root := t.TempDir()
	mustMkdir := func(name string) {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}
	mustMkdir("zebra")
	mustMkdir("Alpha")
	mustMkdir(".hidden-dir")
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	res, err := BrowseDirectories(root)
	if err != nil {
		t.Fatalf("BrowseDirectories failed: %v", err)
	}
	if res.CurrentPath != root {
		t.Fatalf("expected current_path %q, got %q", root, res.CurrentPath)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("expected 3 dir entries (ignoring plain.txt), got %d: %+v", len(res.Entries), res.Entries)
	}
	// Non-hidden sorted case-insensitively first, hidden last.
	if res.Entries[0].Name != "Alpha" || res.Entries[1].Name != "zebra" || res.Entries[2].Name != ".hidden-dir" || !res.Entries[2].IsHidden {
		t.Fatalf("unexpected entry sort order: %+v", res.Entries)
	}
}

func TestLocalServerAuthRotationAndTwoNodeProxySSE(t *testing.T) {
	ctx := context.Background()

	// Setup Remote Node DB + Secrets + mock API handler (app/info, echo, events SSE)
	remoteDB, err := storage.Open(ctx, filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatalf("open remote db: %v", err)
	}
	defer func() { _ = remoteDB.Close() }()
	remoteSecrets := storage.NewMemorySecretStore()

	sseTriggerCh := make(chan string, 4)
	remoteHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsRemoteRequest(r.Context()) {
			t.Errorf("expected IsRemoteRequest(ctx) == true inside LAN handler for %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/app/info":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"app_name":    "Owl",
				"app_version": "0.9.9-remote",
				"os":          "linux",
				"arch":        "amd64",
				"hostname":    "build-box",
			})
		case "/api/v1/echo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path":  r.URL.Path,
				"query": r.URL.RawQuery,
				"hop":   r.Header.Get(ProxyHopHeader),
			})
		case "/api/v1/events":
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flush", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, ": connected\n\n")
			flusher.Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case msg := <-sseTriggerCh:
					_, _ = fmt.Fprintf(w, "event: session.updated\ndata: %s\n\n", msg)
					flusher.Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	})

	remoteMgr := NewManager(ManagerDeps{
		AppCtx:         ctx,
		DB:             remoteDB,
		Secrets:        remoteSecrets,
		ListenHost:     "127.0.0.1",
		HandlerFactory: func() http.Handler { return remoteHandler },
	})
	defer func() { _ = remoteMgr.Close() }()

	// Default disabled.
	st0 := remoteMgr.LocalServerStatus()
	if st0.Enabled || st0.Running {
		t.Fatalf("expected local remote server disabled by default, got %+v", st0)
	}

	// Enable on ephemeral loopback port.
	st, err := remoteMgr.UpdateLocalServer(ctx, LocalServerConfig{
		Enabled:     true,
		Port:        0,
		DisplayName: "Build-Box",
	})
	if err != nil {
		t.Fatalf("UpdateLocalServer enable failed: %v", err)
	}
	if !st.Enabled || !st.Running || st.PairingURI == "" || st.PrimaryURL == "" {
		t.Fatalf("expected running local remote server with pairing URI, got %+v", st)
	}
	// Verify token is stored ONLY in Keychain, not in SQLite app_settings.
	var storedCfg LocalServerConfig
	if ok, err := remoteDB.GetSetting(ctx, LocalServerConfigKey, &storedCfg); err != nil || !ok || !storedCfg.Enabled {
		t.Fatalf("expected non-sensitive config persisted in app_settings, got ok=%v err=%v cfg=%+v", ok, err, storedCfg)
	}
	if tok, err := remoteSecrets.Get(LocalTokenSecretKey); err != nil || len(tok) < 32 {
		t.Fatalf("expected local access token in SecretStore, got err=%v len=%d", err, len(tok))
	}

	// Unauthenticated request directly against remote LAN listener must return 401.
	resp, err := http.Get(st.PrimaryURL + "/api/v1/app/info")
	if err != nil {
		t.Fatalf("direct unauth get failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated LAN call, got %d", resp.StatusCode)
	}

	// Setup Controller Node DB + Secrets + event capture.
	ctrlDB, err := storage.Open(ctx, filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatalf("open controller db: %v", err)
	}
	defer func() { _ = ctrlDB.Close() }()
	ctrlSecrets := storage.NewMemorySecretStore()

	var (
		relayMu sync.Mutex
		relayed []RemoteEventRelay
		relayCh = make(chan RemoteEventRelay, 8)
	)

	ctrlMgr := NewManager(ManagerDeps{
		AppCtx:     ctx,
		DB:         ctrlDB,
		Secrets:    ctrlSecrets,
		ListenHost: "127.0.0.1",
		OnRemoteEvent: func(ev RemoteEventRelay) {
			relayMu.Lock()
			relayed = append(relayed, ev)
			relayMu.Unlock()
			select {
			case relayCh <- ev:
			default:
			}
		},
	})
	defer func() { _ = ctrlMgr.Close() }()

	// Pair remote node via owl-host:// URI.
	paired, err := ctrlMgr.Create(ctx, CreateRemoteHostInput{
		PairingURI: st.PairingURI,
	})
	if err != nil {
		t.Fatalf("controller Create via pairing URI failed: %v", err)
	}
	if paired.Status != StatusLive || paired.Name != "Build-Box" || paired.Platform != "linux/amd64" || paired.AppVersion != "0.9.9-remote" {
		t.Fatalf("unexpected paired host view: %+v", paired)
	}

	// Verify reverse proxy forwards REST request with Bearer auth and query params.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+paired.ID+"/api/v1/echo?foo=bar", nil)
	ctrlMgr.ProxyHTTP(rec, req, paired.ID, "/echo")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from ProxyHTTP, got %d: %s", rec.Code, rec.Body.String())
	}
	var echoBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &echoBody); err != nil {
		t.Fatalf("unmarshal echo: %v", err)
	}
	if echoBody["query"] != "foo=bar" || echoBody["hop"] != "1" {
		t.Fatalf("unexpected proxied echo response: %+v", echoBody)
	}

	// Strict boundary checks:
	// 1. Nested /hosts/* proxy is forbidden (403).
	recNested := httptest.NewRecorder()
	ctrlMgr.ProxyHTTP(recNested, httptest.NewRequest(http.MethodGet, "/", nil), paired.ID, "/hosts/local-server")
	if recNested.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for nested /hosts proxy, got %d", recNested.Code)
	}
	// 2. Unknown host returns 404 (never falls back to local).
	recUnknown := httptest.NewRecorder()
	ctrlMgr.ProxyHTTP(recUnknown, httptest.NewRequest(http.MethodGet, "/", nil), "host_missing", "/echo")
	if recUnknown.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown host, got %d", recUnknown.Code)
	}

	// Verify SSE event relay from remote node into controller callback.
	sseTriggerCh <- `{"type":"session.updated","session_id":"sess_remote_1","payload":{"title":"Remote Build"}}`
	select {
	case ev := <-relayCh:
		if ev.HostID != paired.ID || ev.EventType != "session.updated" || ev.SessionID != "sess_remote_1" {
			t.Fatalf("unexpected relayed event: %+v", ev)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for relayed remote SSE event")
	}

	// Rotate token on remote host -> controller proxy immediately gets 401 and status becomes refused.
	if _, err := remoteMgr.RotateLocalToken(ctx); err != nil {
		t.Fatalf("RotateLocalToken failed: %v", err)
	}
	recAfterRotate := httptest.NewRecorder()
	ctrlMgr.ProxyHTTP(recAfterRotate, httptest.NewRequest(http.MethodGet, "/", nil), paired.ID, "/echo")
	if recAfterRotate.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after remote token rotation, got %d", recAfterRotate.Code)
	}
	probedAfterRotate, err := ctrlMgr.Probe(ctx, paired.ID)
	if err != nil {
		t.Fatalf("Probe after rotate failed: %v", err)
	}
	if probedAfterRotate.Status != StatusRefused {
		t.Fatalf("expected StatusRefused after token rotation, got %s", probedAfterRotate.Status)
	}

	// Shut down remote server -> controller proxy returns 502 and status becomes unverifiable.
	if err := remoteMgr.Close(); err != nil {
		t.Fatalf("close remote manager: %v", err)
	}
	recDown := httptest.NewRecorder()
	ctrlMgr.ProxyHTTP(recDown, httptest.NewRequest(http.MethodGet, "/", nil), paired.ID, "/echo")
	if recDown.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when remote server is down, got %d", recDown.Code)
	}
	viewDown, err := ctrlMgr.Get(ctx, paired.ID)
	if err != nil {
		t.Fatalf("Get after remote shutdown failed: %v", err)
	}
	if viewDown.Status != StatusUnverifiable {
		t.Fatalf("expected StatusUnverifiable when remote is down, got %s", viewDown.Status)
	}
}
