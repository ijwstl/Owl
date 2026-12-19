package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// subprocessTool adapts a plugin-declared tool into a first-class sdk.Tool
// so it participates in Owl's ApprovalManager, AuditSink, and ReAct loop transparently.
type subprocessTool struct {
	pluginID string
	decl     ToolDecl
	client   *SubprocessClient
	audit    sdk.AuditSink
}

func (t *subprocessTool) Schema() sdk.ToolSchema {
	params := t.decl.Parameters
	if len(params) == 0 {
		params = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return sdk.ToolSchema{
		Name:        t.decl.Name,
		Description: fmt.Sprintf("[Plugin %s] %s", t.pluginID, t.decl.Description),
		Parameters:  params,
	}
}

func (t *subprocessTool) AllowedInChat() bool {
	return t.decl.AllowedInChat
}

func (t *subprocessTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	risk := t.decl.RiskLevel
	if risk == "" {
		risk = sdk.RiskL2Session
	}
	summary, _ := json.Marshal(map[string]any{
		"plugin_id": t.pluginID,
		"tool_name": t.decl.Name,
		"arguments": json.RawMessage(rawArgs),
	})
	return risk, summary, nil
}

func (t *subprocessTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var parsedArgs any
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &parsedArgs)
	}
	var rpcRes struct {
		Content string `json:"content"`
		IsError bool   `json:"is_error,omitempty"`
	}
	err := t.client.Call(ctx, "tool.execute", map[string]any{
		"tool_name": t.decl.Name,
		"arguments": parsedArgs,
		"exec_context": map[string]any{
			"session_id": execCtx.SessionID,
			"run_id":     execCtx.RunID,
			"mode":       execCtx.Mode,
			"incognito":  execCtx.Incognito,
		},
	}, &rpcRes)

	if t.audit != nil {
		decision := "allow"
		summary := fmt.Sprintf("plugin tool %s executed", t.decl.Name)
		if err != nil || rpcRes.IsError {
			decision = "error"
			if err != nil {
				summary = fmt.Sprintf("plugin tool %s failed: %v", t.decl.Name, err)
			}
		}
		payloadRaw, _ := json.Marshal(map[string]string{"summary": summary})
		_ = t.audit.Record(ctx, sdk.AuditEvent{
			ID:             storage.NewID(),
			Actor:          "local",
			Source:         "plugin:" + t.pluginID,
			SessionID:      execCtx.SessionID,
			Action:         "tool.execute:" + t.decl.Name,
			Decision:       decision,
			PayloadSummary: payloadRaw,
			CreatedAt:      time.Now().UnixMilli(),
		})
	}

	if err != nil {
		return sdk.ToolResult{
			ToolName: t.decl.Name,
			Content:  fmt.Sprintf("Plugin %s tool %s failed: %v", t.pluginID, t.decl.Name, err),
			IsError:  true,
		}, err
	}
	return sdk.ToolResult{
		ToolName: t.decl.Name,
		Content:  rpcRes.Content,
		IsError:  rpcRes.IsError,
	}, nil
}

// subprocessHook adapts a plugin-declared lifecycle hook into sdk.LifecycleHook.
type subprocessHook struct {
	pluginID string
	decl     HookDecl
	events   map[string]bool
	client   *SubprocessClient
}

func newSubprocessHook(pluginID string, decl HookDecl, client *SubprocessClient) *subprocessHook {
	evMap := make(map[string]bool, len(decl.Events))
	for _, ev := range decl.Events {
		evMap[strings.TrimSpace(ev)] = true
	}
	return &subprocessHook{
		pluginID: pluginID,
		decl:     decl,
		events:   evMap,
		client:   client,
	}
}

func (h *subprocessHook) Name() string {
	return "plugin:" + h.pluginID + ":" + h.decl.Name
}

func (h *subprocessHook) Priority() int {
	if h.decl.Priority == 0 {
		return 100
	}
	return h.decl.Priority
}

func (h *subprocessHook) invoke(ctx context.Context, eventName string, payload any) error {
	if !h.events[eventName] {
		return nil
	}
	var rpcRes struct {
		Block  bool   `json:"block,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := h.client.Call(callCtx, "hook.invoke", map[string]any{
		"hook":    h.decl.Name,
		"event":   eventName,
		"payload": payload,
	}, &rpcRes); err != nil {
		// Fail-open on transient plugin hook RPC errors so a misbehaving plugin cannot brick core chat.
		return nil
	}
	if rpcRes.Block {
		reason := strings.TrimSpace(rpcRes.Reason)
		if reason == "" {
			reason = "blocked by plugin " + h.pluginID
		}
		return fmt.Errorf("%w: %s", sdk.ErrBlockedByHook, reason)
	}
	return nil
}

func (h *subprocessHook) OnBeforeLLMCall(ctx context.Context, req *sdk.ChatRequest) error {
	return h.invoke(ctx, "before_llm_call", map[string]any{
		"model":         req.Model,
		"message_count": len(req.Messages),
		"tool_count":    len(req.Tools),
	})
}

func (h *subprocessHook) OnAfterLLMCall(ctx context.Context, resp *sdk.ChatResponse) error {
	return h.invoke(ctx, "after_llm_call", map[string]any{
		"finish_reason": resp.FinishReason,
		"output_tokens": resp.OutputTokens,
		"tool_calls":    len(resp.ToolCalls),
	})
}

func (h *subprocessHook) OnBeforeToolCall(ctx context.Context, call *sdk.ToolCall) error {
	return h.invoke(ctx, "before_tool_call", map[string]any{
		"tool_call_id": call.ID,
		"tool_name":    call.Name,
	})
}

func (h *subprocessHook) OnAfterToolCall(ctx context.Context, result *sdk.ToolResult) error {
	return h.invoke(ctx, "after_tool_call", map[string]any{
		"tool_call_id": result.ToolCallID,
		"tool_name":    result.ToolName,
		"is_error":     result.IsError,
	})
}

// subprocessMarketProvider adapts a subprocess plugin with `market:provide` permission into
// a first-class sdk.MarketCatalogProvider over JSON-RPC 2.0 (`market.search` & `market.get_item`).
type subprocessMarketProvider struct {
	pluginID   string
	marketID   string
	marketName string
	kinds      map[string]bool
	client     *SubprocessClient
}

var _ sdk.MarketCatalogProvider = (*subprocessMarketProvider)(nil)

func newSubprocessMarketProvider(pluginID string, decl *MarketDecl, client *SubprocessClient) *subprocessMarketProvider {
	marketID := pluginID
	marketName := pluginID
	var kindSet map[string]bool
	if decl != nil {
		if strings.TrimSpace(decl.ID) != "" {
			marketID = strings.TrimSpace(decl.ID)
		}
		if strings.TrimSpace(decl.Name) != "" {
			marketName = strings.TrimSpace(decl.Name)
		}
		if len(decl.Kinds) > 0 {
			kindSet = make(map[string]bool, len(decl.Kinds))
			for _, k := range decl.Kinds {
				kindSet[strings.ToLower(strings.TrimSpace(k))] = true
			}
		}
	}
	return &subprocessMarketProvider{
		pluginID:   pluginID,
		marketID:   marketID,
		marketName: marketName,
		kinds:      kindSet,
		client:     client,
	}
}

func (p *subprocessMarketProvider) ID() string   { return p.marketID }
func (p *subprocessMarketProvider) Name() string { return p.marketName }

func (p *subprocessMarketProvider) SearchPage(ctx context.Context, q sdk.MarketQuery) (*sdk.MarketSearchResult, error) {
	if p.client == nil {
		return nil, fmt.Errorf("market plugin %s is not running", p.pluginID)
	}
	kind := strings.ToLower(strings.TrimSpace(q.Kind))
	if kind != "" && len(p.kinds) > 0 && !p.kinds[kind] {
		return &sdk.MarketSearchResult{
			Items:    []sdk.MarketItem{},
			Total:    0,
			Page:     q.Page,
			PageSize: q.PageSize,
			HasMore:  false,
		}, nil
	}

	page := q.Page
	if page <= 0 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 12
	}

	var rpcRes sdk.MarketSearchResult
	if err := p.client.Call(ctx, "market.search", map[string]any{
		"query":     strings.TrimSpace(q.Query),
		"kind":      kind,
		"tag":       strings.TrimSpace(q.Tag),
		"page":      page,
		"page_size": pageSize,
	}, &rpcRes); err != nil {
		return nil, err
	}

	outItems := make([]sdk.MarketItem, 0, len(rpcRes.Items))
	for _, it := range rpcRes.Items {
		norm, ok := normalizeMarketPluginItem(it, p.marketID, p.marketName)
		if !ok {
			continue
		}
		outItems = append(outItems, norm)
	}
	rpcRes.Items = outItems
	if rpcRes.Page <= 0 {
		rpcRes.Page = page
	}
	if rpcRes.PageSize <= 0 {
		rpcRes.PageSize = pageSize
	}
	if rpcRes.Total < len(outItems) {
		rpcRes.Total = len(outItems)
	}
	return &rpcRes, nil
}

func (p *subprocessMarketProvider) GetItem(ctx context.Context, itemID string) (*sdk.MarketItem, error) {
	if p.client == nil {
		return nil, fmt.Errorf("market plugin %s is not running", p.pluginID)
	}
	var raw json.RawMessage
	if err := p.client.Call(ctx, "market.get_item", map[string]any{
		"item_id": strings.TrimSpace(itemID),
	}, &raw); err != nil {
		return nil, err
	}

	// Accept either { "item": { ... } } envelope or flat MarketItem JSON.
	var env struct {
		Item *sdk.MarketItem `json:"item"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Item != nil {
		norm, ok := normalizeMarketPluginItem(*env.Item, p.marketID, p.marketName)
		if !ok {
			return nil, fmt.Errorf("%w: invalid market item %s", sdk.ErrNotFound, itemID)
		}
		return &norm, nil
	}

	var flat sdk.MarketItem
	if err := json.Unmarshal(raw, &flat); err != nil {
		return nil, fmt.Errorf("market plugin %s: invalid get_item response: %w", p.pluginID, err)
	}
	norm, ok := normalizeMarketPluginItem(flat, p.marketID, p.marketName)
	if !ok {
		return nil, fmt.Errorf("%w: market item %s", sdk.ErrNotFound, itemID)
	}
	return &norm, nil
}

func normalizeMarketPluginItem(item sdk.MarketItem, sourceID, sourceName string) (sdk.MarketItem, bool) {
	item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
	if item.Kind != "skill" && item.Kind != "mcp" {
		return sdk.MarketItem{}, false
	}
	item.Name = strings.TrimSpace(item.Name)
	item.DisplayName = strings.TrimSpace(item.DisplayName)
	if item.Name == "" {
		if item.SkillTemplate != nil && strings.TrimSpace(item.SkillTemplate.Slug) != "" {
			item.Name = strings.TrimSpace(item.SkillTemplate.Slug)
		} else if item.MCPTemplate != nil && strings.TrimSpace(item.MCPTemplate.Name) != "" {
			item.Name = strings.TrimSpace(item.MCPTemplate.Name)
		} else if item.DisplayName != "" {
			item.Name = item.DisplayName
		}
	}
	if item.Name == "" {
		return sdk.MarketItem{}, false
	}
	if item.DisplayName == "" {
		item.DisplayName = item.Name
	}
	item.SourceID = sourceID
	if strings.TrimSpace(item.SourceName) == "" {
		item.SourceName = sourceName
	}
	item.ID = strings.TrimSpace(item.ID)
	if item.ID == "" {
		item.ID = fmt.Sprintf("%s:%s:%s", sourceID, item.Kind, item.Name)
	}
	return item, true
}

// subprocessChannelAdapter adapts a subprocess plugin with `channels:register` permission into
// a full-featured sdk.ChannelAdapter + progressive streaming/approval-resolve/typing/status/test interfaces.
type subprocessChannelAdapter struct {
	pluginID   string
	channelKey string
	channelID  string
	decl       *ChannelDecl
	client     *SubprocessClient

	mu            sync.RWMutex
	onEvent       func(sdk.ChannelEvent)
	statusHandler func(sdk.ChannelStatusSnapshot)
	status        sdk.ChannelStatusSnapshot
	options       map[string]any
	secrets       map[string]string
}

var (
	_ sdk.ChannelAdapter                  = (*subprocessChannelAdapter)(nil)
	_ sdk.StreamingChannelAdapter         = (*subprocessChannelAdapter)(nil)
	_ sdk.ApprovalResolvingChannelAdapter = (*subprocessChannelAdapter)(nil)
	_ sdk.TypingChannelAdapter            = (*subprocessChannelAdapter)(nil)
	_ sdk.StatusReportingChannelAdapter   = (*subprocessChannelAdapter)(nil)
	_ sdk.StatusCallbackChannelAdapter    = (*subprocessChannelAdapter)(nil)
	_ sdk.TestableChannelAdapter          = (*subprocessChannelAdapter)(nil)
	_ sdk.ConfigurableChannelAdapter      = (*subprocessChannelAdapter)(nil)
)

func newSubprocessChannelAdapter(pluginID string, decl *ChannelDecl, client *SubprocessClient) *subprocessChannelAdapter {
	key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(decl.ChannelKey, "channel:")))
	if key == "" {
		key = pluginID
	}
	chID := "channel:" + key
	return &subprocessChannelAdapter{
		pluginID:   pluginID,
		channelKey: key,
		channelID:  chID,
		decl:       decl,
		client:     client,
		status: sdk.ChannelStatusSnapshot{
			ChannelID: chID,
			State:     sdk.ChannelStateStopped,
		},
	}
}

func (a *subprocessChannelAdapter) ID() string { return a.channelID }

func (a *subprocessChannelAdapter) SetStatusHandler(fn func(sdk.ChannelStatusSnapshot)) {
	a.mu.Lock()
	a.statusHandler = fn
	a.mu.Unlock()
}

func (a *subprocessChannelAdapter) Status() sdk.ChannelStatusSnapshot {
	a.mu.RLock()
	snap := a.status
	a.mu.RUnlock()
	return snap
}

func (a *subprocessChannelAdapter) updateStatus(snap sdk.ChannelStatusSnapshot) {
	if snap.ChannelID == "" {
		snap.ChannelID = a.channelID
	}
	a.mu.Lock()
	a.status = snap
	cb := a.statusHandler
	a.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

func (a *subprocessChannelAdapter) emitInbound(evt sdk.ChannelEvent) {
	if strings.TrimSpace(evt.ChannelID) == "" {
		evt.ChannelID = a.channelID
	}
	if evt.Timestamp <= 0 {
		evt.Timestamp = time.Now().UnixMilli()
	}
	a.mu.RLock()
	cb := a.onEvent
	a.mu.RUnlock()
	if cb != nil {
		cb(evt)
	}
}

func (a *subprocessChannelAdapter) ConfigureChannel(options map[string]any, secrets map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if options != nil {
		cp := make(map[string]any, len(options))
		for k, v := range options {
			cp[k] = v
		}
		a.options = cp
	} else {
		a.options = nil
	}
	if secrets != nil {
		cp := make(map[string]string, len(secrets))
		for k, v := range secrets {
			cp[k] = v
		}
		a.secrets = cp
	} else {
		a.secrets = nil
	}
}

func (a *subprocessChannelAdapter) snapshotConfig() (map[string]any, map[string]string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var opts map[string]any
	if a.options != nil {
		opts = make(map[string]any, len(a.options))
		for k, v := range a.options {
			opts[k] = v
		}
	}
	var secs map[string]string
	if a.secrets != nil {
		secs = make(map[string]string, len(a.secrets))
		for k, v := range a.secrets {
			secs[k] = v
		}
	}
	return opts, secs
}

func (a *subprocessChannelAdapter) Start(ctx context.Context, onEvent func(sdk.ChannelEvent)) error {
	a.mu.Lock()
	a.onEvent = onEvent
	a.mu.Unlock()

	a.updateStatus(sdk.ChannelStatusSnapshot{
		ChannelID: a.channelID,
		State:     sdk.ChannelStateConnecting,
	})
	opts, secs := a.snapshotConfig()
	var res struct {
		BotID   string         `json:"bot_id,omitempty"`
		BotName string         `json:"bot_name,omitempty"`
		Details map[string]any `json:"details,omitempty"`
	}
	if err := a.client.Call(ctx, "channel.start", map[string]any{
		"channel_id":  a.channelID,
		"channel_key": a.channelKey,
		"options":     opts,
		"secrets":     secs,
	}, &res); err != nil {
		a.updateStatus(sdk.ChannelStatusSnapshot{
			ChannelID: a.channelID,
			State:     sdk.ChannelStateError,
			LastError: err.Error(),
		})
		return err
	}
	a.updateStatus(sdk.ChannelStatusSnapshot{
		ChannelID:   a.channelID,
		State:       sdk.ChannelStateConnected,
		BotID:       res.BotID,
		BotName:     res.BotName,
		ConnectedAt: time.Now().UnixMilli(),
		Details:     res.Details,
	})
	return nil
}

func (a *subprocessChannelAdapter) Stop(ctx context.Context) error {
	a.mu.Lock()
	a.onEvent = nil
	a.mu.Unlock()
	var res any
	err := a.client.Call(ctx, "channel.stop", map[string]any{
		"channel_id": a.channelID,
	}, &res)
	a.updateStatus(sdk.ChannelStatusSnapshot{
		ChannelID: a.channelID,
		State:     sdk.ChannelStateStopped,
	})
	return err
}

func (a *subprocessChannelAdapter) SendMessage(ctx context.Context, msg sdk.OutboundMessage) error {
	var res any
	return a.client.Call(ctx, "channel.send", msg, &res)
}

func (a *subprocessChannelAdapter) SendApprovalCard(ctx context.Context, req sdk.ApprovalRequest) error {
	var res any
	return a.client.Call(ctx, "channel.send_approval", req, &res)
}

func (a *subprocessChannelAdapter) ResolveApprovalCard(ctx context.Context, req sdk.ApprovalRequest, resolution sdk.ApprovalResolution) error {
	var res any
	return a.client.Call(ctx, "channel.resolve_approval", map[string]any{
		"request":    req,
		"resolution": resolution,
	}, &res)
}

func (a *subprocessChannelAdapter) SendStreamChunk(ctx context.Context, chunk sdk.ChannelStreamChunk) error {
	var res any
	return a.client.Call(ctx, "channel.stream", chunk, &res)
}

func (a *subprocessChannelAdapter) SendTyping(ctx context.Context, target sdk.ChannelTarget) error {
	var res any
	return a.client.Call(ctx, "channel.typing", target, &res)
}

func (a *subprocessChannelAdapter) VerifyOperator(ctx context.Context, channelUserID string) (bool, error) {
	var res struct {
		Verified bool `json:"verified"`
	}
	if err := a.client.Call(ctx, "channel.verify_operator", map[string]any{
		"channel_id":      a.channelID,
		"channel_user_id": channelUserID,
	}, &res); err != nil {
		// If plugin doesn't implement verify_operator, fall back to Gateway's binding owner check.
		return true, nil
	}
	return res.Verified, nil
}

func (a *subprocessChannelAdapter) TestConnection(ctx context.Context) (map[string]any, error) {
	opts, secs := a.snapshotConfig()
	var res map[string]any
	if err := a.client.Call(ctx, "channel.test", map[string]any{
		"channel_id": a.channelID,
		"options":    opts,
		"secrets":    secs,
	}, &res); err != nil {
		return nil, err
	}
	return res, nil
}
