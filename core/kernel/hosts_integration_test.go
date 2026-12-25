package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/hosts"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
)

func TestTwoKernelLANMultiHostEndToEnd(t *testing.T) {
	ctx := context.Background()

	// Boot Remote Kernel with ephemeral loopback remote server enabled.
	remoteKernel, err := New(ctx, Options{
		AppCtx:           ctx,
		DataDir:          t.TempDir(),
		SecretStore:      storage.NewMemorySecretStore(),
		AppVersion:       "0.5.0-remote",
		RemoteListenHost: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("boot remote kernel: %v", err)
	}
	defer func() { _ = remoteKernel.Close() }()

	remoteSt, err := remoteKernel.Hosts.UpdateLocalServer(ctx, hosts.LocalServerConfig{
		Enabled:     true,
		Port:        0,
		DisplayName: "Remote-Workstation",
	})
	if err != nil {
		t.Fatalf("enable remote LAN server: %v", err)
	}
	if !remoteSt.Running || remoteSt.PairingURI == "" {
		t.Fatalf("expected running remote server with pairing URI, got %+v", remoteSt)
	}

	// Boot Controller Kernel + HTTP middleware.
	ctrlKernel, err := New(ctx, Options{
		AppCtx:           ctx,
		DataDir:          t.TempDir(),
		SecretStore:      storage.NewMemorySecretStore(),
		AppVersion:       "0.5.0-ctrl",
		RemoteListenHost: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("boot controller kernel: %v", err)
	}
	defer func() { _ = ctrlKernel.Close() }()

	ctrlHTTP := NewHTTPMiddleware(ctrlKernel)(nil)

	// Subscribe to controller EventBus to assert live remote SSE relay arrives as `host.event`.
	relayedCh := make(chan session.BusEvent, 16)
	unsub := ctrlKernel.Bus.Subscribe("", func(evt session.BusEvent) {
		if evt.Type == session.BusEventHostEvent {
			select {
			case relayedCh <- evt:
			default:
			}
		}
	})
	defer func() { _ = unsub() }()

	// 1. Pair remote host via Controller REST API `POST /api/v1/hosts`.
	pairBody, _ := json.Marshal(map[string]any{
		"pairing_uri": remoteSt.PairingURI,
	})
	pairRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(pairRec, httptest.NewRequest(http.MethodPost, "/api/v1/hosts", bytes.NewReader(pairBody)))
	if pairRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/hosts expected 201, got %d: %s", pairRec.Code, pairRec.Body.String())
	}
	var hostView hosts.RemoteHostView
	if err := json.Unmarshal(pairRec.Body.Bytes(), &hostView); err != nil {
		t.Fatalf("decode paired host view: %v", err)
	}
	if hostView.ID == "" || hostView.Status != hosts.StatusLive || hostView.AppVersion != "0.5.0-remote" {
		t.Fatalf("unexpected paired host view: %+v", hostView)
	}

	// 2. Browse a directory on the remote host via `/api/v1/hosts/{id}/api/v1/system/browse-dirs`.
	remoteProjectDir := filepath.Join(t.TempDir(), "remote-repo")
	if err := os.MkdirAll(filepath.Join(remoteProjectDir, "src"), 0o755); err != nil {
		t.Fatalf("mkdir remoteProjectDir: %v", err)
	}
	browseRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(browseRec, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+hostView.ID+"/api/v1/system/browse-dirs?path="+remoteProjectDir, nil))
	if browseRec.Code != http.StatusOK {
		t.Fatalf("remote browse-dirs expected 200, got %d: %s", browseRec.Code, browseRec.Body.String())
	}
	var browseRes hosts.DirBrowseResult
	if err := json.Unmarshal(browseRec.Body.Bytes(), &browseRes); err != nil {
		t.Fatalf("decode browseRes: %v", err)
	}
	if len(browseRes.Entries) != 1 || browseRes.Entries[0].Name != "src" {
		t.Fatalf("expected remote dir entry 'src', got %+v", browseRes.Entries)
	}

	// 3. Create a workspace and session on the remote host via controller proxy.
	wsBody, _ := json.Marshal(map[string]any{
		"name":  "Remote Project",
		"paths": []string{remoteProjectDir},
	})
	wsRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(wsRec, httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+hostView.ID+"/api/v1/workspaces", bytes.NewReader(wsBody)))
	if wsRec.Code != http.StatusCreated {
		t.Fatalf("remote create workspace expected 201, got %d: %s", wsRec.Code, wsRec.Body.String())
	}

	// Verify strict execution host isolation: controller has 0 local workspaces, remote has 1!
	localWS, err := ctrlKernel.Workspaces.List(ctx)
	if err != nil {
		t.Fatalf("list local workspaces: %v", err)
	}
	if len(localWS) != 0 {
		t.Fatalf("expected 0 local workspaces on controller, got %d", len(localWS))
	}
	remoteWS, err := remoteKernel.Workspaces.List(ctx)
	if err != nil {
		t.Fatalf("list remote workspaces: %v", err)
	}
	if len(remoteWS) != 1 || remoteWS[0].Name != "Remote Project" {
		t.Fatalf("expected 1 workspace on remote kernel, got %+v", remoteWS)
	}

	// 4. Create a session on the remote host and verify SSE relay delivers `host.event` to controller Bus.
	sessBody, _ := json.Marshal(map[string]any{
		"title":        "Remote Session Alpha",
		"mode":         "task",
		"workspace_id": remoteWS[0].ID,
	})
	sessRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(sessRec, httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+hostView.ID+"/api/v1/sessions", bytes.NewReader(sessBody)))
	if sessRec.Code != http.StatusCreated {
		t.Fatalf("remote create session expected 201, got %d: %s", sessRec.Code, sessRec.Body.String())
	}
	// Trigger a live session title update on remote so SSE relay publishes an event.
	remoteSessions, err := remoteKernel.Sessions.ListSessions(ctx, session.ListSessionsFilter{})
	if err != nil || len(remoteSessions) != 1 {
		t.Fatalf("expected 1 remote session, got len=%d err=%v", len(remoteSessions), err)
	}
	if err := remoteKernel.Sessions.UpdateTitle(ctx, remoteSessions[0].ID, "Remote Session Renamed"); err != nil {
		t.Fatalf("remote UpdateTitle failed: %v", err)
	}

	select {
	case ev := <-relayedCh:
		relay, ok := ev.Payload.(hosts.RemoteEventRelay)
		if !ok {
			t.Fatalf("expected hosts.RemoteEventRelay payload, got %T", ev.Payload)
		}
		if relay.HostID != hostView.ID {
			t.Fatalf("expected relayed HostID %q, got %q", hostView.ID, relay.HostID)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for controller EventBus to receive relayed remote SSE event")
	}

	// 5. Verify anti-loop & zero token leak: remote proxy cannot access `/api/v1/hosts/*`.
	nestedRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(nestedRec, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/"+hostView.ID+"/api/v1/hosts/local-server", nil))
	if nestedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 blocking nested /hosts/* proxy, got %d: %s", nestedRec.Code, nestedRec.Body.String())
	}

	// 6. Verify direct authenticated remote call to `/api/v1/hosts/local-server` strips pairing_uri & token_preview,
	//    and `GET /api/v1/hosts` rejects remote callers with 403.
	parsedPair, err := hosts.ParsePairingURI(remoteSt.PairingURI)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	directReq, _ := http.NewRequest(http.MethodGet, parsedPair.URL+"/api/v1/hosts/local-server", nil)
	directReq.Header.Set("Authorization", "Bearer "+parsedPair.Token)
	directResp, err := http.DefaultClient.Do(directReq)
	if err != nil {
		t.Fatalf("direct local-server get failed: %v", err)
	}
	var sanitized hosts.LocalServerStatus
	_ = json.NewDecoder(directResp.Body).Decode(&sanitized)
	_ = directResp.Body.Close()
	if sanitized.PairingURI != "" || sanitized.TokenPreview != "" {
		t.Fatalf("remote caller must never receive pairing_uri or token_preview, got %+v", sanitized)
	}

	directListReq, _ := http.NewRequest(http.MethodGet, parsedPair.URL+"/api/v1/hosts", nil)
	directListReq.Header.Set("Authorization", "Bearer "+parsedPair.Token)
	directListResp, err := http.DefaultClient.Do(directListReq)
	if err != nil {
		t.Fatalf("direct hosts list failed: %v", err)
	}
	_ = directListResp.Body.Close()
	if directListResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when remote caller lists remote's paired hosts, got %d", directListResp.StatusCode)
	}
}
