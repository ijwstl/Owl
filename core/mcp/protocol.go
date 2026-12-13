package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	// JSONRPCVersion is the JSON-RPC specification version required by MCP.
	JSONRPCVersion = "2.0"

	// ProtocolVersion is the MCP protocol revision advertised during initialize.
	ProtocolVersion = "2025-03-26"

	// ClientName identifies Owl during the MCP initialize handshake.
	ClientName = "owl"

	// ClientVersion identifies the Owl MCP client version during handshake.
	ClientVersion = "0.2.0"

	maxListToolsPages = 50
)

// Client abstracts an active MCP protocol session over stdio or HTTP/SSE transports.
type Client interface {
	Initialize(ctx context.Context) error
	ListTools(ctx context.Context) ([]MCPToolDef, error)
	CallTool(ctx context.Context, name string, args json.RawMessage) (string, bool, error)
	Close() error
}

// RPCRequest is a JSON-RPC 2.0 request frame.
type RPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCNotification is a JSON-RPC 2.0 notification frame (no ID, no response expected).
type RPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError carries a structured JSON-RPC 2.0 error payload.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if len(bytes.TrimSpace(e.Data)) > 0 {
		return fmt.Sprintf("mcp rpc error %d: %s (data: %s)", e.Code, e.Message, string(bytes.TrimSpace(e.Data)))
	}
	return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message)
}

// RPCResponse represents a JSON-RPC 2.0 response (or server-initiated message) frame.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// MCPClientInfo describes the MCP client during initialize.
type MCPClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// MCPServerInfo describes the remote MCP server returned by initialize.
type MCPServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// MCPInitializeParams is the payload for the MCP "initialize" request.
type MCPInitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ClientInfo      MCPClientInfo  `json:"clientInfo"`
}

// MCPInitializeResult is the response payload for the MCP "initialize" request.
type MCPInitializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ServerInfo      *MCPServerInfo `json:"serverInfo,omitempty"`
	Instructions    string         `json:"instructions,omitempty"`
}

// MCPToolDef describes a single tool returned by MCP "tools/list".
type MCPToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// MCPToolSummary is a UI/API-friendly view of a discovered MCP tool and its canonical registered name.
type MCPToolSummary struct {
	Name          string          `json:"name"`
	CanonicalName string          `json:"canonical_name"`
	Description   string          `json:"description,omitempty"`
	InputSchema   json.RawMessage `json:"input_schema,omitempty"`
}

// MCPListToolsParams is the payload for MCP "tools/list".
type MCPListToolsParams struct {
	Cursor string `json:"cursor,omitempty"`
}

// MCPListToolsResult is the response payload for MCP "tools/list".
type MCPListToolsResult struct {
	Tools      []MCPToolDef `json:"tools"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

// MCPCallToolParams is the payload for MCP "tools/call".
type MCPCallToolParams struct {
	Name      string `json:"name"`
	Arguments any    `json:"arguments,omitempty"`
}

// MCPResourceContent represents embedded resource content inside an MCP content block.
type MCPResourceContent struct {
	URI      string `json:"uri,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// MCPContentBlock represents a single content entry returned by MCP "tools/call".
type MCPContentBlock struct {
	Type     string              `json:"type"`
	Text     string              `json:"text,omitempty"`
	MimeType string              `json:"mimeType,omitempty"`
	Data     string              `json:"data,omitempty"`
	URI      string              `json:"uri,omitempty"`
	Name     string              `json:"name,omitempty"`
	Resource *MCPResourceContent `json:"resource,omitempty"`
}

// MCPCallResult is the response payload for MCP "tools/call".
type MCPCallResult struct {
	Content           []MCPContentBlock `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError,omitempty"`
}

func defaultInitializeParams() MCPInitializeParams {
	return MCPInitializeParams{
		ProtocolVersion: ProtocolVersion,
		Capabilities:    map[string]any{},
		ClientInfo: MCPClientInfo{
			Name:    ClientName,
			Version: ClientVersion,
		},
	}
}

func parseRPCID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var num int64
	if err := json.Unmarshal(trimmed, &num); err == nil {
		return num, true
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(str), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func parseToolArguments(raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal(trimmed, &args); err != nil {
		return nil, fmt.Errorf("mcp: tool arguments must be a JSON object: %w", err)
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func normalizeInputSchema(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	if _, ok := obj["type"]; !ok {
		obj["type"] = "object"
	}
	if obj["type"] == "object" {
		if _, ok := obj["properties"]; !ok {
			obj["properties"] = map[string]any{}
		}
	}
	normalized, err := json.Marshal(obj)
	if err != nil {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return json.RawMessage(normalized)
}

func formatCallResult(res MCPCallResult) (string, bool) {
	parts := make([]string, 0, len(res.Content))
	for _, block := range res.Content {
		switch strings.ToLower(strings.TrimSpace(block.Type)) {
		case "text":
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		case "resource":
			if block.Resource != nil {
				if block.Resource.Text != "" {
					if block.Resource.URI != "" {
						parts = append(parts, fmt.Sprintf("[%s]\n%s", block.Resource.URI, block.Resource.Text))
					} else {
						parts = append(parts, block.Resource.Text)
					}
				} else {
					parts = append(parts, fmt.Sprintf("[resource %s (%s, %d bytes base64)]",
						block.Resource.URI, block.Resource.MimeType, len(block.Resource.Blob)))
				}
			}
		case "resource_link":
			label := block.Name
			if label == "" {
				label = block.URI
			}
			parts = append(parts, fmt.Sprintf("[resource_link %s: %s]", label, block.URI))
		case "image", "audio":
			mime := block.MimeType
			if mime == "" {
				mime = "application/octet-stream"
			}
			parts = append(parts, fmt.Sprintf("[%s content (%s, %d bytes base64)]", block.Type, mime, len(block.Data)))
		default:
			if block.Text != "" {
				parts = append(parts, block.Text)
			} else if raw, err := json.Marshal(block); err == nil {
				parts = append(parts, string(raw))
			}
		}
	}

	out := strings.Join(parts, "\n")
	if out == "" && len(bytes.TrimSpace(res.StructuredContent)) > 0 {
		out = string(bytes.TrimSpace(res.StructuredContent))
	}
	return out, res.IsError
}
