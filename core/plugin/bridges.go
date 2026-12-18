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
