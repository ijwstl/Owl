package lanroom

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultHistoryRingSize = 1000
	hubWriteTimeout        = 5 * time.Second
	hubHandshakeTimeout    = 10 * time.Second
)

// HubConfig configures a RoomHub (which can run purely in-process for scope='local' or over LAN WebSocket).
type HubConfig struct {
	RoomID         string
	RoomName       string
	Scope          string // "local" | "lan"
	HostUserID     string
	ListenAddr     string // e.g. "0.0.0.0:0" or "127.0.0.1:0"
	AdvertiseHost  string
	JoinToken      string
	MaxAutoHops    int
	AutoHopsPaused bool
	ActiveTopicID  string
	BoardRev       int64
	InitialSeq     int64
	InitialTopics  []TopicRecord
	InitialBoard   []BoardItem
	InitialHistory []RoomMessage
	InitialSeats   []SeatCard
	Store          HubPersistenceStore
	TokenVerifier  sdk.IdentityTokenVerifier
	Logger         *slog.Logger
}

type hubConn struct {
	nodeID    string
	userID    string
	user      UserCard
	isHost    bool
	isLocal   bool
	seatIDs   map[string]struct{}
	conn      *websocket.Conn
	localCbs  *ClientCallbacks
	sendCh    chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func (c *hubConn) closeDone() {
	c.closeOnce.Do(func() {
		close(c.done)
	})
}

// Hub is the authoritative sequencer and coordinator for a multi-seat group room.
// It supports both zero-port in-process mode (scope='local') and LAN WebSocket mode (scope='lan'),
// plus Phase 6 outbound WebSocket tunnel attachment via AcceptTunnelConn.
type Hub struct {
	roomID        string
	roomName      string
	hostUserID    string
	listenAddr    string
	advertiseHost string
	joinToken     string
	store         HubPersistenceStore
	tokenVerifier sdk.IdentityTokenVerifier
	logger        *slog.Logger

	mu             sync.RWMutex
	scope          string
	status         string
	maxAutoHops    int
	autoHopsPaused bool
	activeTopicID  string
	boardRev       int64
	nextSeq        int64
	server         *http.Server
	listener       net.Listener
	wsURL          string

	participants map[string]UserCard    // userID -> UserCard
	seats        map[string]SeatCard    // seatID -> SeatCard
	seatOwner    map[string]string      // seatID -> nodeID
	conns        map[string]*hubConn    // nodeID -> *hubConn
	topics       []TopicRecord
	boardItems   []BoardItem
	history      []RoomMessage
	msgByClient  map[string]RoomMessage
	closed       bool
	closeOnce    sync.Once
}

// GenerateJoinToken returns a high-entropy URL-safe random token for room admission.
func GenerateJoinToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// NewHub constructs an authoritative RoomHub instance.
func NewHub(cfg HubConfig) (*Hub, error) {
	roomID := strings.TrimSpace(cfg.RoomID)
	if roomID == "" {
		return nil, errors.New("lanroom hub: room_id is required")
	}
	roomName := strings.TrimSpace(cfg.RoomName)
	if roomName == "" {
		roomName = roomID
	}
	joinToken := strings.TrimSpace(cfg.JoinToken)
	if joinToken == "" {
		var err error
		joinToken, err = GenerateJoinToken()
		if err != nil {
			return nil, fmt.Errorf("lanroom hub: generate join_token: %w", err)
		}
	}
	listenAddr := strings.TrimSpace(cfg.ListenAddr)
	if listenAddr == "" {
		listenAddr = "0.0.0.0:0"
	}
	maxHops := cfg.MaxAutoHops
	if maxHops <= 0 {
		maxHops = DefaultMaxAutoHops
	}
	boardRev := cfg.BoardRev
	if boardRev <= 0 {
		boardRev = 1
	}

	h := &Hub{
		roomID:         roomID,
		roomName:       roomName,
		scope:          NormalizeRoomScope(cfg.Scope),
		hostUserID:     strings.TrimSpace(cfg.HostUserID),
		listenAddr:     listenAddr,
		advertiseHost:  strings.TrimSpace(cfg.AdvertiseHost),
		joinToken:      joinToken,
		maxAutoHops:    maxHops,
		autoHopsPaused: cfg.AutoHopsPaused,
		activeTopicID:  strings.TrimSpace(cfg.ActiveTopicID),
		boardRev:       boardRev,
		nextSeq:        cfg.InitialSeq,
		store:          cfg.Store,
		tokenVerifier:  cfg.TokenVerifier,
		logger:         cfg.Logger,
		status:         StatusActive,
		participants:   make(map[string]UserCard),
		seats:          make(map[string]SeatCard),
		seatOwner:      make(map[string]string),
		conns:          make(map[string]*hubConn),
		topics:         append([]TopicRecord(nil), cfg.InitialTopics...),
		boardItems:     append([]BoardItem(nil), cfg.InitialBoard...),
		history:        make([]RoomMessage, 0, len(cfg.InitialHistory)),
		msgByClient:    make(map[string]RoomMessage, len(cfg.InitialHistory)),
	}

	for _, s := range cfg.InitialSeats {
		sc := SanitizeSeatCard(s)
		if sc.SeatID != "" {
			sc.State = SeatStateOffline
			h.seats[sc.SeatID] = sc
			if sc.User.UserID != "" {
				u := sc.User
				u.Online = false
				h.participants[u.UserID] = u
			}
		}
	}

	for _, msg := range cfg.InitialHistory {
		h.history = append(h.history, msg)
		if msg.ClientMsgID != "" {
			h.msgByClient[msg.ClientMsgID] = msg
		}
		if msg.Seq > h.nextSeq {
			h.nextSeq = msg.Seq
		}
	}
	if len(h.topics) == 0 {
		t1 := TopicRecord{
			TopicID:    h.activeTopicID,
			RoomID:     roomID,
			TopicIndex: 1,
			Title:      "默认议题",
			StartSeq:   1,
			Status:     TopicStatusActive,
			CreatedAt:  time.Now().UnixMilli(),
		}
		if t1.TopicID == "" {
			t1.TopicID = newTopicID()
			h.activeTopicID = t1.TopicID
		}
		h.topics = []TopicRecord{t1}
	} else if h.activeTopicID == "" {
		h.activeTopicID = h.topics[len(h.topics)-1].TopicID
	}
	return h, nil
}

// StartLAN binds the TCP listener and begins serving LAN WebSocket connections.
// Safe to call when upgrading a scope='local' room to scope='lan'.
func (h *Hub) StartLAN(listenAddrOverride, advertiseHostOverride string) (string, error) {
	h.mu.Lock()
	if h.server != nil && h.wsURL != "" {
		url := h.wsURL
		h.scope = ScopeLAN
		h.mu.Unlock()
		return url, nil
	}
	if strings.TrimSpace(listenAddrOverride) != "" {
		h.listenAddr = strings.TrimSpace(listenAddrOverride)
	}
	if strings.TrimSpace(advertiseHostOverride) != "" {
		h.advertiseHost = strings.TrimSpace(advertiseHostOverride)
	}
	listenAddr := h.listenAddr
	advertiseHost := h.advertiseHost
	h.mu.Unlock()

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "", fmt.Errorf("lanroom hub: listen %s: %w", listenAddr, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/room/"+h.roomID, h.handleWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	port := 0
	if tcpAddr != nil {
		port = tcpAddr.Port
	}
	host := advertiseHost
	if host == "" {
		if tcpAddr != nil && tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() {
			host = tcpAddr.IP.String()
		} else {
			host = detectPreferredLANIP()
		}
	}
	wsURL := fmt.Sprintf("ws://%s:%d/ws/room/%s", host, port, h.roomID)

	h.mu.Lock()
	h.listener = ln
	h.server = srv
	h.wsURL = wsURL
	h.scope = ScopeLAN
	h.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && h.logger != nil {
			h.logger.Warn("lanroom hub serve exited", slog.String("room_id", h.roomID), slog.String("error", err.Error()))
		}
	}()

	return wsURL, nil
}

// StopLAN shuts down the LAN TCP listener and disconnects all remote WebSocket peers,
// returning the room to scope='local' while keeping the host's in-process local node
// and full history intact. Safe to call repeatedly; StartLAN can re-open LAN later.
func (h *Hub) StopLAN() (int, error) {
	h.mu.Lock()
	if h.server == nil && h.scope == ScopeLocal {
		h.mu.Unlock()
		return 0, nil
	}
	srv := h.server
	h.server = nil
	h.listener = nil
	h.wsURL = ""
	h.scope = ScopeLocal

	remotes := make([]*hubConn, 0)
	for _, c := range h.conns {
		if !c.isLocal {
			remotes = append(remotes, c)
		}
	}
	h.mu.Unlock()

	for _, c := range remotes {
		c.closeDone()
		if c.conn != nil {
			_ = c.conn.Close(websocket.StatusNormalClosure, "host closed LAN access")
		}
	}

	var shutErr error
	if srv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		shutErr = srv.Shutdown(shutCtx)
		cancel()
	}
	return len(remotes), shutErr
}

// BroadcastSystemNotice appends and broadcasts a system_notice message (persisted if store is attached).
func (h *Hub) BroadcastSystemNotice(actor UserCard, content string) {
	text := strings.TrimSpace(content)
	if text == "" {
		return
	}
	actor = SanitizeUserCard(actor)
	actorName := actor.DisplayName
	if actorName == "" {
		actorName = actor.UserName
	}

	h.mu.Lock()
	if h.closed || h.status == StatusEnded {
		h.mu.Unlock()
		return
	}
	msg := h.appendMessageLocked(RoomMessage{
		RoomID:            h.roomID,
		ClientMsgID:       "sys_" + storage.NewID(),
		TopicID:           h.activeTopicID,
		MsgKind:           MsgKindSystemNotice,
		SenderUserID:      actor.UserID,
		SenderUserName:    actor.UserName,
		SenderDisplayName: actorName,
		SenderKind:        SenderKindSystem,
		SuppressMentions:  true,
		Content:           text,
		Timestamp:         time.Now().UnixMilli(),
	})
	frame, _ := EncodeFrame(FrameTypeMsgBroadcast, msg)
	conns := h.snapshotConnsLocked()
	store := h.store
	h.mu.Unlock()

	if store != nil {
		_ = store.SaveMessage(context.Background(), msg)
	}
	for _, c := range conns {
		enqueueFrame(c, frame)
	}
}

// URL returns the WebSocket endpoint URL (empty when running in local-only mode).
func (h *Hub) URL() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.wsURL
}

func (h *Hub) JoinToken() string { return h.joinToken }
func (h *Hub) RoomID() string    { return h.roomID }

// AttachLocal registers the Host's own in-process node directly into the Hub (zero TCP port required).
func (h *Hub) AttachLocal(nodeID string, user UserCard, seats []SeatCard, cbs ClientCallbacks) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = "host_local"
	}
	user = SanitizeUserCard(user)
	user.Online = true

	hc := &hubConn{
		nodeID:   nodeID,
		userID:   user.UserID,
		user:     user,
		isHost:   true,
		isLocal:  true,
		seatIDs:  make(map[string]struct{}),
		localCbs: &cbs,
		sendCh:   make(chan []byte, 256),
		done:     make(chan struct{}),
	}

	h.mu.Lock()
	if h.closed || h.status == StatusEnded {
		h.mu.Unlock()
		return errors.New("lanroom hub: room ended")
	}
	if prev := h.conns[nodeID]; prev != nil {
		prev.closeDone()
		delete(h.conns, nodeID)
	}
	now := time.Now().UnixMilli()
	h.participants[user.UserID] = user
	for _, raw := range seats {
		sc := SanitizeSeatCard(raw)
		if sc.SeatID == "" || sc.AgentHandle == "" {
			continue
		}
		sc.User = user
		sc.State = SeatStateOnline
		sc.LastSeenAt = now
		h.seats[sc.SeatID] = sc
		h.seatOwner[sc.SeatID] = nodeID
		hc.seatIDs[sc.SeatID] = struct{}{}
	}
	h.conns[nodeID] = hc
	h.mu.Unlock()

	go h.localDispatchPump(hc)
	if cbs.OnConnected != nil {
		cbs.OnConnected(true)
	}
	return nil
}

// AcceptTunnelConn attaches an already-upgraded WebSocket (from a Phase 6 reverse WS tunnel) into this Hub.
func (h *Hub) AcceptTunnelConn(ctx context.Context, conn *websocket.Conn) {
	if conn == nil {
		return
	}
	h.serveWSConn(ctx, conn)
}

// LocalManageSeat applies a seat upsert/state/remove from the Host's own local node.
func (h *Hub) LocalManageSeat(nodeID string, p SeatManagePayload) error {
	h.mu.RLock()
	hc := h.conns[nodeID]
	h.mu.RUnlock()
	if hc == nil {
		return errors.New("lanroom hub: local host node not attached")
	}
	return h.handleSeatManage(hc, &p)
}

// LocalPostMessage posts a message from the Host's own local node.
func (h *Hub) LocalPostMessage(nodeID string, post MsgPostPayload) (RoomMessage, error) {
	h.mu.RLock()
	hc := h.conns[nodeID]
	h.mu.RUnlock()
	if hc == nil {
		return RoomMessage{}, errors.New("lanroom hub: local host node not attached")
	}
	return h.handleMsgPost(hc, &post)
}

// LocalMutateBoard applies an optimistic-locked Pinned Board mutation from the Host's own local node.
func (h *Hub) LocalMutateBoard(nodeID string, req BoardMutatePayload) (*BoardSyncPayload, error) {
	h.mu.RLock()
	hc := h.conns[nodeID]
	h.mu.RUnlock()
	if hc == nil {
		return nil, errors.New("lanroom hub: local host node not attached")
	}
	res := h.handleBoardMutate(hc, &req)
	if res.Conflict {
		return &res, ErrBoardRevConflict
	}
	if res.Error != "" {
		return &res, errors.New(res.Error)
	}
	return &res, nil
}

// LocalSwitchTopic creates or restores a Topic from the Host's own local node.
func (h *Hub) LocalSwitchTopic(nodeID string, req TopicSwitchPayload) (*TopicSwitchPayload, error) {
	h.mu.RLock()
	hc := h.conns[nodeID]
	h.mu.RUnlock()
	if hc == nil {
		return nil, errors.New("lanroom hub: local host node not attached")
	}
	res := h.handleTopicSwitch(hc, &req)
	if res.Error != "" {
		return &res, errors.New(res.Error)
	}
	return &res, nil
}

// LocalControl executes a room control command from the Host's own local node.
func (h *Hub) LocalControl(nodeID string, ctrl ControlPayload) error {
	h.mu.RLock()
	hc := h.conns[nodeID]
	h.mu.RUnlock()
	if hc == nil {
		return errors.New("lanroom hub: local host node not attached")
	}
	return h.handleControl(hc, &ctrl)
}

// SnapshotParticipants returns all currently tracked human participants (including 0-seat humans).
func (h *Hub) SnapshotParticipants() []UserCard {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]UserCard, 0, len(h.participants))
	for _, u := range h.participants {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DisplayName < out[j].DisplayName
	})
	return out
}

// Dissolve broadcasts `room.dissolve` to all connected peers and shuts down gracefully.
func (h *Hub) Dissolve(dissolvedBy, reason string) error {
	h.mu.Lock()
	if h.status == StatusEnded {
		h.mu.Unlock()
		return h.Close()
	}
	h.status = StatusEnded
	frame, _ := EncodeFrame(FrameTypeDissolve, DissolvePayload{
		RoomID:      h.roomID,
		Reason:      strings.TrimSpace(reason),
		DissolvedBy: strings.TrimSpace(dissolvedBy),
		Timestamp:   time.Now().UnixMilli(),
	})
	conns := h.snapshotConnsLocked()
	h.mu.Unlock()

	for _, c := range conns {
		enqueueFrame(c, frame)
	}
	time.Sleep(80 * time.Millisecond)
	return h.Close()
}

// Close shuts down the HTTP server and closes all active connections without broadcasting dissolve.
func (h *Hub) Close() error {
	var err error
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		conns := h.snapshotConnsLocked()
		h.conns = make(map[string]*hubConn)
		srv := h.server
		h.mu.Unlock()

		for _, c := range conns {
			c.closeDone()
			if c.conn != nil {
				_ = c.conn.Close(websocket.StatusNormalClosure, "hub closed")
			}
		}
		if srv != nil {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = srv.Shutdown(shutCtx)
			cancel()
		}
	})
	return err
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	h.serveWSConn(r.Context(), conn)
}

func (h *Hub) serveWSConn(ctx context.Context, conn *websocket.Conn) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn.SetReadLimit(24 * 1024 * 1024)

	joinCtx, joinCancel := context.WithTimeout(ctx, hubHandshakeTimeout)
	_, raw, err := conn.Read(joinCtx)
	joinCancel()
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "missing join frame")
		return
	}

	frame, err := DecodeFrame(raw)
	if err != nil || frame.Type != FrameTypeJoin || frame.Join == nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid join frame")
		return
	}
	join := frame.Join

	if subtle.ConstantTimeCompare([]byte(join.JoinToken), []byte(h.joinToken)) != 1 {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid join token")
		return
	}
	if join.RoomID != "" && join.RoomID != h.roomID {
		_ = conn.Close(websocket.StatusPolicyViolation, "room_id mismatch")
		return
	}

	user := SanitizeUserCard(join.User)
	if h.tokenVerifier != nil {
		token := strings.TrimSpace(join.AuthToken)
		if token == "" {
			_ = conn.Close(websocket.StatusPolicyViolation, "missing identity auth_token")
			return
		}
		verifyCtx, verifyCancel := context.WithTimeout(ctx, 5*time.Second)
		claim, verifyErr := h.tokenVerifier.VerifyIdentityToken(verifyCtx, token)
		verifyCancel()
		if verifyErr != nil || claim == nil || strings.TrimSpace(claim.UserID) == "" {
			_ = conn.Close(websocket.StatusPolicyViolation, "identity verification failed")
			return
		}
		if user.UserID != "" && user.UserID != claim.UserID {
			_ = conn.Close(websocket.StatusPolicyViolation, "spoofed user_id rejected")
			return
		}
		user = UserCard{
			UserID:       claim.UserID,
			UserName:     claim.UserName,
			DisplayName:  claim.DisplayName,
			Department:   claim.Department,
			AvatarURL:    claim.AvatarURL,
			AuthProvider: claim.AuthProvider,
		}
	} else if user.UserID == "" {
		_ = conn.Close(websocket.StatusPolicyViolation, "missing user_id")
		return
	}
	user.Online = true

	nodeID := strings.TrimSpace(join.NodeID)
	if nodeID == "" {
		nodeID = newNodeID()
	}

	now := time.Now().UnixMilli()
	cleanSeats := make([]SeatCard, 0, len(join.Seats))
	seenInJoin := make(map[string]struct{}, len(join.Seats))
	for _, rawSeat := range join.Seats {
		sc := SanitizeSeatCard(rawSeat)
		if sc.SeatID == "" || sc.AgentHandle == "" {
			_ = conn.Close(websocket.StatusPolicyViolation, "seat missing seat_id or agent_handle")
			return
		}
		if _, dup := seenInJoin[sc.AgentHandle]; dup {
			_ = conn.Close(websocket.StatusPolicyViolation, fmt.Sprintf("handle_conflict:@%s duplicated in join", sc.AgentHandle))
			return
		}
		seenInJoin[sc.AgentHandle] = struct{}{}
		sc.User = user
		sc.State = SeatStateOnline
		sc.LastSeenAt = now
		cleanSeats = append(cleanSeats, sc)
	}

	hc := &hubConn{
		nodeID:  nodeID,
		userID:  user.UserID,
		user:    user,
		isHost:  h.hostUserID != "" && user.UserID == h.hostUserID,
		seatIDs: make(map[string]struct{}, len(cleanSeats)),
		conn:    conn,
		sendCh:  make(chan []byte, 256),
		done:    make(chan struct{}),
	}

	h.mu.Lock()
	if h.closed || h.status == StatusEnded {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "room ended")
		return
	}
	if h.scope != ScopeLAN {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusPolicyViolation, "room is in local-only mode")
		return
	}
	// Check handle uniqueness against all existing seats from different seat_ids.
	for _, sc := range cleanSeats {
		for existingID, existingSeat := range h.seats {
			if existingID != sc.SeatID && NormalizeHandle(existingSeat.AgentHandle) == sc.AgentHandle {
				h.mu.Unlock()
				_ = conn.Close(websocket.StatusPolicyViolation, fmt.Sprintf("handle_conflict:@%s is already in use in this room", sc.AgentHandle))
				return
			}
		}
	}

	if prev := h.conns[nodeID]; prev != nil {
		prev.closeDone()
		if prev.conn != nil {
			_ = prev.conn.Close(websocket.StatusNormalClosure, "replaced by new connection")
		}
	}
	h.conns[nodeID] = hc
	h.participants[user.UserID] = user

	seatFrames := make([][]byte, 0, len(cleanSeats))
	for _, sc := range cleanSeats {
		h.seats[sc.SeatID] = sc
		h.seatOwner[sc.SeatID] = nodeID
		hc.seatIDs[sc.SeatID] = struct{}{}
		f, _ := EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
			RoomID: h.roomID,
			Action: "upsert",
			Seat:   sc,
		})
		seatFrames = append(seatFrames, f)
	}
	partFrame, _ := EncodeFrame(FrameTypeParticipant, ParticipantPayload{
		RoomID: h.roomID,
		User:   user,
		Online: true,
	})
	snapshot := h.buildSnapshotLocked(ctx, join.LastSeq)
	otherConns := h.snapshotConnsExceptLocked(nodeID)
	h.mu.Unlock()

	snapshotFrame, err := EncodeFrame(FrameTypeSnapshot, snapshot)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "encode snapshot failed")
		return
	}

	go h.writePump(hc)
	enqueueFrame(hc, snapshotFrame)
	for _, other := range otherConns {
		enqueueFrame(other, partFrame)
		for _, sf := range seatFrames {
			enqueueFrame(other, sf)
		}
	}

	defer h.handleDisconnect(hc)
	for {
		_, data, readErr := conn.Read(ctx)
		if readErr != nil {
			return
		}
		f, decErr := DecodeFrame(data)
		if decErr != nil {
			// Strict Zero-RCE: silently reject unknown or malformed frames.
			continue
		}
		switch f.Type {
		case FrameTypeSeatManage:
			if f.SeatManage != nil {
				_ = h.handleSeatManage(hc, f.SeatManage)
			}
		case FrameTypeMsgPost:
			if f.MsgPost != nil {
				_, _ = h.handleMsgPost(hc, f.MsgPost)
			}
		case FrameTypeBoardMutate:
			if f.BoardMutate != nil {
				_ = h.handleBoardMutate(hc, f.BoardMutate)
			}
		case FrameTypeTopicSwitch:
			if f.TopicSwitch != nil {
				_ = h.handleTopicSwitch(hc, f.TopicSwitch)
			}
		case FrameTypeControl:
			if f.Control != nil {
				_ = h.handleControl(hc, f.Control)
			}
		}
	}
}

func (h *Hub) handleSeatManage(hc *hubConn, p *SeatManagePayload) error {
	action := strings.ToLower(strings.TrimSpace(p.Action))
	h.mu.Lock()
	if h.status != StatusActive {
		h.mu.Unlock()
		return errors.New("lanroom hub: room is not active")
	}

	var outFrame []byte
	switch action {
	case "remove":
		seatID := strings.TrimSpace(p.SeatID)
		if seatID == "" {
			seatID = strings.TrimSpace(p.Seat.SeatID)
		}
		existing, ok := h.seats[seatID]
		if !ok {
			h.mu.Unlock()
			return nil
		}
		// Seat Sovereignty: only seat owner or host may remove.
		if existing.User.UserID != hc.userID && !hc.isHost {
			h.mu.Unlock()
			return errors.New("lanroom hub: permission denied to remove another user's seat")
		}
		delete(h.seats, seatID)
		delete(h.seatOwner, seatID)
		delete(hc.seatIDs, seatID)
		outFrame, _ = EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
			RoomID: h.roomID,
			Action: "remove",
			SeatID: seatID,
		})

	case "state":
		sc := SanitizeSeatCard(p.Seat)
		existing, ok := h.seats[sc.SeatID]
		if !ok {
			h.mu.Unlock()
			return nil
		}
		if existing.User.UserID != hc.userID {
			h.mu.Unlock()
			return errors.New("lanroom hub: permission denied to update another user's seat state")
		}
		existing.State = NormalizeSeatState(sc.State)
		existing.LastSeenAt = time.Now().UnixMilli()
		h.seats[sc.SeatID] = existing
		outFrame, _ = EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
			RoomID: h.roomID,
			Action: "state",
			Seat:   existing,
		})

	default: // "upsert"
		sc := SanitizeSeatCard(p.Seat)
		if sc.SeatID == "" || sc.AgentHandle == "" {
			h.mu.Unlock()
			return errors.New("lanroom hub: seat_id and agent_handle are required")
		}
		if existing, exists := h.seats[sc.SeatID]; exists && existing.User.UserID != hc.userID {
			h.mu.Unlock()
			return errors.New("lanroom hub: permission denied to modify another user's seat")
		}
		for existingID, existingSeat := range h.seats {
			if existingID != sc.SeatID && NormalizeHandle(existingSeat.AgentHandle) == sc.AgentHandle {
				h.mu.Unlock()
				return fmt.Errorf("%w: @%s", ErrHandleConflict, sc.AgentHandle)
			}
		}
		sc.User = hc.user
		sc.LastSeenAt = time.Now().UnixMilli()
		h.seats[sc.SeatID] = sc
		h.seatOwner[sc.SeatID] = hc.nodeID
		hc.seatIDs[sc.SeatID] = struct{}{}
		outFrame, _ = EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
			RoomID: h.roomID,
			Action: "upsert",
			Seat:   sc,
		})
	}

	conns := h.snapshotConnsLocked()
	h.mu.Unlock()

	for _, c := range conns {
		enqueueFrame(c, outFrame)
	}
	return nil
}

func (h *Hub) handleMsgPost(hc *hubConn, post *MsgPostPayload) (RoomMessage, error) {
	content := strings.TrimSpace(post.Content)
	h.mu.RLock()
	stripLocal := h.scope == ScopeLAN
	h.mu.RUnlock()
	sanitizedAtts, attErr := SanitizeRoomAttachments(post.Attachments, stripLocal)
	if attErr != nil {
		return RoomMessage{}, attErr
	}
	if content == "" && len(sanitizedAtts) == 0 {
		return RoomMessage{}, errors.New("lanroom hub: empty message")
	}

	h.mu.Lock()
	if h.status != StatusActive {
		h.mu.Unlock()
		return RoomMessage{}, errors.New("lanroom hub: room is not active")
	}

	clientMsgID := strings.TrimSpace(post.ClientMsgID)
	if clientMsgID != "" {
		if existing, dup := h.msgByClient[clientMsgID]; dup {
			frame, _ := EncodeFrame(FrameTypeMsgBroadcast, existing)
			h.mu.Unlock()
			enqueueFrame(hc, frame)
			return existing, nil
		}
	}

	senderKind := SenderKindHuman
	if strings.EqualFold(strings.TrimSpace(post.SenderKind), SenderKindAgent) {
		senderKind = SenderKindAgent
	} else if strings.EqualFold(strings.TrimSpace(post.SenderKind), SenderKindSystem) && hc.isHost {
		senderKind = SenderKindSystem
	}

	senderSeatID := strings.TrimSpace(post.SenderSeatID)
	senderHandle := ""
	senderProject := strings.TrimSpace(post.SenderProjectName)
	if senderKind == SenderKindAgent {
		seat, ok := h.seats[senderSeatID]
		if !ok || seat.User.UserID != hc.userID {
			h.mu.Unlock()
			return RoomMessage{}, errors.New("lanroom hub: agent message must originate from a seat owned by caller")
		}
		senderHandle = seat.AgentHandle
		senderProject = seat.ProjectName
	} else {
		senderSeatID = ""
	}

	hopCount := post.HopCount
	if senderKind == SenderKindHuman || hopCount < 0 {
		hopCount = 0
	}

	var mentions []string
	suppress := post.SuppressMentions
	if !suppress {
		if len(post.Mentions) == 0 {
			// Only human messages derive wake targets from bare @mentions in prose.
			// Agent messages MUST supply explicit Mentions (parsed from [[OWL_WAKE:...]]) so prose never causes false wakes.
			if senderKind == SenderKindHuman {
				mentions = ParseMentions(content)
			}
		} else {
			norm := make([]string, 0, len(post.Mentions))
			for _, m := range post.Mentions {
				if n := NormalizeHandle(m); n != "" {
					norm = append(norm, n)
				}
			}
			mentions = norm
		}
	}
	// If auto-hops are paused and this is an Agent message, keep mentions visible for humans
	// while marking suppress_mentions = true so no downstream agent auto-triggers.
	if senderKind == SenderKindAgent && h.autoHopsPaused {
		suppress = true
	}

	topicID := strings.TrimSpace(post.TopicID)
	if topicID == "" {
		topicID = h.activeTopicID
	}
	msgKind := strings.TrimSpace(post.MsgKind)
	if msgKind == "" {
		msgKind = MsgKindChat
	}

	msg := h.appendMessageLocked(RoomMessage{
		RoomID:            h.roomID,
		ClientMsgID:       clientMsgID,
		TopicID:           topicID,
		MsgKind:           msgKind,
		SenderSeatID:      senderSeatID,
		SenderUserID:      hc.user.UserID,
		SenderUserName:    hc.user.UserName,
		SenderDisplayName: hc.user.DisplayName,
		SenderAgentHandle: senderHandle,
		SenderProjectName: senderProject,
		SenderKind:        senderKind,
		Mentions:          mentions,
		SuppressMentions:  suppress,
		HopCount:          hopCount,
		Content:           content,
		Attachments:       sanitizedAtts,
		Timestamp:         time.Now().UnixMilli(),
	})

	frame, _ := EncodeFrame(FrameTypeMsgBroadcast, msg)
	conns := h.snapshotConnsLocked()
	store := h.store
	h.mu.Unlock()

	if store != nil {
		_ = store.SaveMessage(context.Background(), msg)
	}
	for _, c := range conns {
		enqueueFrame(c, frame)
	}
	return msg, nil
}

func (h *Hub) handleBoardMutate(hc *hubConn, req *BoardMutatePayload) BoardSyncPayload {
	h.mu.Lock()
	if h.status != StatusActive {
		res := BoardSyncPayload{
			RoomID:      h.roomID,
			ClientReqID: req.ClientReqID,
			BoardRev:    h.boardRev,
			Items:       cloneBoardItems(h.boardItems),
			Error:       "room is not active",
		}
		h.mu.Unlock()
		return res
	}

	// Optimistic lock verification: reject concurrent stale edits without silent overwrite.
	if req.ExpectedBoardRev > 0 && req.ExpectedBoardRev != h.boardRev {
		conflictResp := BoardSyncPayload{
			RoomID:      h.roomID,
			ClientReqID: req.ClientReqID,
			BoardRev:    h.boardRev,
			Items:       cloneBoardItems(h.boardItems),
			Conflict:    true,
			Error:       fmt.Sprintf("board revision conflict: expected v%d, current is v%d", req.ExpectedBoardRev, h.boardRev),
		}
		frame, _ := EncodeFrame(FrameTypeBoardSync, conflictResp)
		h.mu.Unlock()
		enqueueFrame(hc, frame)
		return conflictResp
	}

	now := time.Now().UnixMilli()
	actorName := hc.user.DisplayName
	if actorName == "" {
		actorName = hc.user.UserName
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var (
		noticeSummary string
		diffPayload   string
	)

	switch action {
	case "create":
		title := strings.TrimSpace(req.Item.Title)
		content := strings.TrimSpace(req.Item.Content)
		if title == "" && content == "" {
			res := BoardSyncPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, BoardRev: h.boardRev, Items: cloneBoardItems(h.boardItems), Error: "board item title or content is required"}
			h.mu.Unlock()
			return res
		}
		if title == "" {
			runes := []rune(content)
			if len(runes) > 36 {
				title = string(runes[:36]) + "…"
			} else {
				title = content
			}
		}
		newRev := h.boardRev + 1
		item := BoardItem{
			ItemID:          strings.TrimSpace(req.Item.ItemID),
			RoomID:          h.roomID,
			Category:        NormalizeBoardCategory(req.Item.Category),
			Title:           title,
			Content:         content,
			Done:            req.Item.Done,
			SourceSeq:       req.Item.SourceSeq,
			Rev:             newRev,
			UpdatedByUserID: hc.userID,
			UpdatedByName:   actorName,
			SortOrder:       len(h.boardItems),
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if item.ItemID == "" {
			item.ItemID = newBoardID()
		}
		h.boardItems = append(h.boardItems, item)
		h.boardRev = newRev
		noticeSummary = fmt.Sprintf("%s 新增置顶黑板条目 [v%d]：%s", actorName, newRev, item.Title)
		diffPayload = fmt.Sprintf("+ [%s] %s\n%s", item.Category, item.Title, item.Content)

	case "update":
		targetID := strings.TrimSpace(req.ItemID)
		if targetID == "" {
			targetID = strings.TrimSpace(req.Item.ItemID)
		}
		idx := -1
		for i := range h.boardItems {
			if h.boardItems[i].ItemID == targetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			res := BoardSyncPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, BoardRev: h.boardRev, Items: cloneBoardItems(h.boardItems), Error: "board item not found"}
			h.mu.Unlock()
			return res
		}
		prev := h.boardItems[idx]
		newRev := h.boardRev + 1
		updated := prev
		if strings.TrimSpace(req.Item.Category) != "" {
			updated.Category = NormalizeBoardCategory(req.Item.Category)
		}
		if strings.TrimSpace(req.Item.Title) != "" {
			updated.Title = strings.TrimSpace(req.Item.Title)
		}
		updated.Content = strings.TrimSpace(req.Item.Content)
		if req.Done != nil {
			updated.Done = *req.Done
		} else {
			updated.Done = req.Item.Done
		}
		updated.Rev = newRev
		updated.UpdatedByUserID = hc.userID
		updated.UpdatedByName = actorName
		updated.UpdatedAt = now
		h.boardItems[idx] = updated
		h.boardRev = newRev
		noticeSummary = fmt.Sprintf("%s 更新了置顶黑板 [v%d]：%s", actorName, newRev, updated.Title)
		diffPayload = fmt.Sprintf("- %s: %s\n+ %s: %s", prev.Title, prev.Content, updated.Title, updated.Content)

	case "toggle_done":
		targetID := strings.TrimSpace(req.ItemID)
		idx := -1
		for i := range h.boardItems {
			if h.boardItems[i].ItemID == targetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			res := BoardSyncPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, BoardRev: h.boardRev, Items: cloneBoardItems(h.boardItems), Error: "board item not found"}
			h.mu.Unlock()
			return res
		}
		newRev := h.boardRev + 1
		nextDone := !h.boardItems[idx].Done
		if req.Done != nil {
			nextDone = *req.Done
		}
		h.boardItems[idx].Done = nextDone
		h.boardItems[idx].Rev = newRev
		h.boardItems[idx].UpdatedByUserID = hc.userID
		h.boardItems[idx].UpdatedByName = actorName
		h.boardItems[idx].UpdatedAt = now
		h.boardRev = newRev
		stateLabel := "待办"
		if nextDone {
			stateLabel = "已完成"
		}
		noticeSummary = fmt.Sprintf("%s 将黑板条目「%s」标记为%s [v%d]", actorName, h.boardItems[idx].Title, stateLabel, newRev)

	case "delete":
		targetID := strings.TrimSpace(req.ItemID)
		idx := -1
		for i := range h.boardItems {
			if h.boardItems[i].ItemID == targetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			res := BoardSyncPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, BoardRev: h.boardRev, Items: cloneBoardItems(h.boardItems), Error: "board item not found"}
			h.mu.Unlock()
			return res
		}
		removed := h.boardItems[idx]
		h.boardItems = append(h.boardItems[:idx], h.boardItems[idx+1:]...)
		h.boardRev++
		noticeSummary = fmt.Sprintf("%s 移除了置顶黑板条目 [v%d]：%s", actorName, h.boardRev, removed.Title)
		diffPayload = fmt.Sprintf("- [%s] %s\n%s", removed.Category, removed.Title, removed.Content)

	default:
		res := BoardSyncPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, BoardRev: h.boardRev, Items: cloneBoardItems(h.boardItems), Error: "unsupported board action"}
		h.mu.Unlock()
		return res
	}

	syncPayload := BoardSyncPayload{
		RoomID:      h.roomID,
		ClientReqID: req.ClientReqID,
		BoardRev:    h.boardRev,
		Items:       cloneBoardItems(h.boardItems),
	}
	var atts []RoomAttachment
	if diffPayload != "" {
		atts = []RoomAttachment{{Kind: "board_diff", Name: fmt.Sprintf("board-v%d.diff", h.boardRev), Content: diffPayload}}
	}
	noticeMsg := h.appendMessageLocked(RoomMessage{
		RoomID:            h.roomID,
		ClientMsgID:       "board_" + storage.NewID(),
		TopicID:           h.activeTopicID,
		MsgKind:           MsgKindBoardNotice,
		SenderUserID:      hc.userID,
		SenderUserName:    hc.user.UserName,
		SenderDisplayName: actorName,
		SenderKind:        SenderKindSystem,
		SuppressMentions:  true,
		Content:           noticeSummary,
		Attachments:       atts,
		Timestamp:         now,
	})

	syncFrame, _ := EncodeFrame(FrameTypeBoardSync, syncPayload)
	msgFrame, _ := EncodeFrame(FrameTypeMsgBroadcast, noticeMsg)
	conns := h.snapshotConnsLocked()
	store := h.store
	boardRev := h.boardRev
	itemsCopy := cloneBoardItems(h.boardItems)
	h.mu.Unlock()

	if store != nil {
		_ = store.SaveBoardSnapshot(context.Background(), h.roomID, boardRev, itemsCopy)
		_ = store.SaveMessage(context.Background(), noticeMsg)
	}
	for _, c := range conns {
		enqueueFrame(c, syncFrame)
		enqueueFrame(c, msgFrame)
	}
	return syncPayload
}

func (h *Hub) handleTopicSwitch(hc *hubConn, req *TopicSwitchPayload) TopicSwitchPayload {
	h.mu.Lock()
	if h.status != StatusActive {
		res := TopicSwitchPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, ActiveTopicID: h.activeTopicID, Topics: cloneTopics(h.topics), Error: "room is not active"}
		h.mu.Unlock()
		return res
	}

	now := time.Now().UnixMilli()
	actorName := hc.user.DisplayName
	if actorName == "" {
		actorName = hc.user.UserName
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var dividerMsg RoomMessage

	switch action {
	case "create":
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = fmt.Sprintf("议题 #%d", len(h.topics)+1)
		}
		prevID := h.activeTopicID
		for i := range h.topics {
			if h.topics[i].TopicID == prevID {
				h.topics[i].Status = TopicStatusArchived
			}
		}
		newTopic := TopicRecord{
			TopicID:       newTopicID(),
			RoomID:        h.roomID,
			TopicIndex:    len(h.topics) + 1,
			Title:         title,
			PrevTopicID:   prevID,
			StartSeq:      h.nextSeq + 1,
			Status:        TopicStatusActive,
			CreatedByName: actorName,
			CreatedAt:     now,
		}
		h.topics = append(h.topics, newTopic)
		h.activeTopicID = newTopic.TopicID

		metaJSON, _ := json.Marshal(map[string]any{
			"action":        "create",
			"topic_id":      newTopic.TopicID,
			"topic_index":   newTopic.TopicIndex,
			"title":         newTopic.Title,
			"prev_topic_id": prevID,
		})
		dividerMsg = h.appendMessageLocked(RoomMessage{
			RoomID:            h.roomID,
			ClientMsgID:       "topic_" + storage.NewID(),
			TopicID:           newTopic.TopicID,
			MsgKind:           MsgKindTopicDivider,
			SenderUserID:      hc.userID,
			SenderUserName:    hc.user.UserName,
			SenderDisplayName: actorName,
			SenderKind:        SenderKindSystem,
			SuppressMentions:  true,
			Content:           fmt.Sprintf("议题 #%d：%s（%s 开启，各席位已切换至轻量新上下文，置顶黑板完整保留）", newTopic.TopicIndex, newTopic.Title, actorName),
			Attachments:       []RoomAttachment{{Kind: "topic_meta", Name: "topic", Content: string(metaJSON)}},
			Timestamp:         now,
		})

	case "restore":
		targetID := strings.TrimSpace(req.TargetTopicID)
		if targetID == "" {
			// Default to restoring the previous topic recorded on the active topic.
			for _, t := range h.topics {
				if t.TopicID == h.activeTopicID {
					targetID = t.PrevTopicID
					break
				}
			}
		}
		targetIdx := -1
		for i := range h.topics {
			if h.topics[i].TopicID == targetID {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			res := TopicSwitchPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, ActiveTopicID: h.activeTopicID, Topics: cloneTopics(h.topics), Error: "target topic not found"}
			h.mu.Unlock()
			return res
		}
		prevActiveID := h.activeTopicID
		for i := range h.topics {
			if h.topics[i].TopicID == prevActiveID && prevActiveID != targetID {
				if h.topics[i].PrevTopicID == targetID {
					h.topics[i].Status = TopicStatusReverted
				} else {
					h.topics[i].Status = TopicStatusArchived
				}
			}
		}
		h.topics[targetIdx].Status = TopicStatusActive
		h.activeTopicID = targetID
		restored := h.topics[targetIdx]

		metaJSON, _ := json.Marshal(map[string]any{
			"action":        "restore",
			"topic_id":      restored.TopicID,
			"topic_index":   restored.TopicIndex,
			"title":         restored.Title,
			"prev_topic_id": prevActiveID,
		})
		dividerMsg = h.appendMessageLocked(RoomMessage{
			RoomID:            h.roomID,
			ClientMsgID:       "topic_restore_" + storage.NewID(),
			TopicID:           restored.TopicID,
			MsgKind:           MsgKindTopicDivider,
			SenderUserID:      hc.userID,
			SenderUserName:    hc.user.UserName,
			SenderDisplayName: actorName,
			SenderKind:        SenderKindSystem,
			SuppressMentions:  true,
			Content:           fmt.Sprintf("已恢复至议题 #%d：%s（%s 撤回/恢复，各席位原会话上下文已无损接回）", restored.TopicIndex, restored.Title, actorName),
			Attachments:       []RoomAttachment{{Kind: "topic_meta", Name: "topic", Content: string(metaJSON)}},
			Timestamp:         now,
		})

	default:
		res := TopicSwitchPayload{RoomID: h.roomID, ClientReqID: req.ClientReqID, ActiveTopicID: h.activeTopicID, Topics: cloneTopics(h.topics), Error: "unsupported topic action"}
		h.mu.Unlock()
		return res
	}

	out := TopicSwitchPayload{
		RoomID:        h.roomID,
		ClientReqID:   req.ClientReqID,
		Action:        action,
		TargetTopicID: h.activeTopicID,
		ActiveTopicID: h.activeTopicID,
		Topics:        cloneTopics(h.topics),
	}
	swFrame, _ := EncodeFrame(FrameTypeTopicSwitch, out)
	msgFrame, _ := EncodeFrame(FrameTypeMsgBroadcast, dividerMsg)
	conns := h.snapshotConnsLocked()
	store := h.store
	activeID := h.activeTopicID
	topicsCopy := cloneTopics(h.topics)
	h.mu.Unlock()

	if store != nil {
		_ = store.SaveTopicSnapshot(context.Background(), h.roomID, activeID, topicsCopy)
		_ = store.SaveMessage(context.Background(), dividerMsg)
	}
	for _, c := range conns {
		enqueueFrame(c, swFrame)
		enqueueFrame(c, msgFrame)
	}
	return out
}

func (h *Hub) handleControl(hc *hubConn, ctrl *ControlPayload) error {
	h.mu.Lock()
	if h.status != StatusActive {
		h.mu.Unlock()
		return errors.New("lanroom hub: room is not active")
	}

	actorName := hc.user.DisplayName
	if actorName == "" {
		actorName = hc.user.UserName
	}
	action := strings.ToLower(strings.TrimSpace(ctrl.Action))
	var (
		outFrames [][]byte
		noticeMsg *RoomMessage
	)

	switch action {
	case "set_auto_hops_paused":
		// Iron Law 4: ANY human participant can freeze/resume Agent->Agent routing without killing any remote process.
		if ctrl.AutoHopsPaused == nil {
			h.mu.Unlock()
			return errors.New("auto_hops_paused is required")
		}
		h.autoHopsPaused = *ctrl.AutoHopsPaused
		f, _ := EncodeFrame(FrameTypeControl, ControlPayload{
			RoomID:         h.roomID,
			Action:         "set_auto_hops_paused",
			AutoHopsPaused: ctrl.AutoHopsPaused,
			ActorUserID:    hc.userID,
			ActorName:      actorName,
		})
		outFrames = append(outFrames, f)
		text := fmt.Sprintf("%s 已恢复 Agent 自动接力", actorName)
		if h.autoHopsPaused {
			text = fmt.Sprintf("%s 已暂停 Agent 自动接力（在途任务安全收尾，后续 Agent 互 @ 将挂起，待人类确认后恢复）", actorName)
		}
		m := h.appendMessageLocked(RoomMessage{
			RoomID:            h.roomID,
			ClientMsgID:       "ctrl_" + storage.NewID(),
			TopicID:           h.activeTopicID,
			MsgKind:           MsgKindSystemNotice,
			SenderUserID:      hc.userID,
			SenderUserName:    hc.user.UserName,
			SenderDisplayName: actorName,
			SenderKind:        SenderKindSystem,
			SuppressMentions:  true,
			Content:           text,
			Timestamp:         time.Now().UnixMilli(),
		})
		noticeMsg = &m

	case "update_max_hops":
		// Iron Law 3: Host-only governance.
		if !hc.isHost {
			h.mu.Unlock()
			return errors.New("lanroom hub: only host may change max_auto_hops")
		}
		if ctrl.MaxAutoHops == nil || *ctrl.MaxAutoHops <= 0 || *ctrl.MaxAutoHops > 50 {
			h.mu.Unlock()
			return errors.New("max_auto_hops must be between 1 and 50")
		}
		h.maxAutoHops = *ctrl.MaxAutoHops
		f, _ := EncodeFrame(FrameTypeControl, ControlPayload{
			RoomID:      h.roomID,
			Action:      "update_max_hops",
			MaxAutoHops: ctrl.MaxAutoHops,
			ActorUserID: hc.userID,
			ActorName:   actorName,
		})
		outFrames = append(outFrames, f)
		m := h.appendMessageLocked(RoomMessage{
			RoomID:            h.roomID,
			ClientMsgID:       "ctrl_" + storage.NewID(),
			TopicID:           h.activeTopicID,
			MsgKind:           MsgKindSystemNotice,
			SenderUserID:      hc.userID,
			SenderUserName:    hc.user.UserName,
			SenderDisplayName: actorName,
			SenderKind:        SenderKindSystem,
			SuppressMentions:  true,
			Content:           fmt.Sprintf("%s 将最大自动互 @ 轮数调整为 %d 轮", actorName, *ctrl.MaxAutoHops),
			Timestamp:         time.Now().UnixMilli(),
		})
		noticeMsg = &m

	case "kick_seat":
		// Iron Law 3: Host-only governance.
		if !hc.isHost {
			h.mu.Unlock()
			return errors.New("lanroom hub: only host may remove other seats")
		}
		seatID := strings.TrimSpace(ctrl.SeatID)
		if seatID == "" {
			h.mu.Unlock()
			return errors.New("seat_id is required")
		}
		delete(h.seats, seatID)
		delete(h.seatOwner, seatID)
		f, _ := EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
			RoomID: h.roomID,
			Action: "remove",
			SeatID: seatID,
		})
		outFrames = append(outFrames, f)

	default:
		h.mu.Unlock()
		return fmt.Errorf("lanroom hub: unsupported control action %q", action)
	}

	conns := h.snapshotConnsLocked()
	store := h.store
	paused := h.autoHopsPaused
	maxHops := h.maxAutoHops
	h.mu.Unlock()

	if store != nil {
		_ = store.UpdateRoomControlState(context.Background(), h.roomID, paused, maxHops)
		if noticeMsg != nil {
			_ = store.SaveMessage(context.Background(), *noticeMsg)
		}
	}
	if noticeMsg != nil {
		mf, _ := EncodeFrame(FrameTypeMsgBroadcast, *noticeMsg)
		outFrames = append(outFrames, mf)
	}
	for _, c := range conns {
		for _, f := range outFrames {
			enqueueFrame(c, f)
		}
	}
	return nil
}

func (h *Hub) appendMessageLocked(msg RoomMessage) RoomMessage {
	h.nextSeq++
	msg.Seq = h.nextSeq
	h.history = append(h.history, msg)
	if len(h.history) > defaultHistoryRingSize {
		dropped := h.history[0]
		h.history = h.history[1:]
		if dropped.ClientMsgID != "" {
			delete(h.msgByClient, dropped.ClientMsgID)
		}
	}
	if msg.ClientMsgID != "" {
		h.msgByClient[msg.ClientMsgID] = msg
	}
	return msg
}

func (h *Hub) handleDisconnect(hc *hubConn) {
	hc.closeDone()
	if hc.conn != nil {
		_ = hc.conn.Close(websocket.StatusNormalClosure, "")
	}

	h.mu.Lock()
	cur, ok := h.conns[hc.nodeID]
	if !ok || cur != hc {
		h.mu.Unlock()
		return
	}
	delete(h.conns, hc.nodeID)

	now := time.Now().UnixMilli()
	var frames [][]byte
	for seatID := range hc.seatIDs {
		if seat, exists := h.seats[seatID]; exists && h.seatOwner[seatID] == hc.nodeID {
			seat.State = SeatStateOffline
			seat.LastSeenAt = now
			h.seats[seatID] = seat
			f, _ := EncodeFrame(FrameTypeSeatManage, SeatManagePayload{
				RoomID: h.roomID,
				Action: "state",
				Seat:   seat,
			})
			frames = append(frames, f)
		}
	}

	// Check if this user still has another online node connected.
	stillOnline := false
	for _, other := range h.conns {
		if other.userID == hc.userID {
			stillOnline = true
			break
		}
	}
	if !stillOnline {
		if u, exists := h.participants[hc.userID]; exists {
			u.Online = false
			h.participants[hc.userID] = u
			pf, _ := EncodeFrame(FrameTypeParticipant, ParticipantPayload{
				RoomID: h.roomID,
				User:   u,
				Online: false,
			})
			frames = append(frames, pf)
		}
	}

	conns := h.snapshotConnsLocked()
	h.mu.Unlock()

	for _, c := range conns {
		for _, f := range frames {
			enqueueFrame(c, f)
		}
	}
}

func (h *Hub) writePump(hc *hubConn) {
	for {
		select {
		case <-hc.done:
			return
		case frame := <-hc.sendCh:
			ctx, cancel := context.WithTimeout(context.Background(), hubWriteTimeout)
			err := hc.conn.Write(ctx, websocket.MessageText, frame)
			cancel()
			if err != nil {
				_ = hc.conn.Close(websocket.StatusGoingAway, "write failed")
				return
			}
		}
	}
}

func (h *Hub) localDispatchPump(hc *hubConn) {
	for {
		select {
		case <-hc.done:
			return
		case raw := <-hc.sendCh:
			if hc.localCbs == nil {
				continue
			}
			f, err := DecodeFrame(raw)
			if err != nil {
				continue
			}
			switch f.Type {
			case FrameTypeSeatManage:
				if f.SeatManage != nil && hc.localCbs.OnSeatManage != nil {
					hc.localCbs.OnSeatManage(*f.SeatManage)
				}
			case FrameTypeParticipant:
				if f.Participant != nil && hc.localCbs.OnParticipant != nil {
					hc.localCbs.OnParticipant(*f.Participant)
				}
			case FrameTypeMsgBroadcast:
				if f.MsgBroadcast != nil && hc.localCbs.OnMessage != nil {
					hc.localCbs.OnMessage(*f.MsgBroadcast)
				}
			case FrameTypeBoardSync:
				if f.BoardSync != nil && !f.BoardSync.Conflict && hc.localCbs.OnBoardSync != nil {
					hc.localCbs.OnBoardSync(*f.BoardSync)
				}
			case FrameTypeTopicSwitch:
				if f.TopicSwitch != nil && f.TopicSwitch.Error == "" && hc.localCbs.OnTopicSwitch != nil {
					hc.localCbs.OnTopicSwitch(*f.TopicSwitch)
				}
			case FrameTypeControl:
				if f.Control != nil && hc.localCbs.OnControl != nil {
					hc.localCbs.OnControl(*f.Control)
				}
			case FrameTypeDissolve:
				if f.Dissolve != nil && hc.localCbs.OnDissolve != nil {
					hc.localCbs.OnDissolve(*f.Dissolve)
				}
			}
		}
	}
}

func (h *Hub) buildSnapshotLocked(ctx context.Context, lastSeq int64) SnapshotPayload {
	participants := make([]UserCard, 0, len(h.participants))
	for _, u := range h.participants {
		participants = append(participants, u)
	}
	seats := make([]SeatCard, 0, len(h.seats))
	for _, s := range h.seats {
		seats = append(seats, s)
	}

	var msgs []RoomMessage
	if h.store != nil {
		if persisted, err := h.store.ListMessagesAfter(ctx, h.roomID, lastSeq); err == nil {
			msgs = persisted
		}
	}
	if msgs == nil {
		msgs = make([]RoomMessage, 0)
		for _, m := range h.history {
			if m.Seq > lastSeq {
				msgs = append(msgs, m)
			}
		}
	}

	return SnapshotPayload{
		RoomID:         h.roomID,
		RoomName:       h.roomName,
		Scope:          h.scope,
		MaxAutoHops:    h.maxAutoHops,
		AutoHopsPaused: h.autoHopsPaused,
		ActiveTopicID:  h.activeTopicID,
		BoardRev:       h.boardRev,
		Status:         h.status,
		Participants:   participants,
		Seats:          seats,
		Topics:         cloneTopics(h.topics),
		BoardItems:     cloneBoardItems(h.boardItems),
		Messages:       msgs,
		LatestSeq:      h.nextSeq,
	}
}

func (h *Hub) snapshotConnsLocked() []*hubConn {
	out := make([]*hubConn, 0, len(h.conns))
	for _, c := range h.conns {
		out = append(out, c)
	}
	return out
}

func (h *Hub) snapshotConnsExceptLocked(skipNodeID string) []*hubConn {
	out := make([]*hubConn, 0, len(h.conns))
	for id, c := range h.conns {
		if id != skipNodeID {
			out = append(out, c)
		}
	}
	return out
}

func enqueueFrame(c *hubConn, frame []byte) {
	if c == nil || len(frame) == 0 {
		return
	}
	select {
	case c.sendCh <- frame:
	default:
	}
}

func cloneBoardItems(in []BoardItem) []BoardItem {
	out := make([]BoardItem, len(in))
	copy(out, in)
	return out
}

func cloneTopics(in []TopicRecord) []TopicRecord {
	out := make([]TopicRecord, len(in))
	copy(out, in)
	return out
}

func detectPreferredLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return "127.0.0.1"
}
