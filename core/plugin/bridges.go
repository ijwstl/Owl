package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
