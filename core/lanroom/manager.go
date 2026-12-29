package lanroom

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const joinTokenSecretPrefix = "lanroom.join_token."

// HostInvoker decouples lanroom from core/hosts so Phase 6 managed fleet operations
// can invoke authenticated remote host REST/WS endpoints without circular package imports.
type HostInvoker interface {
	DoHostJSON(ctx context.Context, hostID, method, subPath string, reqBody any, respOut any) error
	DialHostWS(ctx context.Context, hostID, subPath string) (*websocket.Conn, error)
}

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
	DataDir       string
	TokenVerifier sdk.IdentityTokenVerifier
	AuthTokenFn   func() string
	HostInvoker   HostInvoker
}

// SeatCreateSpec configures one Agent seat when creating/joining a room or adding a seat.
type SeatCreateSpec struct {
	AgentHandle    string `json:"agent_handle"`
	RuntimeID      string `json:"runtime_id,omitempty"`
	ModelOverride  string `json:"model_override,omitempty"`
	AccessMode     string `json:"access_mode,omitempty"` // "readwrite" | "readonly"
	RoleHint       string `json:"role_hint,omitempty"`
	ApprovalPolicy string `json:"approval_policy,omitempty"` // "allow_all" | "smart_deny" | "ask"
}

// SeatUpdateInput mutates a locally owned (or Phase 6 managed_fleet) seat.
type SeatUpdateInput struct {
	RuntimeID      *string `json:"runtime_id,omitempty"`
	ModelOverride  *string `json:"model_override,omitempty"`
	AccessMode     *string `json:"access_mode,omitempty"`
	RoleHint       *string `json:"role_hint,omitempty"`
	ApprovalPolicy *string `json:"approval_policy,omitempty"`
}

// ManagedHostInviteSpec specifies a Phase 6 paired remote host and its requested seats to auto-join.
type ManagedHostInviteSpec struct {
	HostID      string           `json:"host_id"`
	WorkspaceID string           `json:"workspace_id"`
	Seats       []SeatCreateSpec `json:"seats"`
}

// CreateRoomInput configures creating a new multi-seat group room (local or LAN).
type CreateRoomInput struct {
	RoomName       string                  `json:"room_name"`
	Scope          string                  `json:"scope,omitempty"` // "local" | "lan" (default "lan")
	WorkspaceID    string                  `json:"workspace_id"`    // Mandatory local project directory
	Seats          []SeatCreateSpec        `json:"seats,omitempty"` // 0..N local seats (at most 1 readwrite)
	ManagedHosts   []ManagedHostInviteSpec `json:"managed_hosts,omitempty"`
	MaxAutoHops    int                     `json:"max_auto_hops,omitempty"`
	ListenAddr     string                  `json:"listen_addr,omitempty"`
	AdvertiseHost  string                  `json:"advertise_host,omitempty"`
	// Legacy single-seat shorthand fields (mapped seamlessly into Seats when Seats is empty).
	RuntimeID      string                  `json:"runtime_id,omitempty"`
	AgentHandle    string                  `json:"agent_handle,omitempty"`
	ApprovalPolicy string                  `json:"approval_policy,omitempty"`
	AccessMode     string                  `json:"access_mode,omitempty"`
	RoleHint       string                  `json:"role_hint,omitempty"`
	PureHuman      bool                    `json:"pure_human,omitempty"`
}

// JoinRoomInput configures joining an existing Host RoomHub as a Peer (0..N local seats).
type JoinRoomInput struct {
	InviteLink     string           `json:"invite_link,omitempty"`
	RoomID         string           `json:"room_id,omitempty"`
	RoomName       string           `json:"room_name,omitempty"`
	HubURL         string           `json:"hub_url,omitempty"`
	JoinToken      string           `json:"join_token,omitempty"`
	AuthToken      string           `json:"auth_token,omitempty"`
	WorkspaceID    string           `json:"workspace_id"` // Mandatory local project directory
	Seats          []SeatCreateSpec `json:"seats,omitempty"`
	PureHuman      bool             `json:"pure_human,omitempty"`
	// Legacy single-seat shorthand fields.
	RuntimeID      string           `json:"runtime_id,omitempty"`
	AgentHandle    string           `json:"agent_handle,omitempty"`
	ApprovalPolicy string           `json:"approval_policy,omitempty"`
	AccessMode     string           `json:"access_mode,omitempty"`
	RoleHint       string           `json:"role_hint,omitempty"`
}

// ManagedJoinInput is sent from a Phase 6 controller Owl to a paired remote Owl to auto-join a room.
type ManagedJoinInput struct {
	RoomID      string           `json:"room_id"`
	RoomName    string           `json:"room_name"`
	HubURL      string           `json:"hub_url"`
	JoinToken   string           `json:"join_token"`
	WorkspaceID string           `json:"workspace_id"`
	Seats       []SeatCreateSpec `json:"seats"`
	MaxAutoHops int              `json:"max_auto_hops,omitempty"`
}

// ManagedJoinSeatInfo returns private remote session mapping strictly over the authenticated Phase 6 HTTP response.
type ManagedJoinSeatInfo struct {
	SeatID         string `json:"seat_id"`
	AgentHandle    string `json:"agent_handle"`
	ExecSessionID  string `json:"exec_session_id"`
	AccessMode     string `json:"access_mode"`
	ApprovalPolicy string `json:"approval_policy"`
	RuntimeLabel   string `json:"runtime_label"`
	ProjectName    string `json:"project_name"`
}

// ManagedJoinResult is returned by ManagedJoin to the Phase 6 controller.
type ManagedJoinResult struct {
	RoomID          string                `json:"room_id"`
	AnchorSessionID string                `json:"anchor_session_id"`
	ConnectedVia    string                `json:"connected_via"` // "direct" | "tunnel_needed"
	TunnelPath      string                `json:"tunnel_path,omitempty"`
	Seats           []ManagedJoinSeatInfo `json:"seats"`
}

// Manager orchestrates multi-seat project-anchored group rooms, Pinned Board SSOT,
// reversible Topics, local SeatRunners, LAN RoomHub/Client, and Phase 6 fleet integration.
type Manager struct {
	baseCtx       context.Context
	db            *storage.DB
	secrets       sdk.SecretStore
	workspaces    *workspace.Manager
	sessions      *session.Store
	scheduler     *session.Scheduler
	bus           *session.EventBus
	logger        *slog.Logger
	dataDir       string
	tokenVerifier sdk.IdentityTokenVerifier
	authTokenFn   func() string
	hostInvoker   HostInvoker
	discovery     *InviteDiscovery

	mu                  sync.RWMutex
	hubs                map[string]*Hub
	clients             map[string]*Client
	hostNodeIDByRoom    map[string]string
	connectedByRoom     map[string]bool
	participantsByRoom  map[string]map[string]UserCard
	seenSeqByRoom       map[string]map[int64]struct{}
	seenClientMsgByRoom map[string]map[string]struct{}
	pendingDrafts       map[string][]PendingDraft
	pendingTasks        map[string][]PendingTask
	seatRunners         map[string]*seatRunnerState
	tunnelSlots         map[string]chan *websocket.Conn
}

// NewManager constructs a v2 multi-seat group room Manager.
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
		dataDir:             strings.TrimSpace(deps.DataDir),
		tokenVerifier:       deps.TokenVerifier,
		authTokenFn:         deps.AuthTokenFn,
		hostInvoker:         deps.HostInvoker,
		discovery:           NewInviteDiscovery(),
		hubs:                make(map[string]*Hub),
		clients:             make(map[string]*Client),
		hostNodeIDByRoom:    make(map[string]string),
		connectedByRoom:     make(map[string]bool),
		participantsByRoom:  make(map[string]map[string]UserCard),
		seenSeqByRoom:       make(map[string]map[int64]struct{}),
		seenClientMsgByRoom: make(map[string]map[string]struct{}),
		pendingDrafts:       make(map[string][]PendingDraft),
		pendingTasks:        make(map[string][]PendingTask),
		seatRunners:         make(map[string]*seatRunnerState),
		tunnelSlots:         make(map[string]chan *websocket.Conn),
	}
}

func (m *Manager) Discovery() PeerDiscovery { return m.discovery }

func (m *Manager) SetTokenVerifier(v sdk.IdentityTokenVerifier) {
	m.mu.Lock()
	m.tokenVerifier = v
	m.mu.Unlock()
}

func (m *Manager) SetHostInvoker(inv HostInvoker) {
	m.mu.Lock()
	m.hostInvoker = inv
	m.mu.Unlock()
}

// SessionPromptContext implements session.SessionPromptContextProvider so OwlNativeRuntime
// always injects the live seat roster and non-compacting Pinned Board SSOT into every turn
// (including across /compact and approval resume cycles).
func (m *Manager) SessionPromptContext(ctx context.Context, sess *sdk.Session) string {
	if sess == nil {
		return ""
	}
	isGroupSeat := strings.HasPrefix(sess.SubagentRole, "group_seat:")
	if sess.SessionKind != "lan_group" && !isGroupSeat {
		return ""
	}
	seat, err := m.GetSeatByExecSessionID(ctx, sess.ID)
	if err != nil || seat == nil {
		return ""
	}
	room, err := m.GetRoom(ctx, seat.RoomID)
	if err != nil || room == nil {
		return ""
	}
	allSeats, _ := m.ListSeats(ctx, room.RoomID)
	boardItems, _ := m.ListBoardItems(ctx, room.RoomID)
	return BuildSeatSystemPrompt(*room, *seat, allSeats, boardItems)
}

// StartAll resumes persisted active rooms on startup, re-applying kernel hard read-only guards
// for every local readonly seat and hydrating Host hubs directly from SQLite history/board/topics.
func (m *Manager) StartAll(ctx context.Context) {
	if ctx == nil {
		ctx = m.baseCtx
	}
	rooms, err := m.ListRooms(ctx)
	if err != nil {
		return
	}
	localUser, _ := m.db.GetLocalUser(ctx)

	for _, r := range rooms {
		seats, _ := m.ListSeats(ctx, r.RoomID)
		// Re-register kernel-level hard read-only guards across restarts!
		if m.scheduler != nil {
			for _, s := range seats {
				if s.TrustMode == TrustLocal && s.ExecSessionID != "" {
					m.scheduler.SetSessionReadOnly(s.ExecSessionID, s.AccessMode == AccessReadOnly)
				}
			}
		}

		if r.Status != StatusActive {
			continue
		}

		if r.Role == RoleHost {
			token, _ := m.loadJoinToken(r.JoinTokenRef)
			topics, _ := m.ListTopics(ctx, r.RoomID)
			board, _ := m.ListBoardItems(ctx, r.RoomID)
			msgs, _ := m.ListMessagesAfter(ctx, r.RoomID, 0)
			seatCards := make([]SeatCard, 0, len(seats))
			localCards := make([]SeatCard, 0)
			for _, s := range seats {
				c := s.ToCard()
				seatCards = append(seatCards, c)
				if s.TrustMode == TrustLocal {
					localCards = append(localCards, c)
				}
			}
			m.mu.RLock()
			verifier := m.tokenVerifier
			m.mu.RUnlock()

			hub, err := NewHub(HubConfig{
				RoomID:         r.RoomID,
				RoomName:       r.RoomName,
				Scope:          r.Scope,
				HostUserID:     r.LocalUserID,
				ListenAddr:     "0.0.0.0:0",
				JoinToken:      token,
				MaxAutoHops:    r.MaxAutoHops,
				AutoHopsPaused: r.AutoHopsPaused,
				ActiveTopicID:  r.ActiveTopicID,
				BoardRev:       r.BoardRev,
				InitialSeq:     r.LatestSeq,
				InitialTopics:  topics,
				InitialBoard:   board,
				InitialHistory: msgs,
				InitialSeats:   seatCards,
				Store:          m.ensureHubPersistenceAdapter(),
				TokenVerifier:  verifier,
				Logger:         m.logger,
			})
			if err != nil {
				continue
			}
			if r.Scope == ScopeLAN {
				if hubURL, err := hub.StartLAN("", ""); err == nil {
					_ = m.updateRoomFields(ctx, r.RoomID, `UPDATE group_rooms SET hub_url = ?, updated_at = ? WHERE room_id = ?`, hubURL)
				}
			}
			m.seedSeenFromMessages(r.RoomID, msgs)
			nodeID := "host_" + strings.ToLower(storage.NewID())
			userCard := localUserCard(localUser)
			_ = hub.AttachLocal(nodeID, userCard, localCards, m.buildClientCallbacks(r.RoomID))
			m.mu.Lock()
			m.hubs[r.RoomID] = hub
			m.hostNodeIDByRoom[r.RoomID] = nodeID
			m.connectedByRoom[r.RoomID] = true
			m.mu.Unlock()
			continue
		}

		// Peer room reconnect
		token, err := m.loadJoinToken(r.JoinTokenRef)
		if err != nil || token == "" || r.HubURL == "" {
			continue
		}
		msgs, _ := m.ListMessagesAfter(ctx, r.RoomID, 0)
		m.seedSeenFromMessages(r.RoomID, msgs)
		if err := m.startPeerClient(ctx, r, seats, localUser, token, m.resolveAuthToken(""), nil); err != nil && m.logger != nil {
			m.logger.Warn("failed to resume group room peer client", slog.String("room_id", r.RoomID), slog.String("error", err.Error()))
		}
	}
}

// Close gracefully stops all clients and hubs without dissolving rooms.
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

// CreateRoom creates a new multi-seat group room anchored to a mandatory local Project workspace.
// Supports scope='local' (zero port exposure) and scope='lan', with 0..N local seats (at most 1 readwrite)
// plus optional Phase 6 managed remote host seats.
func (m *Manager) CreateRoom(ctx context.Context, in CreateRoomInput) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil || m.sessions == nil || m.workspaces == nil {
		return nil, errors.New("lanroom: manager dependencies not initialized")
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	if wsID == "" {
		return nil, errors.New("lanroom: workspace_id is required (must bind a local project directory)")
	}
	ws, err := m.workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("lanroom: workspace %s: %w", wsID, err)
	}
	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("lanroom: load local user: %w", err)
	}

	scope := NormalizeRoomScope(in.Scope)
	// If paired remote hosts are requested during creation, automatically use LAN scope.
	if len(in.ManagedHosts) > 0 {
		scope = ScopeLAN
	}

	seatSpecs, err := normalizeLocalSeatSpecs(in.Seats, in.PureHuman, in.AgentHandle, in.RuntimeID, in.ApprovalPolicy, in.AccessMode, in.RoleHint, localUser)
	if err != nil {
		return nil, err
	}

	roomID := newRoomID()
	roomName := strings.TrimSpace(in.RoomName)
	if roomName == "" {
		roomName = ws.Name + " 群聊"
	}
	maxHops := in.MaxAutoHops
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}

	// Create 1 anchor parent session (session_kind='lan_group') so SessionSidebar & DetailsPanel stay 100% anchored to ws.ID.
	anchorSess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       roomName,
		SessionKind: "lan_group",
	})
	if err != nil {
		return nil, fmt.Errorf("lanroom: create anchor session: %w", err)
	}

	now := time.Now().UnixMilli()
	initialTopic := TopicRecord{
		TopicID:       newTopicID(),
		RoomID:        roomID,
		TopicIndex:    1,
		Title:         "默认议题",
		StartSeq:      1,
		Status:        TopicStatusActive,
		CreatedByName: localUser.DisplayName,
		CreatedAt:     now,
	}

	joinToken, err := GenerateJoinToken()
	if err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}
	tokenRef := joinTokenSecretPrefix + roomID
	if err := m.storeJoinToken(tokenRef, joinToken); err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, fmt.Errorf("lanroom: store join_token in keychain: %w", err)
	}

	m.mu.RLock()
	verifier := m.tokenVerifier
	m.mu.RUnlock()

	hub, err := NewHub(HubConfig{
		RoomID:        roomID,
		RoomName:      roomName,
		Scope:         scope,
		HostUserID:    localUser.UserID,
		ListenAddr:    in.ListenAddr,
		AdvertiseHost: in.AdvertiseHost,
		JoinToken:     joinToken,
		MaxAutoHops:   maxHops,
		ActiveTopicID: initialTopic.TopicID,
		BoardRev:      1,
		InitialTopics: []TopicRecord{initialTopic},
		Store:         m.ensureHubPersistenceAdapter(),
		TokenVerifier: verifier,
		Logger:        m.logger,
	})
	if err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	hubURL := ""
	if scope == ScopeLAN {
		hubURL, err = hub.StartLAN(in.ListenAddr, in.AdvertiseHost)
		if err != nil {
			_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
			return nil, err
		}
	}

	roomRec := RoomRecord{
		RoomID:          roomID,
		Scope:           scope,
		Role:            RoleHost,
		RoomName:        roomName,
		WorkspaceID:     ws.ID,
		WorkspaceName:   ws.Name,
		AnchorSessionID: anchorSess.ID,
		LocalUserID:     localUser.UserID,
		HubURL:          hubURL,
		JoinTokenRef:    tokenRef,
		ActiveTopicID:   initialTopic.TopicID,
		BoardRev:        1,
		MaxAutoHops:     maxHops,
		LatestSeq:       0,
		Status:          StatusActive,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := m.insertRoom(ctx, roomRec); err != nil {
		_ = hub.Close()
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}
	if err := m.upsertTopic(ctx, initialTopic); err != nil {
		_ = hub.Close()
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	// Provision hidden child exec_session_ids for each local seat.
	localSeatCards := make([]SeatCard, 0, len(seatSpecs))
	for _, sp := range seatSpecs {
		seatRec, createErr := m.createLocalSeatRecord(ctx, roomRec, ws, localUser, sp, initialTopic.TopicID)
		if createErr != nil {
			_ = hub.Close()
			_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
			return nil, createErr
		}
		localSeatCards = append(localSeatCards, seatRec.ToCard())
	}

	nodeID := "host_" + strings.ToLower(storage.NewID())
	userCard := localUserCard(localUser)
	if err := hub.AttachLocal(nodeID, userCard, localSeatCards, m.buildClientCallbacks(roomID)); err != nil {
		_ = hub.Close()
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	m.mu.Lock()
	m.hubs[roomID] = hub
	m.hostNodeIDByRoom[roomID] = nodeID
	m.connectedByRoom[roomID] = true
	m.setParticipantLocked(roomID, userCard, true)
	m.mu.Unlock()

	if scope == ScopeLAN && hubURL != "" {
		go BroadcastLANBeacon(DiscoveredRoom{
			RoomID:   roomID,
			RoomName: roomName,
			HubURL:   hubURL,
			HostName: localUser.DisplayName,
		})
	}

	// Attach any requested Phase 6 paired remote hosts automatically.
	if len(in.ManagedHosts) > 0 {
		for _, mh := range in.ManagedHosts {
			if _, attachErr := m.AttachManagedHost(ctx, roomID, mh); attachErr != nil && m.logger != nil {
				m.logger.Warn("attach managed fleet host failed during room creation",
					slog.String("room_id", roomID),
					slog.String("host_id", mh.HostID),
					slog.String("error", attachErr.Error()),
				)
			}
		}
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// UpgradeRoomToLAN promotes a scope='local' room to scope='lan' on demand so colleagues
// or Phase 6 remote hosts can join without recreating the room or losing history.
func (m *Manager) UpgradeRoomToLAN(ctx context.Context, roomID, listenAddr, advertiseHost string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role != RoleHost {
		return nil, errors.New("lanroom: only host can upgrade a local room to LAN")
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}

	m.mu.RLock()
	hub := m.hubs[roomID]
	m.mu.RUnlock()
	if hub == nil {
		return nil, errors.New("lanroom: room hub is not running")
	}

	hubURL, err := hub.StartLAN(listenAddr, advertiseHost)
	if err != nil {
		return nil, err
	}
	if err := m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET scope = 'lan', hub_url = ?, updated_at = ? WHERE room_id = ?`, hubURL); err != nil {
		return nil, err
	}
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// DowngradeRoomToLocal closes the LAN TCP listener, disconnects remote peers, and switches
// a host room from scope='lan' back to scope='local' while keeping all local seats and history.
func (m *Manager) DowngradeRoomToLocal(ctx context.Context, roomID string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role != RoleHost {
		return nil, errors.New("lanroom: only host can close LAN sharing for a room")
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}
	if room.Scope == ScopeLocal {
		return m.GetRoomDetail(ctx, roomID)
	}

	m.mu.RLock()
	hub := m.hubs[roomID]
	m.mu.RUnlock()
	if hub == nil {
		return nil, errors.New("lanroom: room hub is not running")
	}

	disconnected, err := hub.StopLAN()
	if err != nil {
		return nil, err
	}
	if err := m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET scope = 'local', hub_url = ?, updated_at = ? WHERE room_id = ?`, ""); err != nil {
		return nil, err
	}
	if m.db != nil {
		_, _ = m.db.Writer().ExecContext(ctx, `
			UPDATE group_seats SET state = ?, last_seen_at = ? WHERE room_id = ? AND trust_mode != ?
		`, SeatStateOffline, time.Now().UnixMilli(), roomID, TrustLocal)
	}

	var actor UserCard
	if m.db != nil {
		if u, uErr := m.db.GetLocalUser(ctx); uErr == nil && u != nil {
			actor = localUserCard(u)
		}
	}
	notice := "房主已关闭局域网共享，当前群聊已切换回仅本机模式"
	if disconnected > 0 {
		notice = fmt.Sprintf("房主已关闭局域网共享（已断开 %d 个远端连接），当前群聊已切换回仅本机模式", disconnected)
	}
	hub.BroadcastSystemNotice(actor, notice)

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// JoinRoom connects this Owl as a Peer to a remote Host RoomHub (mandatory workspace_id, 0..N local seats).
func (m *Manager) JoinRoom(ctx context.Context, in JoinRoomInput) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil || m.sessions == nil || m.workspaces == nil {
		return nil, errors.New("lanroom: manager dependencies not initialized")
	}

	wsID := strings.TrimSpace(in.WorkspaceID)
	if wsID == "" {
		return nil, errors.New("lanroom: workspace_id is required (must bind a local project directory)")
	}
	ws, err := m.workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("lanroom: workspace %s: %w", wsID, err)
	}
	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("lanroom: load local user: %w", err)
	}

	roomID := strings.TrimSpace(in.RoomID)
	roomName := strings.TrimSpace(in.RoomName)
	hubURL := strings.TrimSpace(in.HubURL)
	joinToken := strings.TrimSpace(in.JoinToken)
	maxHops := DefaultMaxAutoHops

	if strings.TrimSpace(in.InviteLink) != "" {
		inv, err := ParseInviteLink(in.InviteLink)
		if err != nil {
			return nil, err
		}
		roomID = inv.RoomID
		if roomName == "" {
			roomName = inv.RoomName
		}
		hubURL = inv.HubURL
		joinToken = inv.JoinToken
		if inv.MaxAutoHops > 0 {
			maxHops = inv.MaxAutoHops
		}
	}
	if roomID == "" || hubURL == "" || joinToken == "" {
		return nil, errors.New("lanroom: invite_link or (room_id, hub_url, join_token) is required")
	}
	if roomName == "" {
		roomName = ws.Name + " 群聊"
	}

	// If already joined this room locally, return existing detail.
	if existing, err := m.GetRoom(ctx, roomID); err == nil && existing != nil {
		return m.GetRoomDetail(ctx, roomID)
	}

	seatSpecs, err := normalizeLocalSeatSpecs(in.Seats, in.PureHuman, in.AgentHandle, in.RuntimeID, in.ApprovalPolicy, in.AccessMode, in.RoleHint, localUser)
	if err != nil {
		return nil, err
	}

	tokenRef := joinTokenSecretPrefix + roomID
	if err := m.storeJoinToken(tokenRef, joinToken); err != nil {
		return nil, fmt.Errorf("lanroom: store join_token: %w", err)
	}

	anchorSess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       roomName,
		SessionKind: "lan_group",
	})
	if err != nil {
		return nil, fmt.Errorf("lanroom: create anchor session: %w", err)
	}

	now := time.Now().UnixMilli()
	rec := RoomRecord{
		RoomID:          roomID,
		Scope:           ScopeLAN,
		Role:            RolePeer,
		RoomName:        roomName,
		WorkspaceID:     ws.ID,
		WorkspaceName:   ws.Name,
		AnchorSessionID: anchorSess.ID,
		LocalUserID:     localUser.UserID,
		HubURL:          hubURL,
		JoinTokenRef:    tokenRef,
		BoardRev:        1,
		MaxAutoHops:     maxHops,
		Status:          StatusActive,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := m.insertRoom(ctx, rec); err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	localSeats := make([]SeatRecord, 0, len(seatSpecs))
	for _, sp := range seatSpecs {
		seatRec, sErr := m.createLocalSeatRecord(ctx, rec, ws, localUser, sp, "")
		if sErr != nil {
			_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
			return nil, sErr
		}
		localSeats = append(localSeats, *seatRec)
	}

	if err := m.startPeerClient(ctx, rec, localSeats, localUser, joinToken, m.resolveAuthToken(in.AuthToken), nil); err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	m.mu.RLock()
	cli := m.clients[roomID]
	m.mu.RUnlock()
	if cli != nil {
		waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		hsErr := cli.WaitHandshake(waitCtx)
		cancel()
		if hsErr != nil {
			cli.Close()
			m.mu.Lock()
			delete(m.clients, roomID)
			delete(m.connectedByRoom, roomID)
			m.mu.Unlock()
			_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
			return nil, hsErr
		}
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// ManagedJoin is invoked on a Phase 6 controlled remote Owl via authenticated HTTP so it joins
// the controller's room without manual invite copy-paste. Falls back seamlessly to WS tunnel if direct dial fails.
func (m *Manager) ManagedJoin(ctx context.Context, in ManagedJoinInput) (*ManagedJoinResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(in.RoomID) == "" || strings.TrimSpace(in.JoinToken) == "" || strings.TrimSpace(in.WorkspaceID) == "" {
		return nil, errors.New("lanroom: managed_join requires room_id, join_token, and workspace_id")
	}

	ws, err := m.workspaces.Get(ctx, strings.TrimSpace(in.WorkspaceID))
	if err != nil {
		return nil, fmt.Errorf("lanroom: workspace %s: %w", in.WorkspaceID, err)
	}
	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, err
	}

	seatSpecs, err := normalizeLocalSeatSpecs(in.Seats, len(in.Seats) == 0, "", "", "", "", "", localUser)
	if err != nil {
		return nil, err
	}

	roomID := strings.TrimSpace(in.RoomID)
	roomName := strings.TrimSpace(in.RoomName)
	if roomName == "" {
		roomName = ws.Name + " 群聊"
	}

	// Clean up any stale prior attempt for the same roomID on this controlled host.
	if existing, err := m.GetRoom(ctx, roomID); err == nil && existing != nil {
		_, _ = m.LeaveRoom(ctx, roomID)
		_ = m.sessions.DeleteSession(ctx, existing.AnchorSessionID)
	}

	tokenRef := joinTokenSecretPrefix + roomID
	_ = m.storeJoinToken(tokenRef, in.JoinToken)

	anchorSess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       roomName,
		SessionKind: "lan_group",
	})
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	maxHops := in.MaxAutoHops
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}
	rec := RoomRecord{
		RoomID:          roomID,
		Scope:           ScopeLAN,
		Role:            RolePeer,
		RoomName:        roomName,
		WorkspaceID:     ws.ID,
		WorkspaceName:   ws.Name,
		AnchorSessionID: anchorSess.ID,
		LocalUserID:     localUser.UserID,
		HubURL:          strings.TrimSpace(in.HubURL),
		JoinTokenRef:    tokenRef,
		BoardRev:        1,
		MaxAutoHops:     maxHops,
		Status:          StatusActive,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := m.insertRoom(ctx, rec); err != nil {
		_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
		return nil, err
	}

	localSeats := make([]SeatRecord, 0, len(seatSpecs))
	seatInfos := make([]ManagedJoinSeatInfo, 0, len(seatSpecs))
	for _, sp := range seatSpecs {
		seatRec, sErr := m.createLocalSeatRecord(ctx, rec, ws, localUser, sp, "")
		if sErr != nil {
			_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
			return nil, sErr
		}
		localSeats = append(localSeats, *seatRec)
		seatInfos = append(seatInfos, ManagedJoinSeatInfo{
			SeatID:         seatRec.SeatID,
			AgentHandle:    seatRec.AgentHandle,
			ExecSessionID:  seatRec.ExecSessionID,
			AccessMode:     seatRec.AccessMode,
			ApprovalPolicy: seatRec.ApprovalPolicy,
			RuntimeLabel:   seatRec.RuntimeLabel,
			ProjectName:    seatRec.ProjectName,
		})
	}

	// Attempt direct LAN WebSocket dial first (3s budget).
	connectedVia := "direct"
	tunnelPath := ""
	directOK := false
	if rec.HubURL != "" {
		if err := m.startPeerClient(ctx, rec, localSeats, localUser, in.JoinToken, m.resolveAuthToken(""), nil); err == nil {
			m.mu.RLock()
			cli := m.clients[roomID]
			m.mu.RUnlock()
			if cli != nil {
				waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				hsErr := cli.WaitHandshake(waitCtx)
				cancel()
				if hsErr == nil {
					directOK = true
				} else if errors.Is(hsErr, ErrHandleConflict) {
					cli.Close()
					m.mu.Lock()
					delete(m.clients, roomID)
					m.mu.Unlock()
					_ = m.sessions.DeleteSession(ctx, anchorSess.ID)
					return nil, hsErr
				} else {
					// Firewall/NAT blocked inbound dial back -> prepare reverse WS tunnel fallback!
					cli.Close()
					m.mu.Lock()
					delete(m.clients, roomID)
					m.mu.Unlock()
				}
			}
		}
	}

	if !directOK {
		connectedVia = "tunnel_needed"
		tunnelPath = fmt.Sprintf("/api/v1/lan-rooms/%s/ws-tunnel", roomID)
		slot := make(chan *websocket.Conn, 1)
		m.mu.Lock()
		m.tunnelSlots[roomID] = slot
		m.mu.Unlock()

		dialViaTunnel := func(dCtx context.Context) (*websocket.Conn, error) {
			select {
			case c, ok := <-slot:
				if !ok || c == nil {
					return nil, errors.New("lanroom: ws tunnel closed")
				}
				return c, nil
			case <-dCtx.Done():
				return nil, dCtx.Err()
			}
		}
		_ = m.startPeerClient(ctx, rec, localSeats, localUser, in.JoinToken, m.resolveAuthToken(""), dialViaTunnel)
	}

	m.publishRoomUpdated(roomID)
	return &ManagedJoinResult{
		RoomID:          roomID,
		AnchorSessionID: anchorSess.ID,
		ConnectedVia:    connectedVia,
		TunnelPath:      tunnelPath,
		Seats:           seatInfos,
	}, nil
}

// AcceptManagedWSTunnel delivers an inbound Phase 6 controller WebSocket connection into the
// remote controlled Owl's waiting Peer Client when direct reverse dial was blocked by firewall.
func (m *Manager) AcceptManagedWSTunnel(roomID string, conn *websocket.Conn) error {
	m.mu.Lock()
	slot, ok := m.tunnelSlots[strings.TrimSpace(roomID)]
	m.mu.Unlock()
	if !ok || slot == nil {
		return fmt.Errorf("%w: no pending ws tunnel for room %s", sdk.ErrNotFound, roomID)
	}
	select {
	case slot <- conn:
		return nil
	default:
		return errors.New("lanroom: ws tunnel slot already occupied")
	}
}

// AttachManagedHost commands a Phase 6 paired remote host to auto-join roomID and records its
// private remote_session_id mapping locally for cross-host approval aggregation & remote policy control.
func (m *Manager) AttachManagedHost(ctx context.Context, roomID string, spec ManagedHostInviteSpec) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	invoker := m.hostInvoker
	m.mu.RUnlock()
	if invoker == nil {
		return nil, errors.New("lanroom: Phase 6 host invoker is not configured")
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role != RoleHost || room.Status != StatusActive {
		return nil, errors.New("lanroom: only active host rooms can invite managed remote hosts")
	}
	if room.Scope == ScopeLocal || room.HubURL == "" {
		if _, err := m.UpgradeRoomToLAN(ctx, roomID, "", ""); err != nil {
			return nil, err
		}
		room, err = m.GetRoom(ctx, roomID)
		if err != nil {
			return nil, err
		}
	}
	joinToken, err := m.loadJoinToken(room.JoinTokenRef)
	if err != nil || joinToken == "" {
		return nil, errors.New("lanroom: missing room join_token")
	}

	var joinRes ManagedJoinResult
	req := ManagedJoinInput{
		RoomID:      room.RoomID,
		RoomName:    room.RoomName,
		HubURL:      room.HubURL,
		JoinToken:   joinToken,
		WorkspaceID: spec.WorkspaceID,
		Seats:       spec.Seats,
		MaxAutoHops: room.MaxAutoHops,
	}
	if err := invoker.DoHostJSON(ctx, spec.HostID, "POST", "/api/v1/lan-rooms/managed-join", req, &joinRes); err != nil {
		return nil, fmt.Errorf("lanroom: managed-join on host %s failed: %w", spec.HostID, err)
	}

	// If remote could not dial back directly, establish outbound WS tunnel from controller -> remote host!
	if joinRes.ConnectedVia == "tunnel_needed" && joinRes.TunnelPath != "" {
		m.mu.RLock()
		hub := m.hubs[roomID]
		m.mu.RUnlock()
		if hub != nil {
			tunnelConn, dialErr := invoker.DialHostWS(ctx, spec.HostID, joinRes.TunnelPath)
			if dialErr != nil {
				return nil, fmt.Errorf("lanroom: open Phase 6 ws tunnel to host %s: %w", spec.HostID, dialErr)
			}
			go hub.AcceptTunnelConn(m.baseCtx, tunnelConn)
		}
	}

	// Persist managed_fleet metadata & remote anchor/exec session IDs locally (never broadcast to colleagues).
	localUser, _ := m.db.GetLocalUser(ctx)
	now := time.Now().UnixMilli()
	for _, rs := range joinRes.Seats {
		// Store remote AnchorSessionID as remote_session_id so approvals from this remote host
		// match reliably across ALL Topic switches (because remote approvals always bubble to remote AnchorSessionID).
		remoteSess := joinRes.AnchorSessionID
		if remoteSess == "" {
			remoteSess = rs.ExecSessionID
		}
		_ = m.upsertSeat(ctx, SeatRecord{
			RoomID:          room.RoomID,
			SeatID:          rs.SeatID,
			TrustMode:       TrustManagedFleet,
			HostID:          spec.HostID,
			UserID:          localUser.UserID,
			UserName:        localUser.UserName,
			DisplayName:     localUser.DisplayName,
			AgentHandle:     rs.AgentHandle,
			ProjectName:     rs.ProjectName,
			RuntimeLabel:    rs.RuntimeLabel,
			AccessMode:      rs.AccessMode,
			State:           SeatStateOnline,
			RemoteSessionID: remoteSess,
			ApprovalPolicy:  rs.ApprovalPolicy,
			LastSeenAt:      now,
			CreatedAt:       now,
		})
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// ---------------------------------------------------------------------------
// Local & Managed Seat Management (Seat Sovereignty enforced)
// ---------------------------------------------------------------------------

// AddLocalSeat dynamically adds a new local Agent seat inside roomID (enforcing max 1 local readwrite seat).
func (m *Manager) AddLocalSeat(ctx context.Context, roomID string, spec SeatCreateSpec) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}
	ws, err := m.workspaces.Get(ctx, room.WorkspaceID)
	if err != nil {
		return nil, err
	}
	localUser, err := m.db.GetLocalUser(ctx)
	if err != nil {
		return nil, err
	}

	// Enforce single local writable seat invariant.
	existingSeats, _ := m.ListSeats(ctx, roomID)
	accessMode := NormalizeAccessMode(spec.AccessMode)
	if accessMode == AccessReadWrite {
		for _, s := range existingSeats {
			if s.TrustMode == TrustLocal && s.AccessMode == AccessReadWrite {
				return nil, errors.New("lanroom: same project allows at most 1 local readwrite seat; set additional local seats to readonly")
			}
		}
	}
	if NormalizeHandle(spec.AgentHandle) == "" {
		spec.AgentHandle = fmt.Sprintf("agent-%d", len(existingSeats)+1)
	}

	seatRec, err := m.createLocalSeatRecord(ctx, *room, ws, localUser, spec, room.ActiveTopicID)
	if err != nil {
		return nil, err
	}

	// Announce seat to Hub (checks room-wide handle uniqueness).
	if err := m.broadcastSeatManage(ctx, *room, SeatManagePayload{
		RoomID: roomID,
		Action: "upsert",
		Seat:   seatRec.ToCard(),
	}); err != nil {
		_ = m.deleteSeat(ctx, roomID, seatRec.SeatID)
		if seatRec.ExecSessionID != "" {
			_ = m.sessions.DeleteSession(ctx, seatRec.ExecSessionID)
		}
		return nil, err
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// UpdateSeat updates a locally hosted seat or proxies updates to a Phase 6 managed_fleet remote seat.
func (m *Manager) UpdateSeat(ctx context.Context, roomID, seatID string, in SeatUpdateInput) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil {
		return nil, err
	}

	// Phase 6 controlled remote seat: forward policy/access/runtime change over Bearer-authenticated proxy!
	if seat.TrustMode == TrustManagedFleet && seat.HostID != "" && seat.HostID != "local" {
		m.mu.RLock()
		invoker := m.hostInvoker
		m.mu.RUnlock()
		if invoker == nil {
			return nil, errors.New("lanroom: Phase 6 host invoker unavailable")
		}
		subPath := fmt.Sprintf("/api/v1/lan-rooms/%s/seats/%s", roomID, seatID)
		if err := invoker.DoHostJSON(ctx, seat.HostID, "PATCH", subPath, in, nil); err != nil {
			return nil, fmt.Errorf("lanroom: update remote seat on %s: %w", seat.HostID, err)
		}
		if in.ApprovalPolicy != nil {
			seat.ApprovalPolicy = NormalizeApprovalPolicy(*in.ApprovalPolicy)
		}
		if in.AccessMode != nil {
			seat.AccessMode = NormalizeAccessMode(*in.AccessMode)
		}
		if in.RoleHint != nil {
			seat.RoleHint = strings.TrimSpace(*in.RoleHint)
		}
		_ = m.upsertSeat(ctx, *seat)
		m.publishRoomUpdated(roomID)
		return m.GetRoomDetail(ctx, roomID)
	}

	// Seat Sovereignty (Iron Law 1): only local owner may modify local seats.
	if seat.TrustMode != TrustLocal {
		return nil, errors.New("lanroom: cannot modify colleague's seat (Zero RCE / Seat Sovereignty)")
	}

	if in.AccessMode != nil {
		nextMode := NormalizeAccessMode(*in.AccessMode)
		if nextMode == AccessReadWrite && seat.AccessMode != AccessReadWrite {
			all, _ := m.ListSeats(ctx, roomID)
			for _, other := range all {
				if other.SeatID != seat.SeatID && other.TrustMode == TrustLocal && other.AccessMode == AccessReadWrite {
					return nil, errors.New("lanroom: another local seat is already readwrite; switch it to readonly first")
				}
			}
		}
		seat.AccessMode = nextMode
		if m.scheduler != nil && seat.ExecSessionID != "" {
			m.scheduler.SetSessionReadOnly(seat.ExecSessionID, seat.AccessMode == AccessReadOnly)
		}
	}
	if in.ApprovalPolicy != nil {
		seat.ApprovalPolicy = NormalizeApprovalPolicy(*in.ApprovalPolicy)
		if m.sessions != nil && seat.ExecSessionID != "" {
			_ = m.sessions.SetApprovalPolicy(ctx, seat.ExecSessionID, mapRoomPolicyToSessionPolicy(seat.ApprovalPolicy, false, seat.AccessMode))
		}
	}
	if in.RoleHint != nil {
		seat.RoleHint = stripLocalPaths(strings.TrimSpace(*in.RoleHint))
	}
	if in.RuntimeID != nil && strings.TrimSpace(*in.RuntimeID) != "" {
		seat.LocalRuntimeID = strings.TrimSpace(*in.RuntimeID)
		if m.sessions != nil && seat.ExecSessionID != "" {
			_ = m.sessions.SetRuntimeID(ctx, seat.ExecSessionID, seat.LocalRuntimeID)
		}
	}
	if in.ModelOverride != nil {
		seat.LocalModelOverride = strings.TrimSpace(*in.ModelOverride)
		if m.sessions != nil && seat.ExecSessionID != "" {
			_ = m.sessions.SetModelOverride(ctx, seat.ExecSessionID, seat.LocalModelOverride)
		}
	}
	seat.RuntimeLabel = m.resolveRuntimeLabel(ctx, seat.LocalRuntimeID, seat.LocalModelOverride)

	if err := m.upsertSeat(ctx, *seat); err != nil {
		return nil, err
	}
	_ = m.broadcastSeatManage(ctx, *room, SeatManagePayload{
		RoomID: roomID,
		Action: "upsert",
		Seat:   seat.ToCard(),
	})
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// SetManagedFleetPolicy updates approval_policy for ALL Phase 6 managed_fleet seats in roomID at once
// (e.g. one-click switch all my controlled machines to allow_all or smart_deny).
func (m *Manager) SetManagedFleetPolicy(ctx context.Context, roomID, policy string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := NormalizeApprovalPolicy(policy)
	seats, err := m.ListSeats(ctx, roomID)
	if err != nil {
		return nil, err
	}
	for _, s := range seats {
		if s.TrustMode == TrustManagedFleet {
			p := norm
			if _, err := m.UpdateSeat(ctx, roomID, s.SeatID, SeatUpdateInput{ApprovalPolicy: &p}); err != nil {
				return nil, err
			}
		}
	}
	return m.GetRoomDetail(ctx, roomID)
}

// RemoveSeat removes a locally owned seat (or allows Host to kick a seat under Iron Law 3).
func (m *Manager) RemoveSeat(ctx context.Context, roomID, seatID string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil {
		return nil, err
	}

	if seat.TrustMode == TrustLocal {
		if m.scheduler != nil && seat.ExecSessionID != "" {
			_ = m.scheduler.CancelSession(ctx, seat.ExecSessionID)
			_ = m.scheduler.CloseSessionRuntime(ctx, seat.ExecSessionID)
		}
		_ = m.broadcastSeatManage(ctx, *room, SeatManagePayload{
			RoomID: roomID,
			Action: "remove",
			SeatID: seatID,
		})
		_ = m.deleteSeat(ctx, roomID, seatID)
	} else if room.Role == RoleHost {
		if err := m.sendRoomControl(ctx, *room, ControlPayload{
			RoomID: roomID,
			Action: "kick_seat",
			SeatID: seatID,
		}); err != nil {
			return nil, err
		}
		_ = m.deleteSeat(ctx, roomID, seatID)
	} else {
		return nil, errors.New("lanroom: only seat owner or room host can remove this seat")
	}

	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// StopSeat cancels ONLY the specified locally owned (or managed_fleet) seat's running turn (Iron Law 1).
func (m *Manager) StopSeat(ctx context.Context, roomID, seatID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil {
		return err
	}
	if seat.TrustMode == TrustManagedFleet && seat.HostID != "" && seat.HostID != "local" {
		m.mu.RLock()
		invoker := m.hostInvoker
		m.mu.RUnlock()
		if invoker == nil {
			return errors.New("lanroom: host invoker unavailable")
		}
		return invoker.DoHostJSON(ctx, seat.HostID, "POST", fmt.Sprintf("/api/v1/lan-rooms/%s/seats/%s/stop", roomID, seatID), nil, nil)
	}
	if seat.TrustMode != TrustLocal {
		return errors.New("lanroom: cannot stop another colleague's agent seat (Seat Sovereignty)")
	}
	// Clear pending squashed inbox for this seat and cancel active turn.
	st := m.getSeatRunner(roomID, seatID)
	st.mu.Lock()
	st.pendingMsgs = nil
	st.pendingHop = 0
	st.mu.Unlock()
	if m.scheduler != nil && seat.ExecSessionID != "" {
		_ = m.scheduler.CancelSession(ctx, seat.ExecSessionID)
	}
	m.setLocalSeatState(roomID, seatID, SeatStateOnline)
	return nil
}

// GetSeatTraceEvents returns the private ReAct / tool execution events for a locally owned seat.
func (m *Manager) GetSeatTraceEvents(ctx context.Context, roomID, seatID string) ([]sdk.SessionEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil {
		return nil, err
	}
	if seat.TrustMode == TrustManagedFleet && seat.HostID != "" && seat.HostID != "local" {
		m.mu.RLock()
		invoker := m.hostInvoker
		m.mu.RUnlock()
		if invoker == nil {
			return []sdk.SessionEvent{}, nil
		}
		var out struct {
			Events []sdk.SessionEvent `json:"events"`
		}
		subPath := fmt.Sprintf("/api/v1/lan-rooms/%s/seats/%s/trace", roomID, seatID)
		if err := invoker.DoHostJSON(ctx, seat.HostID, "GET", subPath, nil, &out); err != nil {
			return nil, err
		}
		return out.Events, nil
	}
	if seat.TrustMode != TrustLocal || seat.ExecSessionID == "" || m.sessions == nil {
		return []sdk.SessionEvent{}, nil
	}
	return m.sessions.ListActiveBranchEvents(ctx, seat.ExecSessionID)
}

// RefreshLocalPeerCard refreshes runtime_label when a seat's session runtime/model changes.
func (m *Manager) RefreshLocalPeerCard(ctx context.Context, sessionID string) {
	if ctx == nil {
		ctx = context.Background()
	}
	seat, err := m.GetSeatByExecSessionID(ctx, sessionID)
	if err != nil || seat == nil || seat.TrustMode != TrustLocal {
		return
	}
	room, err := m.GetRoom(ctx, seat.RoomID)
	if err != nil || room == nil || room.Status != StatusActive {
		return
	}
	if sess, err := m.sessions.GetSession(ctx, sessionID); err == nil && sess != nil {
		seat.LocalRuntimeID = sess.RuntimeID
		seat.LocalModelOverride = sess.ModelOverride
		seat.RuntimeLabel = m.resolveRuntimeLabel(ctx, sess.RuntimeID, sess.ModelOverride)
		_ = m.upsertSeat(ctx, *seat)
		_ = m.broadcastSeatManage(ctx, *room, SeatManagePayload{
			RoomID: room.RoomID,
			Action: "upsert",
			Seat:   seat.ToCard(),
		})
		m.publishRoomUpdated(room.RoomID)
	}
}

// ---------------------------------------------------------------------------
// Messaging, Pinned Board (SSOT), Reversible Topics, and Controls
// ---------------------------------------------------------------------------

// PostHumanMessage sends a human message into the room (works even with 0 local Agent seats!).
func (m *Manager) PostHumanMessage(ctx context.Context, roomID, content string, attachments []RoomAttachment) error {
	if ctx == nil {
		ctx = context.Background()
	}
	content = strings.TrimSpace(content)
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return err
	}
	if room.Status != StatusActive {
		return errors.New("lanroom: room is not active")
	}
	preparedAtts, err := m.prepareOutboundAttachments(ctx, *room, attachments)
	if err != nil {
		return err
	}
	sanitizedAtts, err := SanitizeRoomAttachments(preparedAtts, room.Scope == ScopeLAN)
	if err != nil {
		return err
	}
	if content == "" && len(sanitizedAtts) == 0 {
		return errors.New("lanroom: message content must not be empty")
	}
	attachments = sanitizedAtts
	localUser, _ := m.db.GetLocalUser(ctx)
	post := MsgPostPayload{
		RoomID:            room.RoomID,
		ClientMsgID:       "msg_" + storage.NewID(),
		TopicID:           room.ActiveTopicID,
		MsgKind:           MsgKindChat,
		SenderUserID:      localUser.UserID,
		SenderUserName:    localUser.UserName,
		SenderDisplayName: localUser.DisplayName,
		SenderKind:        SenderKindHuman,
		Mentions:          ParseMentions(content),
		HopCount:          0,
		Content:           content,
		Attachments:       attachments,
	}
	return m.dispatchMsgPost(ctx, *room, post)
}

// prepareOutboundAttachments normalizes locally selected/dropped/pasted paths into portable
// workspace-relative references or bounded base64 payloads so both local multi-seat rooms
// and cross-machine LAN rooms receive images, files, and folders without leaking host paths.
func (m *Manager) prepareOutboundAttachments(ctx context.Context, room RoomRecord, atts []RoomAttachment) ([]RoomAttachment, error) {
	if len(atts) == 0 {
		return nil, nil
	}
	var ws *sdk.Workspace
	if m.workspaces != nil && room.WorkspaceID != "" {
		ws, _ = m.workspaces.Get(ctx, room.WorkspaceID)
	}
	findRelInWorkspace := func(canon string) string {
		if ws == nil {
			return ""
		}
		for _, wp := range ws.Paths {
			rootCanon, err := workspace.CanonicalizePath(wp.Path)
			if err != nil {
				continue
			}
			if workspace.IsWithinDir(canon, rootCanon) {
				if rel, err := filepath.Rel(rootCanon, canon); err == nil {
					clean := sanitizeRelPath(rel)
					if clean != "" {
						return clean
					}
					return filepath.Base(rootCanon)
				}
			}
		}
		return ""
	}

	out := make([]RoomAttachment, 0, len(atts))
	for _, att := range atts {
		lp := strings.TrimSpace(att.LocalPath)
		if lp == "" {
			out = append(out, att)
			continue
		}
		canon, err := workspace.CanonicalizePath(lp)
		if err != nil {
			canon = filepath.Clean(lp)
		}
		info, statErr := os.Stat(canon)
		if statErr != nil {
			// Fallback: if caller already supplied content/rel_path, keep sanitized metadata without failing.
			if att.Content != "" || att.RelPath != "" {
				att.LocalPath = ""
				out = append(out, att)
			}
			continue
		}

		name := strings.TrimSpace(att.Name)
		if name == "" {
			name = filepath.Base(canon)
		}
		rel := findRelInWorkspace(canon)

		if info.IsDir() || att.IsDir {
			next := RoomAttachment{
				Kind:    "folder",
				Name:    name,
				RelPath: rel,
				IsDir:   true,
			}
			if room.Scope == ScopeLocal && rel == "" {
				next.LocalPath = canon
			}
			out = append(out, next)
			continue
		}

		// Image file -> always encode as portable base64 image so UI thumbnails & vision work everywhere.
		mime := strings.TrimSpace(att.MIMEType)
		if mime == "" {
			mime = ImageMIMEFromExt(filepath.Ext(canon))
		}
		if ImageExtFromMIME(mime) != "" {
			if info.Size() <= 0 || info.Size() > MaxRoomImageBytes {
				return nil, fmt.Errorf("lanroom: image %q exceeds 10MB size limit", name)
			}
			raw, readErr := os.ReadFile(canon)
			if readErr != nil {
				return nil, fmt.Errorf("lanroom: read image %q: %w", name, readErr)
			}
			out = append(out, RoomAttachment{
				Kind:     "image",
				Name:     name,
				MIMEType: mime,
				RelPath:  rel,
				Content:  base64.StdEncoding.EncodeToString(raw),
			})
			continue
		}

		// Regular non-image file:
		// - Inside bound workspace: carry safe RelPath (and for small files <= 512KB in LAN rooms, also embed portable base64).
		// - Outside bound workspace (e.g. pasted/picked file): embed portable base64 up to MaxRoomFileBytes (4MB).
		next := RoomAttachment{
			Kind:     "file",
			Name:     name,
			MIMEType: mime,
			RelPath:  rel,
		}
		needPortable := rel == "" || (room.Scope == ScopeLAN && info.Size() > 0 && info.Size() <= 512*1024)
		if needPortable && info.Size() > 0 && info.Size() <= MaxRoomFileBytes {
			if raw, readErr := os.ReadFile(canon); readErr == nil {
				next.Content = base64.StdEncoding.EncodeToString(raw)
			}
		} else if rel == "" && room.Scope == ScopeLocal {
			next.LocalPath = canon
		}
		out = append(out, next)
	}
	return out, nil
}

func (m *Manager) postSeatAgentMessage(
	ctx context.Context,
	room RoomRecord,
	seat SeatRecord,
	topicID, content string,
	mentions []string,
	suppressMentions bool,
	hopCount int,
) error {
	post := MsgPostPayload{
		RoomID:            room.RoomID,
		ClientMsgID:       "msg_" + storage.NewID(),
		TopicID:           topicID,
		MsgKind:           MsgKindChat,
		SenderSeatID:      seat.SeatID,
		SenderUserID:      seat.UserID,
		SenderUserName:    seat.UserName,
		SenderDisplayName: seat.DisplayName,
		SenderAgentHandle: seat.AgentHandle,
		SenderProjectName: seat.ProjectName,
		SenderKind:        SenderKindAgent,
		Mentions:          mentions,
		SuppressMentions:  suppressMentions,
		HopCount:          hopCount,
		Content:           content,
	}
	return m.dispatchMsgPost(ctx, room, post)
}

func (m *Manager) dispatchMsgPost(ctx context.Context, room RoomRecord, post MsgPostPayload) error {
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[room.RoomID]
		nodeID := m.hostNodeIDByRoom[room.RoomID]
		m.mu.RUnlock()
		if hub == nil {
			return errors.New("lanroom: host hub not running")
		}
		_, err := hub.LocalPostMessage(nodeID, post)
		return err
	}
	m.mu.RLock()
	cli := m.clients[room.RoomID]
	m.mu.RUnlock()
	if cli == nil {
		return errors.New("lanroom: not connected to room hub")
	}
	return cli.PostMessage(ctx, post)
}

// MutateBoard applies an optimistic-locked Pinned Board update (returns ErrBoardRevConflict on stale expected_board_rev).
func (m *Manager) MutateBoard(ctx context.Context, roomID string, req BoardMutatePayload) (*BoardSyncPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}
	req.RoomID = roomID
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[roomID]
		nodeID := m.hostNodeIDByRoom[roomID]
		m.mu.RUnlock()
		if hub == nil {
			return nil, errors.New("lanroom: host hub not running")
		}
		return hub.LocalMutateBoard(nodeID, req)
	}
	m.mu.RLock()
	cli := m.clients[roomID]
	m.mu.RUnlock()
	if cli == nil {
		return nil, errors.New("lanroom: not connected to room hub")
	}
	return cli.MutateBoard(ctx, req)
}

// PinMessageToBoard is a 1-click convenience action that pins an existing group message onto the Pinned Board.
func (m *Manager) PinMessageToBoard(ctx context.Context, roomID string, seq int64, category, title string, expectedRev int64) (*BoardSyncPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	msg, err := m.GetMessageBySeq(ctx, roomID, seq)
	if err != nil {
		return nil, err
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if expectedRev <= 0 {
		expectedRev = room.BoardRev
	}
	if strings.TrimSpace(title) == "" {
		firstLine := strings.TrimSpace(strings.Split(msg.Content, "\n")[0])
		runes := []rune(firstLine)
		if len(runes) > 48 {
			title = string(runes[:48]) + "…"
		} else {
			title = firstLine
		}
	}
	return m.MutateBoard(ctx, roomID, BoardMutatePayload{
		RoomID:           roomID,
		ExpectedBoardRev: expectedRev,
		Action:           "create",
		Item: BoardItem{
			Category:  NormalizeBoardCategory(category),
			Title:     title,
			Content:   msg.Content,
			SourceSeq: msg.Seq,
		},
	})
}

// CreateTopic switches the room to a new lightweight Topic while preserving every previous Topic's
// per-seat exec_session_id in group_seat_topic_sessions for lossless 1-click undo/restore.
func (m *Manager) CreateTopic(ctx context.Context, roomID, title string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}
	req := TopicSwitchPayload{
		RoomID: roomID,
		Action: "create",
		Title:  strings.TrimSpace(title),
	}
	var res *TopicSwitchPayload
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[roomID]
		nodeID := m.hostNodeIDByRoom[roomID]
		m.mu.RUnlock()
		if hub == nil {
			return nil, errors.New("lanroom: host hub not running")
		}
		res, err = hub.LocalSwitchTopic(nodeID, req)
	} else {
		m.mu.RLock()
		cli := m.clients[roomID]
		m.mu.RUnlock()
		if cli == nil {
			return nil, errors.New("lanroom: not connected to room hub")
		}
		res, err = cli.SwitchTopic(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	if res != nil {
		m.applyTopicSwitchLocally(ctx, roomID, *res)
	}
	return m.GetRoomDetail(ctx, roomID)
}

// RestoreTopic undoes a topic switch or reactivates any historical topic, restoring every seat's
// exact underlying exec_session_id and cursor losslessly from group_seat_topic_sessions.
func (m *Manager) RestoreTopic(ctx context.Context, roomID, targetTopicID string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Status != StatusActive {
		return nil, errors.New("lanroom: room is not active")
	}
	req := TopicSwitchPayload{
		RoomID:        roomID,
		Action:        "restore",
		TargetTopicID: strings.TrimSpace(targetTopicID),
	}
	var res *TopicSwitchPayload
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[roomID]
		nodeID := m.hostNodeIDByRoom[roomID]
		m.mu.RUnlock()
		if hub == nil {
			return nil, errors.New("lanroom: host hub not running")
		}
		res, err = hub.LocalSwitchTopic(nodeID, req)
	} else {
		m.mu.RLock()
		cli := m.clients[roomID]
		m.mu.RUnlock()
		if cli == nil {
			return nil, errors.New("lanroom: not connected to room hub")
		}
		res, err = cli.SwitchTopic(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	if res != nil {
		m.applyTopicSwitchLocally(ctx, roomID, *res)
	}
	return m.GetRoomDetail(ctx, roomID)
}

// SetAutoHopsPaused freezes or resumes Agent->Agent auto-relay routing without killing any process (Iron Law 4).
func (m *Manager) SetAutoHopsPaused(ctx context.Context, roomID string, paused bool) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	p := paused
	if err := m.sendRoomControl(ctx, *room, ControlPayload{
		RoomID:         roomID,
		Action:         "set_auto_hops_paused",
		AutoHopsPaused: &p,
	}); err != nil {
		return nil, err
	}
	_ = m.UpdateRoomControlState(ctx, roomID, paused, room.MaxAutoHops)
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// UpdatePolicy updates max_auto_hops (Host-only) and optionally default local seat approval policy.
func (m *Manager) UpdatePolicy(ctx context.Context, roomID, policy string, maxAutoHops *int) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if maxAutoHops != nil {
		if *maxAutoHops <= 0 || *maxAutoHops > 50 {
			return nil, errors.New("lanroom: max_auto_hops must be between 1 and 50")
		}
		if room.Role != RoleHost {
			return nil, errors.New("lanroom: only host may change max_auto_hops")
		}
		if err := m.sendRoomControl(ctx, *room, ControlPayload{
			RoomID:      roomID,
			Action:      "update_max_hops",
			MaxAutoHops: maxAutoHops,
		}); err != nil {
			return nil, err
		}
		_ = m.UpdateRoomControlState(ctx, roomID, room.AutoHopsPaused, *maxAutoHops)
	}
	if strings.TrimSpace(policy) != "" {
		norm := NormalizeApprovalPolicy(policy)
		seats, _ := m.ListSeats(ctx, roomID)
		for _, s := range seats {
			if s.TrustMode == TrustLocal {
				p := norm
				_, _ = m.UpdateSeat(ctx, roomID, s.SeatID, SeatUpdateInput{ApprovalPolicy: &p})
			}
		}
	}
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// DissolveRoom ends the room (Host-only), notifies all peers, and preserves local history read-only.
func (m *Manager) DissolveRoom(ctx context.Context, roomID, reason string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if room.Role != RoleHost {
		return nil, errors.New("lanroom: only room host can dissolve the room")
	}
	localUser, _ := m.db.GetLocalUser(ctx)
	by := "Host"
	if localUser != nil && localUser.DisplayName != "" {
		by = localUser.DisplayName
	}

	m.mu.Lock()
	hub := m.hubs[roomID]
	delete(m.hubs, roomID)
	delete(m.hostNodeIDByRoom, roomID)
	m.connectedByRoom[roomID] = false
	m.mu.Unlock()

	if hub != nil {
		_ = hub.Dissolve(by, reason)
	}
	m.closeLocalSeatRuntimes(ctx, roomID)
	_ = m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET status = 'ended', updated_at = ? WHERE room_id = ?`)
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// LeaveRoom disconnects a Peer (or Host) from the room while preserving all local chat history read-only.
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
	cli := m.clients[roomID]
	delete(m.clients, roomID)
	m.connectedByRoom[roomID] = false
	if slot, ok := m.tunnelSlots[roomID]; ok {
		close(slot)
		delete(m.tunnelSlots, roomID)
	}
	m.mu.Unlock()

	if cli != nil {
		cli.Close()
	}
	m.closeLocalSeatRuntimes(ctx, roomID)
	_ = m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET status = 'ended', updated_at = ? WHERE room_id = ?`)
	m.publishRoomUpdated(roomID)
	return m.GetRoomDetail(ctx, roomID)
}

// SendDraft confirms and broadcasts a pending outbound agent draft.
func (m *Manager) SendDraft(ctx context.Context, roomID, draftID, editedContent string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	draft, ok := m.popPendingDraft(roomID, draftID)
	if !ok {
		return fmt.Errorf("%w: draft %s", sdk.ErrNotFound, draftID)
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return err
	}
	seat, err := m.GetSeat(ctx, roomID, draft.SeatID)
	if err != nil {
		return err
	}
	content := strings.TrimSpace(editedContent)
	if content == "" {
		content = draft.Content
	}
	cleanedContent, explicitWakes := ExtractWakeDirectives(content)
	mentions := draft.Mentions
	if len(explicitWakes) > 0 {
		mentions = explicitWakes
		content = cleanedContent
	} else if strings.TrimSpace(editedContent) != "" && strings.TrimSpace(editedContent) != strings.TrimSpace(draft.Content) {
		// Human edited the draft manually: honor explicit [[OWL_WAKE:...]] only; do not spuriously re-trigger prose @mentions.
		content = cleanedContent
	}
	suppress := len(mentions) == 0 || room.AutoHopsPaused
	if err := m.postSeatAgentMessage(ctx, *room, *seat, draft.TopicID, content, mentions, suppress, draft.HopCount); err != nil {
		return err
	}
	if !m.hasPendingDraftsForSeat(roomID, draft.SeatID) {
		m.setLocalSeatState(roomID, draft.SeatID, SeatStateOnline)
	}
	m.publishRoomUpdated(roomID)
	return nil
}

// DiscardDraft deletes a pending draft and resets the seat's state back to online.
func (m *Manager) DiscardDraft(ctx context.Context, roomID, draftID string) error {
	draft, ok := m.popPendingDraft(roomID, draftID)
	if !ok {
		return fmt.Errorf("%w: draft %s", sdk.ErrNotFound, draftID)
	}
	if !m.hasPendingDraftsForSeat(roomID, draft.SeatID) {
		m.setLocalSeatState(roomID, draft.SeatID, SeatStateOnline)
	}
	m.publishRoomUpdated(roomID)
	return nil
}

// DecideTask approves or rejects a pending `ask`-mode inbound trigger task for a local seat.
func (m *Manager) DecideTask(ctx context.Context, roomID, taskID string, approve bool) error {
	task, ok := m.popPendingTask(roomID, taskID)
	if !ok {
		return fmt.Errorf("%w: task %s", sdk.ErrNotFound, taskID)
	}
	if !approve {
		m.setLocalSeatState(roomID, task.SeatID, SeatStateOnline)
		m.publishRoomUpdated(roomID)
		return nil
	}
	nextHop := task.Message.HopCount + 1
	if task.Message.SenderKind == SenderKindHuman {
		nextHop = 1
	}
	m.enqueueSeatTurn(roomID, task.SeatID, task.Message, nextHop)
	m.publishRoomUpdated(roomID)
	return nil
}

// GetRoomDetail builds the complete RoomDetailView for UI rendering.
func (m *Manager) GetRoomDetail(ctx context.Context, roomID string) (*RoomDetailView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	seats, _ := m.ListSeats(ctx, roomID)
	if m.scheduler != nil {
		for i := range seats {
			if seats[i].TrustMode == TrustLocal && seats[i].ExecSessionID != "" {
				if st, stErr := m.scheduler.GetSessionStats(ctx, seats[i].ExecSessionID); stErr == nil && st != nil {
					seats[i].ContextUsedTokens = st.ContextUsedTokens
					seats[i].ContextMaxTokens = st.ContextMaxTokens
					seats[i].CachedPromptTokens = st.LastCachedTokens
				}
			}
		}
	}
	topics, _ := m.ListTopics(ctx, roomID)
	board, _ := m.ListBoardItems(ctx, roomID)
	msgs, _ := m.ListMessagesAfter(ctx, roomID, 0)

	participants := m.listParticipants(roomID, seats)

	m.mu.RLock()
	drafts := append([]PendingDraft(nil), m.pendingDrafts[roomID]...)
	tasks := append([]PendingTask(nil), m.pendingTasks[roomID]...)
	m.mu.RUnlock()

	if drafts == nil {
		drafts = []PendingDraft{}
	}
	if tasks == nil {
		tasks = []PendingTask{}
	}
	return &RoomDetailView{
		Room:          *room,
		Participants:  participants,
		Seats:         seats,
		Topics:        topics,
		BoardItems:    board,
		Messages:      msgs,
		PendingDrafts: drafts,
		PendingTasks:  tasks,
	}, nil
}

// ---------------------------------------------------------------------------
// Internal helpers: seat sessions, callbacks, topic switching, state sync
// ---------------------------------------------------------------------------

func normalizeLocalSeatSpecs(
	explicit []SeatCreateSpec,
	pureHuman bool,
	legacyHandle, legacyRuntime, legacyPolicy, legacyAccess, legacyRole string,
	localUser *sdk.UserProfile,
) ([]SeatCreateSpec, error) {
	if pureHuman && len(explicit) == 0 {
		return []SeatCreateSpec{}, nil
	}
	specs := append([]SeatCreateSpec(nil), explicit...)
	if len(specs) == 0 && !pureHuman {
		h := NormalizeHandle(legacyHandle)
		if h == "" && localUser != nil {
			h = NormalizeHandle(localUser.UserName)
			if h == "" {
				h = NormalizeHandle(localUser.DisplayName)
			}
		}
		if h == "" {
			h = "owl-" + strings.ToLower(storage.NewID())[:6]
		}
		specs = []SeatCreateSpec{{
			AgentHandle:    h,
			RuntimeID:      strings.TrimSpace(legacyRuntime),
			ApprovalPolicy: NormalizeApprovalPolicy(legacyPolicy),
			AccessMode:     NormalizeAccessMode(legacyAccess),
			RoleHint:       strings.TrimSpace(legacyRole),
		}}
	}

	seen := make(map[string]struct{}, len(specs))
	writableCount := 0
	for i := range specs {
		h := NormalizeHandle(specs[i].AgentHandle)
		if h == "" {
			h = fmt.Sprintf("seat-%d", i+1)
		}
		if _, dup := seen[h]; dup {
			return nil, fmt.Errorf("%w: duplicate local handle @%s", ErrHandleConflict, h)
		}
		seen[h] = struct{}{}
		specs[i].AgentHandle = h
		specs[i].AccessMode = NormalizeAccessMode(specs[i].AccessMode)
		if specs[i].AccessMode == AccessReadWrite {
			writableCount++
		}
		specs[i].ApprovalPolicy = NormalizeApprovalPolicy(specs[i].ApprovalPolicy)
		if strings.TrimSpace(specs[i].RuntimeID) == "" {
			specs[i].RuntimeID = sdk.DefaultRuntimeID
		}
	}
	if writableCount > 1 {
		return nil, errors.New("lanroom: at most 1 local seat in the same project may be readwrite; additional local seats must be readonly")
	}
	return specs, nil
}

func (m *Manager) createLocalSeatRecord(
	ctx context.Context,
	room RoomRecord,
	ws *sdk.Workspace,
	localUser *sdk.UserProfile,
	sp SeatCreateSpec,
	activeTopicID string,
) (*SeatRecord, error) {
	seatID := newSeatID()
	rtID := strings.TrimSpace(sp.RuntimeID)
	if rtID == "" {
		rtID = sdk.DefaultRuntimeID
	}
	accessMode := NormalizeAccessMode(sp.AccessMode)
	policy := NormalizeApprovalPolicy(sp.ApprovalPolicy)

	// Create hidden child session (parent_session_id = anchor_session_id) so:
	// 1. SessionSidebar never shows ghost solo chats;
	// 2. Tool approvals automatically bubble up to anchor_session_id;
	// 3. Deleting anchor_session_id cascades cleanly.
	execSess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     ws.ID,
		ParentSessionID: room.AnchorSessionID,
		SubagentRole:    "group_seat:@" + sp.AgentHandle,
		Title:           fmt.Sprintf("%s (@%s)", room.RoomName, sp.AgentHandle),
		RuntimeID:       rtID,
		ModelOverride:   strings.TrimSpace(sp.ModelOverride),
		ApprovalPolicy:  mapRoomPolicyToSessionPolicy(policy, false, accessMode),
		SessionKind:     "lan_group",
	})
	if err != nil {
		return nil, fmt.Errorf("lanroom: create seat exec session: %w", err)
	}

	if m.scheduler != nil {
		m.scheduler.SetSessionReadOnly(execSess.ID, accessMode == AccessReadOnly)
	}

	now := time.Now().UnixMilli()
	seatRec := SeatRecord{
		RoomID:               room.RoomID,
		SeatID:               seatID,
		TrustMode:            TrustLocal,
		HostID:               "local",
		UserID:               localUser.UserID,
		UserName:             localUser.UserName,
		DisplayName:          localUser.DisplayName,
		AgentHandle:          sp.AgentHandle,
		RoleHint:             stripLocalPaths(strings.TrimSpace(sp.RoleHint)),
		ProjectName:          ws.Name,
		ProjectSummary:       ws.Description,
		RuntimeLabel:         m.resolveRuntimeLabel(ctx, rtID, strings.TrimSpace(sp.ModelOverride)),
		AccessMode:           accessMode,
		State:                SeatStateOnline,
		ExecSessionID:        execSess.ID,
		LocalRuntimeID:       rtID,
		LocalModelOverride:   strings.TrimSpace(sp.ModelOverride),
		ApprovalPolicy:       policy,
		LastDeliveredSeq:     room.LatestSeq,
		LastInjectedBoardRev: 0,
		LastSeenAt:           now,
		CreatedAt:            now,
	}
	if err := m.upsertSeat(ctx, seatRec); err != nil {
		_ = m.sessions.DeleteSession(ctx, execSess.ID)
		return nil, err
	}

	if activeTopicID != "" {
		_ = m.upsertSeatTopicSession(ctx, SeatTopicSessionRecord{
			RoomID:               room.RoomID,
			SeatID:               seatID,
			TopicID:              activeTopicID,
			ExecSessionID:        execSess.ID,
			LastDeliveredSeq:     room.LatestSeq,
			LastInjectedBoardRev: 0,
		})
	}
	return &seatRec, nil
}

// ensureSeatExecSessionForTopic guarantees a local seat has a valid exec_session_id for topicID,
// restoring from group_seat_topic_sessions if previously visited or lazily creating a clean child session.
func (m *Manager) ensureSeatExecSessionForTopic(ctx context.Context, room RoomRecord, seat *SeatRecord, topicID string) (string, error) {
	if seat.TrustMode != TrustLocal {
		return "", nil
	}
	if topicID == "" {
		return seat.ExecSessionID, nil
	}
	if existing, err := m.getSeatTopicSession(ctx, room.RoomID, seat.SeatID, topicID); err == nil && existing != nil && existing.ExecSessionID != "" {
		if seat.ExecSessionID != existing.ExecSessionID {
			seat.ExecSessionID = existing.ExecSessionID
			seat.LastDeliveredSeq = existing.LastDeliveredSeq
			seat.LastInjectedBoardRev = existing.LastInjectedBoardRev
			_ = m.updateSeatActiveExecSession(ctx, room.RoomID, seat.SeatID, existing.ExecSessionID, existing.LastDeliveredSeq, existing.LastInjectedBoardRev)
		}
		return existing.ExecSessionID, nil
	}

	// If seat already has an exec_session_id not yet mapped to any topic (e.g. just joined Peer), bind it to topicID.
	if seat.ExecSessionID != "" {
		var mappedCount int
		_ = m.db.Reader().QueryRowContext(ctx, `
			SELECT COUNT(1) FROM group_seat_topic_sessions WHERE room_id = ? AND seat_id = ? AND exec_session_id = ?
		`, room.RoomID, seat.SeatID, seat.ExecSessionID).Scan(&mappedCount)
		if mappedCount == 0 {
			_ = m.upsertSeatTopicSession(ctx, SeatTopicSessionRecord{
				RoomID:               room.RoomID,
				SeatID:               seat.SeatID,
				TopicID:              topicID,
				ExecSessionID:        seat.ExecSessionID,
				LastDeliveredSeq:     seat.LastDeliveredSeq,
				LastInjectedBoardRev: seat.LastInjectedBoardRev,
			})
			return seat.ExecSessionID, nil
		}
	}

	// Lazily create a fresh clean hidden child session for this new Topic.
	execSess, err := m.sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     room.WorkspaceID,
		ParentSessionID: room.AnchorSessionID,
		SubagentRole:    "group_seat:@" + seat.AgentHandle,
		Title:           fmt.Sprintf("%s (@%s)", room.RoomName, seat.AgentHandle),
		RuntimeID:       seat.LocalRuntimeID,
		ModelOverride:   seat.LocalModelOverride,
		ApprovalPolicy:  mapRoomPolicyToSessionPolicy(seat.ApprovalPolicy, false, seat.AccessMode),
		SessionKind:     "lan_group",
	})
	if err != nil {
		return "", err
	}
	if m.scheduler != nil {
		m.scheduler.SetSessionReadOnly(execSess.ID, seat.AccessMode == AccessReadOnly)
	}
	startSeq := room.LatestSeq
	topics, _ := m.ListTopics(ctx, room.RoomID)
	for _, t := range topics {
		if t.TopicID == topicID && t.StartSeq > 0 {
			startSeq = t.StartSeq - 1
			break
		}
	}
	_ = m.upsertSeatTopicSession(ctx, SeatTopicSessionRecord{
		RoomID:               room.RoomID,
		SeatID:               seat.SeatID,
		TopicID:              topicID,
		ExecSessionID:        execSess.ID,
		LastDeliveredSeq:     startSeq,
		LastInjectedBoardRev: 0,
	})
	seat.ExecSessionID = execSess.ID
	seat.LastDeliveredSeq = startSeq
	seat.LastInjectedBoardRev = 0
	_ = m.updateSeatActiveExecSession(ctx, room.RoomID, seat.SeatID, execSess.ID, startSeq, 0)
	return execSess.ID, nil
}

func (m *Manager) applyTopicSwitchLocally(ctx context.Context, roomID string, sw TopicSwitchPayload) {
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil {
		return
	}
	oldTopicID := room.ActiveTopicID

	// Save current topic cursors non-destructively before switching.
	seats, _ := m.ListSeats(ctx, roomID)
	if oldTopicID != "" && oldTopicID != sw.ActiveTopicID {
		for _, s := range seats {
			if s.TrustMode == TrustLocal && s.ExecSessionID != "" {
				_ = m.upsertSeatTopicSession(ctx, SeatTopicSessionRecord{
					RoomID:               roomID,
					SeatID:               s.SeatID,
					TopicID:              oldTopicID,
					ExecSessionID:        s.ExecSessionID,
					LastDeliveredSeq:     s.LastDeliveredSeq,
					LastInjectedBoardRev: s.LastInjectedBoardRev,
				})
			}
		}
	}

	_ = m.SaveTopicSnapshot(ctx, roomID, sw.ActiveTopicID, sw.Topics)
	room.ActiveTopicID = sw.ActiveTopicID

	// Switch each local seat's active pointer to either the restored session or a fresh lightweight session.
	for i := range seats {
		if seats[i].TrustMode != TrustLocal {
			continue
		}
		execID, err := m.ensureSeatExecSessionForTopic(ctx, *room, &seats[i], sw.ActiveTopicID)
		if err == nil && execID != "" && m.scheduler != nil {
			m.scheduler.SetSessionReadOnly(execID, seats[i].AccessMode == AccessReadOnly)
		}
	}

	if m.bus != nil {
		m.bus.Publish(session.BusEvent{
			Type:          session.BusEventLANRoomTopicChanged,
			SessionID:     room.AnchorSessionID,
			RootSessionID: room.AnchorSessionID,
			Payload:       sw,
		})
	}
	m.publishRoomUpdated(roomID)
}

func (m *Manager) updateSeatActiveExecSession(ctx context.Context, roomID, seatID, execSessID string, lastDeliveredSeq, lastBoardRev int64) error {
	_, err := m.db.Writer().ExecContext(ctx, `
		UPDATE group_seats
		SET exec_session_id = ?, last_delivered_seq = ?, last_injected_board_rev = ?
		WHERE room_id = ? AND seat_id = ?
	`, execSessID, lastDeliveredSeq, lastBoardRev, roomID, seatID)
	return err
}

func (m *Manager) updateSeatCursors(ctx context.Context, roomID, seatID, topicID string, deliveredSeq, boardRev int64) error {
	_, err := m.db.Writer().ExecContext(ctx, `
		UPDATE group_seats
		SET last_delivered_seq = MAX(last_delivered_seq, ?),
		    last_injected_board_rev = MAX(last_injected_board_rev, ?)
		WHERE room_id = ? AND seat_id = ?
	`, deliveredSeq, boardRev, roomID, seatID)
	if topicID != "" {
		_, _ = m.db.Writer().ExecContext(ctx, `
			UPDATE group_seat_topic_sessions
			SET last_delivered_seq = MAX(last_delivered_seq, ?),
			    last_injected_board_rev = MAX(last_injected_board_rev, ?),
			    updated_at = ?
			WHERE room_id = ? AND seat_id = ? AND topic_id = ?
		`, deliveredSeq, boardRev, time.Now().UnixMilli(), roomID, seatID, topicID)
	}
	return err
}

func (m *Manager) startPeerClient(
	ctx context.Context,
	room RoomRecord,
	localSeats []SeatRecord,
	localUser *sdk.UserProfile,
	joinToken, authToken string,
	dialFunc func(context.Context) (*websocket.Conn, error),
) error {
	cards := make([]SeatCard, 0, len(localSeats))
	for _, s := range localSeats {
		if s.TrustMode == TrustLocal {
			cards = append(cards, s.ToCard())
		}
	}
	cli := NewClient(ClientConfig{
		RoomID:     room.RoomID,
		HubURL:     room.HubURL,
		JoinToken:  joinToken,
		AuthToken:  authToken,
		User:       localUserCard(localUser),
		Seats:      cards,
		InitialSeq: room.LatestSeq,
		Callbacks:  m.buildClientCallbacks(room.RoomID),
		Logger:     m.logger,
		DialFunc:   dialFunc,
	})
	m.mu.Lock()
	if prev := m.clients[room.RoomID]; prev != nil {
		prev.Close()
	}
	m.clients[room.RoomID] = cli
	m.mu.Unlock()
	cli.Start(m.baseCtx)
	return nil
}

func (m *Manager) buildClientCallbacks(roomID string) ClientCallbacks {
	return ClientCallbacks{
		OnConnected: func(connected bool) {
			m.mu.Lock()
			m.connectedByRoom[roomID] = connected
			m.mu.Unlock()
			m.publishRoomUpdated(roomID)
		},
		OnSnapshot: func(snap SnapshotPayload) {
			ctx := m.baseCtx
			if ctx == nil {
				ctx = context.Background()
			}
			_ = m.UpdateRoomControlState(ctx, roomID, snap.AutoHopsPaused, snap.MaxAutoHops)
			_ = m.SaveBoardSnapshot(ctx, roomID, snap.BoardRev, snap.BoardItems)
			_ = m.SaveTopicSnapshot(ctx, roomID, snap.ActiveTopicID, snap.Topics)

			m.mu.Lock()
			for _, u := range snap.Participants {
				m.setParticipantLocked(roomID, u, u.Online)
			}
			m.mu.Unlock()

			// Persist all seats (preserving local / managed_fleet trust_mode via upsert SQL CASE).
			for _, sc := range snap.Seats {
				_ = m.upsertSeat(ctx, SeatRecord{
					RoomID:         roomID,
					SeatID:         sc.SeatID,
					TrustMode:      TrustColleaguePeer,
					HostID:         "",
					UserID:         sc.User.UserID,
					UserName:       sc.User.UserName,
					DisplayName:    sc.User.DisplayName,
					AgentHandle:    sc.AgentHandle,
					RoleHint:       sc.RoleHint,
					ProjectName:    sc.ProjectName,
					ProjectSummary: sc.ProjectSummary,
					RuntimeLabel:   sc.RuntimeLabel,
					AccessMode:     sc.AccessMode,
					State:          sc.State,
					LastSeenAt:     sc.LastSeenAt,
				})
			}
			// Bind local seats to snapshot's active topic.
			if room, err := m.GetRoom(ctx, roomID); err == nil && room != nil {
				localSeats, _ := m.ListSeats(ctx, roomID)
				for i := range localSeats {
					if localSeats[i].TrustMode == TrustLocal {
						_, _ = m.ensureSeatExecSessionForTopic(ctx, *room, &localSeats[i], snap.ActiveTopicID)
					}
				}
			}
			for _, msg := range snap.Messages {
				m.handleInboundRoomMessage(roomID, msg, true)
			}
			m.publishRoomUpdated(roomID)
		},
		OnParticipant: func(evt ParticipantPayload) {
			m.mu.Lock()
			m.setParticipantLocked(roomID, evt.User, evt.Online)
			m.mu.Unlock()
			m.publishPeerUpdated(roomID, evt)
		},
		OnSeatManage: func(evt SeatManagePayload) {
			ctx := m.baseCtx
			if ctx == nil {
				ctx = context.Background()
			}
			if evt.Action == "remove" {
				seatID := evt.SeatID
				if seatID == "" {
					seatID = evt.Seat.SeatID
				}
				_ = m.deleteSeat(ctx, roomID, seatID)
			} else if evt.Seat.SeatID != "" {
				sc := evt.Seat
				_ = m.upsertSeat(ctx, SeatRecord{
					RoomID:         roomID,
					SeatID:         sc.SeatID,
					TrustMode:      TrustColleaguePeer,
					UserID:         sc.User.UserID,
					UserName:       sc.User.UserName,
					DisplayName:    sc.User.DisplayName,
					AgentHandle:    sc.AgentHandle,
					RoleHint:       sc.RoleHint,
					ProjectName:    sc.ProjectName,
					ProjectSummary: sc.ProjectSummary,
					RuntimeLabel:   sc.RuntimeLabel,
					AccessMode:     sc.AccessMode,
					State:          sc.State,
					LastSeenAt:     sc.LastSeenAt,
				})
			}
			m.publishPeerUpdated(roomID, evt)
			m.publishRoomUpdated(roomID)
		},
		OnMessage: func(msg RoomMessage) {
			m.handleInboundRoomMessage(roomID, msg, false)
		},
		OnBoardSync: func(bs BoardSyncPayload) {
			ctx := m.baseCtx
			if ctx == nil {
				ctx = context.Background()
			}
			_ = m.SaveBoardSnapshot(ctx, roomID, bs.BoardRev, bs.Items)
			if room, err := m.GetRoom(ctx, roomID); err == nil && room != nil && m.bus != nil {
				m.bus.Publish(session.BusEvent{
					Type:          session.BusEventLANRoomBoardUpdated,
					SessionID:     room.AnchorSessionID,
					RootSessionID: room.AnchorSessionID,
					Payload:       bs,
				})
			}
			m.publishRoomUpdated(roomID)
		},
		OnTopicSwitch: func(sw TopicSwitchPayload) {
			m.applyTopicSwitchLocally(m.baseCtx, roomID, sw)
		},
		OnControl: func(ctrl ControlPayload) {
			ctx := m.baseCtx
			if ctx == nil {
				ctx = context.Background()
			}
			room, err := m.GetRoom(ctx, roomID)
			if err != nil || room == nil {
				return
			}
			paused := room.AutoHopsPaused
			maxHops := room.MaxAutoHops
			if ctrl.AutoHopsPaused != nil {
				paused = *ctrl.AutoHopsPaused
			}
			if ctrl.MaxAutoHops != nil && *ctrl.MaxAutoHops > 0 {
				maxHops = *ctrl.MaxAutoHops
			}
			_ = m.UpdateRoomControlState(ctx, roomID, paused, maxHops)
			m.publishRoomUpdated(roomID)
		},
		OnDissolve: func(_ DissolvePayload) {
			ctx := m.baseCtx
			if ctx == nil {
				ctx = context.Background()
			}
			m.mu.Lock()
			m.connectedByRoom[roomID] = false
			m.mu.Unlock()
			m.closeLocalSeatRuntimes(ctx, roomID)
			_ = m.updateRoomFields(ctx, roomID, `UPDATE group_rooms SET status = 'ended', updated_at = ? WHERE room_id = ?`)
			m.publishRoomUpdated(roomID)
		},
	}
}

func (m *Manager) broadcastSeatManage(ctx context.Context, room RoomRecord, payload SeatManagePayload) error {
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[room.RoomID]
		nodeID := m.hostNodeIDByRoom[room.RoomID]
		m.mu.RUnlock()
		if hub == nil {
			return nil
		}
		return hub.LocalManageSeat(nodeID, payload)
	}
	m.mu.RLock()
	cli := m.clients[room.RoomID]
	m.mu.RUnlock()
	if cli == nil {
		return nil
	}
	if payload.Action == "remove" {
		return cli.RemoveSeat(ctx, payload.SeatID)
	}
	if payload.Action == "state" {
		cli.UpdateSeatState(payload.Seat.SeatID, payload.Seat.State)
		return nil
	}
	return cli.UpsertSeat(ctx, payload.Seat)
}

func (m *Manager) sendRoomControl(ctx context.Context, room RoomRecord, ctrl ControlPayload) error {
	if room.Role == RoleHost {
		m.mu.RLock()
		hub := m.hubs[room.RoomID]
		nodeID := m.hostNodeIDByRoom[room.RoomID]
		m.mu.RUnlock()
		if hub == nil {
			return errors.New("lanroom: host hub not running")
		}
		return hub.LocalControl(nodeID, ctrl)
	}
	m.mu.RLock()
	cli := m.clients[room.RoomID]
	m.mu.RUnlock()
	if cli == nil {
		return errors.New("lanroom: not connected to room hub")
	}
	return cli.SendControl(ctx, ctrl)
}

func (m *Manager) setLocalSeatState(roomID, seatID, state string) {
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	state = NormalizeSeatState(state)
	_, _ = m.db.Writer().ExecContext(ctx, `
		UPDATE group_seats SET state = ?, last_seen_at = ? WHERE room_id = ? AND seat_id = ?
	`, state, time.Now().UnixMilli(), roomID, seatID)

	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil {
		return
	}
	seat, err := m.GetSeat(ctx, roomID, seatID)
	if err != nil || seat == nil {
		return
	}
	sm := SeatManagePayload{
		RoomID: roomID,
		Action: "state",
		Seat:   seat.ToCard(),
	}
	_ = m.broadcastSeatManage(ctx, *room, sm)
	m.publishPeerUpdated(roomID, sm)
	m.publishRoomUpdated(roomID)
}

func (m *Manager) closeLocalSeatRuntimes(ctx context.Context, roomID string) {
	if m.scheduler == nil {
		return
	}
	seats, _ := m.ListSeats(ctx, roomID)
	for _, s := range seats {
		if s.TrustMode == TrustLocal && s.ExecSessionID != "" {
			_ = m.scheduler.CancelSession(ctx, s.ExecSessionID)
			_ = m.scheduler.CloseSessionRuntime(ctx, s.ExecSessionID)
		}
	}
}

func (m *Manager) resolveRuntimeLabel(ctx context.Context, runtimeID, modelOverride string) string {
	rtID := strings.TrimSpace(runtimeID)
	if rtID == "" {
		rtID = sdk.DefaultRuntimeID
	}
	label := "Owl Native"
	if m.db != nil {
		if cfg, err := m.db.GetRuntime(ctx, rtID); err == nil && cfg != nil && cfg.Name != "" {
			label = cfg.Name
			if cfg.Kind == sdk.RuntimeKindACP {
				label += " (ACP)"
			}
		}
	}
	if strings.TrimSpace(modelOverride) != "" {
		label += " · " + strings.TrimSpace(modelOverride)
	}
	return label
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

func localUserCard(u *sdk.UserProfile) UserCard {
	if u == nil {
		return UserCard{UserID: "local_user", UserName: "local", DisplayName: "Local User", Online: true}
	}
	return SanitizeUserCard(UserCard{
		UserID:       u.UserID,
		UserName:     u.UserName,
		DisplayName:  u.DisplayName,
		Department:   u.Department,
		AvatarURL:    u.AvatarURL,
		AuthProvider: u.AuthProvider,
		Online:       true,
	})
}

func (m *Manager) setParticipantLocked(roomID string, u UserCard, online bool) {
	if u.UserID == "" {
		return
	}
	if m.participantsByRoom[roomID] == nil {
		m.participantsByRoom[roomID] = make(map[string]UserCard)
	}
	u.Online = online
	m.participantsByRoom[roomID][u.UserID] = u
}

func (m *Manager) listParticipants(roomID string, seats []SeatRecord) []UserCard {
	merged := make(map[string]UserCard)
	for _, s := range seats {
		if s.UserID == "" {
			continue
		}
		u := merged[s.UserID]
		u.UserID = s.UserID
		u.UserName = s.UserName
		u.DisplayName = s.DisplayName
		if s.State != SeatStateOffline {
			u.Online = true
		}
		merged[s.UserID] = u
	}
	m.mu.RLock()
	if hub := m.hubs[roomID]; hub != nil {
		for _, u := range hub.SnapshotParticipants() {
			merged[u.UserID] = u
		}
	}
	for uid, u := range m.participantsByRoom[roomID] {
		merged[uid] = u
	}
	m.mu.RUnlock()

	out := make([]UserCard, 0, len(merged))
	for _, u := range merged {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DisplayName < out[j].DisplayName
	})
	return out
}

func (m *Manager) seedSeenFromMessages(roomID string, msgs []RoomMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenSeqByRoom[roomID] == nil {
		m.seenSeqByRoom[roomID] = make(map[int64]struct{}, len(msgs))
	}
	if m.seenClientMsgByRoom[roomID] == nil {
		m.seenClientMsgByRoom[roomID] = make(map[string]struct{}, len(msgs))
	}
	for _, msg := range msgs {
		m.seenSeqByRoom[roomID][msg.Seq] = struct{}{}
		if msg.ClientMsgID != "" {
			m.seenClientMsgByRoom[roomID][msg.ClientMsgID] = struct{}{}
		}
	}
}

func (m *Manager) markMessageSeen(roomID string, msg RoomMessage) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenSeqByRoom[roomID] == nil {
		m.seenSeqByRoom[roomID] = make(map[int64]struct{})
	}
	if m.seenClientMsgByRoom[roomID] == nil {
		m.seenClientMsgByRoom[roomID] = make(map[string]struct{})
	}
	if msg.Seq > 0 {
		if _, dup := m.seenSeqByRoom[roomID][msg.Seq]; dup {
			return false
		}
	}
	if msg.ClientMsgID != "" {
		if _, dup := m.seenClientMsgByRoom[roomID][msg.ClientMsgID]; dup {
			return false
		}
		m.seenClientMsgByRoom[roomID][msg.ClientMsgID] = struct{}{}
	}
	if msg.Seq > 0 {
		m.seenSeqByRoom[roomID][msg.Seq] = struct{}{}
	}
	return true
}

func (m *Manager) addPendingDraft(d PendingDraft) {
	m.mu.Lock()
	m.pendingDrafts[d.RoomID] = append(m.pendingDrafts[d.RoomID], d)
	m.mu.Unlock()
}

func (m *Manager) popPendingDraft(roomID, draftID string) (PendingDraft, bool) {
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

func (m *Manager) hasPendingDraftsForSeat(roomID, seatID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, d := range m.pendingDrafts[roomID] {
		if d.SeatID == seatID {
			return true
		}
	}
	return false
}

func (m *Manager) addPendingTask(t PendingTask) {
	m.mu.Lock()
	m.pendingTasks[t.RoomID] = append(m.pendingTasks[t.RoomID], t)
	m.mu.Unlock()
}

func (m *Manager) popPendingTask(roomID, taskID string) (PendingTask, bool) {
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

func (m *Manager) publishRoomUpdated(roomID string) {
	if m.bus == nil {
		return
	}
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	room, err := m.GetRoom(ctx, roomID)
	if err != nil || room == nil {
		return
	}
	m.bus.Publish(session.BusEvent{
		Type:          session.BusEventLANRoomUpdated,
		SessionID:     room.AnchorSessionID,
		RootSessionID: room.AnchorSessionID,
		Payload:       room,
	})
}

func (m *Manager) publishPeerUpdated(roomID string, payload any) {
	if m.bus == nil {
		return
	}
	ctx := m.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := ""
	if room, err := m.GetRoom(ctx, roomID); err == nil && room != nil {
		sessionID = room.AnchorSessionID
	}
	m.bus.Publish(session.BusEvent{
		Type:          session.BusEventLANRoomPeerUpdated,
		SessionID:     sessionID,
		RootSessionID: sessionID,
		Payload:       payload,
	})
}

func (m *Manager) publishMessageAdded(roomID, anchorSessionID string, msg RoomMessage) {
	if m.bus == nil {
		return
	}
	m.bus.Publish(session.BusEvent{
		Type:          session.BusEventLANRoomMessageAdded,
		SessionID:     anchorSessionID,
		RootSessionID: anchorSessionID,
		Payload:       msg,
	})
}

// Helper for JSON debug / external encoding if needed.
var _ = json.Marshal
