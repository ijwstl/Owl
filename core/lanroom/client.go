package lanroom

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// ErrHandleConflict is returned when a peer attempts to join with an @handle already used in the room.
var ErrHandleConflict = errors.New("lanroom: agent handle already taken in room")

const (
	clientPingInterval  = 15 * time.Second
	clientWriteTimeout  = 5 * time.Second
	clientDialTimeout   = 8 * time.Second
	clientMinBackoff    = 300 * time.Millisecond
	clientMaxBackoff    = 5 * time.Second
)

// ClientCallbacks delivers inbound room frames and connection transitions to the Manager/Orchestrator.
type ClientCallbacks struct {
	OnSnapshot  func(snap SnapshotPayload)
	OnPeerState func(peer PeerCard)
	OnMessage   func(msg RoomMessage)
	OnDissolve  func(dissolve DissolvePayload)
	OnConnected func(connected bool)
}

// ClientConfig configures a reconnecting Peer WebSocket client.
type ClientConfig struct {
	RoomID       string
	HubURL       string
	JoinToken    string
	AuthToken    string
	Peer         PeerCard
	InitialSeq   int64
	Callbacks    ClientCallbacks
	Logger       *slog.Logger
}

// Client manages a persistent auto-reconnecting WebSocket session with a RoomHub.
type Client struct {
	roomID    string
	hubURL    string
	joinToken string
	authToken string
	callbacks ClientCallbacks
	logger    *slog.Logger

	mu        sync.Mutex
	peer      PeerCard
	lastSeq   int64
	conn      *websocket.Conn
	connected bool
	dissolved bool

	ctx           context.Context
	cancel        context.CancelFunc
	closed        atomic.Bool
	wg            sync.WaitGroup
	handshakeCh   chan error
	handshakeOnce sync.Once
}

// NewClient constructs a Peer WebSocket client (call Start to begin connecting).
func NewClient(cfg ClientConfig) *Client {
	return &Client{
		roomID:      strings.TrimSpace(cfg.RoomID),
		hubURL:      strings.TrimSpace(cfg.HubURL),
		joinToken:   strings.TrimSpace(cfg.JoinToken),
		authToken:   strings.TrimSpace(cfg.AuthToken),
		peer:        SanitizePeerCard(cfg.Peer),
		lastSeq:     cfg.InitialSeq,
		callbacks:   cfg.Callbacks,
		logger:      cfg.Logger,
		handshakeCh: make(chan error, 1),
	}
}

func (c *Client) resolveHandshake(err error) {
	c.handshakeOnce.Do(func() {
		c.handshakeCh <- err
	})
}

// WaitHandshake waits until the first room.join -> room.snapshot handshake succeeds or fails.
func (c *Client) WaitHandshake(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case err := <-c.handshakeCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start begins the background dial + read + reconnect loop.
func (c *Client) Start(parentCtx context.Context) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	c.ctx, c.cancel = context.WithCancel(parentCtx)
	c.wg.Add(1)
	go c.runLoop()
}

// Close permanently disconnects the client and waits for its goroutines to unwind.
func (c *Client) Close() {
	if c.closed.Swap(true) {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.connected = false
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "client closed")
	}
	c.wg.Wait()
}

// Connected reports whether the client currently holds an active WebSocket connection.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// LastSeq returns the highest room message sequence synced by this client.
func (c *Client) LastSeq() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastSeq
}

// UpdatePeerCard updates local peer metadata (e.g. runtime_label) and broadcasts `room.peer_state`.
func (c *Client) UpdatePeerCard(updated PeerCard) {
	updated = SanitizePeerCard(updated)
	c.mu.Lock()
	if updated.RuntimeLabel != "" {
		c.peer.RuntimeLabel = updated.RuntimeLabel
	}
	if updated.ProjectName != "" {
		c.peer.ProjectName = updated.ProjectName
	}
	if updated.ProjectSummary != "" {
		c.peer.ProjectSummary = updated.ProjectSummary
	}
	c.peer.LastSeenAt = time.Now().UnixMilli()
	peerCopy := c.peer
	conn := c.conn
	c.mu.Unlock()

	if conn == nil {
		return
	}
	frame, err := EncodeFrame(FrameTypePeerState, PeerStatePayload{
		RoomID: c.roomID,
		Peer:   peerCopy,
	})
	if err != nil {
		return
	}
	wCtx, cancel := context.WithTimeout(context.Background(), clientWriteTimeout)
	_ = conn.Write(wCtx, websocket.MessageText, frame)
	cancel()
}

// UpdatePeerState updates the local PeerCard state and broadcasts `room.peer_state` if connected.
func (c *Client) UpdatePeerState(state string) {
	c.mu.Lock()
	c.peer.State = NormalizePeerState(state)
	c.peer.LastSeenAt = time.Now().UnixMilli()
	peerCopy := c.peer
	conn := c.conn
	c.mu.Unlock()

	if conn == nil {
		return
	}
	frame, err := EncodeFrame(FrameTypePeerState, PeerStatePayload{
		RoomID: c.roomID,
		Peer:   peerCopy,
	})
	if err != nil {
		return
	}
	wCtx, cancel := context.WithTimeout(context.Background(), clientWriteTimeout)
	_ = conn.Write(wCtx, websocket.MessageText, frame)
	cancel()
}

// PostMessage sends a `room.msg_post` frame to the Hub.
func (c *Client) PostMessage(ctx context.Context, msg MsgPostPayload) error {
	c.mu.Lock()
	conn := c.conn
	peer := c.peer
	dissolved := c.dissolved
	c.mu.Unlock()

	if dissolved {
		return errors.New("lanroom client: room has been dissolved")
	}
	if conn == nil {
		return errors.New("lanroom client: not connected to room hub")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	msg.RoomID = c.roomID
	if msg.SenderPeerID == "" {
		msg.SenderPeerID = peer.PeerID
	}
	if msg.SenderUserID == "" {
		msg.SenderUserID = peer.User.UserID
	}
	if msg.SenderUserName == "" {
		msg.SenderUserName = peer.User.UserName
	}
	if msg.SenderDisplayName == "" {
		msg.SenderDisplayName = peer.User.DisplayName
	}
	if msg.SenderAgentHandle == "" {
		msg.SenderAgentHandle = peer.AgentHandle
	}
	if msg.SenderProjectName == "" {
		msg.SenderProjectName = peer.ProjectName
	}

	frame, err := EncodeFrame(FrameTypeMsgPost, msg)
	if err != nil {
		return err
	}
	wCtx, cancel := context.WithTimeout(ctx, clientWriteTimeout)
	defer cancel()
	return conn.Write(wCtx, websocket.MessageText, frame)
}

func (c *Client) runLoop() {
	defer c.wg.Done()

	backoff := clientMinBackoff
	for {
		if c.closed.Load() || c.ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		if c.dissolved {
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()

		connectedOnce, fatal := c.connectAndServe()
		if fatal || c.closed.Load() || c.ctx.Err() != nil {
			return
		}
		if connectedOnce {
			backoff = clientMinBackoff
		}

		select {
		case <-time.After(backoff):
			backoff *= 2
			if backoff > clientMaxBackoff {
				backoff = clientMaxBackoff
			}
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *Client) connectAndServe() (connectedOnce bool, fatal bool) {
	dialCtx, dialCancel := context.WithTimeout(c.ctx, clientDialTimeout)
	conn, _, err := websocket.Dial(dialCtx, c.hubURL, nil)
	dialCancel()
	if err != nil {
		return false, false
	}
	conn.SetReadLimit(2 * 1024 * 1024)

	c.mu.Lock()
	peer := c.peer
	lastSeq := c.lastSeq
	c.mu.Unlock()

	joinFrame, err := EncodeFrame(FrameTypeJoin, JoinPayload{
		RoomID:    c.roomID,
		JoinToken: c.joinToken,
		AuthToken: c.authToken,
		Peer:      peer,
		LastSeq:   lastSeq,
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "encode join failed")
		return false, true
	}

	wCtx, wCancel := context.WithTimeout(c.ctx, clientWriteTimeout)
	writeErr := conn.Write(wCtx, websocket.MessageText, joinFrame)
	wCancel()
	if writeErr != nil {
		_ = conn.Close(websocket.StatusAbnormalClosure, "join write failed")
		return false, false
	}

	// Wait for initial `room.snapshot` before marking connected.
	snapCtx, snapCancel := context.WithTimeout(c.ctx, hubHandshakeTimeout)
	_, snapRaw, snapErr := conn.Read(snapCtx)
	snapCancel()
	if snapErr != nil {
		status := websocket.CloseStatus(snapErr)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if status == websocket.StatusPolicyViolation {
			// Invalid join_token, handle_conflict, or failed enterprise identity verification -> stop reconnecting.
			reason := snapErr.Error()
			if strings.Contains(reason, "handle_conflict:") {
				c.resolveHandshake(fmt.Errorf("%w: %s", ErrHandleConflict, reason))
			} else {
				c.resolveHandshake(fmt.Errorf("lanroom: join rejected by host: %w", snapErr))
			}
			return false, true
		}
		return false, false
	}
	snapFrame, decErr := DecodeFrame(snapRaw)
	if decErr != nil || snapFrame.Type != FrameTypeSnapshot || snapFrame.Snapshot == nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected snapshot")
		return false, false
	}

	c.mu.Lock()
	c.conn = conn
	c.connected = true
	if snapFrame.Snapshot.LatestSeq > c.lastSeq {
		c.lastSeq = snapFrame.Snapshot.LatestSeq
	}
	c.mu.Unlock()
	c.resolveHandshake(nil)

	if c.callbacks.OnConnected != nil {
		c.callbacks.OnConnected(true)
	}
	if c.callbacks.OnSnapshot != nil {
		c.callbacks.OnSnapshot(*snapFrame.Snapshot)
	}

	pingDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(clientPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(c.ctx, clientWriteTimeout)
				err := conn.Ping(pCtx)
				pCancel()
				if err != nil {
					_ = conn.Close(websocket.StatusGoingAway, "ping timeout")
					return
				}
			case <-pingDone:
				return
			case <-c.ctx.Done():
				return
			}
		}
	}()

	defer func() {
		close(pingDone)
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.connected = false
		}
		c.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if c.callbacks.OnConnected != nil {
			c.callbacks.OnConnected(false)
		}
	}()

	for {
		_, data, readErr := conn.Read(c.ctx)
		if readErr != nil {
			return true, false
		}
		f, err := DecodeFrame(data)
		if err != nil {
			continue
		}
		switch f.Type {
		case FrameTypePeerState:
			if f.PeerState != nil && c.callbacks.OnPeerState != nil {
				c.callbacks.OnPeerState(f.PeerState.Peer)
			}
		case FrameTypeMsgBroadcast:
			if f.MsgBroadcast != nil {
				c.mu.Lock()
				if f.MsgBroadcast.Seq > c.lastSeq {
					c.lastSeq = f.MsgBroadcast.Seq
				}
				c.mu.Unlock()
				if c.callbacks.OnMessage != nil {
					c.callbacks.OnMessage(*f.MsgBroadcast)
				}
			}
		case FrameTypeDissolve:
			c.mu.Lock()
			c.dissolved = true
			c.mu.Unlock()
			if f.Dissolve != nil && c.callbacks.OnDissolve != nil {
				c.callbacks.OnDissolve(*f.Dissolve)
			}
			return true, true
		}
	}
}
