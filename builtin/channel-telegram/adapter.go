package channeltelegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
	"golang.org/x/net/proxy"
)

const (
	ChannelKey = "telegram"
	ChannelID  = "channel:telegram"

	defaultTelegramBaseURL = "https://api.telegram.org"
	pollTimeoutSeconds     = 25
	streamEditMinInterval  = 1200 * time.Millisecond
	maxInboundMediaBytes   = 20 * 1024 * 1024
)

// Descriptor returns the canonical ChannelDescriptor for the built-in Telegram Bot driver.
func Descriptor() channel.ChannelDescriptor {
	return channel.ChannelDescriptor{
		Key:         ChannelKey,
		ChannelID:   ChannelID,
		Name:        "Telegram",
		Description: "Telegram Bot API over pure-Go HTTP long polling with proxy support, typing indicator, streaming edits, and inline keyboard approvals.",
		Source:      "builtin",
		Capabilities: []string{
			"streaming",
			"approval_card",
			"approval_resolve",
			"media",
			"typing",
		},
		SecretFields: []string{
			"bot_token",
			"http_proxy_auth",
		},
		DefaultOptions: map[string]any{
			"base_url":    "",
			"http_proxy":  "",
			"show_typing": true,
		},
	}
}

// Config holds normalized Telegram adapter settings.
type Config struct {
	BotToken         string
	BaseURL          string // optional custom Bot API root (e.g. local Bot API server or mirror)
	HTTPProxy        string
	HTTPProxyAuth    string // optional "user:pass"
	ShowTyping       bool
	StreamingEnabled bool
	MediaDir         string
	LogMgr           *logging.Manager
	HTTPClient       *http.Client
}

// Factory implements channel.DriverFactory for registering Telegram with channel.Manager.
func Factory(deps channel.DriverDeps, cfg config.ChannelConfig, secrets map[string]string) (sdk.ChannelAdapter, error) {
	token := strings.TrimSpace(secrets["bot_token"])
	if token == "" {
		return nil, errors.New("telegram: bot_token is required")
	}
	httpProxy := strings.TrimSpace(stringOpt(cfg.Options, "http_proxy"))
	if httpProxy == "" {
		httpProxy = strings.TrimSpace(deps.DefaultProxy)
	}
	return NewAdapter(Config{
		BotToken:         token,
		BaseURL:          strings.TrimSpace(stringOpt(cfg.Options, "base_url")),
		HTTPProxy:        httpProxy,
		HTTPProxyAuth:    strings.TrimSpace(secrets["http_proxy_auth"]),
		ShowTyping:       boolOpt(cfg.Options, "show_typing", true),
		StreamingEnabled: cfg.Display.StreamingEnabled,
		MediaDir:         deps.MediaDir,
		LogMgr:           deps.LogMgr,
	}), nil
}

type tgStreamState struct {
	chatID    string
	threadID  int64
	messageID int64
	lastEdit  time.Time
	lastText  string
	mu        sync.Mutex
}

type sentTGApproval struct {
	chatID    string
	messageID int64
	bodyHTML  string
}

// Adapter implements Owl's pure-Go Telegram Bot API channel adapter.
type Adapter struct {
	cfg     Config
	baseURL string
	http    *http.Client

	mu            sync.RWMutex
	started       bool
	onEvent       func(sdk.ChannelEvent)
	statusHandler func(sdk.ChannelStatusSnapshot)
	status        sdk.ChannelStatusSnapshot
	botID         int64
	botUsername   string
	botName       string

	runCtx    context.Context
	runCancel context.CancelFunc
	wg        sync.WaitGroup

	streamMu      sync.Mutex
	activeStreams map[string]*tgStreamState

	approvalMu    sync.Mutex
	approvalCards map[string]sentTGApproval

	cbTokenMu  sync.Mutex
	cbTokens   map[string]string
	cbTokenSeq uint64
}

var (
	_ sdk.ChannelAdapter                  = (*Adapter)(nil)
	_ sdk.StreamingChannelAdapter         = (*Adapter)(nil)
	_ sdk.ApprovalResolvingChannelAdapter = (*Adapter)(nil)
	_ sdk.TypingChannelAdapter            = (*Adapter)(nil)
	_ sdk.StatusReportingChannelAdapter   = (*Adapter)(nil)
	_ sdk.StatusCallbackChannelAdapter    = (*Adapter)(nil)
	_ sdk.TestableChannelAdapter          = (*Adapter)(nil)
)

// NewAdapter constructs a new pure-Go Telegram Bot adapter.
func NewAdapter(cfg Config) *Adapter {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultTelegramBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = buildTelegramHTTPClient(cfg.HTTPProxy, cfg.HTTPProxyAuth)
	}
	return &Adapter{
		cfg:           cfg,
		baseURL:       base,
		http:          client,
		activeStreams: make(map[string]*tgStreamState),
		approvalCards: make(map[string]sentTGApproval),
		cbTokens:      make(map[string]string),
		status: sdk.ChannelStatusSnapshot{
			ChannelID: ChannelID,
			State:     sdk.ChannelStateStopped,
		},
	}
}

func buildTelegramHTTPClient(proxyRaw, proxyAuth string) *http.Client {
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}

	proxyRaw = strings.TrimSpace(proxyRaw)
	if proxyRaw != "" {
		if u, err := url.Parse(proxyRaw); err == nil && u.Scheme != "" {
			if proxyAuth != "" && u.User == nil {
				if user, pass, ok := strings.Cut(proxyAuth, ":"); ok {
					u.User = url.UserPassword(user, pass)
				} else {
					u.User = url.User(proxyAuth)
				}
			}
			switch strings.ToLower(u.Scheme) {
			case "socks5", "socks5h":
				var auth *proxy.Auth
				if u.User != nil {
					pass, _ := u.User.Password()
					auth = &proxy.Auth{User: u.User.Username(), Password: pass}
				}
				if dialer, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct); err == nil {
					if ctxDialer, ok := dialer.(proxy.ContextDialer); ok {
						transport.DialContext = ctxDialer.DialContext
					} else {
						transport.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
							return dialer.Dial(network, addr)
						}
					}
				}
			default:
				transport.Proxy = http.ProxyURL(u)
			}
		}
	}

	// Timeout > pollTimeoutSeconds so long-polling requests complete cleanly.
	return &http.Client{
		Transport: transport,
		Timeout:   45 * time.Second,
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
	if a.botID > 0 {
		snap.BotID = strconv.FormatInt(a.botID, 10)
	}
	if a.botUsername != "" {
		snap.BotName = "@" + a.botUsername
	} else if a.botName != "" {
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

type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

// TestConnection verifies bot_token and network reachability via getMe.
func (a *Adapter) TestConnection(ctx context.Context) (map[string]any, error) {
	if strings.TrimSpace(a.cfg.BotToken) == "" {
		return nil, errors.New("telegram: bot_token is required")
	}
	var me tgUser
	if err := a.callAPI(ctx, "getMe", nil, &me); err != nil {
		return nil, err
	}
	return map[string]any{
		"bot_id":       me.ID,
		"bot_username": me.Username,
		"bot_name":     strings.TrimSpace(me.FirstName + " " + me.LastName),
		"base_url":     a.baseURL,
	}, nil
}

// Start verifies the bot token via getMe and begins HTTP long polling.
func (a *Adapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(a.cfg.BotToken) == "" {
		return errors.New("telegram: bot_token is required")
	}
	a.updateStatus(sdk.ChannelStateConnecting, "")

	var me tgUser
	if err := a.callAPI(ctx, "getMe", nil, &me); err != nil {
		a.updateStatus(sdk.ChannelStateError, err.Error())
		return err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.botID = me.ID
	a.botUsername = strings.TrimSpace(me.Username)
	a.botName = strings.TrimSpace(me.FirstName + " " + me.LastName)
	a.onEvent = onEvent
	a.started = true
	a.runCtx = runCtx
	a.runCancel = cancel
	a.mu.Unlock()

	a.updateStatus(sdk.ChannelStateConnected, "")

	// Register Owl's native slash command menu in Telegram (non-fatal if mirror rejects).
	go a.registerBotCommands(runCtx)

	a.wg.Add(1)
	go a.pollLoop(runCtx)
	return nil
}

func (a *Adapter) registerBotCommands(ctx context.Context) {
	regCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	commands := []map[string]string{
		{"command": "sessions", "description": "列出近期会话并快速切换"},
		{"command": "workspaces", "description": "列出已配置的项目工作区"},
		{"command": "switch", "description": "切换当前对话到指定会话 (/switch <编号>)"},
		{"command": "new", "description": "新建纯对话或项目任务会话"},
		{"command": "bind", "description": "绑定项目工作区并升级为任务模式"},
		{"command": "status", "description": "查看当前会话状态、项目与模型"},
		{"command": "compact", "description": "压缩历史上下文以节省 Token"},
		{"command": "cancel", "description": "取消当前运行、审批与后台任务"},
		{"command": "approve", "description": "批准待处理的高危工具请求"},
		{"command": "reject", "description": "拒绝待处理的工具请求"},
		{"command": "whoami", "description": "查看当前频道、会话与发送者 ID"},
		{"command": "help", "description": "查看全部可用指令说明"},
	}
	if err := a.callAPI(regCtx, "setMyCommands", map[string]any{"commands": commands}, nil); err != nil {
		a.logger(ctx).Debug("telegram setMyCommands skipped", slog.String("error", err.Error()))
	}
}

func (a *Adapter) encodeCommandCallbackData(cmd string) string {
	direct := "owl_cmd:" + cmd
	if len(direct) <= 64 {
		return direct
	}
	a.cbTokenMu.Lock()
	defer a.cbTokenMu.Unlock()
	if len(a.cbTokens) > 512 {
		a.cbTokens = make(map[string]string)
	}
	a.cbTokenSeq++
	key := strconv.FormatUint(a.cbTokenSeq, 36)
	a.cbTokens[key] = cmd
	return "owl_cmd_k:" + key
}

func (a *Adapter) decodeCommandCallbackData(data string) (string, bool) {
	if strings.HasPrefix(data, "owl_cmd:") {
		cmd := strings.TrimSpace(strings.TrimPrefix(data, "owl_cmd:"))
		return cmd, cmd != ""
	}
	if strings.HasPrefix(data, "owl_cmd_k:") {
		key := strings.TrimSpace(strings.TrimPrefix(data, "owl_cmd_k:"))
		a.cbTokenMu.Lock()
		cmd, ok := a.cbTokens[key]
		a.cbTokenMu.Unlock()
		return strings.TrimSpace(cmd), ok && strings.TrimSpace(cmd) != ""
	}
	return "", false
}

// Stop stops the long-polling loop gracefully.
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
// Long-Polling Loop & Inbound Dispatch
// ---------------------------------------------------------------------------

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message"`
	EditedMessage *tgMessage       `json:"edited_message"`
	CallbackQuery *tgCallbackQuery `json:"callback_query"`
}

type tgChat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"` // "private" | "group" | "supergroup" | "channel"
	Title string `json:"title"`
}

type tgMessageEntity struct {
	Type   string  `json:"type"`
	Offset int     `json:"offset"`
	Length int     `json:"length"`
	User   *tgUser `json:"user"`
}

type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

type tgDocument struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MIMEType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

type tgMessage struct {
	MessageID       int64             `json:"message_id"`
	MessageThreadID int64             `json:"message_thread_id"`
	From            *tgUser           `json:"from"`
	Chat            tgChat            `json:"chat"`
	Date            int64             `json:"date"`
	Text            string            `json:"text"`
	Caption         string            `json:"caption"`
	Entities        []tgMessageEntity `json:"entities"`
	CaptionEntities []tgMessageEntity `json:"caption_entities"`
	Photo           []tgPhotoSize     `json:"photo"`
	Document        *tgDocument       `json:"document"`
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

func (a *Adapter) pollLoop(ctx context.Context) {
	defer a.wg.Done()

	var offset int64
	backoff := time.Second

	for ctx.Err() == nil {
		var updates []tgUpdate
		err := a.callAPI(ctx, "getUpdates", map[string]any{
			"offset":          offset,
			"timeout":         pollTimeoutSeconds,
			"allowed_updates": []string{"message", "edited_message", "callback_query"},
		}, &updates)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.updateStatus(sdk.ChannelStateReconnecting, err.Error())
			a.logger(ctx).Warn("telegram getUpdates failed; retrying", slog.String("error", err.Error()), slog.Duration("backoff", backoff))
			if !sleepCtx(ctx, backoff) {
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			continue
		}

		backoff = time.Second
		if a.Status().State != sdk.ChannelStateConnected {
			a.updateStatus(sdk.ChannelStateConnected, "")
		}

		for _, upd := range updates {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			a.mu.Lock()
			a.status.LastEventAt = time.Now().UnixMilli()
			a.mu.Unlock()

			if upd.CallbackQuery != nil {
				a.handleCallbackQuery(ctx, upd.UpdateID, upd.CallbackQuery)
				continue
			}
			msg := upd.Message
			if msg == nil {
				msg = upd.EditedMessage
			}
			if msg != nil {
				a.handleInboundMessage(ctx, upd.UpdateID, msg)
			}
		}
	}
}

func (a *Adapter) handleInboundMessage(ctx context.Context, updateID int64, msg *tgMessage) {
	if msg == nil || msg.From == nil || msg.From.IsBot {
		return
	}
	a.mu.RLock()
	onEvent := a.onEvent
	botUsername := a.botUsername
	botID := a.botID
	a.mu.RUnlock()
	if onEvent == nil {
		return
	}

	rawText := msg.Text
	entities := msg.Entities
	if rawText == "" && msg.Caption != "" {
		rawText = msg.Caption
		entities = msg.CaptionEntities
	}

	mentioned := false
	for _, ent := range entities {
		if ent.Type == "text_mention" && ent.User != nil && ent.User.ID == botID {
			mentioned = true
		} else if ent.Type == "mention" && botUsername != "" {
			if strings.Contains(strings.ToLower(rawText), "@"+strings.ToLower(botUsername)) {
				mentioned = true
			}
		}
	}
	if !mentioned && botUsername != "" && strings.Contains(strings.ToLower(rawText), "@"+strings.ToLower(botUsername)) {
		mentioned = true
	}

	text := strings.TrimSpace(rawText)
	if mentioned && botUsername != "" {
		re := regexp.MustCompile(`(?i)@` + regexp.QuoteMeta(botUsername) + `\b`)
		text = strings.TrimSpace(re.ReplaceAllString(text, ""))
	}

	var attachments []sdk.ChannelAttachment
	if len(msg.Photo) > 0 {
		best := msg.Photo[len(msg.Photo)-1]
		if localPath, err := a.downloadTelegramFile(ctx, best.FileID, ".jpg"); err == nil && localPath != "" {
			attachments = append(attachments, sdk.ChannelAttachment{
				Kind:      "image",
				Path:      localPath,
				Filename:  filepath.Base(localPath),
				SizeBytes: best.FileSize,
			})
		}
	}
	if msg.Document != nil && msg.Document.FileID != "" {
		ext := filepath.Ext(msg.Document.FileName)
		if localPath, err := a.downloadTelegramFile(ctx, msg.Document.FileID, ext); err == nil && localPath != "" {
			kind := "file"
			if strings.HasPrefix(strings.ToLower(msg.Document.MIMEType), "image/") {
				kind = "image"
			}
			attachments = append(attachments, sdk.ChannelAttachment{
				Kind:      kind,
				Path:      localPath,
				Filename:  msg.Document.FileName,
				MIMEType:  msg.Document.MIMEType,
				SizeBytes: msg.Document.FileSize,
			})
		}
	}

	if text == "" && len(attachments) == 0 {
		return
	}

	chatIDStr := strconv.FormatInt(msg.Chat.ID, 10)
	threadIDStr := ""
	extChatID := chatIDStr
	if msg.MessageThreadID > 1 {
		threadIDStr = strconv.FormatInt(msg.MessageThreadID, 10)
		extChatID = chatIDStr + ":" + threadIDStr
	}

	chatType := "dm"
	if msg.Chat.Type == "group" || msg.Chat.Type == "supergroup" || msg.Chat.Type == "channel" {
		chatType = "group"
	}

	senderName := strings.TrimSpace(msg.From.Username)
	if senderName == "" {
		senderName = strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)
	}

	ts := msg.Date * 1000
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}

	onEvent(sdk.ChannelEvent{
		EventID:        "tg:" + strconv.FormatInt(updateID, 10),
		MessageID:      strconv.FormatInt(msg.MessageID, 10),
		ChannelID:      ChannelID,
		ExternalChatID: extChatID,
		ChatType:       chatType,
		ThreadID:       threadIDStr,
		SenderID:       strconv.FormatInt(msg.From.ID, 10),
		SenderName:     senderName,
		Mentioned:      mentioned,
		Kind:           channel.EventKindMessage,
		Text:           text,
		Attachments:    attachments,
		Metadata: map[string]string{
			"telegram_chat_id":   chatIDStr,
			"telegram_thread_id": threadIDStr,
		},
		Timestamp: ts,
	})
}

func (a *Adapter) handleCallbackQuery(ctx context.Context, updateID int64, cq *tgCallbackQuery) {
	if cq == nil {
		return
	}
	data := strings.TrimSpace(cq.Data)

	// 1. Interactive command buttons (e.g. click-to-switch /sessions or /workspaces).
	if cmd, ok := a.decodeCommandCallbackData(data); ok {
		_ = a.answerCallbackQuery(ctx, cq.ID, "OK")
		a.mu.RLock()
		onEvent := a.onEvent
		a.mu.RUnlock()
		if onEvent == nil {
			return
		}
		extChatID := ""
		threadIDStr := ""
		chatIDStr := ""
		chatType := "dm"
		msgID := ""
		if cq.Message != nil {
			chatIDStr = strconv.FormatInt(cq.Message.Chat.ID, 10)
			extChatID = chatIDStr
			if cq.Message.MessageThreadID > 1 {
				threadIDStr = strconv.FormatInt(cq.Message.MessageThreadID, 10)
				extChatID = chatIDStr + ":" + threadIDStr
			}
			if cq.Message.Chat.Type == "group" || cq.Message.Chat.Type == "supergroup" || cq.Message.Chat.Type == "channel" {
				chatType = "group"
			}
			msgID = strconv.FormatInt(cq.Message.MessageID, 10)
		}
		onEvent(sdk.ChannelEvent{
			EventID:        "tg:cmd:" + strconv.FormatInt(updateID, 10),
			MessageID:      msgID,
			ChannelID:      ChannelID,
			ExternalChatID: extChatID,
			ChatType:       chatType,
			ThreadID:       threadIDStr,
			SenderID:       strconv.FormatInt(cq.From.ID, 10),
			SenderName:     strings.TrimSpace(cq.From.Username),
			Mentioned:      true,
			Kind:           channel.EventKindMessage,
			Text:           cmd,
			Metadata: map[string]string{
				"telegram_chat_id":   chatIDStr,
				"telegram_thread_id": threadIDStr,
			},
			Timestamp: time.Now().UnixMilli(),
		})
		return
	}

	// 2. HITL tool approval buttons: "owl_ap:<a|s|r>:<approval_id>"
	if !strings.HasPrefix(data, "owl_ap:") {
		_ = a.answerCallbackQuery(ctx, cq.ID, "")
		return
	}
	parts := strings.SplitN(data, ":", 3)
	if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
		_ = a.answerCallbackQuery(ctx, cq.ID, "Invalid approval action")
		return
	}
	actionCode := parts[1]
	approvalID := strings.TrimSpace(parts[2])
	approved := actionCode == "a" || actionCode == "s"
	allowSession := actionCode == "s"

	toast := "Rejected"
	if approved {
		toast = "Approved"
	}
	_ = a.answerCallbackQuery(ctx, cq.ID, toast)

	a.mu.RLock()
	onEvent := a.onEvent
	a.mu.RUnlock()
	if onEvent == nil {
		return
	}

	extChatID := ""
	msgID := ""
	if cq.Message != nil {
		chatIDStr := strconv.FormatInt(cq.Message.Chat.ID, 10)
		extChatID = chatIDStr
		if cq.Message.MessageThreadID > 1 {
			extChatID = chatIDStr + ":" + strconv.FormatInt(cq.Message.MessageThreadID, 10)
		}
		msgID = strconv.FormatInt(cq.Message.MessageID, 10)
	}

	actPayload, _ := json.Marshal(channel.ApprovalActionPayload{
		ApprovalID:   approvalID,
		Approved:     approved,
		AllowSession: allowSession,
	})
	onEvent(sdk.ChannelEvent{
		EventID:        "tg:cb:" + strconv.FormatInt(updateID, 10),
		MessageID:      msgID,
		ChannelID:      ChannelID,
		ExternalChatID: extChatID,
		SenderID:       strconv.FormatInt(cq.From.ID, 10),
		SenderName:     strings.TrimSpace(cq.From.Username),
		Kind:           channel.EventKindApprovalAction,
		Payload:        actPayload,
		Timestamp:      time.Now().UnixMilli(),
	})
}

// ---------------------------------------------------------------------------
// Outbound Messages, Typing, Streaming & Inline Keyboard Approvals
// ---------------------------------------------------------------------------

func parseTGTarget(externalChatID, threadID string, meta map[string]string) (chatID string, thread int64) {
	chatID = strings.TrimSpace(externalChatID)
	if idx := strings.IndexByte(chatID, ':'); idx > 0 {
		if threadID == "" {
			threadID = chatID[idx+1:]
		}
		chatID = chatID[:idx]
	}
	if meta != nil {
		if cid := strings.TrimSpace(meta["telegram_chat_id"]); cid != "" {
			chatID = cid
		}
		if tid := strings.TrimSpace(meta["telegram_thread_id"]); tid != "" && threadID == "" {
			threadID = tid
		}
	}
	if threadID != "" {
		if v, err := strconv.ParseInt(strings.TrimSpace(threadID), 10, 64); err == nil && v > 1 {
			thread = v
		}
	}
	return chatID, thread
}

// SendTyping emits a Telegram "typing" chat action when show_typing is enabled.
func (a *Adapter) SendTyping(ctx context.Context, target sdk.ChannelTarget) error {
	if !a.cfg.ShowTyping {
		return nil
	}
	chatID, threadID := parseTGTarget(target.ExternalChatID, target.ThreadID, target.Metadata)
	if chatID == "" {
		return nil
	}
	req := map[string]any{
		"chat_id": chatID,
		"action":  "typing",
	}
	if threadID > 1 {
		req["message_thread_id"] = threadID
	}
	return a.callAPI(ctx, "sendChatAction", req, nil)
}

// SendMessage sends chunked Markdown-to-HTML text (with automatic plain-text fallback
// and optional InlineKeyboard buttons for interactive command replies).
func (a *Adapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	chatID, threadID := parseTGTarget(msg.ExternalChatID, msg.ThreadID, msg.Metadata)
	if chatID == "" {
		return errors.New("telegram: missing target chat_id")
	}

	var replyMarkup any
	if msg.EventType == channel.OutboundEventCommandReply && len(msg.Payload) > 0 {
		var cp channel.CommandReplyPayload
		if err := json.Unmarshal(msg.Payload, &cp); err == nil && len(cp.Buttons) > 0 {
			keyboard := make([][]map[string]any, 0, len(cp.Buttons))
			for _, row := range cp.Buttons {
				if len(row) == 0 {
					continue
				}
				tgRow := make([]map[string]any, 0, len(row))
				for _, btn := range row {
					if strings.TrimSpace(btn.Label) == "" || strings.TrimSpace(btn.Command) == "" {
						continue
					}
					tgRow = append(tgRow, map[string]any{
						"text":          btn.Label,
						"callback_data": a.encodeCommandCallbackData(btn.Command),
					})
				}
				if len(tgRow) > 0 {
					keyboard = append(keyboard, tgRow)
				}
			}
			if len(keyboard) > 0 {
				replyMarkup = map[string]any{"inline_keyboard": keyboard}
			}
		}
	}

	chunks := chunkTelegramText(text, telegramSendChunkUTF16)
	for i, chunk := range chunks {
		var markup any
		if i == len(chunks)-1 {
			markup = replyMarkup
		}
		if _, err := a.sendFormattedText(ctx, chatID, threadID, chunk, markup); err != nil {
			return err
		}
	}
	return nil
}

// SendStreamChunk performs throttled Telegram message-edit streaming.
func (a *Adapter) SendStreamChunk(ctx context.Context, chunk sdk.ChannelStreamChunk) error {
	key := chunk.ExternalChatID + "\x00" + chunk.RunID
	chatID, threadID := parseTGTarget(chunk.ExternalChatID, chunk.ThreadID, chunk.Metadata)
	if chatID == "" {
		return errors.New("telegram: missing chat_id for stream")
	}

	isFinal := chunk.Phase == "end"
	htmlBody, plainBody := buildTelegramStreamPayload(chunk.AccumulatedContent, chunk.AccumulatedReasoning, isFinal)

	switch chunk.Phase {
	case "start":
		if strings.TrimSpace(plainBody) == "" {
			return nil
		}
		previewHTML := htmlBody
		previewPlain := truncateUTF16(plainBody, telegramSendChunkUTF16)
		if utf16Len(previewHTML) > telegramSendChunkUTF16 {
			previewHTML = markdownToTelegramHTML(previewPlain)
		}
		msgID, err := a.sendPreparedHTML(ctx, chatID, threadID, previewHTML, previewPlain, nil)
		if err != nil {
			return err
		}
		a.streamMu.Lock()
		a.activeStreams[key] = &tgStreamState{
			chatID:    chatID,
			threadID:  threadID,
			messageID: msgID,
			lastEdit:  time.Now(),
			lastText:  previewHTML,
		}
		a.streamMu.Unlock()
		return nil

	case "delta":
		if strings.TrimSpace(plainBody) == "" {
			return nil
		}
		a.streamMu.Lock()
		st := a.activeStreams[key]
		a.streamMu.Unlock()
		if st == nil {
			return nil
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		previewHTML := htmlBody
		previewPlain := truncateUTF16(plainBody, telegramSendChunkUTF16)
		if utf16Len(previewHTML) > telegramSendChunkUTF16 {
			previewHTML = markdownToTelegramHTML(previewPlain)
		}
		if previewHTML == st.lastText || time.Since(st.lastEdit) < streamEditMinInterval {
			return nil
		}
		st.lastEdit = time.Now()
		st.lastText = previewHTML
		return a.editPreparedHTML(ctx, st.chatID, st.messageID, previewHTML, previewPlain, nil)

	case "end":
		a.streamMu.Lock()
		st := a.activeStreams[key]
		delete(a.activeStreams, key)
		a.streamMu.Unlock()
		if st == nil {
			return errors.New("telegram: no active stream")
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if strings.TrimSpace(plainBody) == "" {
			return nil
		}
		// If the full HTML payload (including optional collapsible <blockquote expandable> thinking)
		// fits inside Telegram's 4000 UTF-16 code unit limit, edit the streaming message in place directly.
		if utf16Len(htmlBody) <= telegramSendChunkUTF16 {
			if htmlBody != st.lastText {
				_ = a.editPreparedHTML(ctx, st.chatID, st.messageID, htmlBody, truncateUTF16(plainBody, telegramSendChunkUTF16), nil)
			}
			return nil
		}
		// Otherwise split across multiple messages cleanly, preserving thinking block at top when present.
		chunks := chunkTelegramText(plainBody, telegramSendChunkUTF16)
		if len(chunks) == 0 {
			return nil
		}
		firstHTML := markdownToTelegramHTML(chunks[0])
		if firstHTML != st.lastText {
			_ = a.editPreparedHTML(ctx, st.chatID, st.messageID, firstHTML, chunks[0], nil)
		}
		for _, extra := range chunks[1:] {
			if _, err := a.sendFormattedText(ctx, st.chatID, st.threadID, extra, nil); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

// SendApprovalCard posts a Telegram message with interactive InlineKeyboard approval buttons.
func (a *Adapter) SendApprovalCard(ctx context.Context, req sdk.ApprovalRequest) error {
	chatID, threadID := parseTGTarget(req.ExternalChatID, req.ThreadID, req.Metadata)
	if chatID == "" {
		return errors.New("telegram: approval card missing chat_id")
	}

	bodyMD := formatTelegramApprovalMarkdown(req)
	row := []map[string]any{
		{"text": "✅ Approve", "callback_data": "owl_ap:a:" + req.ID},
	}
	if req.RiskLevel == sdk.RiskL2Session {
		row = append(row, map[string]any{
			"text":          "✅ Session",
			"callback_data": "owl_ap:s:" + req.ID,
		})
	}
	row = append(row, map[string]any{
		"text":          "❌ Reject",
		"callback_data": "owl_ap:r:" + req.ID,
	})
	replyMarkup := map[string]any{
		"inline_keyboard": [][]map[string]any{row},
	}

	msgID, err := a.sendFormattedText(ctx, chatID, threadID, bodyMD, replyMarkup)
	if err != nil {
		return err
	}
	if msgID > 0 {
		a.approvalMu.Lock()
		a.approvalCards[req.ID] = sentTGApproval{
			chatID:    chatID,
			messageID: msgID,
			bodyHTML:  markdownToTelegramHTML(bodyMD),
		}
		a.approvalMu.Unlock()
	}
	return nil
}

// ResolveApprovalCard edits the Telegram approval message in-place and removes its inline buttons.
func (a *Adapter) ResolveApprovalCard(ctx context.Context, req sdk.ApprovalRequest, resolution sdk.ApprovalResolution) error {
	a.approvalMu.Lock()
	sent, ok := a.approvalCards[req.ID]
	delete(a.approvalCards, req.ID)
	a.approvalMu.Unlock()
	if !ok || sent.messageID <= 0 {
		return errors.New("telegram: approval message_id not tracked")
	}

	statusBadge := "⌛ Cancelled"
	switch resolution.Status {
	case sdk.ApprovalApproved:
		statusBadge = "✅ Approved"
		if resolution.AllowSession {
			statusBadge = "✅ Approved (Session Grant)"
		}
	case sdk.ApprovalRejected:
		statusBadge = "❌ Rejected"
		if reason := strings.TrimSpace(resolution.RejectReason); reason != "" {
			statusBadge += ": " + reason
		}
	}
	if ch := strings.TrimSpace(resolution.OperatorChannel); ch != "" {
		statusBadge += fmt.Sprintf(" via %s", ch)
	}

	updatedMD := fmt.Sprintf("🛡️ **Tool Approval (`%s`)**\n%s", req.ToolName, statusBadge)
	return a.editFormattedText(ctx, sent.chatID, sent.messageID, updatedMD, map[string]any{
		"inline_keyboard": [][]any{},
	})
}

func formatTelegramApprovalMarkdown(req sdk.ApprovalRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🛡️ **Owl Tool Approval Required**\n")
	fmt.Fprintf(&b, "**Tool:** `%s` (`%s`)\n", req.ToolName, req.RiskLevel)
	if len(req.Summary) > 0 {
		var m map[string]any
		if err := json.Unmarshal(req.Summary, &m); err == nil {
			if cmd, ok := m["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				fmt.Fprintf(&b, "```bash\n%s\n```\n", truncateUTF16(strings.TrimSpace(cmd), 1000))
			} else if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
				fmt.Fprintf(&b, "**Path:** `%s`\n", strings.TrimSpace(p))
			}
		}
	}
	shortID := req.ID
	if len(shortID) > 10 {
		shortID = shortID[:10]
	}
	fmt.Fprintf(&b, "Fallback: `/approve %s` or `/reject %s`", shortID, shortID)
	return b.String()
}

// ---------------------------------------------------------------------------
// Telegram Bot API HTTP Helpers
// ---------------------------------------------------------------------------

func (a *Adapter) sendFormattedText(ctx context.Context, chatID string, threadID int64, markdownText string, replyMarkup any) (int64, error) {
	return a.sendPreparedHTML(ctx, chatID, threadID, markdownToTelegramHTML(markdownText), markdownText, replyMarkup)
}

func (a *Adapter) sendPreparedHTML(ctx context.Context, chatID string, threadID int64, htmlText, plainFallback string, replyMarkup any) (int64, error) {
	payload := map[string]any{
		"chat_id":    chatID,
		"text":       htmlText,
		"parse_mode": "HTML",
	}
	if threadID > 1 {
		payload["message_thread_id"] = threadID
	}
	if replyMarkup != nil {
		payload["reply_markup"] = replyMarkup
	}
	var res tgMessage
	err := a.callAPI(ctx, "sendMessage", payload, &res)
	if err != nil && isEntityParseError(err) {
		delete(payload, "parse_mode")
		payload["text"] = plainFallback
		err = a.callAPI(ctx, "sendMessage", payload, &res)
	}
	return res.MessageID, err
}

func (a *Adapter) editFormattedText(ctx context.Context, chatID string, messageID int64, markdownText string, replyMarkup any) error {
	return a.editPreparedHTML(ctx, chatID, messageID, markdownToTelegramHTML(markdownText), markdownText, replyMarkup)
}

func (a *Adapter) editPreparedHTML(ctx context.Context, chatID string, messageID int64, htmlText, plainFallback string, replyMarkup any) error {
	payload := map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       htmlText,
		"parse_mode": "HTML",
	}
	if replyMarkup != nil {
		payload["reply_markup"] = replyMarkup
	}
	err := a.callAPI(ctx, "editMessageText", payload, nil)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
			return nil
		}
		if isEntityParseError(err) {
			delete(payload, "parse_mode")
			payload["text"] = plainFallback
			err = a.callAPI(ctx, "editMessageText", payload, nil)
		}
	}
	return err
}

func (a *Adapter) answerCallbackQuery(ctx context.Context, callbackID, text string) error {
	payload := map[string]any{
		"callback_query_id": callbackID,
	}
	if text != "" {
		payload["text"] = text
	}
	return a.callAPI(ctx, "answerCallbackQuery", payload, nil)
}

func (a *Adapter) downloadTelegramFile(ctx context.Context, fileID, extHint string) (string, error) {
	if strings.TrimSpace(a.cfg.MediaDir) == "" || strings.TrimSpace(fileID) == "" {
		return "", nil
	}
	var tgFile struct {
		FilePath string `json:"file_path"`
		FileSize int64  `json:"file_size"`
	}
	if err := a.callAPI(ctx, "getFile", map[string]any{"file_id": fileID}, &tgFile); err != nil {
		return "", err
	}
	if tgFile.FilePath == "" || tgFile.FileSize > maxInboundMediaBytes {
		return "", nil
	}
	fileURL := fmt.Sprintf("%s/file/bot%s/%s", a.baseURL, a.cfg.BotToken, strings.TrimPrefix(tgFile.FilePath, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("telegram file HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInboundMediaBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInboundMediaBytes {
		return "", err
	}
	if err := os.MkdirAll(a.cfg.MediaDir, 0o700); err != nil {
		return "", err
	}
	ext := filepath.Ext(tgFile.FilePath)
	if ext == "" {
		ext = extHint
	}
	if ext == "" {
		ext = ".bin"
	}
	safeID := fileID
	if len(safeID) > 12 {
		safeID = safeID[:12]
	}
	dst := filepath.Join(a.cfg.MediaDir, fmt.Sprintf("tg_%d_%s%s", time.Now().UnixMilli(), safeID, ext))
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}

func (a *Adapter) callAPI(ctx context.Context, method string, body any, out any) error {
	endpoint := fmt.Sprintf("%s/bot%s/%s", a.baseURL, a.cfg.BotToken, method)
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}
	if err := json.Unmarshal(rawResp, &env); err != nil {
		return fmt.Errorf("telegram %s HTTP %d: invalid json response", method, resp.StatusCode)
	}
	if !env.OK {
		return fmt.Errorf("telegram %s error %d: %s", method, env.ErrorCode, env.Description)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("telegram %s decode result: %w", method, err)
		}
	}
	return nil
}

func isEntityParseError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "can't parse entities") || strings.Contains(msg, "cannot parse entities")
}

func truncateUTF16(s string, maxUnits int) string {
	chunks := chunkTelegramText(s, maxUnits)
	if len(chunks) == 0 {
		return ""
	}
	return chunks[0]
}

func (a *Adapter) logger(ctx context.Context) *slog.Logger {
	if a.cfg.LogMgr != nil {
		return a.cfg.LogMgr.ForContext(ctx, "channel-telegram")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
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
