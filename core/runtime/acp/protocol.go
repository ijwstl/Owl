package acp

import (
	"encoding/json"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ProtocolVersion is the current ACP integer protocol version.
	ProtocolVersion = 1

	MethodInitialize               = "initialize"
	MethodSessionNew               = "session/new"
	MethodSessionLoad              = "session/load"
	MethodSessionResume            = "session/resume"
	MethodSessionSetModel          = "session/set_model"
	MethodSessionPrompt            = "session/prompt"
	MethodSessionCancel            = "session/cancel"
	MethodSessionUpdate            = "session/update"
	MethodSessionRequestPermission = "session/request_permission"
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type implementationInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

type fsClientCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type clientCapabilities struct {
	FS       fsClientCapabilities `json:"fs"`
	Terminal bool                 `json:"terminal"`
}

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientInfo         implementationInfo `json:"clientInfo"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
}

type initializeResult struct {
	ProtocolVersion   int                `json:"protocolVersion"`
	AgentInfo         implementationInfo `json:"agentInfo,omitempty"`
	AgentCapabilities json.RawMessage    `json:"agentCapabilities,omitempty"`
}

type acpMCPServer struct {
	Name    string         `json:"name"`
	Type    string         `json:"type,omitempty"`
	Command string         `json:"command,omitempty"`
	Args    []string       `json:"args,omitempty"`
	Env     []acpEnvVar    `json:"env,omitempty"`
	URL     string         `json:"url,omitempty"`
	Headers []acpHTTPHeader `json:"headers,omitempty"`
}

type acpEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type acpHTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sessionNewParams struct {
	CWD                   string         `json:"cwd"`
	AdditionalDirectories []string       `json:"additionalDirectories,omitempty"`
	MCPServers            []acpMCPServer `json:"mcpServers"`
}

type sessionLoadParams struct {
	SessionID             string         `json:"sessionId"`
	CWD                   string         `json:"cwd"`
	AdditionalDirectories []string       `json:"additionalDirectories,omitempty"`
	MCPServers            []acpMCPServer `json:"mcpServers"`
}

type sessionModelInfo struct {
	ModelID string `json:"modelId"`
	ID      string `json:"id"`
	Name    string `json:"name"`
}

type sessionModelsState struct {
	CurrentModelID  string             `json:"currentModelId,omitempty"`
	AvailableModels []sessionModelInfo `json:"availableModels,omitempty"`
}

type sessionNewResult struct {
	SessionID string              `json:"sessionId"`
	Models    *sessionModelsState `json:"models,omitempty"`
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

type sessionSetModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type sessionPromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

type usageStats struct {
	InputTokens      int `json:"inputTokens,omitempty"`
	OutputTokens     int `json:"outputTokens,omitempty"`
	PromptTokens     int `json:"promptTokens,omitempty"`
	CompletionTokens int `json:"completionTokens,omitempty"`
	CachedReadTokens int `json:"cachedReadTokens,omitempty"`
	CachedTokens     int `json:"cachedTokens,omitempty"`
}

type sessionPromptResult struct {
	StopReason string      `json:"stopReason,omitempty"`
	Usage      *usageStats `json:"usage,omitempty"`
}

type sessionCancelParams struct {
	SessionID string `json:"sessionId"`
}

type sessionUpdateParams struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type toolLocation struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type toolCallContent struct {
	Type    string          `json:"type,omitempty"`
	Text    string          `json:"text,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
	Path    string          `json:"path,omitempty"`
	OldText string          `json:"oldText,omitempty"`
	NewText string          `json:"newText,omitempty"`
}

type sessionUpdateEnvelope struct {
	SessionUpdate string                 `json:"sessionUpdate"`
	Content       json.RawMessage        `json:"content,omitempty"`
	ToolCallID    string                 `json:"toolCallId,omitempty"`
	Title         string                 `json:"title,omitempty"`
	Kind          string                 `json:"kind,omitempty"`
	Status        string                 `json:"status,omitempty"`
	RawInput      json.RawMessage        `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage        `json:"rawOutput,omitempty"`
	Locations     []toolLocation         `json:"locations,omitempty"`
	Entries       []sdk.RuntimePlanEntry `json:"entries,omitempty"`
	Usage         *usageStats            `json:"usage,omitempty"`
	InputTokens   int                    `json:"inputTokens,omitempty"`
	OutputTokens  int                    `json:"outputTokens,omitempty"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // "allow_once" | "allow_always" | "reject_once" | "reject_always"
}

type permissionToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"` // "read" | "edit" | "delete" | "move" | "search" | "execute" | "think" | "fetch" | "other"
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Locations  []toolLocation  `json:"locations,omitempty"`
}

type requestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  permissionToolCall `json:"toolCall"`
	Options   []permissionOption `json:"options"`
}

type permissionOutcome struct {
	Outcome  string `json:"outcome"`            // "selected" | "cancelled"
	OptionID string `json:"optionId,omitempty"` // set when outcome == "selected"
}

type requestPermissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}

// parseAgentCapabilities decodes both ACP v1 and RFD capability layouts into sdk.RuntimeCapabilities.
func parseAgentCapabilities(res initializeResult) sdk.RuntimeCapabilities {
	caps := sdk.RuntimeCapabilities{
		SupportsApprovalBridge: true,
		AgentName:              strings.TrimSpace(res.AgentInfo.Name),
		AgentVersion:           strings.TrimSpace(res.AgentInfo.Version),
		ProtocolVersion:        res.ProtocolVersion,
	}
	if caps.AgentName == "" {
		caps.AgentName = strings.TrimSpace(res.AgentInfo.Title)
	}
	if len(res.AgentCapabilities) == 0 {
		return caps
	}

	var raw map[string]any
	if err := json.Unmarshal(res.AgentCapabilities, &raw); err != nil {
		return caps
	}

	if truthyField(raw["loadSession"]) {
		caps.SupportsLoadSession = true
	}
	if truthyField(raw["additionalDirectories"]) {
		caps.SupportsMultiRoot = true
	}
	if truthyField(raw["mcpServers"]) {
		caps.SupportsMCPServers = true
	}
	if mcpCaps, ok := raw["mcpCapabilities"].(map[string]any); ok {
		if truthyField(mcpCaps["http"]) || truthyField(mcpCaps["sse"]) || truthyField(mcpCaps["stdio"]) {
			caps.SupportsMCPServers = true
		}
	}
	if sessCaps, ok := raw["sessionCapabilities"].(map[string]any); ok {
		if sessCaps["resume"] != nil {
			caps.SupportsLoadSession = true
		}
		if truthyField(sessCaps["additionalDirectories"]) || sessCaps["additionalDirectories"] != nil && !isExplicitFalse(sessCaps["additionalDirectories"]) {
			caps.SupportsMultiRoot = true
		}
	}
	if wsCaps, ok := raw["workspaceCapabilities"].(map[string]any); ok {
		if truthyField(wsCaps["additionalDirectories"]) {
			caps.SupportsMultiRoot = true
		}
	}
	if promptCaps, ok := raw["promptCapabilities"].(map[string]any); ok {
		if truthyField(promptCaps["image"]) {
			caps.SupportsImage = true
		}
	}

	return caps
}

func truthyField(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case map[string]any:
		return true
	default:
		return false
	}
}

func isExplicitFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func convertMCPServers(in []sdk.MCPServerSpec) []acpMCPServer {
	out := make([]acpMCPServer, 0, len(in))
	for _, s := range in {
		srv := acpMCPServer{
			Name:    s.Name,
			Type:    s.Type,
			Command: s.Command,
			Args:    append([]string(nil), s.Args...),
			URL:     s.URL,
		}
		for k, v := range s.Env {
			srv.Env = append(srv.Env, acpEnvVar{Name: k, Value: v})
		}
		for k, v := range s.Headers {
			srv.Headers = append(srv.Headers, acpHTTPHeader{Name: k, Value: v})
		}
		out = append(out, srv)
	}
	return out
}

func extractTextFromContent(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var block contentBlock
	if err := json.Unmarshal(raw, &block); err == nil && block.Text != "" {
		return block.Text
	}
	var blocks []toolCallContent
	if err := json.Unmarshal(raw, &blocks); err == nil && len(blocks) > 0 {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
				continue
			}
			if len(b.Content) > 0 {
				if nested := extractTextFromContent(b.Content); nested != "" {
					parts = append(parts, nested)
				}
			}
			if b.Type == "diff" && b.Path != "" {
				parts = append(parts, "Modified "+b.Path)
			}
		}
		return strings.Join(parts, "\n")
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return plain
	}
	return ""
}
