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
	"github.com/owl-agent/owl/core/lanroom"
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

func TestTwoKernelManagedFleetGroupRoomAndPolicyPropagation(t *testing.T) {
	ctx := context.Background()

	// Boot Remote Kernel (managed device) with loopback remote server enabled.
	remoteKernel, err := New(ctx, Options{
		AppCtx:           ctx,
		DataDir:          t.TempDir(),
		SecretStore:      storage.NewMemorySecretStore(),
		AppVersion:       "0.6.0-remote",
		RemoteListenHost: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("boot remote kernel: %v", err)
	}
	defer func() { _ = remoteKernel.Close() }()

	remoteSt, err := remoteKernel.Hosts.UpdateLocalServer(ctx, hosts.LocalServerConfig{
		Enabled:     true,
		Port:        0,
		DisplayName: "Remote-GPU-Box",
	})
	if err != nil {
		t.Fatalf("enable remote server: %v", err)
	}

	// Boot Controller Kernel + HTTP middleware.
	ctrlKernel, err := New(ctx, Options{
		AppCtx:           ctx,
		DataDir:          t.TempDir(),
		SecretStore:      storage.NewMemorySecretStore(),
		AppVersion:       "0.6.0-ctrl",
		RemoteListenHost: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("boot controller kernel: %v", err)
	}
	defer func() { _ = ctrlKernel.Close() }()

	ctrlHTTP := NewHTTPMiddleware(ctrlKernel)(nil)

	// 1. Pair remote host via Phase 6.
	pairBody, _ := json.Marshal(map[string]any{"pairing_uri": remoteSt.PairingURI})
	pairRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(pairRec, httptest.NewRequest(http.MethodPost, "/api/v1/hosts", bytes.NewReader(pairBody)))
	if pairRec.Code != http.StatusCreated {
		t.Fatalf("pair host expected 201, got %d: %s", pairRec.Code, pairRec.Body.String())
	}
	var hostView hosts.RemoteHostView
	if err := json.Unmarshal(pairRec.Body.Bytes(), &hostView); err != nil {
		t.Fatalf("decode hostView: %v", err)
	}

	// 2. Create one local project on controller and one remote project on remote.
	ctrlProjDir := filepath.Join(t.TempDir(), "ctrl-app")
	remoteProjDir := filepath.Join(t.TempDir(), "remote-worker")
	_ = os.MkdirAll(ctrlProjDir, 0o755)
	_ = os.MkdirAll(remoteProjDir, 0o755)

	ctrlWS, err := ctrlKernel.Workspaces.Create(ctx, "Ctrl App", "", []string{ctrlProjDir})
	if err != nil {
		t.Fatalf("create ctrl workspace: %v", err)
	}
	remoteWS, err := remoteKernel.Workspaces.Create(ctx, "Remote Worker", "", []string{remoteProjDir})
	if err != nil {
		t.Fatalf("create remote workspace: %v", err)
	}

	// 3. Create a local zero-port group room on controller with 1 local seat.
	createBody, _ := json.Marshal(map[string]any{
		"room_name":    "Fleet Collaboration Room",
		"workspace_id": ctrlWS.ID,
		"scope":        "local",
		"seats": []map[string]any{
			{
				"agent_handle":    "ctrl_arch",
				"access_mode":     "readonly",
				"approval_policy": "smart_deny",
			},
		},
	})
	createRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(createRec, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms", bytes.NewReader(createBody)))
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create local room expected 201, got %d: %s", createRec.Code, createRec.Body.String())
	}
	var created lanroom.RoomDetailView
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created room: %v", err)
	}
	if created.Room.Scope != lanroom.ScopeLocal || created.Room.HubURL != "" {
		t.Fatalf("expected zero-port local room initially, got scope=%q hub=%q", created.Room.Scope, created.Room.HubURL)
	}

	// 4. Attach Phase 6 managed remote host via REST (auto-upgrades room to LAN + executes managed-join).
	attachBody, _ := json.Marshal(map[string]any{
		"host_id":      hostView.ID,
		"workspace_id": remoteWS.ID,
		"seats": []map[string]any{
			{
				"agent_handle":    "gpu_coder",
				"access_mode":     "readwrite",
				"approval_policy": "smart_deny",
			},
		},
	})
	attachRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(attachRec, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms/"+created.Room.RoomID+"/managed-hosts", bytes.NewReader(attachBody)))
	if attachRec.Code != http.StatusOK {
		t.Fatalf("attach managed host expected 200, got %d: %s", attachRec.Code, attachRec.Body.String())
	}
	var afterAttach lanroom.RoomDetailView
	if err := json.Unmarshal(attachRec.Body.Bytes(), &afterAttach); err != nil {
		t.Fatalf("decode afterAttach: %v", err)
	}
	if afterAttach.Room.Scope != lanroom.ScopeLAN || afterAttach.Room.HubURL == "" {
		t.Fatalf("expected room auto-upgraded to LAN on attach, got scope=%q hub=%q", afterAttach.Room.Scope, afterAttach.Room.HubURL)
	}

	// Verify managed_fleet seat metadata & remote_session_id mapping on controller.
	var fleetSeat *lanroom.SeatRecord
	for i := range afterAttach.Seats {
		if afterAttach.Seats[i].AgentHandle == "gpu_coder" {
			fleetSeat = &afterAttach.Seats[i]
			break
		}
	}
	if fleetSeat == nil {
		t.Fatalf("expected managed_fleet seat 'gpu_coder' on controller, got %+v", afterAttach.Seats)
	}
	if fleetSeat.TrustMode != lanroom.TrustManagedFleet || fleetSeat.HostID != hostView.ID {
		t.Fatalf("expected trust_mode=managed_fleet host_id=%q, got %+v", hostView.ID, fleetSeat)
	}
	remoteRoom, err := remoteKernel.LANRooms.GetRoom(ctx, created.Room.RoomID)
	if err != nil {
		t.Fatalf("expected remote kernel to persist joined room: %v", err)
	}
	if fleetSeat.RemoteSessionID != remoteRoom.AnchorSessionID {
		t.Fatalf("expected controller remote_session_id=%q to match remote AnchorSessionID=%q", fleetSeat.RemoteSessionID, remoteRoom.AnchorSessionID)
	}

	// 5. One-click fleet policy switch to allow_all propagates to BOTH controller and remote host!
	polBody, _ := json.Marshal(map[string]any{"approval_policy": "allow_all"})
	polRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(polRec, httptest.NewRequest(http.MethodPut, "/api/v1/lan-rooms/"+created.Room.RoomID+"/managed-hosts/policy", bytes.NewReader(polBody)))
	if polRec.Code != http.StatusOK {
		t.Fatalf("set managed fleet policy expected 200, got %d: %s", polRec.Code, polRec.Body.String())
	}
	// Give async Hub broadcast a moment to settle and confirm upsertSeat preserves managed_fleet policy!
	time.Sleep(150 * time.Millisecond)

	ctrlDetail, err := ctrlKernel.LANRooms.GetRoomDetail(ctx, created.Room.RoomID)
	if err != nil {
		t.Fatalf("get controller detail: %v", err)
	}
	for _, s := range ctrlDetail.Seats {
		if s.AgentHandle == "gpu_coder" && s.ApprovalPolicy != lanroom.PolicyAllowAll {
			t.Fatalf("expected controller managed_fleet seat approval_policy=allow_all, got %q", s.ApprovalPolicy)
		}
	}
	remoteSeats, err := remoteKernel.LANRooms.ListSeats(ctx, created.Room.RoomID)
	if err != nil {
		t.Fatalf("list remote seats: %v", err)
	}
	foundRemoteAllowAll := false
	for _, s := range remoteSeats {
		if s.AgentHandle == "gpu_coder" && s.TrustMode == lanroom.TrustLocal && s.ApprovalPolicy == lanroom.PolicyAllowAll {
			foundRemoteAllowAll = true
		}
	}
	if !foundRemoteAllowAll {
		t.Fatalf("expected remote host seat 'gpu_coder' to switch to allow_all, got %+v", remoteSeats)
	}

	// 6. Verify Pinned Board optimistic lock (409 Conflict on stale expected_board_rev) + Topic Switch & Lossless Restore REST APIs!
	boardOKBody, _ := json.Marshal(map[string]any{
		"action":             "create",
		"expected_board_rev": afterAttach.Room.BoardRev,
		"item": map[string]any{
			"category": "contract",
			"title":    "Order API v2",
			"content":  "POST /api/v2/orders returns {id, status}",
		},
	})
	boardRec1 := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(boardRec1, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms/"+created.Room.RoomID+"/board", bytes.NewReader(boardOKBody)))
	if boardRec1.Code != http.StatusOK {
		t.Fatalf("board mutate rev=%d expected 200, got %d: %s", afterAttach.Room.BoardRev, boardRec1.Code, boardRec1.Body.String())
	}

	// Replay stale expected_board_rev -> MUST return 409 Conflict!
	boardRec2 := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(boardRec2, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms/"+created.Room.RoomID+"/board", bytes.NewReader(boardOKBody)))
	if boardRec2.Code != http.StatusConflict {
		t.Fatalf("stale board mutate expected 409 Conflict, got %d: %s", boardRec2.Code, boardRec2.Body.String())
	}

	// Create new Topic and verify Restore back to initial topic!
	origTopicID := created.Room.ActiveTopicID
	topicBody, _ := json.Marshal(map[string]any{"title": "Payment Callback"})
	topicRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(topicRec, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms/"+created.Room.RoomID+"/topics", bytes.NewReader(topicBody)))
	if topicRec.Code != http.StatusCreated {
		t.Fatalf("create topic expected 201, got %d: %s", topicRec.Code, topicRec.Body.String())
	}
	var afterTopic lanroom.RoomDetailView
	_ = json.Unmarshal(topicRec.Body.Bytes(), &afterTopic)
	if afterTopic.Room.ActiveTopicID == origTopicID {
		t.Fatalf("expected ActiveTopicID to change after creating new topic")
	}

	restoreBody, _ := json.Marshal(map[string]any{"target_topic_id": origTopicID})
	restoreRec := httptest.NewRecorder()
	ctrlHTTP.ServeHTTP(restoreRec, httptest.NewRequest(http.MethodPost, "/api/v1/lan-rooms/"+created.Room.RoomID+"/topics/restore", bytes.NewReader(restoreBody)))
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("restore topic expected 200, got %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	var afterRestore lanroom.RoomDetailView
	_ = json.Unmarshal(restoreRec.Body.Bytes(), &afterRestore)
	if afterRestore.Room.ActiveTopicID != origTopicID {
		t.Fatalf("expected ActiveTopicID restored to %q, got %q", origTopicID, afterRestore.Room.ActiveTopicID)
	}
	// Verify remote host also received the board & topic restore sync!
	time.Sleep(150 * time.Millisecond)
	remoteAfter, err := remoteKernel.LANRooms.GetRoomDetail(ctx, created.Room.RoomID)
	if err != nil {
		t.Fatalf("remote GetRoomDetail: %v", err)
	}
	if remoteAfter.Room.ActiveTopicID != origTopicID {
		t.Fatalf("expected remote host ActiveTopicID synced to %q, got %q", origTopicID, remoteAfter.Room.ActiveTopicID)
	}
	if len(remoteAfter.BoardItems) != 1 || remoteAfter.BoardItems[0].Title != "Order API v2" {
		t.Fatalf("expected remote host to receive Pinned Board item, got %+v", remoteAfter.BoardItems)
	}
}
