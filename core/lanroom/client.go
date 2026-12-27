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
	"github.com/owl-agent/owl/core/storage"
)

// ErrHandleConflict is returned when a seat attempts to join with an @handle already used in the room.
var ErrHandleConflict = errors.New("lanroom: agent handle already taken in room")

// ErrBoardRevConflict is returned when an optimistic-locked Pinned Board mutation detects a stale expected_board_rev.
var ErrBoardRevConflict = errors.New("lanroom: pinned board revision conflict")

const (
	clientPingInterval = 15 * time.Second
	clientWriteTimeout = 5 * time.Second
	clientDialTimeout  = 8 * time.Second
	clientMinBackoff   = 300 * time.Millisecond
	clientMaxBackoff   = 5 * time.Second
)

// ClientCallbacks delivers inbound room frames and connection transitions to the Manager/Orchestrator.
type ClientCallbacks struct {
	OnSnapshot    func(snap SnapshotPayload)
	OnSeatManage  func(evt SeatManagePayload)
	OnParticipant func(evt ParticipantPayload)
	OnMessage     func(msg RoomMessage)
	OnBoardSync   func(sync BoardSyncPayload)
	OnTopicSwitch func(sw TopicSwitchPayload)
	OnControl     func(ctrl ControlPayload)
	OnDissolve    func(dissolve DissolvePayload)
	OnConnected   func(connected bool)
}

// ClientConfig configures a reconnecting multi-seat WebSocket client.
type ClientConfig struct {
	RoomID     string
	HubURL     string
	JoinToken  string
	AuthToken  string
	NodeID     string
	User       UserCard
	Seats      []SeatCard
	InitialSeq int64
	Callbacks  ClientCallbacks
	Logger     *slog.Logger
	// Optional custom dialer (e.g. Phase 6 WS tunnel fallback when direct LAN dial is blocked).
	DialFunc func(ctx context.Context) (*websocket.Conn, error)
}

// Client manages a persistent auto-reconnecting WebSocket session for 1 Owl node (holding 0..N seats).
type Client struct {
	roomID    string
	hubURL    string
	joinToken string
	authToken string
	nodeID    string
	callbacks ClientCallbacks
	logger    *slog.Logger
	dialFunc  func(ctx context.Context) (*websocket.Conn, error)

	mu        sync.Mutex
	user      UserCard
	seats     map[string]SeatCard
	lastSeq   int64
	conn      *websocket.Conn
	connected bool
	dissolved bool

	reqMu       sync.Mutex
	boardWaiter map[string]chan BoardSyncPayload
	topicWaiter map[string]chan TopicSwitchPayload

	ctx           context.Context
	cancel        context.CancelFunc
	closed        atomic.Bool
	wg            sync.WaitGroup
	handshakeCh   chan error
	handshakeOnce sync.Once
}

// NewClient constructs a multi-seat WebSocket room client.
func NewClient(cfg ClientConfig) *Client {
	nodeID := strings.TrimSpace(cfg.NodeID)
	if nodeID == "" {
		nodeID = newNodeID()
	}
	seatMap := make(map[string]SeatCard, len(cfg.Seats))
	for _, s := range cfg.Seats {
		sc := SanitizeSeatCard(s)
		if sc.SeatID != "" {
			seatMap[sc.SeatID] = sc
		}
	}
	return &Client{
		roomID:      strings.TrimSpace(cfg.RoomID),
		hubURL:      strings.TrimSpace(cfg.HubURL),
		joinToken:   strings.TrimSpace(cfg.JoinToken),
		authToken:   strings.TrimSpace(cfg.AuthToken),
		nodeID:      nodeID,
		user:        SanitizeUserCard(cfg.User),
		seats:       seatMap,
		lastSeq:     cfg.InitialSeq,
		callbacks:   cfg.Callbacks,
		logger:      cfg.Logger,
		dialFunc:    cfg.DialFunc,
		boardWaiter: make(map[string]chan BoardSyncPayload),
		topicWaiter: make(map[string]chan TopicSwitchPayload),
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

func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

func (c *Client) LastSeq() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastSeq
}

func (c *Client) writeFrame(ctx context.Context, frameType string, payload any) error {
	c.mu.Lock()
	conn := c.conn
	dissolved := c.dissolved
	c.mu.Unlock()
	if dissolved {
		return errors.New("lanroom client: room has been dissolved")
	}
	if conn == nil {
		return errors.New("lanroom client: not connected to room hub")
	}
	frame, err := EncodeFrame(frameType, payload)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	wCtx, cancel := context.WithTimeout(ctx, clientWriteTimeout)
	defer cancel()
	return conn.Write(wCtx, websocket.MessageText, frame)
}

// UpsertSeat updates the client's tracked seat list (for reconnects) and sends `room.seat_manage`.
func (c *Client) UpsertSeat(ctx context.Context, seat SeatCard) error {
	sc := SanitizeSeatCard(seat)
	sc.LastSeenAt = time.Now().UnixMilli()
	c.mu.Lock()
	if sc.User.UserID == "" {
		sc.User = c.user
	}
	c.seats[sc.SeatID] = sc
	c.mu.Unlock()
	return c.writeFrame(ctx, FrameTypeSeatManage, SeatManagePayload{
		RoomID: c.roomID,
		Action: "upsert",
		Seat:   sc,
	})
}

// UpdateSeatState updates a single local seat's presence state and broadcasts `room.seat_manage`.
func (c *Client) UpdateSeatState(seatID, state string) {
	c.mu.Lock()
	sc, ok := c.seats[seatID]
	if !ok {
		c.mu.Unlock()
		return
	}
	sc.State = NormalizeSeatState(state)
	sc.LastSeenAt = time.Now().UnixMilli()
	c.seats[seatID] = sc
	c.mu.Unlock()
	_ = c.writeFrame(context.Background(), FrameTypeSeatManage, SeatManagePayload{
		RoomID: c.roomID,
		Action: "state",
		Seat:   sc,
	})
}

// RemoveSeat removes a local seat and sends `room.seat_manage (action=remove)`.
func (c *Client) RemoveSeat(ctx context.Context, seatID string) error {
	c.mu.Lock()
	delete(c.seats, seatID)
	c.mu.Unlock()
	return c.writeFrame(ctx, FrameTypeSeatManage, SeatManagePayload{
		RoomID: c.roomID,
		Action: "remove",
		SeatID: seatID,
	})
}

// PostMessage sends a `room.msg_post` frame to the Hub.
func (c *Client) PostMessage(ctx context.Context, msg MsgPostPayload) error {
	c.mu.Lock()
	user := c.user
	var seat SeatCard
	hasSeat := false
	if msg.SenderSeatID != "" {
		seat, hasSeat = c.seats[msg.SenderSeatID]
	}
	c.mu.Unlock()

	msg.RoomID = c.roomID
	if msg.SenderUserID == "" {
		msg.SenderUserID = user.UserID
	}
	if msg.SenderUserName == "" {
		msg.SenderUserName = user.UserName
	}
	if msg.SenderDisplayName == "" {
		msg.SenderDisplayName = user.DisplayName
	}
	if hasSeat {
		if msg.SenderAgentHandle == "" {
			msg.SenderAgentHandle = seat.AgentHandle
		}
		if msg.SenderProjectName == "" {
			msg.SenderProjectName = seat.ProjectName
		}
	}
	return c.writeFrame(ctx, FrameTypeMsgPost, msg)
}

// MutateBoard sends an optimistic-locked `room.board_mutate` frame and awaits the Hub's `room.board_sync` reply.
func (c *Client) MutateBoard(ctx context.Context, req BoardMutatePayload) (*BoardSyncPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.RoomID = c.roomID
	if req.ClientReqID == "" {
		req.ClientReqID = "breq_" + storage.NewID()
	}
	ch := make(chan BoardSyncPayload, 1)
	c.reqMu.Lock()
	c.boardWaiter[req.ClientReqID] = ch
	c.reqMu.Unlock()
	defer func() {
		c.reqMu.Lock()
		delete(c.boardWaiter, req.ClientReqID)
		c.reqMu.Unlock()
	}()

	if err := c.writeFrame(ctx, FrameTypeBoardMutate, req); err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case resp := <-ch:
		if resp.Conflict {
			return &resp, ErrBoardRevConflict
		}
		if resp.Error != "" {
			return &resp, errors.New(resp.Error)
		}
		return &resp, nil
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	}
}

// SwitchTopic sends `room.topic_switch` and awaits the Hub's response.
func (c *Client) SwitchTopic(ctx context.Context, req TopicSwitchPayload) (*TopicSwitchPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.RoomID = c.roomID
	if req.ClientReqID == "" {
		req.ClientReqID = "treq_" + storage.NewID()
	}
	ch := make(chan TopicSwitchPayload, 1)
	c.reqMu.Lock()
	c.topicWaiter[req.ClientReqID] = ch
	c.reqMu.Unlock()
	defer func() {
		c.reqMu.Lock()
		delete(c.topicWaiter, req.ClientReqID)
		c.reqMu.Unlock()
	}()

	if err := c.writeFrame(ctx, FrameTypeTopicSwitch, req); err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case resp := <-ch:
		if resp.Error != "" {
			return &resp, errors.New(resp.Error)
		}
		return &resp, nil
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	}
}

// SendControl sends a `room.control` frame to the Hub.
func (c *Client) SendControl(ctx context.Context, ctrl ControlPayload) error {
	ctrl.RoomID = c.roomID
	return c.writeFrame(ctx, FrameTypeControl, ctrl)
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
	var (
		conn *websocket.Conn
		err  error
	)
	if c.dialFunc != nil {
		conn, err = c.dialFunc(dialCtx)
	} else {
		conn, _, err = websocket.Dial(dialCtx, c.hubURL, nil)
	}
	dialCancel()
	if err != nil {
		return false, false
	}
	conn.SetReadLimit(24 * 1024 * 1024)

	c.mu.Lock()
	user := c.user
	seats := make([]SeatCard, 0, len(c.seats))
	for _, s := range c.seats {
		seats = append(seats, s)
	}
	lastSeq := c.lastSeq
	c.mu.Unlock()

	joinFrame, err := EncodeFrame(FrameTypeJoin, JoinPayload{
		RoomID:    c.roomID,
		JoinToken: c.joinToken,
		AuthToken: c.authToken,
		NodeID:    c.nodeID,
		User:      user,
		Seats:     seats,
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

	snapCtx, snapCancel := context.WithTimeout(c.ctx, hubHandshakeTimeout)
	_, snapRaw, snapErr := conn.Read(snapCtx)
	snapCancel()
	if snapErr != nil {
		status := websocket.CloseStatus(snapErr)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if status == websocket.StatusPolicyViolation {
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
		case FrameTypeSeatManage:
			if f.SeatManage != nil && c.callbacks.OnSeatManage != nil {
				c.callbacks.OnSeatManage(*f.SeatManage)
			}
		case FrameTypeParticipant:
			if f.Participant != nil && c.callbacks.OnParticipant != nil {
				c.callbacks.OnParticipant(*f.Participant)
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
		case FrameTypeBoardSync:
			if f.BoardSync != nil {
				if f.BoardSync.ClientReqID != "" {
					c.reqMu.Lock()
					ch := c.boardWaiter[f.BoardSync.ClientReqID]
					c.reqMu.Unlock()
					if ch != nil {
						select {
						case ch <- *f.BoardSync:
						default:
						}
					}
				}
				if !f.BoardSync.Conflict && c.callbacks.OnBoardSync != nil {
					c.callbacks.OnBoardSync(*f.BoardSync)
				}
			}
		case FrameTypeTopicSwitch:
			if f.TopicSwitch != nil {
				if f.TopicSwitch.ClientReqID != "" {
					c.reqMu.Lock()
					ch := c.topicWaiter[f.TopicSwitch.ClientReqID]
					c.reqMu.Unlock()
					if ch != nil {
						select {
						case ch <- *f.TopicSwitch:
						default:
						}
					}
				}
				if f.TopicSwitch.Error == "" && c.callbacks.OnTopicSwitch != nil {
					c.callbacks.OnTopicSwitch(*f.TopicSwitch)
				}
			}
		case FrameTypeControl:
			if f.Control != nil && c.callbacks.OnControl != nil {
				c.callbacks.OnControl(*f.Control)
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
