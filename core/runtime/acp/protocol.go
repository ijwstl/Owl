package acp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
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
	MethodSessionFork              = "session/fork"
	MethodSessionSetModel          = "session/set_model"
	MethodSessionSetConfigOption   = "session/set_config_option"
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
	if detail := compactErrorData(e.Data, 400); detail != "" {
		return fmt.Sprintf("%s (%s)", e.Message, detail)
	}
	return e.Message
}

func compactErrorData(raw json.RawMessage, maxLen int) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err == nil {
		trimmed = buf.Bytes()
	}
	s := string(trimmed)
	if maxLen > 0 && len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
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

// acpMCPServerStdio matches the strict ACP McpServerStdio variant (untagged, required args/env arrays).
type acpMCPServerStdio struct {
	Name    string      `json:"name"`
	Command string      `json:"command"`
	Args    []string    `json:"args"`
	Env     []acpEnvVar `json:"env"`
}

// acpMCPServerRemote matches the strict ACP McpServerHttp / McpServerSse variants (tagged, required headers array).
type acpMCPServerRemote struct {
	Type    string          `json:"type"`
	Name    string          `json:"name"`
	URL     string          `json:"url"`
	Headers []acpHTTPHeader `json:"headers"`
}

type acpEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type acpHTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type mcpTransportCaps struct {
	HTTP  bool
	SSE   bool
	Stdio bool
}

type sessionNewParams struct {
	CWD                   string   `json:"cwd"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	MCPServers            []any    `json:"mcpServers"`
}

type sessionLoadParams struct {
	SessionID             string   `json:"sessionId"`
	CWD                   string   `json:"cwd"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	MCPServers            []any    `json:"mcpServers"`
}

type sessionForkParams struct {
	SessionID             string   `json:"sessionId"`
	CWD                   string   `json:"cwd"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	MCPServers            []any    `json:"mcpServers"`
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

// sessionConfigSelectOption decodes both flat SessionConfigSelectOption ({value, name})
// and grouped SessionConfigSelectGroup ({group, name, options: [...]}) per the ACP spec.
type sessionConfigSelectOption struct {
	Value       string                      `json:"value,omitempty"`
	Group       string                      `json:"group,omitempty"`
	Name        string                      `json:"name,omitempty"`
	Description string                      `json:"description,omitempty"`
	Options     []sessionConfigSelectOption `json:"options,omitempty"`
}

type sessionConfigOption struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name,omitempty"`
	Description  string                      `json:"description,omitempty"`
	Category     string                      `json:"category,omitempty"`
	Type         string                      `json:"type,omitempty"`
	CurrentValue string                      `json:"currentValue,omitempty"`
	Options      []sessionConfigSelectOption `json:"options,omitempty"`
}

type sessionNewResult struct {
	SessionID     string                `json:"sessionId"`
	Models        *sessionModelsState   `json:"models,omitempty"`
	ConfigOptions []sessionConfigOption `json:"configOptions,omitempty"`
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

type sessionSetConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type sessionSetConfigOptionResult struct {
	ConfigOptions []sessionConfigOption `json:"configOptions,omitempty"`
}

type sessionPromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

type usageStats struct {
	InputTokens            int `json:"inputTokens,omitempty"`
	InputTokensSnake       int `json:"input_tokens,omitempty"`
	OutputTokens           int `json:"outputTokens,omitempty"`
	OutputTokensSnake      int `json:"output_tokens,omitempty"`
	PromptTokens           int `json:"promptTokens,omitempty"`
	PromptTokensSnake      int `json:"prompt_tokens,omitempty"`
	CompletionTokens       int `json:"completionTokens,omitempty"`
	CompletionTokensSnake  int `json:"completion_tokens,omitempty"`
	CachedReadTokens       int `json:"cachedReadTokens,omitempty"`
	CachedReadTokensSnake  int `json:"cached_read_tokens,omitempty"`
	CacheReadInputTokens   int `json:"cache_read_input_tokens,omitempty"`
	CachedWriteTokens      int `json:"cachedWriteTokens,omitempty"`
	CachedWriteTokensSnake int `json:"cached_write_tokens,omitempty"`
	CacheCreationInputToks int `json:"cache_creation_input_tokens,omitempty"`
	CachedTokens           int `json:"cachedTokens,omitempty"`
	CachedTokensSnake      int `json:"cached_tokens,omitempty"`
	TotalTokens            int `json:"totalTokens,omitempty"`
	TotalTokensSnake       int `json:"total_tokens,omitempty"`
	Used                   int `json:"used,omitempty"`
	Size                   int `json:"size,omitempty"`
	ContextWindow          int `json:"contextWindow,omitempty"`
	ContextWindowSnake     int `json:"context_window,omitempty"`
}

func firstPosInt(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// normalizeUsageFields extracts prompt, cached-read, output, context-used, and context-max tokens
// while normalizing Anthropic-style exclusive input_tokens (where cached read/write are reported
// separately from input_tokens) vs OpenAI-style inclusive input_tokens.
func normalizeUsageFields(rawIn, rawOut, rawCachedRead, rawCachedWrite, rawCtxUsed, rawCtxMax int) (promptToks, cachedRead, outToks, ctxUsed, ctxMax int) {
	outToks = rawOut
	cachedRead = rawCachedRead
	ctxUsed = rawCtxUsed
	ctxMax = rawCtxMax
	promptToks = rawIn

	// Anthropic / Claude reports input_tokens EXCLUDING cache_read_input_tokens and cache_creation_input_tokens,
	// whereas OpenAI / Codex reports input_tokens INCLUDING cached_read_tokens (and cachedWrite == 0).
	if rawCachedWrite > 0 || (rawCachedRead > 0 && rawCachedRead > rawIn) {
		promptToks = rawIn + rawCachedRead + rawCachedWrite
	} else if promptToks == 0 && rawCachedRead > 0 {
		promptToks = rawCachedRead
	}
	return promptToks, cachedRead, outToks, ctxUsed, ctxMax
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

type acpCommandInput struct {
	Hint string `json:"hint,omitempty"`
}

type acpAvailableCommand struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Input       *acpCommandInput `json:"input,omitempty"`
}

type sessionUpdateEnvelope struct {
	SessionUpdate     string                 `json:"sessionUpdate"`
	Content           json.RawMessage        `json:"content,omitempty"`
	ToolCallID        string                 `json:"toolCallId,omitempty"`
	Title             string                 `json:"title,omitempty"`
	Name              string                 `json:"name,omitempty"`
	Kind              string                 `json:"kind,omitempty"`
	Status            string                 `json:"status,omitempty"`
	RawInput          json.RawMessage        `json:"rawInput,omitempty"`
	RawOutput         json.RawMessage        `json:"rawOutput,omitempty"`
	Locations         []toolLocation         `json:"locations,omitempty"`
	Entries           []sdk.RuntimePlanEntry `json:"entries,omitempty"`
	Usage                  *usageStats           `json:"usage,omitempty"`
	InputTokens            int                   `json:"inputTokens,omitempty"`
	InputTokensSnake       int                   `json:"input_tokens,omitempty"`
	OutputTokens           int                   `json:"outputTokens,omitempty"`
	OutputTokensSnake      int                   `json:"output_tokens,omitempty"`
	CachedReadTokens       int                   `json:"cachedReadTokens,omitempty"`
	CachedReadTokensSnake  int                   `json:"cached_read_tokens,omitempty"`
	CacheReadInputTokens   int                   `json:"cache_read_input_tokens,omitempty"`
	CachedWriteTokens      int                   `json:"cachedWriteTokens,omitempty"`
	CachedWriteTokensSnake int                   `json:"cached_write_tokens,omitempty"`
	CacheCreationInputToks int                   `json:"cache_creation_input_tokens,omitempty"`
	CachedTokens           int                   `json:"cachedTokens,omitempty"`
	CachedTokensSnake      int                   `json:"cached_tokens,omitempty"`
	Used                   int                   `json:"used,omitempty"`
	Size                   int                   `json:"size,omitempty"`
	ContextWindow          int                   `json:"contextWindow,omitempty"`
	ContextWindowSnake     int                   `json:"context_window,omitempty"`
	AvailableCommands      []acpAvailableCommand `json:"availableCommands,omitempty"`
	ConfigOptions     []sessionConfigOption  `json:"configOptions,omitempty"`
	Meta              json.RawMessage        `json:"_meta,omitempty"`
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
	caps, _ := parseAgentCapabilitiesDetailed(res)
	return caps
}

func parseAgentCapabilitiesDetailed(res initializeResult) (sdk.RuntimeCapabilities, mcpTransportCaps) {
	caps := sdk.RuntimeCapabilities{
		SupportsApprovalBridge: true,
		AgentName:              strings.TrimSpace(res.AgentInfo.Name),
		AgentVersion:           strings.TrimSpace(res.AgentInfo.Version),
		ProtocolVersion:        res.ProtocolVersion,
	}
	mcpCaps := mcpTransportCaps{Stdio: true}
	if caps.AgentName == "" {
		caps.AgentName = strings.TrimSpace(res.AgentInfo.Title)
	}
	if len(res.AgentCapabilities) == 0 {
		return caps, mcpCaps
	}

	var raw map[string]any
	if err := json.Unmarshal(res.AgentCapabilities, &raw); err != nil {
		return caps, mcpCaps
	}

	if truthyField(raw["loadSession"]) {
		caps.SupportsLoadSession = true
	}
	if truthyField(raw["forkSession"]) {
		caps.SupportsForkSession = true
	}
	if truthyField(raw["additionalDirectories"]) {
		caps.SupportsMultiRoot = true
	}
	if truthyField(raw["mcpServers"]) {
		caps.SupportsMCPServers = true
		mcpCaps.HTTP = true
		mcpCaps.SSE = true
		mcpCaps.Stdio = true
	}
	if rawMCP, ok := raw["mcpCapabilities"].(map[string]any); ok {
		mcpCaps.HTTP = truthyField(rawMCP["http"])
		mcpCaps.SSE = truthyField(rawMCP["sse"])
		if _, hasStdio := rawMCP["stdio"]; hasStdio {
			mcpCaps.Stdio = !isExplicitFalse(rawMCP["stdio"])
		}
		if mcpCaps.HTTP || mcpCaps.SSE || truthyField(rawMCP["stdio"]) {
			caps.SupportsMCPServers = true
		}
	}
	if sessCaps, ok := raw["sessionCapabilities"].(map[string]any); ok {
		if sessCaps["resume"] != nil && !isExplicitFalse(sessCaps["resume"]) {
			caps.SupportsLoadSession = true
		}
		if sessCaps["fork"] != nil && !isExplicitFalse(sessCaps["fork"]) {
			caps.SupportsForkSession = true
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

	return caps, mcpCaps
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

func convertMCPServers(in []sdk.MCPServerSpec, caps mcpTransportCaps) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			continue
		}
		transport := strings.ToLower(strings.TrimSpace(s.Type))
		switch transport {
		case "":
			if strings.TrimSpace(s.Command) != "" {
				transport = "stdio"
			} else if strings.TrimSpace(s.URL) != "" {
				transport = "http"
			}
		case "streamable_http", "streamable-http", "streamablehttp":
			transport = "http"
		}

		switch transport {
		case "stdio":
			if !caps.Stdio {
				continue
			}
			cmd := strings.TrimSpace(s.Command)
			if cmd == "" {
				continue
			}
			if !filepath.IsAbs(cmd) {
				if resolved, err := exec.LookPath(cmd); err == nil && filepath.IsAbs(resolved) {
					cmd = resolved
				}
			}
			args := make([]string, len(s.Args))
			copy(args, s.Args)
			env := make([]acpEnvVar, 0, len(s.Env))
			if len(s.Env) > 0 {
				keys := make([]string, 0, len(s.Env))
				for k := range s.Env {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					env = append(env, acpEnvVar{Name: k, Value: s.Env[k]})
				}
			}
			out = append(out, acpMCPServerStdio{
				Name:    name,
				Command: cmd,
				Args:    args,
				Env:     env,
			})

		case "http":
			if !caps.HTTP {
				continue
			}
			rawURL := strings.TrimSpace(s.URL)
			if rawURL == "" {
				continue
			}
			out = append(out, acpMCPServerRemote{
				Type:    "http",
				Name:    name,
				URL:     rawURL,
				Headers: convertMCPHeaders(s.Headers),
			})

		case "sse":
			if !caps.SSE {
				continue
			}
			rawURL := strings.TrimSpace(s.URL)
			if rawURL == "" {
				continue
			}
			out = append(out, acpMCPServerRemote{
				Type:    "sse",
				Name:    name,
				URL:     rawURL,
				Headers: convertMCPHeaders(s.Headers),
			})
		}
	}
	return out
}

func convertMCPHeaders(in map[string]string) []acpHTTPHeader {
	headers := make([]acpHTTPHeader, 0, len(in))
	if len(in) == 0 {
		return headers
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		headers = append(headers, acpHTTPHeader{Name: k, Value: in[k]})
	}
	return headers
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

func isNonEmptyJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return false
	}
	switch string(trimmed) {
	case "null", "{}", "[]", `""`:
		return false
	default:
		return true
	}
}

func extractRawOutputText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var plain string
	if err := json.Unmarshal(trimmed, &plain); err == nil {
		return plain
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err == nil && len(obj) > 0 {
		// Unwrap common ACP / Codex / Claude tool rawOutput envelopes cleanly.
		for _, key := range []string{"formatted_output", "aggregated_output", "output", "text", "content"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		stdout, _ := obj["stdout"].(string)
		stderr, _ := obj["stderr"].(string)
		if strings.TrimSpace(stdout) != "" || strings.TrimSpace(stderr) != "" {
			if strings.TrimSpace(stdout) != "" && strings.TrimSpace(stderr) != "" {
				return strings.TrimRight(stdout, "\n") + "\n" + stderr
			}
			if strings.TrimSpace(stdout) != "" {
				return stdout
			}
			return stderr
		}
	}
	if s := extractTextFromContent(trimmed); s != "" {
		return s
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, trimmed, "", "  "); err == nil {
		return pretty.String()
	}
	return string(trimmed)
}

// extractMetaToolOutput parses ACP `_meta` terminal payloads emitted by runtimes such as codex-acp
// (e.g. `_meta.terminal_output_delta.data`, `_meta.terminal_output.data`, `_meta.terminal_exit.exit_code`).
func extractMetaToolOutput(meta json.RawMessage) (delta string, snapshot string, exitCode *int) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || len(obj) == 0 {
		return "", "", nil
	}
	if rawDelta, ok := obj["terminal_output_delta"]; ok {
		var d struct {
			Data   string `json:"data"`
			Output string `json:"output"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(rawDelta, &d); err == nil {
			delta = firstNonEmptyString(d.Data, d.Output, d.Text)
		} else {
			var plain string
			if err := json.Unmarshal(rawDelta, &plain); err == nil {
				delta = plain
			}
		}
	}
	if rawOut, ok := obj["terminal_output"]; ok {
		var o struct {
			Data   string `json:"data"`
			Output string `json:"output"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(rawOut, &o); err == nil {
			snapshot = firstNonEmptyString(o.Data, o.Output, o.Text)
		} else {
			var plain string
			if err := json.Unmarshal(rawOut, &plain); err == nil {
				snapshot = plain
			}
		}
	}
	if snapshot == "" {
		// Generic fallback for other _meta output keys (stdout/stderr/output).
		var generic map[string]any
		if err := json.Unmarshal(trimmed, &generic); err == nil {
			for _, k := range []string{"formatted_output", "aggregated_output", "output"} {
				if s, ok := generic[k].(string); ok && strings.TrimSpace(s) != "" {
					snapshot = s
					break
				}
			}
			if snapshot == "" {
				stdout, _ := generic["stdout"].(string)
				stderr, _ := generic["stderr"].(string)
				if stdout != "" || stderr != "" {
					if stdout != "" && stderr != "" {
						snapshot = strings.TrimRight(stdout, "\n") + "\n" + stderr
					} else if stdout != "" {
						snapshot = stdout
					} else {
						snapshot = stderr
					}
				}
			}
		}
	}
	if rawExit, ok := obj["terminal_exit"]; ok {
		var ex struct {
			ExitCode *int `json:"exit_code"`
			Code     *int `json:"code"`
		}
		if err := json.Unmarshal(rawExit, &ex); err == nil {
			if ex.ExitCode != nil {
				exitCode = ex.ExitCode
			} else if ex.Code != nil {
				exitCode = ex.Code
			}
		}
	}
	return delta, snapshot, exitCode
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func convertAvailableCommands(in []acpAvailableCommand) []sdk.RuntimeCommand {
	if len(in) == 0 {
		return nil
	}
	out := make([]sdk.RuntimeCommand, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, c := range in {
		name := strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		hint := ""
		if c.Input != nil {
			hint = strings.TrimSpace(c.Input.Hint)
		}
		out = append(out, sdk.RuntimeCommand{
			Name:        name,
			Description: strings.TrimSpace(c.Description),
			InputHint:   hint,
		})
	}
	return out
}
