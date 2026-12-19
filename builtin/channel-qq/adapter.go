package channelqq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ChannelKey = "qq"
	ChannelID  = "channel:qq"

	defaultQQAPIBase  = "https://api.sgroup.qq.com"
	defaultQQTokenURL = "https://bots.qq.com/app/getAppAccessToken"

	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opResume         = 6
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatAck   = 11

	intentPublicGuildMessages = 1 << 30
	intentDirectMessage       = 1 << 12
	intentGroupAndC2C         = 1 << 25
	intentInteraction         = 1 << 26

	maxQQMessageRunes    = 2000
	maxInboundMediaBytes = 15 * 1024 * 1024
)

var (
	qqMentionRE = regexp.MustCompile(`<@![^>]+>\s*`)
	qqURLRE     = regexp.MustCompile(`https?://[^\s<>"]+`)
)

// Descriptor returns the canonical ChannelDescriptor for the built-in QQ Bot driver.
func Descriptor() channel.ChannelDescriptor {
	return channel.ChannelDescriptor{
		Key:         ChannelKey,
		ChannelID:   ChannelID,
		Name:        "QQ Bot",
		Description: "Official QQ Open Platform Bot over WebSocket Gateway supporting C2C direct messages, Group @ messages, Guild channels, and C2C streaming.",
		Source:      "builtin",
		Capabilities: []string{
			"streaming",
			"approval_card",
			"media",
			"websocket",
		},
		SecretFields: []string{
			"client_secret",
		},
		DefaultOptions: map[string]any{
			"app_id":           "",
			"markdown_enabled": true,
			"ack_message":      "",
			"api_base":         "",
		},
	}
}

// Config holds normalized QQ Bot adapter settings.
type Config struct {
	AppID            string
	ClientSecret     string
	APIBase          string // optional override (e.g. sandbox https://sandbox.api.sgroup.qq.com)
	TokenURL         string // optional override for testing
	MarkdownEnabled  bool
	StreamingEnabled bool
	AckMessage       string
	MediaDir         string
	LogMgr           *logging.Manager
	HTTPClient       *http.Client
}

// Factory implements channel.DriverFactory for registering QQ Bot with channel.Manager.
func Factory(deps channel.DriverDeps, cfg config.ChannelConfig, secrets map[string]string) (sdk.ChannelAdapter, error) {
	appID := strings.TrimSpace(stringOpt(cfg.Options, "app_id"))
	secret := strings.TrimSpace(secrets["client_secret"])
	if appID == "" || secret == "" {
		return nil, errors.New("qq: app_id and client_secret are required")
	}
	return NewAdapter(Config{
		AppID:            appID,
		ClientSecret:     secret,
		APIBase:          strings.TrimSpace(stringOpt(cfg.Options, "api_base")),
		MarkdownEnabled:  boolOpt(cfg.Options, "markdown_enabled", true),
		StreamingEnabled: cfg.Display.StreamingEnabled,
		AckMessage:       strings.TrimSpace(stringOpt(cfg.Options, "ack_message")),
		MediaDir:         deps.MediaDir,
		LogMgr:           deps.LogMgr,
	}), nil
}

type qqStreamState struct {
	streamMsgID string
	index       int
	openID      string
	replyMsgID  string
	lastText    string
	mu          sync.Mutex
}

// Adapter implements Owl's pure-Go QQ Open Platform Bot WebSocket adapter.
type Adapter struct {
	cfg      Config
	apiBase  string
	tokenURL string
	http     *http.Client

	mu            sync.RWMutex
	started       bool
	onEvent       func(sdk.ChannelEvent)
	statusHandler func(sdk.ChannelStatusSnapshot)
	status        sdk.ChannelStatusSnapshot
	botID         string
	botName       string

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time

	seqMu  sync.Mutex
	msgSeq map[string]int

	wsMu        sync.Mutex
	wsSessionID string
	wsLastSeq   int64

	runCtx    context.Context
	runCancel context.CancelFunc
	wg        sync.WaitGroup

	streamMu      sync.Mutex
	activeStreams map[string]*qqStreamState
}

var (
	_ sdk.ChannelAdapter                  = (*Adapter)(nil)
	_ sdk.StreamingChannelAdapter         = (*Adapter)(nil)
	_ sdk.ApprovalResolvingChannelAdapter = (*Adapter)(nil)
	_ sdk.StatusReportingChannelAdapter   = (*Adapter)(nil)
	_ sdk.StatusCallbackChannelAdapter    = (*Adapter)(nil)
	_ sdk.TestableChannelAdapter          = (*Adapter)(nil)
)

// NewAdapter constructs a new pure-Go QQ Bot adapter.
func NewAdapter(cfg Config) *Adapter {
	apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	if apiBase == "" {
		apiBase = defaultQQAPIBase
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = defaultQQTokenURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	return &Adapter{
		cfg:           cfg,
		apiBase:       apiBase,
		tokenURL:      tokenURL,
		http:          client,
		msgSeq:        make(map[string]int),
		activeStreams: make(map[string]*qqStreamState),
		status: sdk.ChannelStatusSnapshot{
			ChannelID: ChannelID,
			State:     sdk.ChannelStateStopped,
		},
	}
}

func (a *Adapter) ID() string { return ChannelID }

func (a *Adapter) SetStatusHandler(fn func(sdk.ChannelStatusSnapshot)) {
	a.mu.Lock()
	a.statusHandler = fn
	a.mu.Unlock()
}

func (a *Adapter) Status() sdk.ChannelStatusSnapshot {
	a.mu.RLock()
	snap := a.status
	a.mu.RUnlock()
	return snap
}

func (a *Adapter) updateStatus(state sdk.ChannelHealthState, errMsg string) {
	a.mu.Lock()
	snap := a.status
	snap.ChannelID = ChannelID
	snap.State = state
	snap.LastError = errMsg
	if a.botID != "" {
		snap.BotID = a.botID
	}
	if a.botName != "" {
		snap.BotName = a.botName
	}
	if state == sdk.ChannelStateConnected && snap.ConnectedAt == 0 {
		snap.ConnectedAt = time.Now().UnixMilli()
	}
	if state == sdk.ChannelStateStopped {
		snap.ConnectedAt = 0
	}
	a.status = snap
	cb := a.statusHandler
	a.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// TestConnection verifies app_id/client_secret via getAppAccessToken and queries /gateway.
func (a *Adapter) TestConnection(ctx context.Context) (map[string]any, error) {
	if strings.TrimSpace(a.cfg.AppID) == "" || strings.TrimSpace(a.cfg.ClientSecret) == "" {
		return nil, errors.New("qq: app_id and client_secret are required")
	}
	if _, err := a.getAccessToken(ctx, true); err != nil {
		return nil, err
	}
	gwURL, err := a.fetchGatewayURL(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"app_id":      a.cfg.AppID,
		"api_base":    a.apiBase,
		"gateway_url": gwURL,
	}, nil
}

// Start authenticates, resolves the QQ WebSocket gateway URL, and starts the supervised loop.
func (a *Adapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(a.cfg.AppID) == "" || strings.TrimSpace(a.cfg.ClientSecret) == "" {
		return errors.New("qq: app_id and client_secret are required")
	}
	a.updateStatus(sdk.ChannelStateConnecting, "")

	if _, err := a.getAccessToken(ctx, true); err != nil {
		a.updateStatus(sdk.ChannelStateError, err.Error())
		return err
	}
	gwURL, err := a.fetchGatewayURL(ctx)
	if err != nil {
		a.updateStatus(sdk.ChannelStateError, err.Error())
		return err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.onEvent = onEvent
	a.started = true
	a.runCtx = runCtx
	a.runCancel = cancel
	a.mu.Unlock()

	a.wg.Add(1)
	go a.superviseLoop(runCtx, gwURL)
	return nil
}

// Stop closes the QQ WebSocket gateway loop cleanly.
func (a *Adapter) Stop(ctx context.Context) error {
	a.mu.Lock()
	cancel := a.runCancel
	a.runCancel = nil
	a.started = false
	a.onEvent = nil
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
	case <-ctx.Done():
	}

	a.updateStatus(sdk.ChannelStateStopped, "")
	return nil
}

func (a *Adapter) VerifyOperator(_ context.Context, channelUserID string) (bool, error) {
	return strings.TrimSpace(channelUserID) != "", nil
}

// ---------------------------------------------------------------------------
// QQ WebSocket Gateway Supervisor
// ---------------------------------------------------------------------------

type qqPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int64          `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
	ID string          `json:"id,omitempty"`
}

func (a *Adapter) superviseLoop(ctx context.Context, initialGW string) {
	defer a.wg.Done()

	delays := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
	}
	attempt := 0
	gwURL := initialGW

	for ctx.Err() == nil {
		if gwURL == "" {
			a.updateStatus(sdk.ChannelStateReconnecting, "")
			var err error
			gwURL, err = a.fetchGatewayURL(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				a.updateStatus(sdk.ChannelStateReconnecting, err.Error())
				delay := delays[minInt(attempt, len(delays)-1)]
				attempt++
				if !sleepCtx(ctx, delay) {
					return
				}
				continue
			}
		}

		connectedAt := time.Now()
		err := a.runWSConnection(ctx, gwURL)
		gwURL = ""
		if ctx.Err() != nil {
			return
		}
		if time.Since(connectedAt) > 15*time.Second {
			attempt = 0
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		a.updateStatus(sdk.ChannelStateReconnecting, errMsg)
		delay := delays[minInt(attempt, len(delays)-1)]
		attempt++
		a.logger(ctx).Warn("qq ws disconnected; reconnecting", slog.String("error", errMsg), slog.Duration("backoff", delay))
		if !sleepCtx(ctx, delay) {
			return
		}
	}
}

func (a *Adapter) runWSConnection(ctx context.Context, gwURL string) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dialCtx, gwURL, &websocket.DialOptions{
		HTTPClient: a.http,
	})
	cancelDial()
	if err != nil {
		return fmt.Errorf("qq dial ws: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(4 * 1024 * 1024)

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wCtx, cancelW := context.WithTimeout(ctx, 10*time.Second)
		defer cancelW()
		return conn.Write(wCtx, websocket.MessageText, raw)
	}

	hbCtx, cancelHB := context.WithCancel(ctx)
	defer cancelHB()
	var hbStarted sync.Once

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame qqPayload
		if err := json.Unmarshal(data, &frame); err != nil {
			continue
		}
		if frame.S != nil && *frame.S > 0 {
			a.wsMu.Lock()
			a.wsLastSeq = *frame.S
			a.wsMu.Unlock()
		}

		switch frame.Op {
		case opHello:
			var hello struct {
				HeartbeatInterval int `json:"heartbeat_interval"`
			}
			_ = json.Unmarshal(frame.D, &hello)
			hbInterval := time.Duration(hello.HeartbeatInterval) * time.Millisecond
			if hbInterval < 5*time.Second || hbInterval > 120*time.Second {
				hbInterval = 30 * time.Second
			}

			tok, tokErr := a.getAccessToken(ctx, false)
			if tokErr != nil {
				return tokErr
			}

			a.wsMu.Lock()
			resumeSID := a.wsSessionID
			resumeSeq := a.wsLastSeq
			a.wsMu.Unlock()

			if resumeSID != "" && resumeSeq > 0 {
				if err := sendJSON(map[string]any{
					"op": opResume,
					"d": map[string]any{
						"token":      "QQBot " + tok,
						"session_id": resumeSID,
						"seq":        resumeSeq,
					},
				}); err != nil {
					return err
				}
			} else {
				intents := intentGroupAndC2C | intentPublicGuildMessages | intentDirectMessage | intentInteraction
				if err := sendJSON(map[string]any{
					"op": opIdentify,
					"d": map[string]any{
						"token":   "QQBot " + tok,
						"intents": intents,
						"shard":   []int{0, 1},
					},
				}); err != nil {
					return err
				}
			}

			hbStarted.Do(func() {
				go func() {
					ticker := time.NewTicker(hbInterval)
					defer ticker.Stop()
					for {
						select {
						case <-hbCtx.Done():
							return
						case <-ticker.C:
							a.wsMu.Lock()
							seq := a.wsLastSeq
							a.wsMu.Unlock()
							var d any
							if seq > 0 {
								d = seq
							}
							if err := sendJSON(map[string]any{"op": opHeartbeat, "d": d}); err != nil {
								_ = conn.CloseNow()
								return
							}
						}
					}
				}()
			})

		case opHeartbeatAck:
			// Healthy heartbeat acknowledged.

		case opReconnect:
			return errors.New("qq gateway requested reconnect")

		case opInvalidSession:
			a.wsMu.Lock()
			a.wsSessionID = ""
			a.wsLastSeq = 0
			a.wsMu.Unlock()
			a.clearTokenCache()
			return errors.New("qq gateway invalid session")

		case opDispatch:
			a.handleDispatch(ctx, frame.T, frame.ID, frame.D)
		}
	}
}

func (a *Adapter) handleDispatch(ctx context.Context, eventType, dispatchID string, raw json.RawMessage) {
	a.mu.Lock()
	a.status.LastEventAt = time.Now().UnixMilli()
	a.mu.Unlock()

	switch eventType {
	case "READY":
		var ready struct {
			SessionID string `json:"session_id"`
			User      struct {
				ID       string `json:"id"`
				Username string `json:"username"`
			} `json:"user"`
		}
		if err := json.Unmarshal(raw, &ready); err == nil {
			a.wsMu.Lock()
			a.wsSessionID = ready.SessionID
			a.wsMu.Unlock()
			a.mu.Lock()
			a.botID = ready.User.ID
			a.botName = ready.User.Username
			a.mu.Unlock()
		}
		a.updateStatus(sdk.ChannelStateConnected, "")

	case "RESUMED":
		a.updateStatus(sdk.ChannelStateConnected, "")

	case "C2C_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE", "GROUP_MESSAGE_CREATE", "AT_MESSAGE_CREATE", "DIRECT_MESSAGE_CREATE":
		go a.handleInboundMessage(ctx, eventType, dispatchID, raw)

	case "INTERACTION_CREATE":
		go a.handleInteraction(ctx, dispatchID, raw)
	}
}

type qqInboundMsg struct {
	ID          string `json:"id"`
	Content     string `json:"content"`
	Timestamp   string `json:"timestamp"`
	GroupOpenID string `json:"group_openid"`
	ChannelID   string `json:"channel_id"`
	GuildID     string `json:"guild_id"`
	Author      struct {
		ID           string `json:"id"`
		UserOpenID   string `json:"user_openid"`
		MemberOpenID string `json:"member_openid"`
		Username     string `json:"username"`
	} `json:"author"`
	Attachments []struct {
		URL         string `json:"url"`
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
	} `json:"attachments"`
}

func (a *Adapter) handleInboundMessage(ctx context.Context, eventType, dispatchID string, raw json.RawMessage) {
	var msg qqInboundMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}

	a.mu.RLock()
	onEvent := a.onEvent
	a.mu.RUnlock()
	if onEvent == nil {
		return
	}

	var (
		msgType   string
		chatType  string
		senderID  string
		extChatID string
		mentioned bool
	)

	switch eventType {
	case "C2C_MESSAGE_CREATE":
		msgType = "c2c"
		chatType = "dm"
		senderID = firstNonEmpty(msg.Author.UserOpenID, msg.Author.ID)
		extChatID = "c2c:" + senderID
		mentioned = true
	case "GROUP_AT_MESSAGE_CREATE", "GROUP_MESSAGE_CREATE":
		msgType = "group"
		chatType = "group"
		senderID = firstNonEmpty(msg.Author.MemberOpenID, msg.Author.ID)
		extChatID = "group:" + strings.TrimSpace(msg.GroupOpenID)
		mentioned = eventType == "GROUP_AT_MESSAGE_CREATE"
	case "AT_MESSAGE_CREATE":
		msgType = "guild"
		chatType = "guild"
		senderID = firstNonEmpty(msg.Author.ID, msg.Author.Username)
		extChatID = "guild:" + strings.TrimSpace(msg.ChannelID)
		mentioned = true
	case "DIRECT_MESSAGE_CREATE":
		msgType = "dm"
		chatType = "dm"
		senderID = firstNonEmpty(msg.Author.ID, msg.Author.Username)
		extChatID = "dm:" + strings.TrimSpace(msg.GuildID)
		mentioned = true
	default:
		return
	}

	text := strings.TrimSpace(qqMentionRE.ReplaceAllString(msg.Content, ""))

	var attachments []sdk.ChannelAttachment
	for _, att := range msg.Attachments {
		if strings.TrimSpace(att.URL) == "" {
			continue
		}
		if localPath, err := a.downloadAttachment(ctx, att.URL, att.Filename, att.ContentType); err == nil && localPath != "" {
			kind := "file"
			if strings.HasPrefix(strings.ToLower(att.ContentType), "image/") {
				kind = "image"
			}
			attachments = append(attachments, sdk.ChannelAttachment{
				Kind:      kind,
				Path:      localPath,
				Filename:  att.Filename,
				MIMEType:  att.ContentType,
				SizeBytes: att.Size,
			})
		}
	}

	if text == "" && len(attachments) == 0 {
		return
	}

	meta := map[string]string{
		"qq_message_type": msgType,
		"qq_sender_id":    senderID,
		"qq_group_openid": strings.TrimSpace(msg.GroupOpenID),
		"qq_channel_id":   strings.TrimSpace(msg.ChannelID),
		"qq_guild_id":     strings.TrimSpace(msg.GuildID),
		"qq_msg_id":       strings.TrimSpace(msg.ID),
	}

	// Optional immediate acknowledgment message for responsive UX in QQ.
	if ack := strings.TrimSpace(a.cfg.AckMessage); ack != "" && !strings.HasPrefix(text, "/") {
		_ = a.sendPassiveText(ctx, extChatID, msg.ID, meta, ack, false)
	}

	eventID := firstNonEmpty(strings.TrimSpace(dispatchID), strings.TrimSpace(msg.ID))
	onEvent(sdk.ChannelEvent{
		EventID:        "qq:" + eventID,
		MessageID:      strings.TrimSpace(msg.ID),
		ChannelID:      ChannelID,
		ExternalChatID: extChatID,
		ChatType:       chatType,
		SenderID:       senderID,
		SenderName:     strings.TrimSpace(msg.Author.Username),
		Mentioned:      mentioned,
		Kind:           channel.EventKindMessage,
		Text:           text,
		Attachments:    attachments,
		Metadata:       meta,
		Timestamp:      time.Now().UnixMilli(),
	})
}

func (a *Adapter) handleInteraction(ctx context.Context, dispatchID string, raw json.RawMessage) {
	var inter struct {
		ID           string `json:"id"`
		GroupOpenID  string `json:"group_openid"`
		GroupMember  string `json:"group_member_openid"`
		UserOpenID   string `json:"user_openid"`
		ChannelID    string `json:"channel_id"`
		GuildID      string `json:"guild_id"`
		Data         struct {
			Resolved struct {
				ButtonData string `json:"button_data"`
			} `json:"resolved"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &inter); err != nil {
		return
	}
	if inter.ID != "" {
		// Acknowledge interaction promptly (HTTP PUT /interactions/{id} code=0).
		_ = a.doAPI(ctx, http.MethodPut, "/interactions/"+inter.ID, map[string]int{"code": 0}, nil)
	}
	btn := strings.TrimSpace(inter.Data.Resolved.ButtonData)
	if !strings.HasPrefix(btn, "owl_ap:") {
		return
	}
	parts := strings.SplitN(btn, ":", 3)
	if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
		return
	}
	approved := parts[1] == "a" || parts[1] == "s"
	allowSession := parts[1] == "s"
	approvalID := strings.TrimSpace(parts[2])

	senderID := firstNonEmpty(inter.GroupMember, inter.UserOpenID)
	extChatID := ""
	if inter.GroupOpenID != "" {
		extChatID = "group:" + inter.GroupOpenID
	} else if inter.UserOpenID != "" {
		extChatID = "c2c:" + inter.UserOpenID
	} else if inter.ChannelID != "" {
		extChatID = "guild:" + inter.ChannelID
	} else if inter.GuildID != "" {
		extChatID = "dm:" + inter.GuildID
	}

	a.mu.RLock()
	onEvent := a.onEvent
	a.mu.RUnlock()
	if onEvent == nil {
		return
	}
	actPayload, _ := json.Marshal(channel.ApprovalActionPayload{
		ApprovalID:   approvalID,
		Approved:     approved,
		AllowSession: allowSession,
	})
	onEvent(sdk.ChannelEvent{
		EventID:        "qq:inter:" + firstNonEmpty(dispatchID, inter.ID),
		ChannelID:      ChannelID,
		ExternalChatID: extChatID,
		SenderID:       senderID,
		Kind:           channel.EventKindApprovalAction,
		Payload:        actPayload,
		Timestamp:      time.Now().UnixMilli(),
	})
}

// ---------------------------------------------------------------------------
// Outbound Messages, C2C Streaming & Approval Prompts
// ---------------------------------------------------------------------------

func resolveQQSendEndpoint(externalChatID string, meta map[string]string) (msgType, endpoint, targetID string, err error) {
	if meta != nil {
		msgType = strings.TrimSpace(meta["qq_message_type"])
	}
	ext := strings.TrimSpace(externalChatID)
	if prefix, rest, ok := strings.Cut(ext, ":"); ok {
		if msgType == "" {
			msgType = prefix
		}
		targetID = strings.TrimSpace(rest)
	} else {
		targetID = ext
	}
	if msgType == "" {
		msgType = "c2c"
	}

	switch msgType {
	case "c2c":
		id := firstNonEmpty(targetID, metaVal(meta, "qq_sender_id"))
		if id == "" {
			return "", "", "", errors.New("qq: missing c2c openid")
		}
		return "c2c", "/v2/users/" + id + "/messages", id, nil
	case "group":
		id := firstNonEmpty(targetID, metaVal(meta, "qq_group_openid"))
		if id == "" {
			return "", "", "", errors.New("qq: missing group_openid")
		}
		return "group", "/v2/groups/" + id + "/messages", id, nil
	case "guild":
		id := firstNonEmpty(targetID, metaVal(meta, "qq_channel_id"))
		if id == "" {
			return "", "", "", errors.New("qq: missing guild channel_id")
		}
		return "guild", "/channels/" + id + "/messages", id, nil
	case "dm":
		id := firstNonEmpty(targetID, metaVal(meta, "qq_guild_id"))
		if id == "" {
			return "", "", "", errors.New("qq: missing dm guild_id")
		}
		return "dm", "/dms/" + id + "/messages", id, nil
	default:
		return "", "", "", fmt.Errorf("qq: unsupported message type %q", msgType)
	}
}

func (a *Adapter) nextMsgSeq(key string) int {
	a.seqMu.Lock()
	defer a.seqMu.Unlock()
	if len(a.msgSeq) > 1000 {
		a.msgSeq = make(map[string]int)
	}
	a.msgSeq[key]++
	return a.msgSeq[key]
}

// SendMessage sends chunked text or markdown messages back to the QQ C2C/Group/Guild route.
func (a *Adapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	replyMsgID := firstNonEmpty(strings.TrimSpace(msg.ReplyToMessageID), metaVal(msg.Metadata, "qq_msg_id"))
	chunks := splitRunes(text, maxQQMessageRunes)
	for _, chunk := range chunks {
		if err := a.sendPassiveText(ctx, msg.ExternalChatID, replyMsgID, msg.Metadata, chunk, a.cfg.MarkdownEnabled); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) sendPassiveText(ctx context.Context, externalChatID, replyMsgID string, meta map[string]string, text string, tryMarkdown bool) error {
	msgType, endpoint, _, err := resolveQQSendEndpoint(externalChatID, meta)
	if err != nil {
		return err
	}

	// Guild/DM v1 API uses {"content": ..., "msg_id": ...}.
	if msgType == "guild" || msgType == "dm" {
		body := map[string]any{"content": text}
		if replyMsgID != "" {
			body["msg_id"] = replyMsgID
		}
		return a.doAPI(ctx, http.MethodPost, endpoint, body, nil)
	}

	// C2C / Group v2 API supports msg_type=2 (markdown) with fallback to msg_type=0 (plain text).
	seqKey := firstNonEmpty(replyMsgID, externalChatID)
	if tryMarkdown {
		body := map[string]any{
			"msg_type": 2,
			"markdown": map[string]string{"content": text},
			"msg_seq":  a.nextMsgSeq(seqKey),
		}
		if replyMsgID != "" {
			body["msg_id"] = replyMsgID
		}
		if err := a.doAPI(ctx, http.MethodPost, endpoint, body, nil); err == nil {
			return nil
		}
	}

	plainBody := map[string]any{
		"msg_type": 0,
		"content":  text,
		"msg_seq":  a.nextMsgSeq(seqKey),
	}
	if replyMsgID != "" {
		plainBody["msg_id"] = replyMsgID
	}
	err = a.doAPI(ctx, http.MethodPost, endpoint, plainBody, nil)
	if err != nil && isQQURLRestrictedError(err) {
		// QQ restricts raw URLs in unverified bots; strip schemes/dots gracefully and retry once.
		plainBody["content"] = sanitizeQQUrls(text)
		plainBody["msg_seq"] = a.nextMsgSeq(seqKey)
		return a.doAPI(ctx, http.MethodPost, endpoint, plainBody, nil)
	}
	return err
}

// SendStreamChunk implements QQ C2C passive replace-mode streaming (matching QwenPaw's QQ stream driver).
// Group/Guild/DM routes return an error so Gateway cleanly falls back to completed SendMessage.
func (a *Adapter) SendStreamChunk(ctx context.Context, chunk sdk.ChannelStreamChunk) error {
	msgType, _, openID, err := resolveQQSendEndpoint(chunk.ExternalChatID, chunk.Metadata)
	if err != nil || msgType != "c2c" {
		return errors.New("qq: streaming is supported for c2c direct chats only")
	}
	replyMsgID := firstNonEmpty(strings.TrimSpace(chunk.ReplyToMessageID), metaVal(chunk.Metadata, "qq_msg_id"))
	if replyMsgID == "" {
		return errors.New("qq: c2c stream requires inbound msg_id")
	}

	key := chunk.ExternalChatID + "\x00" + chunk.RunID
	text := formatQQStreamText(chunk.AccumulatedContent, chunk.AccumulatedReasoning)

	switch chunk.Phase {
	case "start":
		// Lazy open: do not send empty placeholders (QQ replace streams require prefix preservation).
		a.streamMu.Lock()
		a.activeStreams[key] = &qqStreamState{
			openID:     openID,
			replyMsgID: replyMsgID,
		}
		a.streamMu.Unlock()
		if text != "" {
			return a.sendQQStreamSlice(ctx, key, text, false)
		}
		return nil

	case "delta":
		if text == "" {
			return nil
		}
		return a.sendQQStreamSlice(ctx, key, text, false)

	case "end":
		err := a.sendQQStreamSlice(ctx, key, text, true)
		a.streamMu.Lock()
		delete(a.activeStreams, key)
		a.streamMu.Unlock()
		return err
	}
	return nil
}

func (a *Adapter) sendQQStreamSlice(ctx context.Context, key, text string, final bool) error {
	a.streamMu.Lock()
	st := a.activeStreams[key]
	a.streamMu.Unlock()
	if st == nil {
		return errors.New("qq: no active c2c stream")
	}
	st.mu.Lock()
	defer st.mu.Unlock()

	if text == "" {
		text = st.lastText
	}
	if text == "" {
		return errors.New("qq: empty stream payload")
	}
	// Preserve previously delivered prefix if text was normalized.
	if st.lastText != "" && !strings.HasPrefix(text, st.lastText) && !final {
		return nil
	}

	stateCode := 1
	if final {
		stateCode = 10
	}
	st.index++
	streamObj := map[string]any{
		"state": stateCode,
		"index": st.index,
		"reset": true,
	}
	if st.streamMsgID != "" {
		streamObj["id"] = st.streamMsgID
	}

	body := map[string]any{
		"msg_type": 0,
		"content":  truncateRunes(text, maxQQMessageRunes),
		"msg_id":   st.replyMsgID,
		"msg_seq":  a.nextMsgSeq(st.replyMsgID),
		"stream":   streamObj,
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := a.doAPI(ctx, http.MethodPost, "/v2/users/"+st.openID+"/messages", body, &resp); err != nil {
		return err
	}
	if st.streamMsgID == "" && resp.ID != "" {
		st.streamMsgID = resp.ID
	}
	st.lastText = text
	return nil
}

func formatQQStreamText(content, reasoning string) string {
	c := strings.TrimSpace(content)
	r := strings.TrimSpace(reasoning)
	if r == "" {
		return c
	}
	rTrunc := truncateRunes(r, 600)
	if c == "" {
		return "💭 Thinking\n" + rTrunc
	}
	return "💭 Thinking\n" + rTrunc + "\n\n" + c
}

// SendApprovalCard delivers a clear structured approval prompt with /approve and /reject commands.
func (a *Adapter) SendApprovalCard(ctx context.Context, req sdk.ApprovalRequest) error {
	shortID := req.ID
	if len(shortID) > 10 {
		shortID = shortID[:10]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🛡️ Owl 工具审批请求 (%s)\n", req.RiskLevel)
	fmt.Fprintf(&b, "工具: %s\n", req.ToolName)
	if len(req.Summary) > 0 {
		var m map[string]any
		if err := json.Unmarshal(req.Summary, &m); err == nil {
			if cmd, ok := m["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				fmt.Fprintf(&b, "命令: %s\n", truncateRunes(strings.TrimSpace(cmd), 600))
			} else if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
				fmt.Fprintf(&b, "路径: %s\n", strings.TrimSpace(p))
			}
		}
	}
	fmt.Fprintf(&b, "回复 `/approve %s` 批准", shortID)
	if req.RiskLevel == sdk.RiskL2Session {
		fmt.Fprintf(&b, "（或 `/approve %s session` 本会话放行）", shortID)
	}
	fmt.Fprintf(&b, "，或回复 `/reject %s` 拒绝。", shortID)

	return a.sendPassiveText(ctx, req.ExternalChatID, req.ReplyToMessageID, req.Metadata, b.String(), false)
}

// ResolveApprovalCard sends a concise approval outcome notice on QQ.
func (a *Adapter) ResolveApprovalCard(ctx context.Context, req sdk.ApprovalRequest, resolution sdk.ApprovalResolution) error {
	statusText := "已取消"
	switch resolution.Status {
	case sdk.ApprovalApproved:
		statusText = "✅ 已批准"
	case sdk.ApprovalRejected:
		statusText = "❌ 已拒绝"
		if reason := strings.TrimSpace(resolution.RejectReason); reason != "" {
			statusText += "（" + reason + "）"
		}
	}
	text := fmt.Sprintf("审批结果 [%s]: %s", req.ToolName, statusText)
	if ch := strings.TrimSpace(resolution.OperatorChannel); ch != "" {
		text += fmt.Sprintf("（来源: %s）", ch)
	}
	return a.sendPassiveText(ctx, req.ExternalChatID, req.ReplyToMessageID, req.Metadata, text, false)
}

// ---------------------------------------------------------------------------
// QQ Open Platform Auth & HTTP Helpers
// ---------------------------------------------------------------------------

func (a *Adapter) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	a.tokenMu.Lock()
	if !forceRefresh && a.accessToken != "" && time.Now().Before(a.tokenExpiry) {
		tok := a.accessToken
		a.tokenMu.Unlock()
		return tok, nil
	}
	a.tokenMu.Unlock()

	body, _ := json.Marshal(map[string]string{
		"appId":        a.cfg.AppID,
		"clientSecret": a.cfg.ClientSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.tokenURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("qq: getAppAccessToken: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   any    `json:"expires_in"`
		Code        int    `json:"code"`
		Message     string `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode >= 400 || parsed.AccessToken == "" {
		return "", formatQQAPIError("getAppAccessToken", resp.StatusCode, parsed.Code, parsed.Message, string(raw))
	}

	expiresSec := 7200
	switch v := parsed.ExpiresIn.(type) {
	case float64:
		if v > 0 {
			expiresSec = int(v)
		}
	case string:
		var parsedInt int
		if _, err := fmt.Sscanf(v, "%d", &parsedInt); err == nil && parsedInt > 0 {
			expiresSec = parsedInt
		}
	}
	ttl := time.Duration(expiresSec)*time.Second - 5*time.Minute
	if ttl < time.Minute {
		ttl = time.Minute
	}
	a.tokenMu.Lock()
	a.accessToken = parsed.AccessToken
	a.tokenExpiry = time.Now().Add(ttl)
	a.tokenMu.Unlock()
	return parsed.AccessToken, nil
}

func (a *Adapter) clearTokenCache() {
	a.tokenMu.Lock()
	a.accessToken = ""
	a.tokenExpiry = time.Time{}
	a.tokenMu.Unlock()
}

func (a *Adapter) fetchGatewayURL(ctx context.Context) (string, error) {
	var resp struct {
		URL string `json:"url"`
	}
	if err := a.doAPI(ctx, http.MethodGet, "/gateway", nil, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.URL) == "" {
		return "", errors.New("qq: empty gateway url")
	}
	return strings.TrimSpace(resp.URL), nil
}

func (a *Adapter) doAPI(ctx context.Context, method, path string, body any, out any) error {
	tok, err := a.getAccessToken(ctx, false)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.apiBase+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "QQBot "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errBody struct {
			Code    int    `json:"code"`
			ErrCode int    `json:"err_code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rawResp, &errBody)
		code := errBody.Code
		if code == 0 {
			code = errBody.ErrCode
		}
		return formatQQAPIError(method+" "+path, resp.StatusCode, code, errBody.Message, string(rawResp))
	}
	if out != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, out); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) downloadAttachment(ctx context.Context, rawURL, filename, contentType string) (string, error) {
	if strings.TrimSpace(a.cfg.MediaDir) == "" {
		return "", nil
	}
	if strings.HasPrefix(rawURL, "//") {
		rawURL = "https:" + rawURL
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return "", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("qq attachment HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInboundMediaBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInboundMediaBytes {
		return "", err
	}
	if err := os.MkdirAll(a.cfg.MediaDir, 0o700); err != nil {
		return "", err
	}
	ext := filepath.Ext(filename)
	if ext == "" {
		if strings.Contains(strings.ToLower(contentType), "png") {
			ext = ".png"
		} else if strings.Contains(strings.ToLower(contentType), "jpeg") || strings.Contains(strings.ToLower(contentType), "jpg") {
			ext = ".jpg"
		} else {
			ext = ".bin"
		}
	}
	dst := filepath.Join(a.cfg.MediaDir, fmt.Sprintf("qq_%d%s", time.Now().UnixMilli(), ext))
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

func formatQQAPIError(op string, status, code int, message, raw string) error {
	hint := ""
	if code == 11298 || code == 40023002 || strings.Contains(message, "IP不在白名单") {
		hint = " (请将当前公网出口 IP 添加到 QQ 开放平台白名单)"
	}
	detail := strings.TrimSpace(message)
	if detail == "" {
		detail = strings.TrimSpace(raw)
	}
	return fmt.Errorf("qq %s failed (HTTP %d, code=%d): %s%s", op, status, code, detail, hint)
}

func isQQURLRestrictedError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "url") || strings.Contains(lower, "40054005") || strings.Contains(lower, "不允许")
}

func sanitizeQQUrls(text string) string {
	return qqURLRE.ReplaceAllStringFunc(text, func(u string) string {
		clean := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		return strings.ReplaceAll(clean, ".", " . ")
	})
}

func (a *Adapter) logger(ctx context.Context) *slog.Logger {
	if a.cfg.LogMgr != nil {
		return a.cfg.LogMgr.ForContext(ctx, "channel-qq")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func metaVal(m map[string]string, k string) string {
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[k])
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

func splitRunes(text string, maxRunes int) []string {
	r := []rune(text)
	if len(r) <= maxRunes {
		return []string{text}
	}
	var out []string
	for len(r) > 0 {
		if len(r) <= maxRunes {
			out = append(out, string(r))
			break
		}
		cut := maxRunes
		for i := maxRunes - 1; i > maxRunes/2; i-- {
			if r[i] == '\n' {
				cut = i + 1
				break
			}
		}
		out = append(out, string(r[:cut]))
		r = r[cut:]
	}
	return out
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func stringOpt(opts map[string]any, key string) string {
	if opts == nil {
		return ""
	}
	s, _ := opts[key].(string)
	return s
}

func boolOpt(opts map[string]any, key string, fallback bool) bool {
	if opts == nil {
		return fallback
	}
	if b, ok := opts[key].(bool); ok {
		return b
	}
	return fallback
}
