package channelfeishu

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ChannelKey = "feishu"
	ChannelID  = "channel:feishu"

	defaultFeishuBaseURL = "https://open.feishu.cn"
	defaultLarkBaseURL   = "https://open.larksuite.com"

	maxOutboundCardRunes = 24000
	maxInboundMediaBytes = 15 * 1024 * 1024
)

var feishuMentionPlaceholderRE = regexp.MustCompile(`@_user_\d+\s*`)

// Descriptor returns the canonical ChannelDescriptor for the built-in Feishu/Lark driver.
func Descriptor() channel.ChannelDescriptor {
	return channel.ChannelDescriptor{
		Key:         ChannelKey,
		ChannelID:   ChannelID,
		Name:        "Feishu / Lark",
		Description: "Feishu / Lark Bot over WebSocket long connection (zero public webhook needed) with CardKit streaming and interactive approval cards.",
		Source:      "builtin",
		Capabilities: []string{
			"streaming",
			"approval_card",
			"approval_resolve",
			"media",
			"websocket",
		},
		SecretFields: []string{
			"app_secret",
			"encrypt_key",
			"verification_token",
		},
		DefaultOptions: map[string]any{
			"app_id":                 "",
			"domain":                 "feishu",
			"share_session_in_group": false,
		},
	}
}

// Config holds normalized Feishu adapter settings.
type Config struct {
	AppID               string
	AppSecret           string
	EncryptKey          string
	VerificationToken   string
	Domain              string // "feishu" | "lark" | "https://..."
	ShareSessionInGroup bool
	StreamingEnabled    bool
	MediaDir            string
	LogMgr              *logging.Manager
	HTTPClient          *http.Client
}

// Factory implements channel.DriverFactory for registering Feishu with channel.Manager.
func Factory(deps channel.DriverDeps, cfg config.ChannelConfig, secrets map[string]string) (sdk.ChannelAdapter, error) {
	appID := strings.TrimSpace(stringOpt(cfg.Options, "app_id"))
	appSecret := strings.TrimSpace(secrets["app_secret"])
	if appID == "" || appSecret == "" {
		return nil, errors.New("feishu: app_id and app_secret are required")
	}
	domain := strings.TrimSpace(stringOpt(cfg.Options, "domain"))
	if domain == "" {
		domain = "feishu"
	}
	return NewAdapter(Config{
		AppID:               appID,
		AppSecret:           appSecret,
		EncryptKey:          strings.TrimSpace(secrets["encrypt_key"]),
		VerificationToken:   strings.TrimSpace(secrets["verification_token"]),
		Domain:              domain,
		ShareSessionInGroup: boolOpt(cfg.Options, "share_session_in_group", false),
		StreamingEnabled:    cfg.Display.StreamingEnabled,
		MediaDir:            deps.MediaDir,
		LogMgr:              deps.LogMgr,
	}), nil
}

type activeCardStream struct {
	cardID   string
	seq      int
	mu       sync.Mutex
	closed   bool
	lastText string
}

type sentApprovalCard struct {
	messageID string
	body      string
}

// Adapter implements Owl's pure-Go Feishu / Lark WebSocket channel adapter.
type Adapter struct {
	cfg     Config
	baseURL string
	http    *http.Client

	mu            sync.RWMutex
	started       bool
	onEvent       func(sdk.ChannelEvent)
	statusHandler func(sdk.ChannelStatusSnapshot)
	status        sdk.ChannelStatusSnapshot
	botOpenID     string
	botName       string

	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time

	runCtx    context.Context
	runCancel context.CancelFunc
	wg        sync.WaitGroup

	seqCounter atomic.Uint64
	combiner   *frameCombiner

	streamMu      sync.Mutex
	activeStreams map[string]*activeCardStream // key: externalChatID\0runID

	approvalMu    sync.Mutex
	approvalCards map[string]sentApprovalCard // key: approvalID
}

var (
	_ sdk.ChannelAdapter                  = (*Adapter)(nil)
	_ sdk.StreamingChannelAdapter         = (*Adapter)(nil)
	_ sdk.ApprovalResolvingChannelAdapter = (*Adapter)(nil)
	_ sdk.StatusReportingChannelAdapter   = (*Adapter)(nil)
	_ sdk.StatusCallbackChannelAdapter    = (*Adapter)(nil)
	_ sdk.TestableChannelAdapter          = (*Adapter)(nil)
)

// NewAdapter constructs a new pure-Go Feishu / Lark channel adapter.
func NewAdapter(cfg Config) *Adapter {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 25 * time.Second}
	}
	return &Adapter{
		cfg:           cfg,
		baseURL:       resolveFeishuBaseURL(cfg.Domain),
		http:          httpClient,
		combiner:      newFrameCombiner(),
		activeStreams: make(map[string]*activeCardStream),
		approvalCards: make(map[string]sentApprovalCard),
		status: sdk.ChannelStatusSnapshot{
			ChannelID: ChannelID,
			State:     sdk.ChannelStateStopped,
		},
	}
}

func resolveFeishuBaseURL(domain string) string {
	d := strings.TrimSpace(domain)
	switch strings.ToLower(d) {
	case "", "feishu":
		return defaultFeishuBaseURL
	case "lark":
		return defaultLarkBaseURL
	default:
		if strings.HasPrefix(d, "http://") || strings.HasPrefix(d, "https://") {
			return strings.TrimRight(d, "/")
		}
		return defaultFeishuBaseURL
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
	if a.botOpenID != "" {
		snap.BotID = a.botOpenID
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

// TestConnection validates app_id & app_secret by acquiring a tenant token and querying bot info.
func (a *Adapter) TestConnection(ctx context.Context) (map[string]any, error) {
	if strings.TrimSpace(a.cfg.AppID) == "" || strings.TrimSpace(a.cfg.AppSecret) == "" {
		return nil, errors.New("feishu: app_id and app_secret are required")
	}
	tok, err := a.getTenantToken(ctx, true)
	if err != nil {
		return nil, err
	}
	info, infoErr := a.fetchBotInfo(ctx, tok)
	details := map[string]any{
		"base_url": a.baseURL,
		"app_id":   a.cfg.AppID,
	}
	if infoErr == nil && info != nil {
		details["bot_name"] = info.AppName
		details["bot_open_id"] = info.OpenID
	}
	return details, nil
}

// Start validates credentials, connects to the Feishu WebSocket long-connection gateway,
// and launches a supervised reconnect loop.
func (a *Adapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(a.cfg.AppID) == "" || strings.TrimSpace(a.cfg.AppSecret) == "" {
		return errors.New("feishu: app_id and app_secret are required")
	}

	a.updateStatus(sdk.ChannelStateConnecting, "")

	tok, err := a.getTenantToken(ctx, true)
	if err != nil {
		a.updateStatus(sdk.ChannelStateError, err.Error())
		return err
	}
	if info, infoErr := a.fetchBotInfo(ctx, tok); infoErr == nil && info != nil {
		a.mu.Lock()
		a.botOpenID = info.OpenID
		a.botName = info.AppName
		a.mu.Unlock()
	}

	// Verify initial WS endpoint acquisition synchronously so invalid credentials or disabled
	// long-connection mode fail fast and clearly in the UI.
	ep, err := a.fetchWSEndpoint(ctx)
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
	go a.superviseLoop(runCtx, ep)
	return nil
}

// Stop gracefully closes the WebSocket loop and waits for worker goroutines to exit.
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

// VerifyOperator returns true for non-empty Feishu user open_ids (binding owner match is enforced by Gateway).
func (a *Adapter) VerifyOperator(_ context.Context, channelUserID string) (bool, error) {
	return strings.TrimSpace(channelUserID) != "", nil
}

// ---------------------------------------------------------------------------
// Feishu WebSocket Long Connection Supervisor
// ---------------------------------------------------------------------------

type wsEndpointResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		URL          string `json:"URL"`
		ClientConfig struct {
			ReconnectCount    int `json:"ReconnectCount"`
			ReconnectInterval int `json:"ReconnectInterval"`
			ReconnectNonce    int `json:"ReconnectNonce"`
			PingInterval      int `json:"PingInterval"`
		} `json:"ClientConfig"`
	} `json:"data"`
}

func (a *Adapter) fetchWSEndpoint(ctx context.Context) (*wsEndpointResp, error) {
	body, _ := json.Marshal(map[string]string{
		"AppID":     a.cfg.AppID,
		"AppSecret": a.cfg.AppSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/callback/ws/endpoint", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("locale", "zh")

	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feishu: ws endpoint request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("feishu: read ws endpoint response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("feishu: ws endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed wsEndpointResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("feishu: decode ws endpoint response: %w", err)
	}
	if parsed.Code != 0 || strings.TrimSpace(parsed.Data.URL) == "" {
		return nil, fmt.Errorf("feishu: ws endpoint rejected (code=%d): %s", parsed.Code, parsed.Msg)
	}
	return &parsed, nil
}

func (a *Adapter) superviseLoop(ctx context.Context, initialEP *wsEndpointResp) {
	defer a.wg.Done()

	backoff := time.Second
	ep := initialEP

	for ctx.Err() == nil {
		if ep == nil {
			a.updateStatus(sdk.ChannelStateReconnecting, "")
			var err error
			ep, err = a.fetchWSEndpoint(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				a.updateStatus(sdk.ChannelStateReconnecting, err.Error())
				a.logger(ctx).Warn("feishu ws endpoint retry failed", slog.String("error", err.Error()))
				if !sleepContext(ctx, backoff) {
					return
				}
				backoff = minDuration(backoff*2, 30*time.Second)
				continue
			}
		}

		connectedAt := time.Now()
		err := a.runWSConnection(ctx, ep)
		ep = nil
		if ctx.Err() != nil {
			return
		}

		if time.Since(connectedAt) > 15*time.Second {
			backoff = time.Second
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		a.updateStatus(sdk.ChannelStateReconnecting, errMsg)
		a.logger(ctx).Warn("feishu ws disconnected; reconnecting", slog.String("error", errMsg), slog.Duration("backoff", backoff))
		if !sleepContext(ctx, backoff) {
			return
		}
		backoff = minDuration(backoff*2, 30*time.Second)
	}
}

func (a *Adapter) runWSConnection(ctx context.Context, ep *wsEndpointResp) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dialCtx, ep.Data.URL, &websocket.DialOptions{
		HTTPClient: a.http,
	})
	cancelDial()
	if err != nil {
		return fmt.Errorf("dial ws: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(8 * 1024 * 1024)

	serviceID := extractServiceIDFromURL(ep.Data.URL)
	pingInterval := time.Duration(ep.Data.ClientConfig.PingInterval) * time.Second
	if pingInterval <= 0 || pingInterval > 120*time.Second {
		pingInterval = 90 * time.Second
	}

	a.updateStatus(sdk.ChannelStateConnected, "")

	var writeMu sync.Mutex
	writeFrame := func(f *wsFrame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		wCtx, cancelW := context.WithTimeout(ctx, 10*time.Second)
		defer cancelW()
		return conn.Write(wCtx, websocket.MessageBinary, encodeWSFrame(f))
	}

	// Heartbeat ping loop.
	pingCtx, cancelPing := context.WithCancel(ctx)
	defer cancelPing()
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-ticker.C:
				pingFrame := &wsFrame{
					SeqID:   a.seqCounter.Add(1),
					Service: serviceID,
					Method:  frameMethodControl,
					Headers: []wsHeader{{Key: "type", Value: frameTypePing}},
				}
				if err := writeFrame(pingFrame); err != nil {
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		if msgType != websocket.MessageBinary {
			continue
		}
		frame, err := decodeWSFrame(data)
		if err != nil {
			a.logger(ctx).Warn("feishu pbbp2 decode error", slog.String("error", err.Error()))
			continue
		}
		if frame.Method == frameMethodControl {
			// Handle server ping or pong control frames.
			if frame.getHeader("type") == frameTypePing {
				frame.setHeader("type", frameTypePong)
				_ = writeFrame(frame)
			}
			continue
		}
		if frame.Method != frameMethodData {
			continue
		}

		payload, complete := a.combiner.Combine(frame)
		if !complete {
			continue
		}

		frameType := frame.getHeader("type")
		startTS := time.Now()
		respCode, respData := a.handleDataFrame(ctx, frameType, payload)

		ackBody := map[string]any{
			"code":    respCode,
			"headers": map[string]string{},
		}
		if len(respData) > 0 {
			ackBody["data"] = base64.StdEncoding.EncodeToString(respData)
		}
		ackJSON, _ := json.Marshal(ackBody)

		ackFrame := &wsFrame{
			SeqID:           frame.SeqID,
			LogID:           frame.LogID,
			Service:         frame.Service,
			Method:          frame.Method,
			Headers:         append([]wsHeader(nil), frame.Headers...),
			PayloadEncoding: frame.PayloadEncoding,
			PayloadType:     frame.PayloadType,
			Payload:         ackJSON,
			LogIDNew:        frame.LogIDNew,
		}
		ackFrame.setHeader("biz_rt", strconv.FormatInt(time.Since(startTS).Milliseconds(), 10))
		if err := writeFrame(ackFrame); err != nil {
			return err
		}
	}
}

func (a *Adapter) handleDataFrame(ctx context.Context, frameType string, payload []byte) (int, []byte) {
	a.mu.Lock()
	a.status.LastEventAt = time.Now().UnixMilli()
	a.mu.Unlock()

	switch frameType {
	case frameTypeEvent:
		go a.handleEventPayload(ctx, payload)
		return http.StatusOK, nil
	case frameTypeCard:
		return a.handleCardActionPayload(ctx, payload)
	default:
		return http.StatusOK, nil
	}
}

// ---------------------------------------------------------------------------
// Inbound Event & Interactive Card Callback Handling
// ---------------------------------------------------------------------------

type feishuEventEnvelope struct {
	Schema string `json:"schema"`
	Header struct {
		EventID    string `json:"event_id"`
		EventType  string `json:"event_type"`
		CreateTime string `json:"create_time"`
	} `json:"header"`
	Event json.RawMessage `json:"event"`
}

type feishuMessageEvent struct {
	Sender struct {
		SenderID struct {
			OpenID  string `json:"open_id"`
			UserID  string `json:"user_id"`
			UnionID string `json:"union_id"`
		} `json:"sender_id"`
		SenderType string `json:"sender_type"`
	} `json:"sender"`
	Message struct {
		MessageID   string `json:"message_id"`
		RootID      string `json:"root_id"`
		ParentID    string `json:"parent_id"`
		ThreadID    string `json:"thread_id"`
		CreateTime  string `json:"create_time"`
		ChatID      string `json:"chat_id"`
		ChatType    string `json:"chat_type"` // "p2p" | "group"
		MessageType string `json:"message_type"`
		Content     string `json:"content"`
		Mentions    []struct {
			Key string `json:"key"`
			ID  struct {
				OpenID string `json:"open_id"`
			} `json:"id"`
			Name string `json:"name"`
		} `json:"mentions"`
	} `json:"message"`
}

func (a *Adapter) handleEventPayload(ctx context.Context, payload []byte) {
	var env feishuEventEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return
	}
	if env.Header.EventType != "im.message.receive_v1" {
		return
	}
	var msgEvt feishuMessageEvent
	if err := json.Unmarshal(env.Event, &msgEvt); err != nil {
		return
	}

	// Ignore messages from apps/bots (prevents self-loops).
	if strings.EqualFold(msgEvt.Sender.SenderType, "app") {
		return
	}
	senderOpenID := strings.TrimSpace(msgEvt.Sender.SenderID.OpenID)
	a.mu.RLock()
	botOpenID := a.botOpenID
	onEvent := a.onEvent
	a.mu.RUnlock()
	if onEvent == nil || (botOpenID != "" && senderOpenID == botOpenID) {
		return
	}

	// Determine mention state & clean mention placeholders.
	mentioned := false
	for _, m := range msgEvt.Message.Mentions {
		if botOpenID != "" && strings.TrimSpace(m.ID.OpenID) == botOpenID {
			mentioned = true
			break
		}
		if botOpenID == "" {
			mentioned = true
		}
	}

	text, attachments := a.extractInboundContent(ctx, msgEvt.Message.MessageID, msgEvt.Message.MessageType, msgEvt.Message.Content)
	text = strings.TrimSpace(feishuMentionPlaceholderRE.ReplaceAllString(text, ""))
	if text == "" && len(attachments) == 0 {
		return
	}

	chatType := "dm"
	if strings.EqualFold(msgEvt.Message.ChatType, "group") {
		chatType = "group"
	}

	chatID := strings.TrimSpace(msgEvt.Message.ChatID)
	extChatID := chatID
	if chatType == "group" && !a.cfg.ShareSessionInGroup && senderOpenID != "" {
		extChatID = chatID + ":" + senderOpenID
	}
	if extChatID == "" {
		extChatID = senderOpenID
	}

	meta := map[string]string{
		"feishu_chat_id":         chatID,
		"feishu_receive_id_type": "chat_id",
		"feishu_receive_id":      chatID,
		"feishu_message_id":      msgEvt.Message.MessageID,
	}
	if chatID == "" && senderOpenID != "" {
		meta["feishu_receive_id_type"] = "open_id"
		meta["feishu_receive_id"] = senderOpenID
	}
	if msgEvt.Message.ThreadID != "" {
		meta["feishu_thread_id"] = msgEvt.Message.ThreadID
	}

	ts := time.Now().UnixMilli()
	if parsedTS, err := strconv.ParseInt(msgEvt.Message.CreateTime, 10, 64); err == nil && parsedTS > 0 {
		ts = parsedTS
	}

	eventID := strings.TrimSpace(env.Header.EventID)
	if eventID == "" {
		eventID = msgEvt.Message.MessageID
	}

	onEvent(sdk.ChannelEvent{
		EventID:        eventID,
		MessageID:      msgEvt.Message.MessageID,
		ChannelID:      ChannelID,
		ExternalChatID: extChatID,
		ChatType:       chatType,
		ThreadID:       msgEvt.Message.ThreadID,
		SenderID:       senderOpenID,
		Mentioned:      mentioned,
		Kind:           channel.EventKindMessage,
		Text:           text,
		Attachments:    attachments,
		Metadata:       meta,
		Timestamp:      ts,
	})
}

func (a *Adapter) extractInboundContent(ctx context.Context, messageID, msgType, rawContent string) (string, []sdk.ChannelAttachment) {
	switch strings.ToLower(strings.TrimSpace(msgType)) {
	case "text":
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(rawContent), &p); err == nil {
			return p.Text, nil
		}
		return rawContent, nil

	case "post":
		return extractFeishuPostText(rawContent), nil

	case "image":
		var p struct {
			ImageKey string `json:"image_key"`
		}
		if err := json.Unmarshal([]byte(rawContent), &p); err == nil && p.ImageKey != "" {
			if localPath, err := a.downloadResource(ctx, messageID, p.ImageKey, "image", ".png"); err == nil && localPath != "" {
				return "", []sdk.ChannelAttachment{{
					Kind:     "image",
					Path:     localPath,
					Filename: filepath.Base(localPath),
				}}
			}
		}
		return "[Image]", nil

	case "file":
		var p struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if err := json.Unmarshal([]byte(rawContent), &p); err == nil && p.FileKey != "" {
			ext := filepath.Ext(p.FileName)
			if localPath, err := a.downloadResource(ctx, messageID, p.FileKey, "file", ext); err == nil && localPath != "" {
				return "", []sdk.ChannelAttachment{{
					Kind:     "file",
					Path:     localPath,
					Filename: p.FileName,
				}}
			}
		}
		return "[File]", nil

	default:
		return "", nil
	}
}

func extractFeishuPostText(rawContent string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(rawContent), &parsed); err != nil {
		return ""
	}
	// Handle both localized {"zh_cn": {"title":..., "content":...}} and flat {"title":..., "content":...} shapes.
	postObj := parsed
	if _, hasContent := parsed["content"]; !hasContent {
		for _, v := range parsed {
			if m, ok := v.(map[string]any); ok {
				if _, ok2 := m["content"]; ok2 {
					postObj = m
					break
				}
			}
		}
	}
	var lines []string
	if title, ok := postObj["title"].(string); ok && strings.TrimSpace(title) != "" {
		lines = append(lines, strings.TrimSpace(title))
	}
	if rows, ok := postObj["content"].([]any); ok {
		for _, row := range rows {
			elems, ok := row.([]any)
			if !ok {
				continue
			}
			var line strings.Builder
			for _, elem := range elems {
				m, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				if txt, ok := m["text"].(string); ok {
					line.WriteString(txt)
				}
			}
			if s := strings.TrimSpace(line.String()); s != "" {
				lines = append(lines, s)
			}
		}
	}
	return strings.Join(lines, "\n")
}

type feishuCardActionEnvelope struct {
	Header struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
	} `json:"header"`
	Event struct {
		Operator struct {
			OpenID string `json:"open_id"`
		} `json:"operator"`
		Action struct {
			Value map[string]any `json:"value"`
		} `json:"action"`
		Context struct {
			OpenMessageID string `json:"open_message_id"`
			OpenChatID    string `json:"open_chat_id"`
		} `json:"context"`
	} `json:"event"`
}

func (a *Adapter) handleCardActionPayload(_ context.Context, payload []byte) (int, []byte) {
	var env feishuCardActionEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return http.StatusOK, nil
	}
	val := env.Event.Action.Value
	if val == nil {
		return http.StatusOK, nil
	}

	// 1. Interactive slash command buttons (e.g. /sessions, /workspaces click-to-switch).
	if val["type"] == commandActionType {
		cmd, _ := val["command"].(string)
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			return http.StatusOK, nil
		}
		extChatID, _ := val["external_chat_id"].(string)
		if strings.TrimSpace(extChatID) == "" {
			extChatID = env.Event.Context.OpenChatID
		}
		senderOpenID := strings.TrimSpace(env.Event.Operator.OpenID)
		meta := map[string]string{
			"feishu_chat_id":    env.Event.Context.OpenChatID,
			"feishu_message_id": env.Event.Context.OpenMessageID,
		}
		if env.Event.Context.OpenChatID != "" {
			meta["feishu_receive_id"] = env.Event.Context.OpenChatID
			meta["feishu_receive_id_type"] = "chat_id"
		}

		a.mu.RLock()
		onEvent := a.onEvent
		a.mu.RUnlock()
		if onEvent != nil {
			go onEvent(sdk.ChannelEvent{
				EventID:        env.Header.EventID,
				MessageID:      env.Event.Context.OpenMessageID,
				ChannelID:      ChannelID,
				ExternalChatID: extChatID,
				SenderID:       senderOpenID,
				Mentioned:      true,
				Kind:           channel.EventKindMessage,
				Text:           cmd,
				Metadata:       meta,
				Timestamp:      time.Now().UnixMilli(),
			})
		}
		respBody, _ := json.Marshal(map[string]any{
			"toast": map[string]any{
				"type":    "info",
				"content": "OK",
			},
		})
		return http.StatusOK, respBody
	}

	// 2. HITL tool approval card actions.
	if val["type"] != approvalActionType {
		return http.StatusOK, nil
	}
	approvalID, _ := val["approval_id"].(string)
	action, _ := val["action"].(string)
	extChatID, _ := val["external_chat_id"].(string)
	if extChatID == "" {
		extChatID = env.Event.Context.OpenChatID
	}
	if strings.TrimSpace(approvalID) == "" {
		return http.StatusOK, nil
	}

	approved := action == "approve" || action == "approve_session"
	allowSession := action == "approve_session"

	a.mu.RLock()
	onEvent := a.onEvent
	a.mu.RUnlock()

	if onEvent != nil {
		actPayload, _ := json.Marshal(channel.ApprovalActionPayload{
			ApprovalID:   approvalID,
			Approved:     approved,
			AllowSession: allowSession,
		})
		go onEvent(sdk.ChannelEvent{
			EventID:        env.Header.EventID,
			MessageID:      env.Event.Context.OpenMessageID,
			ChannelID:      ChannelID,
			ExternalChatID: extChatID,
			SenderID:       strings.TrimSpace(env.Event.Operator.OpenID),
			Kind:           channel.EventKindApprovalAction,
			Payload:        actPayload,
			Timestamp:      time.Now().UnixMilli(),
		})
	}

	toastMsg := "Rejected"
	toastType := "info"
	if approved {
		toastMsg = "Approved"
		toastType = "success"
	}
	respBody, _ := json.Marshal(map[string]any{
		"toast": map[string]any{
			"type":    toastType,
			"content": toastMsg,
		},
	})
	return http.StatusOK, respBody
}

// ---------------------------------------------------------------------------
// Outbound Messages, CardKit Streaming & Approval Cards
// ---------------------------------------------------------------------------

func (a *Adapter) resolveReceiveTarget(externalChatID string, meta map[string]string) (idType, id string) {
	if meta != nil {
		if rid := strings.TrimSpace(meta["feishu_receive_id"]); rid != "" {
			rt := strings.TrimSpace(meta["feishu_receive_id_type"])
			if rt == "" {
				rt = "chat_id"
			}
			return rt, rid
		}
		if cid := strings.TrimSpace(meta["feishu_chat_id"]); cid != "" {
			return "chat_id", cid
		}
	}
	raw := strings.TrimSpace(externalChatID)
	// Strip group-member isolation suffix ("oc_xxx:ou_yyy" -> "oc_xxx").
	if idx := strings.IndexByte(raw, ':'); idx > 0 && strings.HasPrefix(raw, "oc_") {
		raw = raw[:idx]
	}
	if strings.HasPrefix(raw, "oc_") {
		return "chat_id", raw
	}
	return "open_id", raw
}

// SendMessage delivers a text or markdown card message to Feishu.
func (a *Adapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	idType, receiveID := a.resolveReceiveTarget(msg.ExternalChatID, msg.Metadata)
	if receiveID == "" {
		return errors.New("feishu: missing target chat/open id")
	}

	var cmdButtons [][]channel.CommandButton
	if msg.EventType == channel.OutboundEventCommandReply && len(msg.Payload) > 0 {
		var cp channel.CommandReplyPayload
		if err := json.Unmarshal(msg.Payload, &cp); err == nil && len(cp.Buttons) > 0 {
			cmdButtons = cp.Buttons
		}
	}

	chunks := splitRunes(text, maxOutboundCardRunes)
	for i, chunk := range chunks {
		cardJSON := buildMarkdownCardJSON(chunk)
		if i == len(chunks)-1 && len(cmdButtons) > 0 {
			cardJSON = buildCommandCardJSON(chunk, cmdButtons, msg.ExternalChatID)
		}
		if i == 0 && msg.ThreadID != "" && msg.ReplyToMessageID != "" {
			if _, err := a.replyMessage(ctx, msg.ReplyToMessageID, "interactive", cardJSON, true); err == nil {
				continue
			}
		}
		if _, err := a.createMessage(ctx, idType, receiveID, "interactive", cardJSON); err != nil {
			return err
		}
	}
	return nil
}

// SendStreamChunk drives Feishu CardKit v1 real-time typewriter streaming cards.
func (a *Adapter) SendStreamChunk(ctx context.Context, chunk sdk.ChannelStreamChunk) error {
	key := chunk.ExternalChatID + "\x00" + chunk.RunID
	text := formatFeishuStreamMarkdown(chunk.AccumulatedContent, chunk.AccumulatedReasoning, chunk.Phase == "end")

	switch chunk.Phase {
	case "start":
		idType, receiveID := a.resolveReceiveTarget(chunk.ExternalChatID, chunk.Metadata)
		if receiveID == "" {
			return errors.New("feishu: missing target for stream start")
		}
		cardID, err := a.createCardKitCard(ctx, buildStreamingCardJSON(text))
		if err != nil {
			return err
		}
		content, _ := json.Marshal(map[string]any{
			"type": "card",
			"data": map[string]string{"card_id": cardID},
		})
		if _, err := a.createMessage(ctx, idType, receiveID, "interactive", string(content)); err != nil {
			return err
		}
		a.streamMu.Lock()
		a.activeStreams[key] = &activeCardStream{
			cardID:   cardID,
			seq:      1,
			lastText: text,
		}
		a.streamMu.Unlock()
		return nil

	case "delta":
		a.streamMu.Lock()
		st := a.activeStreams[key]
		a.streamMu.Unlock()
		if st == nil {
			return nil
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.closed || text == "" || text == st.lastText {
			return nil
		}
		st.seq++
		st.lastText = text
		return a.updateCardKitContent(ctx, st.cardID, feishuStreamElementID, text, st.seq)

	case "end":
		a.streamMu.Lock()
		st := a.activeStreams[key]
		delete(a.activeStreams, key)
		a.streamMu.Unlock()
		if st == nil {
			return errors.New("feishu: no active card stream")
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		st.closed = true
		finalText := strings.TrimSpace(text)
		if finalText == "" {
			finalText = st.lastText
		}
		if finalText != "" {
			st.seq++
			_ = a.updateCardKitContent(ctx, st.cardID, feishuStreamElementID, truncateRunes(finalText, maxOutboundCardRunes), st.seq)
		}
		st.seq++
		_ = a.closeCardKitStreaming(ctx, st.cardID, st.seq)
		return nil
	}
	return nil
}

func formatFeishuStreamMarkdown(content, reasoning string, isFinal bool) string {
	c := strings.TrimSpace(content)
	r := strings.TrimSpace(reasoning)
	if r == "" {
		return c
	}
	rTrunc := truncateRunes(r, 1500)
	if c == "" {
		if isFinal {
			return "💭 **Thinking**\n" + rTrunc
		}
		return "💭 *Thinking...*\n\n" + rTrunc
	}
	return "💭 **Thinking**\n" + rTrunc + "\n\n---\n\n" + c
}

// SendApprovalCard posts an interactive approval card to the bound Feishu chat.
func (a *Adapter) SendApprovalCard(ctx context.Context, req sdk.ApprovalRequest) error {
	idType, receiveID := a.resolveReceiveTarget(req.ExternalChatID, req.Metadata)
	if receiveID == "" {
		return errors.New("feishu: approval card missing external_chat_id")
	}
	cardJSON := buildApprovalCardJSON(req)
	msgID, err := a.createMessage(ctx, idType, receiveID, "interactive", cardJSON)
	if err != nil {
		return err
	}
	if msgID != "" {
		a.approvalMu.Lock()
		a.approvalCards[req.ID] = sentApprovalCard{
			messageID: msgID,
			body:      formatApprovalBody(req),
		}
		a.approvalMu.Unlock()
	}
	return nil
}

// ResolveApprovalCard updates the previously sent Feishu approval card in-place, removing buttons.
func (a *Adapter) ResolveApprovalCard(ctx context.Context, req sdk.ApprovalRequest, resolution sdk.ApprovalResolution) error {
	a.approvalMu.Lock()
	sent, ok := a.approvalCards[req.ID]
	delete(a.approvalCards, req.ID)
	a.approvalMu.Unlock()
	if !ok || sent.messageID == "" {
		return errors.New("feishu: approval card message_id not tracked")
	}
	resolvedJSON := buildResolvedApprovalCardJSON(req, resolution, sent.body)
	return a.patchMessage(ctx, sent.messageID, resolvedJSON)
}

// ---------------------------------------------------------------------------
// Feishu REST API Helpers (Pure Go net/http)
// ---------------------------------------------------------------------------

func (a *Adapter) getTenantToken(ctx context.Context, forceRefresh bool) (string, error) {
	a.tokenMu.Lock()
	if !forceRefresh && a.accessToken != "" && time.Now().Before(a.tokenExpiry) {
		tok := a.accessToken
		a.tokenMu.Unlock()
		return tok, nil
	}
	a.tokenMu.Unlock()

	payload, _ := json.Marshal(map[string]string{
		"app_id":     a.cfg.AppID,
		"app_secret": a.cfg.AppSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("feishu: token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var parsed struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return "", fmt.Errorf("feishu: decode token response: %w", err)
	}
	if resp.StatusCode >= 400 || parsed.Code != 0 || parsed.TenantAccessToken == "" {
		return "", fmt.Errorf("feishu: token rejected (http=%d code=%d): %s", resp.StatusCode, parsed.Code, parsed.Msg)
	}
	ttl := time.Duration(parsed.Expire)*time.Second - 5*time.Minute
	if ttl < time.Minute {
		ttl = time.Minute
	}
	a.tokenMu.Lock()
	a.accessToken = parsed.TenantAccessToken
	a.tokenExpiry = time.Now().Add(ttl)
	a.tokenMu.Unlock()
	return parsed.TenantAccessToken, nil
}

type feishuBotInfo struct {
	AppName string `json:"app_name"`
	OpenID  string `json:"open_id"`
}

func (a *Adapter) fetchBotInfo(ctx context.Context, tok string) (*feishuBotInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var parsed struct {
		Code int            `json:"code"`
		Bot  *feishuBotInfo `json:"bot"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil, err
	}
	if parsed.Code != 0 || parsed.Bot == nil {
		return nil, fmt.Errorf("feishu: bot info code=%d", parsed.Code)
	}
	return parsed.Bot, nil
}

func (a *Adapter) doAuthedJSON(ctx context.Context, method, path string, body any, out any) error {
	tok, err := a.getTenantToken(ctx, false)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, mErr := json.Marshal(body)
		if mErr != nil {
			return mErr
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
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
		return fmt.Errorf("feishu %s %s HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(rawResp, &envelope); err == nil && envelope.Code != 0 {
		return fmt.Errorf("feishu %s %s code=%d: %s", method, path, envelope.Code, envelope.Msg)
	}
	if out != nil {
		if err := json.Unmarshal(rawResp, out); err != nil {
			return err
		}
	}
	return nil
}

func (a *Adapter) createMessage(ctx context.Context, idType, receiveID, msgType, content string) (string, error) {
	var resp struct {
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages?receive_id_type=%s", url.QueryEscape(idType))
	err := a.doAuthedJSON(ctx, http.MethodPost, path, map[string]any{
		"receive_id": receiveID,
		"msg_type":   msgType,
		"content":    content,
	}, &resp)
	return resp.Data.MessageID, err
}

func (a *Adapter) replyMessage(ctx context.Context, messageID, msgType, content string, replyInThread bool) (string, error) {
	var resp struct {
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s/reply", url.PathEscape(messageID))
	err := a.doAuthedJSON(ctx, http.MethodPost, path, map[string]any{
		"msg_type":        msgType,
		"content":         content,
		"reply_in_thread": replyInThread,
	}, &resp)
	return resp.Data.MessageID, err
}

func (a *Adapter) patchMessage(ctx context.Context, messageID, cardJSON string) error {
	path := fmt.Sprintf("/open-apis/im/v1/messages/%s", url.PathEscape(messageID))
	return a.doAuthedJSON(ctx, http.MethodPatch, path, map[string]any{
		"content": cardJSON,
	}, nil)
}

func (a *Adapter) createCardKitCard(ctx context.Context, cardJSON string) (string, error) {
	var resp struct {
		Data struct {
			CardID string `json:"card_id"`
		} `json:"data"`
	}
	err := a.doAuthedJSON(ctx, http.MethodPost, "/open-apis/cardkit/v1/cards", map[string]any{
		"type": "card_json",
		"data": cardJSON,
	}, &resp)
	if err != nil {
		return "", err
	}
	if resp.Data.CardID == "" {
		return "", errors.New("feishu cardkit: empty card_id")
	}
	return resp.Data.CardID, nil
}

func (a *Adapter) updateCardKitContent(ctx context.Context, cardID, elementID, content string, seq int) error {
	path := fmt.Sprintf("/open-apis/cardkit/v1/cards/%s/elements/%s/content", url.PathEscape(cardID), url.PathEscape(elementID))
	return a.doAuthedJSON(ctx, http.MethodPut, path, map[string]any{
		"content":  content,
		"sequence": seq,
	}, nil)
}

func (a *Adapter) closeCardKitStreaming(ctx context.Context, cardID string, seq int) error {
	path := fmt.Sprintf("/open-apis/cardkit/v1/cards/%s/settings", url.PathEscape(cardID))
	settings, _ := json.Marshal(map[string]any{
		"config": map[string]any{"streaming_mode": false},
	})
	return a.doAuthedJSON(ctx, http.MethodPatch, path, map[string]any{
		"settings": string(settings),
		"sequence": seq,
	}, nil)
}

func (a *Adapter) downloadResource(ctx context.Context, messageID, fileKey, resType, extHint string) (string, error) {
	if strings.TrimSpace(a.cfg.MediaDir) == "" {
		return "", nil
	}
	tok, err := a.getTenantToken(ctx, false)
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/open-apis/im/v1/messages/%s/resources/%s?type=%s",
		a.baseURL, url.PathEscape(messageID), url.PathEscape(fileKey), url.QueryEscape(resType))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("feishu download HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInboundMediaBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInboundMediaBytes {
		return "", err
	}
	if err := os.MkdirAll(a.cfg.MediaDir, 0o700); err != nil {
		return "", err
	}
	ext := extHint
	if ext == "" {
		ext = ".bin"
	}
	safeName := fmt.Sprintf("feishu_%d_%s%s", time.Now().UnixMilli(), shortPrefix(fileKey, 12), ext)
	dst := filepath.Join(a.cfg.MediaDir, safeName)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

func (a *Adapter) logger(ctx context.Context) *slog.Logger {
	if a.cfg.LogMgr != nil {
		return a.cfg.LogMgr.ForContext(ctx, "channel-feishu")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func extractServiceIDFromURL(rawURL string) int32 {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(u.Query().Get("service_id"))
	return int32(v)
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

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func minDuration(a, b time.Duration) time.Duration {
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
