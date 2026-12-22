package lanroom

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultHistoryRingSize = 1000
	hubWriteTimeout        = 5 * time.Second
	hubHandshakeTimeout    = 10 * time.Second
)

// HubConfig configures a Host-Spoke RoomHub WebSocket server.
type HubConfig struct {
	RoomID        string
	RoomName      string
	ListenAddr    string // e.g. "0.0.0.0:0" or "127.0.0.1:0"
	AdvertiseHost string // optional explicit LAN IP/host override
	JoinToken     string // generated if empty
	MaxAutoHops   int
	InitialSeq    int64
	InitialHistory []RoomMessage
	TokenVerifier sdk.IdentityTokenVerifier
	Logger        *slog.Logger
}

type hubConn struct {
	peerID string
	userID string
	conn   *websocket.Conn
	sendCh chan []byte
	done   chan struct{}
}

// Hub is the authoritative Host-Spoke WebSocket room server responsible for peer presence,
// identity token enforcement, monotonic message sequencing (`seq`), idempotent `client_msg_id`
// deduplication, `last_seq` catch-up snapshots, and graceful room dissolution.
type Hub struct {
	roomID        string
	roomName      string
	listenAddr    string
	advertiseHost string
	joinToken     string
	maxAutoHops   int
	tokenVerifier sdk.IdentityTokenVerifier
	logger        *slog.Logger

	server   *http.Server
	listener net.Listener
	wsURL    string

	mu           sync.RWMutex
	status       string
	nextSeq      int64
	peers        map[string]PeerCard
	conns        map[string]*hubConn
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

// NewHub constructs a RoomHub instance (call Start to bind and serve).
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

	h := &Hub{
		roomID:        roomID,
		roomName:      roomName,
		listenAddr:    listenAddr,
		advertiseHost: strings.TrimSpace(cfg.AdvertiseHost),
		joinToken:     joinToken,
		maxAutoHops:   maxHops,
		tokenVerifier: cfg.TokenVerifier,
		logger:        cfg.Logger,
		status:        StatusActive,
		nextSeq:       cfg.InitialSeq,
		peers:         make(map[string]PeerCard),
		conns:         make(map[string]*hubConn),
		history:       make([]RoomMessage, 0, len(cfg.InitialHistory)),
		msgByClient:   make(map[string]RoomMessage, len(cfg.InitialHistory)),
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
	return h, nil
}

// Start binds the TCP listener and begins serving WebSocket connections.
func (h *Hub) Start() (string, error) {
	ln, err := net.Listen("tcp", h.listenAddr)
	if err != nil {
		return "", fmt.Errorf("lanroom hub: listen %s: %w", h.listenAddr, err)
	}
	h.listener = ln

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/room/"+h.roomID, h.handleWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	h.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	port := 0
	if tcpAddr != nil {
		port = tcpAddr.Port
	}
	host := h.advertiseHost
	if host == "" {
		if tcpAddr != nil && tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() {
			host = tcpAddr.IP.String()
		} else {
			host = detectPreferredLANIP()
		}
	}
	h.wsURL = fmt.Sprintf("ws://%s:%d/ws/room/%s", host, port, h.roomID)

	go func() {
		if err := h.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && h.logger != nil {
			h.logger.Warn("lanroom hub serve exited", slog.String("room_id", h.roomID), slog.String("error", err.Error()))
		}
	}()

	return h.wsURL, nil
}

// URL returns the WebSocket endpoint URL peers connect to.
func (h *Hub) URL() string { return h.wsURL }

// JoinToken returns the room's secret admission token.
func (h *Hub) JoinToken() string { return h.joinToken }

// RoomID returns the hub's room ID.
func (h *Hub) RoomID() string { return h.roomID }

// Dissolve broadcasts `room.dissolve` to all connected peers and shuts down the listener gracefully.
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
	// Give outbound write pumps a brief window to flush the dissolve notification.
	time.Sleep(80 * time.Millisecond)
	return h.Close()
}

// Close shuts down the HTTP server and closes all active peer sockets without broadcasting dissolve.
func (h *Hub) Close() error {
	var err error
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		conns := h.snapshotConnsLocked()
		h.conns = make(map[string]*hubConn)
		h.mu.Unlock()

		for _, c := range conns {
			_ = c.conn.Close(websocket.StatusNormalClosure, "hub closed")
		}
		if h.server != nil {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = h.server.Shutdown(shutCtx)
			cancel()
		}
	})
	return err
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // LAN clients connect from desktop/WebView/Go dialers
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(2 * 1024 * 1024)

	// 1. Expect `room.join` as the very first frame.
	joinCtx, joinCancel := context.WithTimeout(r.Context(), hubHandshakeTimeout)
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

	// 2. Verify join_token using constant-time comparison.
	if subtle.ConstantTimeCompare([]byte(join.JoinToken), []byte(h.joinToken)) != 1 {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid join token")
		return
	}
	if join.RoomID != "" && join.RoomID != h.roomID {
		_ = conn.Close(websocket.StatusPolicyViolation, "room_id mismatch")
		return
	}

	peer := SanitizePeerCard(join.Peer)
	if peer.PeerID == "" || peer.AgentHandle == "" {
		_ = conn.Close(websocket.StatusPolicyViolation, "missing peer_id or agent_handle")
		return
	}

	// 3. Enterprise anti-spoofing: if IdentityTokenVerifier is configured, validate auth_token
	// and overwrite client-claimed user identity fields with authoritative claims.
	if h.tokenVerifier != nil {
		token := strings.TrimSpace(join.AuthToken)
		if token == "" {
			_ = conn.Close(websocket.StatusPolicyViolation, "missing identity auth_token")
			return
		}
		verifyCtx, verifyCancel := context.WithTimeout(r.Context(), 5*time.Second)
		claim, verifyErr := h.tokenVerifier.VerifyIdentityToken(verifyCtx, token)
		verifyCancel()
		if verifyErr != nil || claim == nil || strings.TrimSpace(claim.UserID) == "" {
			_ = conn.Close(websocket.StatusPolicyViolation, "identity verification failed")
			return
		}
		if peer.User.UserID != "" && peer.User.UserID != claim.UserID {
			_ = conn.Close(websocket.StatusPolicyViolation, "spoofed user_id rejected")
			return
		}
		peer.User = UserCard{
			UserID:       claim.UserID,
			UserName:     claim.UserName,
			DisplayName:  claim.DisplayName,
			Department:   claim.Department,
			AvatarURL:    claim.AvatarURL,
			AuthProvider: claim.AuthProvider,
		}
	} else if peer.User.UserID == "" {
		_ = conn.Close(websocket.StatusPolicyViolation, "missing user_id")
		return
	}

	now := time.Now().UnixMilli()
	peer.State = PeerStateOnline
	peer.LastSeenAt = now

	hc := &hubConn{
		peerID: peer.PeerID,
		userID: peer.User.UserID,
		conn:   conn,
		sendCh: make(chan []byte, 128),
		done:   make(chan struct{}),
	}

	h.mu.Lock()
	if h.closed || h.status == StatusEnded {
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "room ended")
		return
	}
	// Reject duplicate @agent_handle from a different peer so one @mention never triggers multiple nodes unintentionally.
	for existingID, existingPeer := range h.peers {
		if existingID != peer.PeerID && NormalizeHandle(existingPeer.AgentHandle) == peer.AgentHandle {
			h.mu.Unlock()
			_ = conn.Close(
				websocket.StatusPolicyViolation,
				fmt.Sprintf("handle_conflict:@%s is already in use in this room", peer.AgentHandle),
			)
			return
		}
	}
	if prev := h.conns[peer.PeerID]; prev != nil {
		_ = prev.conn.Close(websocket.StatusNormalClosure, "replaced by new connection")
	}
	h.conns[peer.PeerID] = hc
	h.peers[peer.PeerID] = peer

	snapshot := h.buildSnapshotLocked(join.LastSeq)
	peerStateFrame, _ := EncodeFrame(FrameTypePeerState, PeerStatePayload{
		RoomID: h.roomID,
		Peer:   peer,
	})
	otherConns := h.snapshotConnsExceptLocked(peer.PeerID)
	h.mu.Unlock()

	snapshotFrame, err := EncodeFrame(FrameTypeSnapshot, snapshot)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "encode snapshot failed")
		return
	}

	go h.writePump(hc)
	enqueueFrame(hc, snapshotFrame)
	for _, other := range otherConns {
		enqueueFrame(other, peerStateFrame)
	}

	// 4. Read loop for subsequent frames from this peer.
	defer h.handleDisconnect(hc)
	for {
		_, data, readErr := conn.Read(r.Context())
		if readErr != nil {
			return
		}
		f, decErr := DecodeFrame(data)
		if decErr != nil {
			// Ignore malformed or disallowed non-whitelisted frames (Zero RCE).
			continue
		}
		switch f.Type {
		case FrameTypePeerState:
			if f.PeerState == nil {
				continue
			}
			h.handlePeerStateUpdate(hc, f.PeerState.Peer)
		case FrameTypeMsgPost:
			if f.MsgPost == nil {
				continue
			}
			h.handleMsgPost(hc, f.MsgPost)
		}
	}
}

func (h *Hub) handlePeerStateUpdate(hc *hubConn, incoming PeerCard) {
	h.mu.Lock()
	existing, ok := h.peers[hc.peerID]
	if !ok {
		h.mu.Unlock()
		return
	}
	incoming = SanitizePeerCard(incoming)
	// Preserve authenticated user_id/peer_id so peers cannot spoof identity mid-session.
	existing.State = NormalizePeerState(incoming.State)
	if incoming.ProjectName != "" {
		existing.ProjectName = incoming.ProjectName
	}
	if incoming.ProjectSummary != "" {
		existing.ProjectSummary = incoming.ProjectSummary
	}
	if incoming.RuntimeLabel != "" {
		existing.RuntimeLabel = incoming.RuntimeLabel
	}
	existing.LastSeenAt = time.Now().UnixMilli()
	h.peers[hc.peerID] = existing

	frame, _ := EncodeFrame(FrameTypePeerState, PeerStatePayload{
		RoomID: h.roomID,
		Peer:   existing,
	})
	conns := h.snapshotConnsLocked()
	h.mu.Unlock()

	for _, c := range conns {
		enqueueFrame(c, frame)
	}
}

func (h *Hub) handleMsgPost(hc *hubConn, post *MsgPostPayload) {
	content := strings.TrimSpace(post.Content)
	if content == "" && len(post.Attachments) == 0 {
		return
	}

	h.mu.Lock()
	if h.status != StatusActive {
		h.mu.Unlock()
		return
	}

	// Idempotent deduplication by client_msg_id.
	clientMsgID := strings.TrimSpace(post.ClientMsgID)
	if clientMsgID != "" {
		if existing, dup := h.msgByClient[clientMsgID]; dup {
			frame, _ := EncodeFrame(FrameTypeMsgBroadcast, existing)
			h.mu.Unlock()
			enqueueFrame(hc, frame)
			return
		}
	}

	peer := h.peers[hc.peerID]
	senderKind := SenderKindHuman
	if strings.EqualFold(strings.TrimSpace(post.SenderKind), SenderKindAgent) {
		senderKind = SenderKindAgent
	}
	hopCount := post.HopCount
	if senderKind == SenderKindHuman || hopCount < 0 {
		hopCount = 0
	}

	var mentions []string
	if !post.SuppressMentions {
		if len(post.Mentions) == 0 {
			mentions = ParseMentions(content)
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

	h.nextSeq++
	msg := RoomMessage{
		Seq:               h.nextSeq,
		RoomID:            h.roomID,
		ClientMsgID:       clientMsgID,
		SenderUserID:      peer.User.UserID,
		SenderUserName:    peer.User.UserName,
		SenderDisplayName: peer.User.DisplayName,
		SenderPeerID:      peer.PeerID,
		SenderAgentHandle: peer.AgentHandle,
		SenderProjectName: peer.ProjectName,
		SenderKind:        senderKind,
		Mentions:          mentions,
		HopCount:          hopCount,
		Content:           content,
		Attachments:       post.Attachments,
		Timestamp:         time.Now().UnixMilli(),
	}

	h.history = append(h.history, msg)
	if len(h.history) > defaultHistoryRingSize {
		dropped := h.history[0]
		h.history = h.history[1:]
		if dropped.ClientMsgID != "" {
			delete(h.msgByClient, dropped.ClientMsgID)
		}
	}
	if clientMsgID != "" {
		h.msgByClient[clientMsgID] = msg
	}

	frame, _ := EncodeFrame(FrameTypeMsgBroadcast, msg)
	conns := h.snapshotConnsLocked()
	h.mu.Unlock()

	for _, c := range conns {
		enqueueFrame(c, frame)
	}
}

func (h *Hub) handleDisconnect(hc *hubConn) {
	close(hc.done)
	_ = hc.conn.Close(websocket.StatusNormalClosure, "")

	h.mu.Lock()
	if cur, ok := h.conns[hc.peerID]; ok && cur == hc {
		delete(h.conns, hc.peerID)
		if peer, exists := h.peers[hc.peerID]; exists {
			peer.State = PeerStateOffline
			peer.LastSeenAt = time.Now().UnixMilli()
			h.peers[hc.peerID] = peer
			frame, _ := EncodeFrame(FrameTypePeerState, PeerStatePayload{
				RoomID: h.roomID,
				Peer:   peer,
			})
			conns := h.snapshotConnsLocked()
			h.mu.Unlock()
			for _, c := range conns {
				enqueueFrame(c, frame)
			}
			return
		}
	}
	h.mu.Unlock()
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

func (h *Hub) buildSnapshotLocked(lastSeq int64) SnapshotPayload {
	peers := make([]PeerCard, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	msgs := make([]RoomMessage, 0)
	for _, m := range h.history {
		if m.Seq > lastSeq {
			msgs = append(msgs, m)
		}
	}
	return SnapshotPayload{
		RoomID:      h.roomID,
		RoomName:    h.roomName,
		MaxAutoHops: h.maxAutoHops,
		Status:      h.status,
		Peers:       peers,
		Messages:    msgs,
		LatestSeq:   h.nextSeq,
	}
}

func (h *Hub) snapshotConnsLocked() []*hubConn {
	out := make([]*hubConn, 0, len(h.conns))
	for _, c := range h.conns {
		out = append(out, c)
	}
	return out
}

func (h *Hub) snapshotConnsExceptLocked(skipPeerID string) []*hubConn {
	out := make([]*hubConn, 0, len(h.conns))
	for id, c := range h.conns {
		if id != skipPeerID {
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
		// Slow consumer; drop frame rather than blocking the hub.
	}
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
