package sdk

import (
	"context"
	"encoding/json"
)

// ConfigPatch holds a partial JSON configuration overlay returned by a ConfigLoader.
// Keys mirror the EffectiveConfig structure; LockedPaths optionally adds enterprise locks.
type ConfigPatch struct {
	Data        map[string]any `json:"data"`
	LockedPaths []string       `json:"locked_paths,omitempty"`
}

// ConfigLoader loads a single layer in Owl's ordered configuration pipeline
// (brand -> env -> local file -> remote stub).
type ConfigLoader interface {
	Name() string
	Load(ctx context.Context) (*ConfigPatch, error)
}

// SecretStore abstracts OS-native credential storage (macOS Keychain, Linux Secret Service).
type SecretStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// AuthProvider handles desktop authentication (local, OIDC, LDAP, enterprise SSO).
type AuthProvider interface {
	ID() string
	Login(ctx context.Context, req LoginRequest) (*UserSession, error)
	Refresh(ctx context.Context, refreshToken string) (*UserSession, error)
	Logout(ctx context.Context, sessionID string) error
}

// IdentityTokenVerifier is an optional enterprise identity verification interface used by
// LAN RoomHub and owl-registry to validate peer auth_token claims and prevent impersonation.
type IdentityTokenVerifier interface {
	VerifyIdentityToken(ctx context.Context, token string) (*UserIdentityClaim, error)
}

// CredentialResolver resolves per-request authentication headers for a ModelProvider.
// Personal setups read API keys from SecretStore; enterprises may inject refreshed OIDC
// tokens or call an internal key broker.
type CredentialResolver interface {
	Resolve(ctx context.Context, providerID string, session *UserSession) (*Credentials, error)
}

// ModelProvider abstracts LLM chat streaming and embedding generation.
type ModelProvider interface {
	ID() string
	ListModels(ctx context.Context) ([]ModelMeta, error)
	ChatStream(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// ChannelAdapter unifies Desktop UI (channel:desktop) and IM bots (Feishu, Telegram, QQ, plugins).
type ChannelAdapter interface {
	ID() string
	Start(ctx context.Context, onEvent func(ChannelEvent)) error
	Stop(ctx context.Context) error
	SendMessage(ctx context.Context, msg OutboundMessage) error
	SendApprovalCard(ctx context.Context, req ApprovalRequest) error
	VerifyOperator(ctx context.Context, channelUserID string) (bool, error)
}

// StreamingChannelAdapter is an optional extension for channels that support real-time
// incremental streaming cards or message edits (e.g., Feishu CardKit, Telegram editMessage, QQ C2C stream).
type StreamingChannelAdapter interface {
	SendStreamChunk(ctx context.Context, chunk ChannelStreamChunk) error
}

// ApprovalResolvingChannelAdapter is an optional extension for channels that can update
// an existing interactive approval card/keyboard in place after approval or rejection.
type ApprovalResolvingChannelAdapter interface {
	ResolveApprovalCard(ctx context.Context, req ApprovalRequest, resolution ApprovalResolution) error
}

// TypingChannelAdapter is an optional extension for channels that can display typing/processing indicators.
type TypingChannelAdapter interface {
	SendTyping(ctx context.Context, target ChannelTarget) error
}

// StatusReportingChannelAdapter is an optional extension for channels that report live health snapshots.
type StatusReportingChannelAdapter interface {
	Status() ChannelStatusSnapshot
}

// StatusCallbackChannelAdapter is an optional extension allowing the host to subscribe to live status transitions.
type StatusCallbackChannelAdapter interface {
	SetStatusHandler(fn func(ChannelStatusSnapshot))
}

// TestableChannelAdapter is an optional extension for verifying credentials and platform connectivity.
type TestableChannelAdapter interface {
	TestConnection(ctx context.Context) (map[string]any, error)
}

// ConfigurableChannelAdapter is an optional interface implemented by plugin-hosted
// channel adapters so ChannelManager can inject persisted non-secret options and
// Keychain secrets prior to Start / TestConnection.
type ConfigurableChannelAdapter interface {
	ConfigureChannel(options map[string]any, secrets map[string]string)
}

// ApprovalPolicy evaluates the risk level and approval decision for a tool call.
type ApprovalPolicy interface {
	Evaluate(ctx context.Context, call ToolCall, ws *Workspace) (RiskLevel, Decision, error)
}

// LifecycleHook intercepts LLM and tool lifecycle boundaries for audit, DLP, memory, etc.
type LifecycleHook interface {
	Name() string
	Priority() int
	OnBeforeLLMCall(ctx context.Context, req *ChatRequest) error
	OnAfterLLMCall(ctx context.Context, resp *ChatResponse) error
	OnBeforeToolCall(ctx context.Context, call *ToolCall) error
	OnAfterToolCall(ctx context.Context, result *ToolResult) error
}

// AuditSink persists or forwards audit events (local SQLite or enterprise SIEM).
type AuditSink interface {
	Record(ctx context.Context, event AuditEvent) error
}

// ToolExecContext carries runtime execution context for built-in, MCP, or plugin tools.
type ToolExecContext struct {
	SessionID           string
	RunID               string
	SourceChannel       string
	Mode                SessionMode
	Workspace           *Workspace
	Incognito           bool
	ApprovalPolicy      SessionApprovalPolicy
	UnattendedDenyOnAsk bool
	ReadOnlySeat        bool
}

// Tool defines a callable capability exposed to the Agent loop.
type Tool interface {
	Schema() ToolSchema
	AllowedInChat() bool
	EvaluateRisk(ctx context.Context, execCtx ToolExecContext, args json.RawMessage) (RiskLevel, json.RawMessage, error)
	Execute(ctx context.Context, execCtx ToolExecContext, args json.RawMessage) (ToolResult, error)
}

// Retriever indexes and searches local memory and knowledge chunks.
type Retriever interface {
	Index(ctx context.Context, chunk MemoryChunk) error
	Search(ctx context.Context, query SearchQuery) ([]SearchHit, error)
}

// DisposeFunc releases a single registered resource when a plugin scope shuts down.
type DisposeFunc func() error

// PluginScope tracks all side-effects registered by a plugin so disable/uninstall/crash
// cleanly rolls back every tool, hook, slot, route, and listener.
type PluginScope interface {
	PluginID() string
	OnDispose(fn DisposeFunc)
	Dispose() error
}
