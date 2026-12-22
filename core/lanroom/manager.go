package lanroom

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const joinTokenSecretPrefix = "lanroom.join_token."

// ManagerDeps bundles all collaborators wired into lanroom.Manager.
type ManagerDeps struct {
	AppCtx        context.Context
	DB            *storage.DB
	Secrets       sdk.SecretStore
	Workspaces    *workspace.Manager
	Sessions      *session.Store
	Scheduler     *session.Scheduler
	Bus           *session.EventBus
	Logger        *slog.Logger
	TokenVerifier sdk.IdentityTokenVerifier
	AuthTokenFn   func() string
}

// CreateRoomInput configures creating a new Host-mode LAN group room.
type CreateRoomInput struct {
	RoomName       string `json:"room_name"`
	WorkspaceID    string `json:"workspace_id"`
	RuntimeID      string `json:"runtime_id,omitempty"`
	AgentHandle    string `json:"agent_handle,omitempty"`
	ApprovalPolicy string `json:"approval_policy,omitempty"`
	MaxAutoHops    int    `json:"max_auto_hops,omitempty"`
	ListenAddr     string `json:"listen_addr,omitempty"`
	AdvertiseHost  string `json:"advertise_host,omitempty"`
}

// JoinRoomInput configures joining an existing Host RoomHub as a Peer.
type JoinRoomInput struct {
	InviteLink     string `json:"invite_link,omitempty"`
	RoomID         string `json:"room_id,omitempty"`
	RoomName       string `json:"room_name,omitempty"`
	HubURL         string `json:"hub_url,omitempty"`
	JoinToken      string `json:"join_token,omitempty"`
	AuthToken      string `json:"auth_token,omitempty"`
	WorkspaceID    string `json:"workspace_id"`
	RuntimeID      string `json:"runtime_id,omitempty"`
	AgentHandle    string `json:"agent_handle,omitempty"`
	ApprovalPolicy string `json:"approval_policy,omitempty"`
	MaxAutoHops    int    `json:"max_auto_hops,omitempty"`
}

// Manager orchestrates LAN multi-Owl group rooms, local SQLite persistence, Keychain token storage,
// Host RoomHub servers, Peer WebSocket clients, and perspective-projected agent execution.
type Manager struct {
	baseCtx       context.Context
	db            *storage.DB
	secrets       sdk.SecretStore
	workspaces    *workspace.Manager
	sessions      *session.Store
	scheduler     *session.Scheduler
	bus           *session.EventBus
	logger        *slog.Logger
	tokenVerifier sdk.IdentityTokenVerifier
	authTokenFn   func() string
	discovery     *InviteDiscovery

	mu                  sync.RWMutex
	hubs                map[string]*Hub
	clients             map[string]*Client
	connectedByRoom     map[string]bool
	seenSeqByRoom       map[string]map[int64]struct{}
	seenClientMsgByRoom map[string]map[string]struct{}
	localOutboundIDs    map[string]map[string]struct{}
	pendingDrafts       map[string][]PendingDraft
	pendingTasks        map[string][]PendingTask
}

// NewManager constructs a LAN room Manager.
func NewManager(deps ManagerDeps) *Manager {
	ctx := deps.AppCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return &Manager{
		baseCtx:             ctx,
		db:                  deps.DB,
		secrets:             deps.Secrets,
		workspaces:          deps.Workspaces,
		sessions:            deps.Sessions,
		scheduler:           deps.Scheduler,
		bus:                 deps.Bus,
		logger:              deps.Logger,
		tokenVerifier:       deps.TokenVerifier,
		authTokenFn:         deps.AuthTokenFn,
		discovery:           NewInviteDiscovery(),
		hubs:                make(map[string]*Hub),
		clients:             make(map[string]*Client),
		connectedByRoom:     make(map[string]bool),
		seenSeqByRoom:       make(map[string]map[int64]struct{}),
		seenClientMsgByRoom: make(map[string]map[string]struct{}),
		localOutboundIDs:    make(map[string]map[string]struct{}),
		pendingDrafts:       make(map[string][]PendingDraft),
		pendingTasks:        make(map[string][]PendingTask),
	}
}

// Discovery returns the local PeerDiscovery implementation.
func (m *Manager) Discovery() PeerDiscovery { return m.discovery }

// SetTokenVerifier installs or updates an optional enterprise IdentityTokenVerifier.
func (m *Manager) SetTokenVerifier(v sdk.IdentityTokenVerifier) {
	m.mu.Lock()
	m.tokenVerifier = v
	m.mu.Unlock()
}

// SessionPromptContext implements session.SessionPromptContextProvider so OwlNativeRuntime
// always receives the live LAN room roster even across approval pause/resume cycles.
func (m *Manager) SessionPromptContext(ctx context.Context, sess *sdk.Session) string {
	if sess == nil || sess.SessionKind != "lan_group" {
		return ""
	}
	room, err := m.GetRoomBySessionID(ctx, sess.ID)
	if err != nil || room == nil {
		return ""
	}
	peers, _ := m.ListPeers(ctx, room.RoomID)
	return BuildRoomSystemPrompt(*room, peers)
}

// StartAll resumes any persisted active rooms on startup (Host hubs and Peer clients).
func (m *Manager) StartAll(ctx context.Context) {
	if ctx == nil {
		ctx = m.baseCtx
	}
	rooms, err := m.ListRooms(ctx)
	if err != nil {
		return
	}
	for _, r := range rooms {
		if r.Status != StatusActive {
			continue
		}
		token, err := m.loadJoinToken(r.JoinTokenRef)
		if err != nil || token == "" {
			continue
		}
		if r.Role == RoleHost {
			m.mu.RLock()
			verifier := m.tokenVerifier
			m.mu.RUnlock()
			hub, err := NewHub(HubConfig{
				RoomID:        r.RoomID,
				RoomName:      r.RoomName,
				ListenAddr:    "0.0.0.0:0",
				JoinToken:     token,
				MaxAutoHops:   r.MaxAutoHops,
				InitialSeq:    r.LastSyncedSeq,
				TokenVerifier: verifier,
				Logger:        m.logger,
			})
			if err != nil {
				continue
			}
			hubURL, err := hub.Start()
			if err != nil {
				continue
			}
			_ = m.updateHubURL(ctx, r.RoomID, hubURL)
			r.HubURL = hubURL
			m.mu.Lock()
			m.hubs[r.RoomID] = hub
			m.mu.Unlock()
		}
		if err := m.startClientForRoom(ctx, r, token, m.resolveAuthToken("")); err != nil && m.logger != nil {
			m.logger.Warn("failed to resume lan room client", slog.String("room_id", r.RoomID), slog.String("error", err.Error()))
		}
	}
}

// Close gracefully closes all Peer clients and Host RoomHubs without dissolving rooms.
func (m *Manager) Close() error {
	m.mu.Lock()
	clients := make([]*Client, 0, len(m.clients))
	for id, c := range m.clients {
		clients = append(clients, c)
		delete(m.clients, id)
	}
	hubs := make([]*Hub, 0, len(m.hubs))
	for id, h := range m.hubs {
		hubs = append(hubs, h)
		delete(m.hubs, id)
	}
	m.mu.Unlock()

	for _, c := range clients {
		c.Close()
	}
	for _, h := range hubs {
		_ = h.Close()
	}
	return nil
}

// CreateRoom starts a local Host RoomHub, binds 1 Workspace + 1 dedicated lan_group Session,
// stores join_token in SecretStore, and connects the Host's own Peer client.
func (m *Manager) CreateRoom(ctx context.Context, in CreateRoomInput) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil || m.sessions == nil || m.workspaces == nil {
		return nil, errors.New("lanroom: manager dependencies not initialized")
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	if wsID == "" {
		return nil, errors.New("lanroom: workspace_id is required (1 room binds 1 local project)")
	}
	ws, err := m.workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("lanroom: workspace %s: %w", wsID, err)
	}

	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("lanroom: load local user: %w", err)
	}

	roomID := "room_" + strings.ToLower(storage.NewID())
	roomName := strings.TrimSpace(in.RoomName)
	if roomName == "" {
		roomName = ws.Name + " Group"
	}
	handle := NormalizeHandle(in.AgentHandle)
	if handle == "" {
		handle = NormalizeHandle(localUser.UserName)
	}
	if handle == "" {
		handle = NormalizeHandle(localUser.DisplayName)
	}
	if handle == "" {
		handle = "owl-" + strings.ToLower(storage.NewID())[:6]
	}
	policy := NormalizeApprovalPolicy(in.ApprovalPolicy)
	maxHops := in.MaxAutoHops
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}

	m.mu.RLock()
	verifier := m.tokenVerifier
	m.mu.RUnlock()

	hub, err := NewHub(HubConfig{
		RoomID:        roomID,
		RoomName:      roomName,
		ListenAddr:    in.ListenAddr,
		AdvertiseHost: in.AdvertiseHost,
		MaxAutoHops:   maxHops,
		TokenVerifier: verifier,
		Logger:        m.logger,
	})
	if err != nil {
		return nil, err
	}
	hubURL, err := hub.Start()
	if err != nil {
		return nil, err
	}

	tokenRef := joinTokenSecretPrefix + roomID
	if err := m.storeJoinToken(tokenRef, hub.JoinToken()); err != nil {
		_ = hub.Close()
		return nil, fmt.Errorf("lanroom: store join_token in keychain: %w", err)
	}

	sess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:           sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		Title:          roomName,
		RuntimeID:      strings.TrimSpace(in.RuntimeID),
		ApprovalPolicy: mapRoomPolicyToSessionPolicy(policy),
		SessionKind:    "lan_group",
	})
	if err != nil {
		_ = hub.Close()
		return nil, fmt.Errorf("lanroom: create lan_group session: %w", err)
	}

	now := time.Now().UnixMilli()
	rec := RoomRecord{
		RoomID:           roomID,
		SessionID:        sess.ID,
		WorkspaceID:      ws.ID,
		WorkspaceName:    ws.Name,
		RuntimeID:        sess.RuntimeID,
		LocalUserID:      localUser.UserID,
		Role:             RoleHost,
		RoomName:         roomName,
		HubURL:           hubURL,
		JoinTokenRef:     tokenRef,
		LocalPeerID:      "peer_" + strings.ToLower(storage.NewID()),
		LocalAgentHandle: handle,
		ApprovalPolicy:   policy,
		MaxAutoHops:      maxHops,
		LastSyncedSeq:    0,
		Status:           StatusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := m.insertRoom(ctx, rec); err != nil {
		_ = hub.Close()
		_ = m.sessions.DeleteSession(ctx, sess.ID)
		return nil, err
	}

	m.mu.Lock()
	m.hubs[roomID] = hub
	m.mu.Unlock()

	if err := m.startClientForRoom(ctx, rec, hub.JoinToken(), m.resolveAuthToken("")); err != nil {
		_ = hub.Close()
		return nil, err
	}

	// Best-effort LAN beacon (never includes join_token).
	go BroadcastLANBeacon(DiscoveredRoom{
		RoomID:   roomID,
		RoomName: roomName,
		HubURL:   hubURL,
		HostName: localUser.DisplayName,
	})

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// JoinRoom connects this Owl as a Peer to a remote Host RoomHub using either an invite link or explicit coords.
func (m *Manager) JoinRoom(ctx context.Context, in JoinRoomInput) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil || m.sessions == nil || m.workspaces == nil {
		return nil, errors.New("lanroom: manager dependencies not initialized")
	}

	roomID := strings.TrimSpace(in.RoomID)
	roomName := strings.TrimSpace(in.RoomName)
	hubURL := strings.TrimSpace(in.HubURL)
	joinToken := strings.TrimSpace(in.JoinToken)
	maxHops := in.MaxAutoHops

	if strings.TrimSpace(in.InviteLink) != "" {
		inv, err := m.discovery.ResolveInvite(ctx, in.InviteLink)
		if err != nil {
			return nil, err
		}
		if roomID == "" {
			roomID = inv.RoomID
		}
		if roomName == "" {
			roomName = inv.RoomName
		}
		if hubURL == "" {
			hubURL = inv.HubURL
		}
		if joinToken == "" {
			joinToken = inv.JoinToken
		}
		if maxHops <= 0 {
			maxHops = inv.MaxAutoHops
		}
	}

	if roomID == "" || hubURL == "" || joinToken == "" {
		return nil, errors.New("lanroom: invite_link or (room_id, hub_url, join_token) are required")
	}
	if roomName == "" {
		roomName = roomID
	}
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	if wsID == "" {
		return nil, errors.New("lanroom: workspace_id is required (1 room binds 1 local project)")
	}
	ws, err := m.workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("lanroom: workspace %s: %w", wsID, err)
	}

	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("lanroom: load local user: %w", err)
	}

	handle := NormalizeHandle(in.AgentHandle)
	if handle == "" {
		handle = NormalizeHandle(localUser.UserName)
	}
	if handle == "" {
		handle = NormalizeHandle(localUser.DisplayName)
	}
	if handle == "" {
		handle = "owl-" + strings.ToLower(storage.NewID())[:6]
	}
	policy := NormalizeApprovalPolicy(in.ApprovalPolicy)

	tokenRef := joinTokenSecretPrefix + roomID
	if err := m.storeJoinToken(tokenRef, joinToken); err != nil {
		return nil, fmt.Errorf("lanroom: store join_token in keychain: %w", err)
	}

	sess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:           sdk.SessionModeTask,
		WorkspaceID:    ws.ID,
		Title:          roomName,
		RuntimeID:      strings.TrimSpace(in.RuntimeID),
		ApprovalPolicy: mapRoomPolicyToSessionPolicy(policy),
		SessionKind:    "lan_group",
	})
	if err != nil {
		return nil, fmt.Errorf("lanroom: create lan_group session: %w", err)
	}

	now := time.Now().UnixMilli()
	rec := RoomRecord{
		RoomID:           roomID,
		SessionID:        sess.ID,
		WorkspaceID:      ws.ID,
		WorkspaceName:    ws.Name,
		RuntimeID:        sess.RuntimeID,
		LocalUserID:      localUser.UserID,
		Role:             RolePeer,
		RoomName:         roomName,
		HubURL:           hubURL,
		JoinTokenRef:     tokenRef,
		LocalPeerID:      "peer_" + strings.ToLower(storage.NewID()),
		LocalAgentHandle: handle,
		ApprovalPolicy:   policy,
		MaxAutoHops:      maxHops,
		LastSyncedSeq:    0,
		Status:           StatusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := m.insertRoom(ctx, rec); err != nil {
		_ = m.sessions.DeleteSession(ctx, sess.ID)
		return nil, err
	}

	if err := m.startClientForRoom(ctx, rec, joinToken, m.resolveAuthToken(in.AuthToken)); err != nil {
		_ = m.sessions.DeleteSession(ctx, sess.ID)
		return nil, err
	}

	// Synchronously verify initial room.join -> room.snapshot handshake (catches @handle conflicts & invalid tokens).
	m.mu.RLock()
	joinedClient := m.clients[roomID]
	m.mu.RUnlock()
	if joinedClient != nil {
		hsCtx, hsCancel := context.WithTimeout(ctx, 6*time.Second)
		hsErr := joinedClient.WaitHandshake(hsCtx)
		hsCancel()
		if hsErr != nil {
			joinedClient.Close()
			m.mu.Lock()
			delete(m.clients, roomID)
			delete(m.connectedByRoom, roomID)
			m.mu.Unlock()
			_ = m.sessions.DeleteSession(ctx, sess.ID)
			return nil, hsErr
		}
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// RefreshLocalPeerCard reloads local workspace/runtime metadata for sessionID and broadcasts
// the updated PeerCard (e.g. after switching runtime_id inside an active LAN group room).
func (m *Manager) RefreshLocalPeerCard(ctx context.Context, sessionID string) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoomBySessionID(ctx, sessionID)
	if err != nil || room == nil || room.Status != StatusActive {
		return
	}
	card, err := m.buildLocalPeerCard(ctx, *room)
	if err != nil {
		return
	}
	_ = m.upsertPeer(ctx, room.RoomID, card)
	m.mu.RLock()
	client := m.clients[room.RoomID]
	m.mu.RUnlock()
	if client != nil {
		client.UpdatePeerCard(card)
	}
	m.publishRoomUpdated(room.RoomID)
}

// UpdatePolicy updates the local peer's three-tier policy (allow_all | smart_deny | ask) and optionally max_auto_hops.
func (m *Manager) UpdatePolicy(ctx context.Context, roomID, policy string, maxAutoHops *int) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	normPolicy := NormalizeApprovalPolicy(policy)
	nextHops := room.MaxAutoHops
	if maxAutoHops != nil && *maxAutoHops > 0 {
		nextHops = *maxAutoHops
	}

	now := time.Now().UnixMilli()
	if _, err := m.db.Writer().ExecContext(ctx, `
		UPDATE lan_rooms SET approval_policy = ?, max_auto_hops = ?, updated_at = ? WHERE room_id = ?
	`, normPolicy, nextHops, now, room.RoomID); err != nil {
		return nil, fmt.Errorf("lanroom: update policy: %w", err)
	}
	if m.sessions != nil {
		_ = m.sessions.SetApprovalPolicy(ctx, room.SessionID, mapRoomPolicyToSessionPolicy(normPolicy))
	}
	m.publishRoomUpdated(room.RoomID)
	return m.GetRoomDetail(ctx, room.RoomID)
}

// DissolveRoom dissolves a Host-owned room, broadcasts `room.dissolve` to all peers,
// marks local status='ended', and preserves the local lan_group session history intact.
func (m *Manager) DissolveRoom(ctx context.Context, roomID, reason string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role != RoleHost {
		return nil, errors.New("lanroom: only the host can dissolve a room; peers should leave")
	}

	localUser, _ := m.db.GetLocalUser(ctx)
	dissolvedBy := room.LocalUserID
	if localUser != nil && localUser.DisplayName != "" {
		dissolvedBy = localUser.DisplayName
	}

	m.mu.Lock()
	hub := m.hubs[room.RoomID]
	delete(m.hubs, room.RoomID)
	client := m.clients[room.RoomID]
	delete(m.clients, room.RoomID)
	m.connectedByRoom[room.RoomID] = false
	delete(m.pendingDrafts, room.RoomID)
	delete(m.pendingTasks, room.RoomID)
	m.mu.Unlock()

	if hub != nil {
		_ = hub.Dissolve(dissolvedBy, reason)
	}
	if client != nil {
		client.Close()
	}

	if err := m.markRoomEnded(ctx, room.RoomID, reason); err != nil {
		return nil, err
	}
	m.publishRoomUpdated(room.RoomID)
	return m.GetRoomDetail(ctx, room.RoomID)
}

// LeaveRoom disconnects a Peer from the room and marks the local record `ended` while preserving history.
func (m *Manager) LeaveRoom(ctx context.Context, roomID string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role == RoleHost {
		return m.DissolveRoom(ctx, roomID, "host left room")
	}

	m.mu.Lock()
	client := m.clients[room.RoomID]
	delete(m.clients, room.RoomID)
	m.connectedByRoom[room.RoomID] = false
	delete(m.pendingDrafts, room.RoomID)
	delete(m.pendingTasks, room.RoomID)
	m.mu.Unlock()

	if client != nil {
		client.Close()
	}
	if err := m.markRoomEnded(ctx, room.RoomID, "left room"); err != nil {
		return nil, err
	}
	m.publishRoomUpdated(room.RoomID)
	return m.GetRoomDetail(ctx, room.RoomID)
}

// PostHumanMessage sends a human message from the local user into the LAN room (hop_count = 0).
func (m *Manager) PostHumanMessage(ctx context.Context, roomID, content string, attachments []RoomAttachment) error {
	if ctx == nil {
		ctx = context.Background()
	}
	content = strings.TrimSpace(content)
	if content == "" && len(attachments) == 0 {
		return errors.New("lanroom: message content must not be empty")
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return err
	}
	if room.Status != StatusActive {
		return errors.New("lanroom: room is ended (read-only archive)")
	}
	m.mu.RLock()
	client := m.clients[room.RoomID]
	m.mu.RUnlock()
	if client == nil {
		return errors.New("lanroom: room client is not connected")
	}

	clientMsgID := storage.NewID()
	return client.PostMessage(ctx, MsgPostPayload{
		RoomID:      room.RoomID,
		ClientMsgID: clientMsgID,
		SenderKind:  SenderKindHuman,
		Mentions:    ParseMentions(content),
		HopCount:    0,
		Content:     content,
		Attachments: attachments,
	})
}

// SendDraft confirms (optionally with edited content) and publishes a pending outbound Agent draft.
func (m *Manager) SendDraft(ctx context.Context, roomID, draftID, editedContent string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	draft, ok := m.removePendingDraft(roomID, draftID)
	if !ok {
		return fmt.Errorf("%w: draft %s", sdk.ErrNotFound, draftID)
	}
	content := strings.TrimSpace(editedContent)
	if content == "" {
		content = draft.Content
	}
	room, _ := m.GetRoom(ctx, roomID)
	localHandle := ""
	if room != nil {
		localHandle = room.LocalAgentHandle
	}
	segments := SplitOutboundAgentMessages(content, localHandle)
	if len(segments) == 0 {
		segments = []OutboundSegment{{Content: content, SuppressMentions: true}}
	}
	for _, seg := range segments {
		if err := m.postAgentReplyWithMentions(ctx, roomID, seg.Content, seg.Mentions, seg.SuppressMentions, draft.HopCount); err != nil {
			return err
		}
	}
	m.syncStateAfterQueueChange(roomID)
	m.publishRoomUpdated(roomID)
	return nil
}

// DiscardDraft deletes a pending outbound Agent draft without posting it to the room.
func (m *Manager) DiscardDraft(_ context.Context, roomID, draftID string) error {
	if _, ok := m.removePendingDraft(roomID, draftID); !ok {
		return fmt.Errorf("%w: draft %s", sdk.ErrNotFound, draftID)
	}
	m.syncStateAfterQueueChange(roomID)
	m.publishRoomUpdated(roomID)
	return nil
}

// DecideTask approves or rejects a pending `ask`-mode inbound @mention task.
func (m *Manager) DecideTask(_ context.Context, roomID, taskID string, approve bool) error {
	task, ok := m.removePendingTask(roomID, taskID)
	if !ok {
		return fmt.Errorf("%w: task %s", sdk.ErrNotFound, taskID)
	}
	if approve {
		room, err := m.GetRoom(context.Background(), roomID)
		if err != nil || room == nil || room.Status != StatusActive {
			m.syncStateAfterQueueChange(roomID)
			return err
		}
		decision := EvaluateTrigger(task.Message, *room)
		nextHop := decision.NextHopCount
		if nextHop <= 0 {
			nextHop = 1
		}
		go m.executeTriggeredTurn(roomID, task.Message, nextHop)
	} else {
		m.syncStateAfterQueueChange(roomID)
	}
	m.publishRoomUpdated(roomID)
	return nil
}

func (m *Manager) postAgentReply(ctx context.Context, roomID, content string, hopCount int) error {
	mentions := ParseMentions(content)
	return m.postAgentReplyWithMentions(ctx, roomID, content, mentions, len(mentions) == 0, hopCount)
}

func (m *Manager) postAgentReplyWithMentions(ctx context.Context, roomID, content string, mentions []string, suppressMentions bool, hopCount int) error {
	m.mu.RLock()
	client := m.clients[roomID]
	m.mu.RUnlock()
	if client == nil {
		return errors.New("lanroom: room client is not connected")
	}
	clientMsgID := storage.NewID()
	m.markLocalOutboundClientID(roomID, clientMsgID)
	return client.PostMessage(ctx, MsgPostPayload{
		RoomID:           roomID,
		ClientMsgID:      clientMsgID,
		SenderKind:       SenderKindAgent,
		Mentions:         mentions,
		SuppressMentions: suppressMentions,
		HopCount:         hopCount,
		Content:          strings.TrimSpace(content),
	})
}

func (m *Manager) startClientForRoom(ctx context.Context, rec RoomRecord, joinToken, authToken string) error {
	peerCard, err := m.buildLocalPeerCard(ctx, rec)
	if err != nil {
		return err
	}

	client := NewClient(ClientConfig{
		RoomID:     rec.RoomID,
		HubURL:     rec.HubURL,
		JoinToken:  joinToken,
		AuthToken:  authToken,
		Peer:       peerCard,
		InitialSeq: rec.LastSyncedSeq,
		Logger:     m.logger,
		Callbacks: ClientCallbacks{
			OnConnected: func(connected bool) {
				m.mu.Lock()
				m.connectedByRoom[rec.RoomID] = connected
				m.mu.Unlock()
				m.publishRoomUpdated(rec.RoomID)
			},
			OnSnapshot: func(snap SnapshotPayload) {
				for _, p := range snap.Peers {
					_ = m.upsertPeer(m.baseCtx, rec.RoomID, p)
				}
				for _, msg := range snap.Messages {
					m.handleInboundRoomMessage(rec.RoomID, msg, true)
				}
				m.publishPeerUpdated(rec.RoomID, rec.SessionID, snap.Peers)
				m.publishRoomUpdated(rec.RoomID)
			},
			OnPeerState: func(peer PeerCard) {
				_ = m.upsertPeer(m.baseCtx, rec.RoomID, peer)
				peers, _ := m.ListPeers(m.baseCtx, rec.RoomID)
				m.publishPeerUpdated(rec.RoomID, rec.SessionID, peers)
			},
			OnMessage: func(msg RoomMessage) {
				m.handleInboundRoomMessage(rec.RoomID, msg, false)
			},
			OnDissolve: func(dissolve DissolvePayload) {
				_ = m.markRoomEnded(m.baseCtx, rec.RoomID, dissolve.Reason)
				m.mu.Lock()
				m.connectedByRoom[rec.RoomID] = false
				delete(m.pendingDrafts, rec.RoomID)
				delete(m.pendingTasks, rec.RoomID)
				m.mu.Unlock()
				m.publishRoomUpdated(rec.RoomID)
			},
		},
	})

	m.mu.Lock()
	if prev := m.clients[rec.RoomID]; prev != nil {
		prev.Close()
	}
	m.clients[rec.RoomID] = client
	m.mu.Unlock()

	client.Start(m.baseCtx)
	return nil
}

func (m *Manager) buildLocalPeerCard(ctx context.Context, rec RoomRecord) (PeerCard, error) {
	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return PeerCard{}, err
	}
	projName := rec.WorkspaceName
	projSummary := ""
	if m.workspaces != nil && rec.WorkspaceID != "" {
		if ws, err := m.workspaces.Get(ctx, rec.WorkspaceID); err == nil && ws != nil {
			projName = ws.Name
			projSummary = ws.Description
		}
	}
	runtimeLabel := "Owl Native"
	if rec.RuntimeID != "" && rec.RuntimeID != sdk.DefaultRuntimeID && m.db != nil {
		if rt, err := m.db.GetRuntime(ctx, rec.RuntimeID); err == nil && rt != nil {
			runtimeLabel = rt.Name
			if rt.Kind == sdk.RuntimeKindACP {
				runtimeLabel += " (ACP)"
			}
		}
	}
	return SanitizePeerCard(PeerCard{
		PeerID: rec.LocalPeerID,
		User: UserCard{
			UserID:       localUser.UserID,
			UserName:     localUser.UserName,
			DisplayName:  localUser.DisplayName,
			Department:   localUser.Department,
			AvatarURL:    localUser.AvatarURL,
			AuthProvider: localUser.AuthProvider,
		},
		AgentHandle:    rec.LocalAgentHandle,
		ProjectName:    projName,
		ProjectSummary: projSummary,
		RuntimeLabel:   runtimeLabel,
		State:          PeerStateOnline,
		LastSeenAt:     time.Now().UnixMilli(),
	}), nil
}

// ListRooms returns all persisted LAN group rooms (active and ended archives).
func (m *Manager) ListRooms(ctx context.Context) ([]RoomRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT r.room_id, r.session_id, r.workspace_id, COALESCE(w.name, ''), COALESCE(s.runtime_id, 'owl-native'),
		       r.local_user_id, r.role, r.room_name, r.hub_url, r.join_token_ref,
		       r.local_peer_id, r.local_agent_handle, r.approval_policy, r.max_auto_hops,
		       r.last_synced_seq, r.status, r.created_at, r.updated_at
		FROM lan_rooms r
		LEFT JOIN workspaces w ON w.id = r.workspace_id
		LEFT JOIN sessions s ON s.id = r.session_id
		ORDER BY r.updated_at DESC, r.created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("lanroom: list rooms: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RoomRecord, 0)
	for rows.Next() {
		rec, err := scanRoomRecord(rows)
		if err != nil {
			return nil, err
		}
		m.enrichRoomRecord(&rec)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetRoom returns a single RoomRecord by room_id.
func (m *Manager) GetRoom(ctx context.Context, roomID string) (*RoomRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT r.room_id, r.session_id, r.workspace_id, COALESCE(w.name, ''), COALESCE(s.runtime_id, 'owl-native'),
		       r.local_user_id, r.role, r.room_name, r.hub_url, r.join_token_ref,
		       r.local_peer_id, r.local_agent_handle, r.approval_policy, r.max_auto_hops,
		       r.last_synced_seq, r.status, r.created_at, r.updated_at
		FROM lan_rooms r
		LEFT JOIN workspaces w ON w.id = r.workspace_id
		LEFT JOIN sessions s ON s.id = r.session_id
		WHERE r.room_id = ?
	`, strings.TrimSpace(roomID))
	rec, err := scanRoomRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: lan room %s", sdk.ErrNotFound, roomID)
	}
	if err != nil {
		return nil, fmt.Errorf("lanroom: get room %s: %w", roomID, err)
	}
	m.enrichRoomRecord(&rec)
	return &rec, nil
}

// GetRoomBySessionID retrieves the LAN room bound to a specific lan_group session.
func (m *Manager) GetRoomBySessionID(ctx context.Context, sessionID string) (*RoomRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	row := m.db.Reader().QueryRowContext(ctx, `
		SELECT r.room_id, r.session_id, r.workspace_id, COALESCE(w.name, ''), COALESCE(s.runtime_id, 'owl-native'),
		       r.local_user_id, r.role, r.room_name, r.hub_url, r.join_token_ref,
		       r.local_peer_id, r.local_agent_handle, r.approval_policy, r.max_auto_hops,
		       r.last_synced_seq, r.status, r.created_at, r.updated_at
		FROM lan_rooms r
		LEFT JOIN workspaces w ON w.id = r.workspace_id
		LEFT JOIN sessions s ON s.id = r.session_id
		WHERE r.session_id = ?
	`, strings.TrimSpace(sessionID))
	rec, err := scanRoomRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: lan room for session %s", sdk.ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	m.enrichRoomRecord(&rec)
	return &rec, nil
}

// GetRoomDetail returns the complete RoomDetailView including peers, pending drafts, and pending tasks.
func (m *Manager) GetRoomDetail(ctx context.Context, roomID string) (*RoomDetailView, error) {
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	peers, err := m.ListPeers(ctx, room.RoomID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	drafts := append([]PendingDraft(nil), m.pendingDrafts[room.RoomID]...)
	tasks := append([]PendingTask(nil), m.pendingTasks[room.RoomID]...)
	m.mu.RUnlock()
	if drafts == nil {
		drafts = []PendingDraft{}
	}
	if tasks == nil {
		tasks = []PendingTask{}
	}
	return &RoomDetailView{
		Room:          *room,
		Peers:         peers,
		PendingDrafts: drafts,
		PendingTasks:  tasks,
	}, nil
}

// ListPeers returns cached peer cards for a room ordered with online peers first.
func (m *Manager) ListPeers(ctx context.Context, roomID string) ([]PeerCard, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT p.peer_id, p.user_id, p.user_name, p.display_name,
		       COALESCE(u.department, ''), COALESCE(u.avatar_url, ''), COALESCE(u.auth_provider, 'local'),
		       p.agent_handle, p.project_name, p.project_summary, p.runtime_label, p.state, p.last_seen_at
		FROM lan_room_peers p
		LEFT JOIN users u ON u.user_id = p.user_id
		WHERE p.room_id = ?
		ORDER BY CASE WHEN p.state = 'offline' THEN 1 ELSE 0 END, p.agent_handle ASC
	`, strings.TrimSpace(roomID))
	if err != nil {
		return nil, fmt.Errorf("lanroom: list peers for %s: %w", roomID, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]PeerCard, 0)
	for rows.Next() {
		var p PeerCard
		if err := rows.Scan(
			&p.PeerID,
			&p.User.UserID,
			&p.User.UserName,
			&p.User.DisplayName,
			&p.User.Department,
			&p.User.AvatarURL,
			&p.User.AuthProvider,
			&p.AgentHandle,
			&p.ProjectName,
			&p.ProjectSummary,
			&p.RuntimeLabel,
			&p.State,
			&p.LastSeenAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Manager) enrichRoomRecord(rec *RoomRecord) {
	m.mu.RLock()
	rec.Connected = m.connectedByRoom[rec.RoomID]
	hub := m.hubs[rec.RoomID]
	m.mu.RUnlock()

	if rec.Status == StatusActive && rec.Role == RoleHost && hub != nil {
		localUser, _ := m.db.GetLocalUser(context.Background())
		hostName := ""
		if localUser != nil {
			hostName = localUser.DisplayName
		}
		if link, err := EncodeInviteLink(RoomInvite{
			RoomID:      rec.RoomID,
			RoomName:    rec.RoomName,
			HubURL:      hub.URL(),
			JoinToken:   hub.JoinToken(),
			HostName:    hostName,
			MaxAutoHops: rec.MaxAutoHops,
		}); err == nil {
			rec.InviteLink = link
		}
	}
}

func (m *Manager) insertRoom(ctx context.Context, r RoomRecord) error {
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO lan_rooms(
			room_id, session_id, workspace_id, local_user_id, role, room_name,
			hub_url, join_token_ref, local_peer_id, local_agent_handle,
			approval_policy, max_auto_hops, last_synced_seq, status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		r.RoomID, r.SessionID, r.WorkspaceID, r.LocalUserID, r.Role, r.RoomName,
		r.HubURL, r.JoinTokenRef, r.LocalPeerID, r.LocalAgentHandle,
		r.ApprovalPolicy, r.MaxAutoHops, r.LastSyncedSeq, r.Status, r.CreatedAt, r.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("lanroom: insert room: %w", err)
	}
	return nil
}

func (m *Manager) upsertPeer(ctx context.Context, roomID string, peer PeerCard) error {
	peer = SanitizePeerCard(peer)
	if peer.PeerID == "" || peer.User.UserID == "" {
		return nil
	}
	_, _ = m.db.UpsertRemoteUser(ctx, sdk.UserProfile{
		UserID:       peer.User.UserID,
		AuthProvider: peer.User.AuthProvider,
		UserName:     peer.User.UserName,
		DisplayName:  peer.User.DisplayName,
		Department:   peer.User.Department,
		AvatarURL:    peer.User.AvatarURL,
	})
	lastSeen := peer.LastSeenAt
	if lastSeen == 0 {
		lastSeen = time.Now().UnixMilli()
	}
	_, err := m.db.Writer().ExecContext(ctx, `
		INSERT INTO lan_room_peers(
			room_id, peer_id, user_id, user_name, display_name,
			agent_handle, project_name, project_summary, runtime_label, state, last_seen_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(room_id, peer_id) DO UPDATE SET
			user_id = excluded.user_id,
			user_name = excluded.user_name,
			display_name = excluded.display_name,
			agent_handle = excluded.agent_handle,
			project_name = excluded.project_name,
			project_summary = excluded.project_summary,
			runtime_label = excluded.runtime_label,
			state = excluded.state,
			last_seen_at = excluded.last_seen_at
	`,
		roomID, peer.PeerID, peer.User.UserID, peer.User.UserName, peer.User.DisplayName,
		peer.AgentHandle, peer.ProjectName, peer.ProjectSummary, peer.RuntimeLabel, peer.State, lastSeen,
	)
	return err
}

func (m *Manager) updateLastSyncedSeq(ctx context.Context, roomID string, seq int64) error {
	_, err := m.db.Writer().ExecContext(ctx, `
		UPDATE lan_rooms SET last_synced_seq = ?, updated_at = ? WHERE room_id = ? AND last_synced_seq < ?
	`, seq, time.Now().UnixMilli(), roomID, seq)
	return err
}

func (m *Manager) updateHubURL(ctx context.Context, roomID, hubURL string) error {
	_, err := m.db.Writer().ExecContext(ctx, `
		UPDATE lan_rooms SET hub_url = ?, updated_at = ? WHERE room_id = ?
	`, hubURL, time.Now().UnixMilli(), roomID)
	return err
}

func (m *Manager) markRoomEnded(ctx context.Context, roomID, reason string) error {
	now := time.Now().UnixMilli()
	_, err := m.db.Writer().ExecContext(ctx, `
		UPDATE lan_rooms SET status = 'ended', updated_at = ? WHERE room_id = ?
	`, now, roomID)
	if err != nil {
		return err
	}
	_, _ = m.db.Writer().ExecContext(ctx, `
		UPDATE lan_room_peers SET state = 'offline', last_seen_at = ? WHERE room_id = ?
	`, now, roomID)

	if m.sessions != nil {
		if room, getErr := m.GetRoom(ctx, roomID); getErr == nil && room != nil {
			msg := "局域网群聊房间已结束，当前会话已切换为只读历史归档（历史记录完整保留）。"
			if strings.TrimSpace(reason) != "" {
				msg = fmt.Sprintf("局域网群聊房间已结束（%s），当前会话已切换为只读历史归档。", strings.TrimSpace(reason))
			}
			_, _ = m.sessions.AppendEvent(ctx, room.SessionID, storage.NewID(), "channel:lan_room", sdk.EventSystemNotice, session.SystemNoticePayload{
				Level:   "info",
				Message: msg,
			})
		}
	}
	return nil
}

func (m *Manager) storeJoinToken(ref, token string) error {
	if m.secrets == nil {
		return errors.New("lanroom: secret store is not configured")
	}
	return m.secrets.Set(ref, token)
}

func (m *Manager) loadJoinToken(ref string) (string, error) {
	if m.secrets == nil {
		return "", errors.New("lanroom: secret store is not configured")
	}
	return m.secrets.Get(ref)
}

func (m *Manager) resolveAuthToken(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if m.authTokenFn != nil {
		return strings.TrimSpace(m.authTokenFn())
	}
	return ""
}

func (m *Manager) setLocalPeerState(roomID, state string) {
	m.mu.RLock()
	client := m.clients[roomID]
	m.mu.RUnlock()
	if client != nil {
		client.UpdatePeerState(state)
	}
}

func (m *Manager) syncStateAfterQueueChange(roomID string) {
	m.mu.RLock()
	hasDraft := len(m.pendingDrafts[roomID]) > 0
	hasTask := len(m.pendingTasks[roomID]) > 0
	m.mu.RUnlock()
	switch {
	case hasDraft:
		m.setLocalPeerState(roomID, PeerStateDraftPending)
	case hasTask:
		m.setLocalPeerState(roomID, PeerStateWaitingApproval)
	default:
		m.setLocalPeerState(roomID, PeerStateOnline)
	}
}

func (m *Manager) addPendingDraft(d PendingDraft) {
	m.mu.Lock()
	m.pendingDrafts[d.RoomID] = append(m.pendingDrafts[d.RoomID], d)
	m.mu.Unlock()
}

func (m *Manager) removePendingDraft(roomID, draftID string) (PendingDraft, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.pendingDrafts[roomID]
	for i, d := range list {
		if d.ID == draftID {
			m.pendingDrafts[roomID] = append(list[:i], list[i+1:]...)
			return d, true
		}
	}
	return PendingDraft{}, false
}

func (m *Manager) addPendingTask(t PendingTask) {
	m.mu.Lock()
	m.pendingTasks[t.RoomID] = append(m.pendingTasks[t.RoomID], t)
	m.mu.Unlock()
}

func (m *Manager) removePendingTask(roomID, taskID string) (PendingTask, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.pendingTasks[roomID]
	for i, t := range list {
		if t.ID == taskID {
			m.pendingTasks[roomID] = append(list[:i], list[i+1:]...)
			return t, true
		}
	}
	return PendingTask{}, false
}

func (m *Manager) markMessageSeen(roomID string, msg RoomMessage) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if msg.Seq > 0 {
		seqSet := m.seenSeqByRoom[roomID]
		if seqSet == nil {
			seqSet = make(map[int64]struct{})
			m.seenSeqByRoom[roomID] = seqSet
		}
		if _, dup := seqSet[msg.Seq]; dup {
			return false
		}
		seqSet[msg.Seq] = struct{}{}
	}
	if cid := strings.TrimSpace(msg.ClientMsgID); cid != "" {
		cidSet := m.seenClientMsgByRoom[roomID]
		if cidSet == nil {
			cidSet = make(map[string]struct{})
			m.seenClientMsgByRoom[roomID] = cidSet
		}
		if _, dup := cidSet[cid]; dup {
			return false
		}
		cidSet[cid] = struct{}{}
	}
	return true
}

func (m *Manager) markLocalOutboundClientID(roomID, clientMsgID string) {
	if clientMsgID == "" {
		return
	}
	m.mu.Lock()
	set := m.localOutboundIDs[roomID]
	if set == nil {
		set = make(map[string]struct{})
		m.localOutboundIDs[roomID] = set
	}
	set[clientMsgID] = struct{}{}
	m.mu.Unlock()
}

func (m *Manager) consumeLocalOutboundClientID(roomID, clientMsgID string) bool {
	if clientMsgID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.localOutboundIDs[roomID]
	if set == nil {
		return false
	}
	if _, ok := set[clientMsgID]; ok {
		delete(set, clientMsgID)
		return true
	}
	return false
}

func (m *Manager) publishRoomUpdated(roomID string) {
	if m.bus == nil {
		return
	}
	detail, err := m.GetRoomDetail(context.Background(), roomID)
	if err != nil {
		return
	}
	m.bus.Publish(session.BusEvent{
		Type:      session.BusEventLANRoomUpdated,
		SessionID: detail.Room.SessionID,
		Payload:   detail,
	})
}

func (m *Manager) publishPeerUpdated(roomID, sessionID string, peers []PeerCard) {
	if m.bus == nil {
		return
	}
	m.bus.Publish(session.BusEvent{
		Type:      session.BusEventLANRoomPeerUpdated,
		SessionID: sessionID,
		Payload: map[string]any{
			"room_id": roomID,
			"peers":   peers,
		},
	})
}

type roomScanner interface {
	Scan(dest ...any) error
}

func scanRoomRecord(s roomScanner) (RoomRecord, error) {
	var r RoomRecord
	if err := s.Scan(
		&r.RoomID,
		&r.SessionID,
		&r.WorkspaceID,
		&r.WorkspaceName,
		&r.RuntimeID,
		&r.LocalUserID,
		&r.Role,
		&r.RoomName,
		&r.HubURL,
		&r.JoinTokenRef,
		&r.LocalPeerID,
		&r.LocalAgentHandle,
		&r.ApprovalPolicy,
		&r.MaxAutoHops,
		&r.LastSyncedSeq,
		&r.Status,
		&r.CreatedAt,
		&r.UpdatedAt,
	); err != nil {
		return RoomRecord{}, err
	}
	return r, nil
}
