package sdk

import "encoding/json"

// SessionMode defines whether a session is pure Chat or Workspace-bound Task.
type SessionMode string

const (
	SessionModeChat SessionMode = "chat"
	SessionModeTask SessionMode = "task"
)

// SessionApprovalPolicy controls per-session tool execution approval behavior.
type SessionApprovalPolicy string

const (
	SessionApprovalDefault  SessionApprovalPolicy = "default"
	SessionApprovalSmart    SessionApprovalPolicy = "smart"
	SessionApprovalAllowAll SessionApprovalPolicy = "allow_all"
)

// SessionStatus tracks the current execution state of a session.
type SessionStatus string

const (
	SessionStatusIdle            SessionStatus = "idle"
	SessionStatusRunning         SessionStatus = "running"
	SessionStatusWaitingApproval SessionStatus = "waiting_approval"
	SessionStatusError           SessionStatus = "error"
)

// EventType enumerates all append-only session_events types.
type EventType string

const (
	EventUserMessage       EventType = "user_message"
	EventAssistantMessage  EventType = "assistant_message"
	EventToolCall          EventType = "tool_call"
	EventToolResult        EventType = "tool_result"
	EventApprovalRequested EventType = "approval_requested"
	EventApprovalResolved  EventType = "approval_resolved"
	EventJobCallback       EventType = "job_callback"
	EventSubagentSpawned   EventType = "subagent_spawned"
	EventSubagentCompleted EventType = "subagent_completed"
	EventModeUpgraded      EventType = "mode_upgraded"
	EventSystemNotice      EventType = "system_notice"
	EventContextCompacted  EventType = "context_compacted"
)

// RiskLevel represents the three-tier HITL approval risk classification.
type RiskLevel string

const (
	RiskL1Auto    RiskLevel = "L1"
	RiskL2Session RiskLevel = "L2"
	RiskL3Always  RiskLevel = "L3"
)

// Decision is the approval policy evaluation result.
type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionAsk   Decision = "ask"
	DecisionDeny  Decision = "deny"
)

// ApprovalStatus tracks the lifecycle of a persisted approval ticket.
type ApprovalStatus string

const (
	ApprovalPending   ApprovalStatus = "pending"
	ApprovalApproved  ApprovalStatus = "approved"
	ApprovalRejected  ApprovalStatus = "rejected"
	ApprovalCancelled ApprovalStatus = "cancelled"
)

// MemoryStorageMode determines where project-level memory Markdown files live.
type MemoryStorageMode string

const (
	MemoryStorageAppData         MemoryStorageMode = "app_data"
	MemoryStorageWorkspaceDotOwl MemoryStorageMode = "workspace_dot_owl"
)

// WorkspacePath is a single root directory attached to a Workspace.
type WorkspacePath struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path"`
	Readonly    bool   `json:"readonly"`
	CreatedAt   int64  `json:"created_at"`
}

// Workspace represents a multi-root project workspace.
type Workspace struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Description       string            `json:"description"`
	MemoryEnabled     bool              `json:"memory_enabled"`
	MemoryStorageMode MemoryStorageMode `json:"memory_storage_mode"`
	SortOrder         int               `json:"sort_order"`
	Paths             []WorkspacePath   `json:"paths,omitempty"`
	CreatedAt         int64             `json:"created_at"`
	UpdatedAt         int64             `json:"updated_at"`
}

// Session represents a conversation or task, including child subagent sessions.
type Session struct {
	ID              string                `json:"id"`
	Mode            SessionMode           `json:"mode"`
	WorkspaceID     string                `json:"workspace_id,omitempty"`
	ParentSessionID string                `json:"parent_session_id,omitempty"`
	ParentRunID     string                `json:"parent_run_id,omitempty"`
	SubagentRole    string                `json:"subagent_role,omitempty"`
	Incognito       bool                  `json:"incognito"`
	HeadEventID     string                `json:"head_event_id,omitempty"`
	Title           string                `json:"title"`
	Status            SessionStatus         `json:"status"`
	ModelOverride     string                `json:"model_override,omitempty"`
	ThinkingEffort    string                `json:"thinking_effort,omitempty"`
	ApprovalPolicy    SessionApprovalPolicy `json:"approval_policy"`
	RuntimeID         string                `json:"runtime_id,omitempty"`
	ExternalSessionID string                `json:"external_session_id,omitempty"`
	SessionKind       string                `json:"session_kind,omitempty"` // "standard" | "lan_group"
	Pinned            bool                  `json:"pinned"`
	PinnedAt        int64                 `json:"pinned_at,omitempty"`
	CreatedAt       int64                 `json:"created_at"`
	UpdatedAt       int64                 `json:"updated_at"`
}

// SessionEvent is an immutable append-only event recorded in session_events.
type SessionEvent struct {
	ID            string          `json:"id"`
	SessionID     string          `json:"session_id"`
	Seq           int64           `json:"seq"`
	ParentEventID string          `json:"parent_event_id,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	EventType     EventType       `json:"event_type"`
	SourceChannel string          `json:"source_channel"`
	Payload       json.RawMessage `json:"payload"`
	CreatedAt     int64           `json:"created_at"`
}

// UserSession represents an authenticated desktop user identity.
type UserSession struct {
	SessionID    string            `json:"session_id"`
	UserID       string            `json:"user_id"`
	UserName     string            `json:"user_name"`
	DisplayName  string            `json:"display_name"`
	Email        string            `json:"email,omitempty"`
	Department   string            `json:"department,omitempty"`
	AvatarURL    string            `json:"avatar_url,omitempty"`
	AuthProvider string            `json:"auth_provider,omitempty"` // "local" | "oidc" | "ldap" | "custom"
	AccessToken  string            `json:"-"`
	RefreshToken string            `json:"-"`
	ExpiresAt    int64             `json:"expires_at,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// UserIdentityClaim is the verified authoritative identity extracted from an enterprise SSO/LDAP token.
type UserIdentityClaim struct {
	UserID          string `json:"user_id"`
	UserName        string `json:"user_name"`
	DisplayName     string `json:"display_name"`
	Email           string `json:"email,omitempty"`
	Department      string `json:"department,omitempty"`
	AvatarURL       string `json:"avatar_url,omitempty"`
	AuthProvider    string `json:"auth_provider"`
	ExternalSubject string `json:"external_subject,omitempty"`
}

// UserProfile represents a persisted user identity record in Owl's unified users table.
type UserProfile struct {
	UserID          string `json:"user_id"`
	AuthProvider    string `json:"auth_provider"` // "local" | "oidc" | "ldap" | "custom"
	ExternalSubject string `json:"external_subject,omitempty"`
	UserName        string `json:"user_name"`
	DisplayName     string `json:"display_name"`
	Email           string `json:"email,omitempty"`
	Department      string `json:"department,omitempty"`
	AvatarURL       string `json:"avatar_url,omitempty"`
	IsLocal         bool   `json:"is_local"`
	LastLoginAt     int64  `json:"last_login_at,omitempty"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

// LoginRequest carries credentials or parameters for AuthProvider.Login.
type LoginRequest struct {
	ProviderID string            `json:"provider_id"`
	Username   string            `json:"username,omitempty"`
	Password   string            `json:"-"`
	Params     map[string]string `json:"params,omitempty"`
}

// Credentials holds resolved authentication headers for a model provider request.
type Credentials struct {
	Headers map[string]string `json:"-"`
}

// ModelCapabilities declares optional capabilities and generation defaults for a model.
type ModelCapabilities struct {
	ToolCalling           bool      `json:"tool_calling"`
	Vision                bool      `json:"vision"`
	Reasoning             bool      `json:"reasoning"`
	MaxContext            int       `json:"max_context"`
	MaxOutputTokens       int       `json:"max_output_tokens,omitempty"`
	ThinkingEffort        string    `json:"thinking_effort,omitempty"`         // "", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra" (legacy "off" accepted)
	ThinkingEffortOptions *[]string `json:"thinking_effort_options,omitempty"` // nil = unset/auto-match preset; empty slice = explicitly disabled; non-empty = selectable levels
}

// ThinkingEffortOptionsPtr constructs a non-nil pointer to a copy of opts for ModelCapabilities.ThinkingEffortOptions.
func ThinkingEffortOptionsPtr(opts ...string) *[]string {
	cp := make([]string, len(opts))
	copy(cp, opts)
	return &cp
}

// ModelMeta describes an available model from a provider.
type ModelMeta struct {
	ID           string            `json:"id"`
	ProviderID   string            `json:"provider_id"`
	Name         string            `json:"name"`
	Capabilities ModelCapabilities `json:"capabilities"`
}

// ImagePart represents an inline base64-encoded image attached to a multimodal ChatMessage.
type ImagePart struct {
	MIMEType string `json:"mime_type"` // e.g. "image/png", "image/jpeg", "image/webp", "image/gif"
	Base64   string `json:"base64"`
}

// ChatMessage is a single message in a model request/response conversation.
type ChatMessage struct {
	Role       string      `json:"role"`
	Content    string      `json:"content"`
	Images     []ImagePart `json:"images,omitempty"`
	Reasoning  string      `json:"reasoning,omitempty"`
	ToolCallID string      `json:"tool_call_id,omitempty"`
	ToolName   string      `json:"tool_name,omitempty"`
	ToolCalls  []ToolCall  `json:"tool_calls,omitempty"`
}

// ToolSchema describes a tool exposed to the LLM.
type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ChatRequest is passed to ModelProvider.ChatStream.
type ChatRequest struct {
	SessionID      string            `json:"session_id"`
	RunID          string            `json:"run_id"`
	ProviderID     string            `json:"provider_id"`
	Model          string            `json:"model"`
	Messages       []ChatMessage     `json:"messages"`
	Tools          []ToolSchema      `json:"tools,omitempty"`
	Temperature    *float64          `json:"temperature,omitempty"`
	MaxTokens      int               `json:"max_tokens,omitempty"`
	ThinkingEffort string            `json:"thinking_effort,omitempty"`
	ExtraHeader    map[string]string `json:"extra_header,omitempty"`
}

// ChatChunk represents an incremental streaming chunk from a model.
type ChatChunk struct {
	ContentDelta       string     `json:"content_delta,omitempty"`
	ReasoningDelta     string     `json:"reasoning_delta,omitempty"`
	ToolCalls          []ToolCall `json:"tool_calls,omitempty"`
	FinishReason       string     `json:"finish_reason,omitempty"`
	PromptTokens       int        `json:"prompt_tokens,omitempty"`
	CachedPromptTokens int        `json:"cached_prompt_tokens,omitempty"`
	OutputTokens       int        `json:"output_tokens,omitempty"`
	Err                error      `json:"-"`
}

// ChatResponse is the aggregated result of a completed LLM call.
type ChatResponse struct {
	Content            string     `json:"content"`
	Reasoning          string     `json:"reasoning,omitempty"`
	ToolCalls          []ToolCall `json:"tool_calls,omitempty"`
	FinishReason       string     `json:"finish_reason,omitempty"`
	PromptTokens       int        `json:"prompt_tokens,omitempty"`
	CachedPromptTokens int        `json:"cached_prompt_tokens,omitempty"`
	OutputTokens       int        `json:"output_tokens,omitempty"`
	DurationMs         int64      `json:"duration_ms,omitempty"`
	FirstTokenMs       int64      `json:"first_token_ms,omitempty"`
	TokensPerSec       float64    `json:"tokens_per_sec,omitempty"`
}

// ToolCall represents a single model-invoked tool execution request.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult represents the outcome of executing a tool.
type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error,omitempty"`
	JobID      string `json:"job_id,omitempty"` // Set when a long-running tool promotes to background job
}

// ApprovalRequest represents a pending HITL approval broadcast to UI / IM channels.
type ApprovalRequest struct {
	ID               string            `json:"id"`
	SessionID        string            `json:"session_id"`
	OriginSessionID  string            `json:"origin_session_id,omitempty"`
	RunID            string            `json:"run_id"`
	ToolCallID       string            `json:"tool_call_id"`
	SourceType       string            `json:"source_type"`
	SourceID         string            `json:"source_id"`
	ToolName         string            `json:"tool_name"`
	RiskLevel        RiskLevel         `json:"risk_level"`
	Summary          json.RawMessage   `json:"summary"`
	Args             json.RawMessage   `json:"args"`
	Status           ApprovalStatus    `json:"status"`
	CreatedAt        int64             `json:"created_at"`
	ChannelID        string            `json:"channel_id,omitempty"`
	ExternalChatID   string            `json:"external_chat_id,omitempty"`
	ChatType         string            `json:"chat_type,omitempty"`
	ThreadID         string            `json:"thread_id,omitempty"`
	ReplyToMessageID string            `json:"reply_to_message_id,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// ApprovalResolution carries the final decision for an approval card update.
type ApprovalResolution struct {
	ApprovalID      string         `json:"approval_id"`
	Status          ApprovalStatus `json:"status"`
	AllowSession    bool           `json:"allow_session,omitempty"`
	OperatorChannel string         `json:"operator_channel,omitempty"`
	OperatorID      string         `json:"operator_id,omitempty"`
	RejectReason    string         `json:"reject_reason,omitempty"`
	ResolvedAt      int64          `json:"resolved_at,omitempty"`
}

// ChannelAttachment describes a media or document file attached to a channel message.
type ChannelAttachment struct {
	Kind      string `json:"kind"` // "image" | "file" | "audio" | "video"
	Path      string `json:"path,omitempty"`
	Filename  string `json:"filename,omitempty"`
	MIMEType  string `json:"mime_type,omitempty"`
	URL       string `json:"url,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// ChannelTarget identifies a specific destination chat/thread on a channel.
type ChannelTarget struct {
	ChannelID        string            `json:"channel_id"`
	ExternalChatID   string            `json:"external_chat_id"`
	SessionID        string            `json:"session_id,omitempty"`
	ChatType         string            `json:"chat_type,omitempty"` // "dm" | "group" | "guild"
	ThreadID         string            `json:"thread_id,omitempty"`
	ReplyToMessageID string            `json:"reply_to_message_id,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// ChannelEvent represents an inbound message or interactive callback from a channel.
type ChannelEvent struct {
	EventID        string              `json:"event_id,omitempty"`
	MessageID      string              `json:"message_id,omitempty"`
	ChannelID      string              `json:"channel_id"`
	ExternalChatID string              `json:"external_chat_id"`
	ChatType       string              `json:"chat_type,omitempty"` // "dm" | "group" | "guild"
	ThreadID       string              `json:"thread_id,omitempty"`
	SenderID       string              `json:"sender_id"`
	SenderName     string              `json:"sender_name,omitempty"`
	Mentioned      bool                `json:"mentioned,omitempty"`
	Kind           string              `json:"kind"` // "message" | "approval_action"
	Text           string              `json:"text,omitempty"`
	Attachments    []ChannelAttachment `json:"attachments,omitempty"`
	Metadata       map[string]string   `json:"metadata,omitempty"`
	Payload        json.RawMessage     `json:"payload,omitempty"`
	Timestamp      int64               `json:"timestamp"`
}

// OutboundMessage is sent by Core to any ChannelAdapter.
type OutboundMessage struct {
	ChannelID        string              `json:"channel_id"`
	ExternalChatID   string              `json:"external_chat_id"`
	SessionID        string              `json:"session_id"`
	ChatType         string              `json:"chat_type,omitempty"`
	ThreadID         string              `json:"thread_id,omitempty"`
	ReplyToMessageID string              `json:"reply_to_message_id,omitempty"`
	EventType        string              `json:"event_type"`
	Text             string              `json:"text,omitempty"`
	Attachments      []ChannelAttachment `json:"attachments,omitempty"`
	Metadata         map[string]string   `json:"metadata,omitempty"`
	Payload          json.RawMessage     `json:"payload,omitempty"`
}

// ChannelStreamChunk delivers throttled streaming updates to adapters implementing StreamingChannelAdapter.
type ChannelStreamChunk struct {
	ChannelID            string            `json:"channel_id"`
	ExternalChatID       string            `json:"external_chat_id"`
	SessionID            string            `json:"session_id"`
	RunID                string            `json:"run_id"`
	Phase                string            `json:"phase"` // "start" | "delta" | "end"
	ContentDelta         string            `json:"content_delta,omitempty"`
	AccumulatedContent   string            `json:"accumulated_content,omitempty"`
	ReasoningDelta       string            `json:"reasoning_delta,omitempty"`
	AccumulatedReasoning string            `json:"accumulated_reasoning,omitempty"`
	ChatType             string            `json:"chat_type,omitempty"`
	ThreadID             string            `json:"thread_id,omitempty"`
	ReplyToMessageID     string            `json:"reply_to_message_id,omitempty"`
	Metadata             map[string]string `json:"metadata,omitempty"`
}

// ChannelHealthState describes the live connection state of a channel adapter.
type ChannelHealthState string

const (
	ChannelStateStopped      ChannelHealthState = "stopped"
	ChannelStateConnecting   ChannelHealthState = "connecting"
	ChannelStateConnected    ChannelHealthState = "connected"
	ChannelStateReconnecting ChannelHealthState = "reconnecting"
	ChannelStateError        ChannelHealthState = "error"
)

// ChannelStatusSnapshot reports live runtime status and diagnostics for a channel adapter.
type ChannelStatusSnapshot struct {
	ChannelID   string             `json:"channel_id"`
	State       ChannelHealthState `json:"state"`
	LastError   string             `json:"last_error,omitempty"`
	BotID       string             `json:"bot_id,omitempty"`
	BotName     string             `json:"bot_name,omitempty"`
	ConnectedAt int64              `json:"connected_at,omitempty"`
	LastEventAt int64              `json:"last_event_at,omitempty"`
	Details     map[string]any     `json:"details,omitempty"`
}

// ChannelPolicy controls unified host-side access control and group mention gating for a channel.
type ChannelPolicy struct {
	DMPolicy       string   `json:"dm_policy,omitempty"`    // "open" | "allowlist"
	GroupPolicy    string   `json:"group_policy,omitempty"` // "open" | "allowlist"
	DMDisabled     bool     `json:"dm_disabled,omitempty"`
	GroupDisabled  bool     `json:"group_disabled,omitempty"`
	RequireMention bool     `json:"require_mention,omitempty"`
	AllowFrom      []string `json:"allow_from,omitempty"`
	DenyMessage    string   `json:"deny_message,omitempty"`
}

// ChannelDisplayOptions controls how agent output, reasoning, and tool events are rendered to IM users.
type ChannelDisplayOptions struct {
	BotPrefix           string `json:"bot_prefix,omitempty"`
	ShowThinking        bool   `json:"show_thinking,omitempty"`
	ShowToolCalls       bool   `json:"show_tool_calls,omitempty"`
	ShowToolResults     bool   `json:"show_tool_results,omitempty"`
	ToolCallMaxLength   int    `json:"tool_call_max_length,omitempty"`
	ToolResultMaxLength int    `json:"tool_result_max_length,omitempty"`
	StreamingEnabled    bool   `json:"streaming_enabled,omitempty"`
}

// AuditEvent is written to AuditSink for every sensitive agent or plugin operation.
type AuditEvent struct {
	ID             string          `json:"id"`
	Actor          string          `json:"actor"`
	Source         string          `json:"source"` // "agent" or "plugin:<id>"
	SessionID      string          `json:"session_id,omitempty"`
	Action         string          `json:"action"`
	Decision       string          `json:"decision"`
	PayloadSummary json.RawMessage `json:"payload_summary"`
	CreatedAt      int64           `json:"created_at"`
}

// MemoryChunk represents a single indexed slice of Markdown memory or knowledge.
type MemoryChunk struct {
	ID             string    `json:"id"`
	Scope          string    `json:"scope"` // "global" | "workspace"
	Tier           string    `json:"tier"`  // "L1_core" | "L2_daily" | "knowledge"
	WorkspaceID    string    `json:"workspace_id,omitempty"`
	FilePath       string    `json:"file_path,omitempty"`
	FileMtime      int64     `json:"file_mtime,omitempty"`
	Archived       bool      `json:"archived"`
	Content        string    `json:"content"`
	Embedding      []float32 `json:"-"`
	EmbeddingModel string    `json:"embedding_model,omitempty"`
	CreatedAt      int64     `json:"created_at"`
	UpdatedAt      int64     `json:"updated_at"`
}

// SearchQuery defines parameters for local memory/knowledge retrieval.
type SearchQuery struct {
	Query           string   `json:"query"`
	Scopes          []string `json:"scopes,omitempty"`
	WorkspaceID     string   `json:"workspace_id,omitempty"`
	Tiers           []string `json:"tiers,omitempty"`
	IncludeArchived bool     `json:"include_archived,omitempty"`
	TopK            int      `json:"top_k,omitempty"`
}

// SearchHit is a ranked retrieval result.
type SearchHit struct {
	Chunk MemoryChunk `json:"chunk"`
	Score float64     `json:"score"`
	Mode  string      `json:"mode"` // "bm25" | "hybrid_rrf"
}

// BackgroundJob tracks a long-running shell, subagent, or plugin background job.
type BackgroundJob struct {
	ID            string `json:"id"`
	SessionID     string `json:"session_id"`
	RunID         string `json:"run_id,omitempty"`
	JobType       string `json:"job_type"` // "shell" | "subagent" | "plugin"
	Status        string `json:"status"`   // "running" | "completed" | "failed" | "cancelled" | "interrupted"
	Description   string `json:"description"`
	PID           int    `json:"pid,omitempty"`
	LogPath       string `json:"log_path,omitempty"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	ResultSummary string `json:"result_summary,omitempty"`
	NotifyMode    string `json:"notify_mode"` // "wakeup_agent" | "notify_only"
	StartedAt     int64  `json:"started_at"`
	FinishedAt    *int64 `json:"finished_at,omitempty"`
}

// MemoryCandidate represents a proposed memory waiting in the Staging Inbox.
type MemoryCandidate struct {
	ID              string `json:"id"`
	Scope           string `json:"scope"` // "global" | "workspace"
	WorkspaceID     string `json:"workspace_id,omitempty"`
	TargetTier      string `json:"target_tier"` // "L1_core" | "L2_daily"
	SourceSessionID string `json:"source_session_id,omitempty"`
	ProposedContent string `json:"proposed_content"`
	ConflictChunkID string `json:"conflict_chunk_id,omitempty"`
	Status          string `json:"status"` // "pending" | "accepted" | "rejected"
	CreatedAt       int64  `json:"created_at"`
	ResolvedAt      *int64 `json:"resolved_at,omitempty"`
}
