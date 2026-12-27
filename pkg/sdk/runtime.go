package sdk

import (
	"context"
	"encoding/json"
)

const (
	// DefaultRuntimeID is the built-in Owl Native ReAct runtime identifier.
	DefaultRuntimeID = "owl-native"

	// RuntimeKindNative identifies Owl's built-in ReAct engine.
	RuntimeKindNative = "native"
	// RuntimeKindACP identifies an external Agent Client Protocol (JSON-RPC 2.0 over stdio) runtime.
	RuntimeKindACP = "acp"
)

// RuntimeEventKind classifies unified streaming events emitted by any AgentRuntime.
type RuntimeEventKind string

const (
	RuntimeEventThinkingDelta      RuntimeEventKind = "thinking_delta"
	RuntimeEventContentDelta       RuntimeEventKind = "content_delta"
	RuntimeEventObservedToolCall   RuntimeEventKind = "observed_tool_call"
	RuntimeEventObservedToolResult RuntimeEventKind = "observed_tool_result"
	RuntimeEventPlanUpdate         RuntimeEventKind = "plan_update"
	RuntimeEventUsage              RuntimeEventKind = "usage"
	RuntimeEventNotice             RuntimeEventKind = "notice"
)

// WorkspaceRoot represents a single local directory attached to a Workspace for runtime consumption.
type WorkspaceRoot struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"readonly"`
}

// MCPServerSpec is a runtime-neutral MCP server descriptor that can be forwarded to ACP runtimes
// during session/new or session/load when the agent declares MCP server support.
type MCPServerSpec struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"` // "stdio" | "http" | "sse"
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// RuntimeCommand describes a slash command advertised by an external ACP runtime via available_commands_update.
type RuntimeCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
}

// RuntimeCapabilities reports negotiated or static capabilities of an AgentRuntime.
type RuntimeCapabilities struct {
	SupportsMultiRoot      bool             `json:"supports_multi_root"`
	SupportsLoadSession    bool             `json:"supports_load_session"`
	SupportsForkSession    bool             `json:"supports_fork_session"`
	SupportsMCPServers     bool             `json:"supports_mcp_servers"`
	SupportsApprovalBridge bool             `json:"supports_approval_bridge"`
	SupportsImage          bool             `json:"supports_image"`
	CurrentModel           string           `json:"current_model,omitempty"`
	AvailableModels        []string         `json:"available_models,omitempty"`
	AvailableCommands      []RuntimeCommand `json:"available_commands,omitempty"`
	AgentName              string           `json:"agent_name,omitempty"`
	AgentVersion           string           `json:"agent_version,omitempty"`
	ProtocolVersion        int              `json:"protocol_version,omitempty"`
}

// RuntimeSessionSpec defines the workspace, policy, and session bindings passed to EnsureSession.
type RuntimeSessionSpec struct {
	OwlSessionID        string                `json:"owl_session_id"`
	ExternalSessionID   string                `json:"external_session_id,omitempty"`
	WorkspaceName       string                `json:"workspace_name,omitempty"`
	PrimaryCWD          string                `json:"primary_cwd,omitempty"`
	PrimaryReadOnly     bool                  `json:"primary_readonly,omitempty"`
	AdditionalDirs      []WorkspaceRoot       `json:"additional_dirs,omitempty"`
	ModelOverride       string                `json:"model_override,omitempty"`
	ApprovalPolicy      SessionApprovalPolicy `json:"approval_policy,omitempty"`
	UnattendedDenyOnAsk bool                  `json:"unattended_deny_on_ask,omitempty"`
	ReadOnlySeat        bool                  `json:"readonly_seat,omitempty"`
	MCPServers          []MCPServerSpec       `json:"mcp_servers,omitempty"`
}

// RuntimeTurnRequest carries a single turn input for AgentRuntime.RunTurn.
type RuntimeTurnRequest struct {
	SessionID           string                `json:"session_id"`
	ExternalSessionID   string                `json:"external_session_id,omitempty"`
	RunID               string                `json:"run_id"`
	SourceChannel       string                `json:"source_channel,omitempty"`
	Prompt              string                `json:"prompt"`
	Images              []ImagePart           `json:"images,omitempty"`
	ModelOverride       string                `json:"model_override,omitempty"`
	SessionSpec         RuntimeSessionSpec    `json:"session_spec"`
	ApprovalPolicy      SessionApprovalPolicy `json:"approval_policy,omitempty"`
	UnattendedDenyOnAsk bool                  `json:"unattended_deny_on_ask,omitempty"`
	ReadOnlySeat        bool                  `json:"readonly_seat,omitempty"`
	StartFromPending    bool                  `json:"start_from_pending,omitempty"`
	TrailingContext     string                `json:"trailing_context,omitempty"`
}

// RuntimeTurnResult summarizes the terminal outcome of a single AgentRuntime.RunTurn call.
type RuntimeTurnResult struct {
	Status             SessionStatus `json:"status"`
	ExternalSessionID  string        `json:"external_session_id,omitempty"`
	Content            string        `json:"content,omitempty"`
	Reasoning          string        `json:"reasoning,omitempty"`
	StopReason         string        `json:"stop_reason,omitempty"`
	PendingApprovalID  string        `json:"pending_approval_id,omitempty"`
	PromptTokens       int           `json:"prompt_tokens,omitempty"`
	CachedPromptTokens int           `json:"cached_prompt_tokens,omitempty"`
	OutputTokens       int           `json:"output_tokens,omitempty"`
	ContextUsedTokens  int           `json:"context_used_tokens,omitempty"`
	ContextMaxTokens   int           `json:"context_max_tokens,omitempty"`
	DurationMs         int64         `json:"duration_ms,omitempty"`
	FirstTokenMs       int64         `json:"first_token_ms,omitempty"`
	TokensPerSec       float64       `json:"tokens_per_sec,omitempty"`
	PersistedByRuntime bool          `json:"persisted_by_runtime,omitempty"`
}

// RuntimePlanEntry describes a single item in an ACP agent execution plan update.
type RuntimePlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status,omitempty"`
}

// RuntimeEvent is a normalized streaming event emitted by an AgentRuntime to Owl's session runner.
type RuntimeEvent struct {
	Kind               RuntimeEventKind   `json:"kind"`
	RuntimeID          string             `json:"runtime_id,omitempty"`
	Delta              string             `json:"delta,omitempty"`
	ToolCallID         string             `json:"tool_call_id,omitempty"`
	ToolName           string             `json:"tool_name,omitempty"`
	ToolKind           string             `json:"tool_kind,omitempty"`
	ToolStatus         string             `json:"tool_status,omitempty"`
	Arguments          json.RawMessage    `json:"arguments,omitempty"`
	Content            string             `json:"content,omitempty"`
	IsError            bool               `json:"is_error,omitempty"`
	Observed           bool               `json:"observed,omitempty"`
	Plan               []RuntimePlanEntry `json:"plan,omitempty"`
	Level              string             `json:"level,omitempty"` // "info" | "warn" | "error"
	Message            string             `json:"message,omitempty"`
	PromptTokens       int                `json:"prompt_tokens,omitempty"`
	CachedPromptTokens int                `json:"cached_prompt_tokens,omitempty"`
	OutputTokens       int                `json:"output_tokens,omitempty"`
	ContextUsedTokens  int                `json:"context_used_tokens,omitempty"`
	ContextMaxTokens   int                `json:"context_max_tokens,omitempty"`
	FirstTokenMs       int64              `json:"first_token_ms,omitempty"`
	TokensPerSec       float64            `json:"tokens_per_sec,omitempty"`
}

// RuntimeEventSink receives real-time streaming events emitted during AgentRuntime.RunTurn.
type RuntimeEventSink interface {
	Emit(ctx context.Context, event RuntimeEvent) error
}

// RuntimeEventSinkFunc adapts a plain function to RuntimeEventSink.
type RuntimeEventSinkFunc func(ctx context.Context, event RuntimeEvent) error

// Emit invokes the underlying function when non-nil.
func (f RuntimeEventSinkFunc) Emit(ctx context.Context, event RuntimeEvent) error {
	if f == nil {
		return nil
	}
	return f(ctx, event)
}

// AgentRuntime abstracts a single-session agent execution engine (Owl Native ReAct or external ACP).
type AgentRuntime interface {
	ID() string
	Kind() string // "native" | "acp"
	Capabilities(ctx context.Context) (RuntimeCapabilities, error)

	// EnsureSession creates or restores the runtime session state for an Owl session and returns
	// the external session ID to persist (empty string for native runtime).
	EnsureSession(ctx context.Context, spec RuntimeSessionSpec) (externalSessionID string, err error)

	// RunTurn executes one user turn and streams normalized RuntimeEvents via sink.
	RunTurn(ctx context.Context, req RuntimeTurnRequest, sink RuntimeEventSink) (*RuntimeTurnResult, error)

	// Cancel aborts an in-flight turn (mapped to ACP session/cancel for external runtimes).
	Cancel(ctx context.Context, sessionID, runID string) error

	// Close releases any subprocess or runtime state associated with sessionID.
	Close(ctx context.Context, sessionID string) error
}

// CachedCapabilitiesProvider is optionally implemented by an AgentRuntime that caches
// live-negotiated capabilities (such as available models and commands) without spawning a probe.
type CachedCapabilitiesProvider interface {
	CachedCapabilities() (RuntimeCapabilities, bool)
}

// ForkableRuntime is optionally implemented by external AgentRuntime drivers (such as ACP agents
// advertising sessionCapabilities.fork) that support native server-side session/fork branching.
type ForkableRuntime interface {
	ForkSession(ctx context.Context, sourceOwlSessionID, sourceExternalSessionID string, targetSpec RuntimeSessionSpec) (forkedExternalSessionID string, err error)
}

// AgentRuntimeConfig represents a persisted or built-in runtime definition stored in agent_runtimes.
type AgentRuntimeConfig struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Kind        string            `json:"kind"` // "native" | "acp"
	Preset      string            `json:"preset,omitempty"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	AddDirFlag  string            `json:"add_dir_flag,omitempty"`
	Enabled     bool              `json:"enabled"`
	Builtin     bool              `json:"builtin"`
	CreatedAt   int64             `json:"created_at"`
	UpdatedAt   int64             `json:"updated_at"`
}

// RuntimeProbeResult reports live binary availability and negotiated ACP capabilities.
type RuntimeProbeResult struct {
	RuntimeID    string              `json:"runtime_id"`
	Kind         string              `json:"kind"`
	Available    bool                `json:"available"`
	Command      string              `json:"command,omitempty"`
	ResolvedPath string              `json:"resolved_path,omitempty"`
	LatencyMs    int64               `json:"latency_ms,omitempty"`
	Capabilities RuntimeCapabilities `json:"capabilities"`
	Error        string              `json:"error,omitempty"`
}
