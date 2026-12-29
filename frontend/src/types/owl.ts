// Complete TypeScript DTOs mirroring Owl's Go backend JSON contracts
// (pkg/sdk/types.go, core/config/*, core/session/*, core/approval/*, core/memory/*, core/logging/*).

export type ThemeMode = 'dark' | 'light';
export type UIFontScale = 'standard' | 'large' | 'xlarge';
export type UILanguage = 'zh-CN' | 'en-US';
export type AppView =
  | 'workbench'
  | 'memory'
  | 'skills'
  | 'schedules'
  | 'analytics'
  | 'plugins'
  | 'settings';
export type RightPanelTab =
  | 'roster'
  | 'jobs'
  | 'terminal'
  | 'prompt'
  | 'capabilities'
  | 'workspace'
  | (string & {});

// ---- App & Config ----

export interface AppInfo {
  app_name: string;
  app_id: string;
  app_version: string;
  data_dir: string;
  os?: string;
  arch?: string;
  hostname?: string;
  platform?: string;
  go_version?: string;
  retrieval_mode?: 'bm25' | 'hybrid_rrf' | string;
}

export interface AuthConfig {
  provider: string;
  issuer_url: string;
}

export type CanonicalThinkingEffort =
  | 'none'
  | 'minimal'
  | 'low'
  | 'medium'
  | 'high'
  | 'xhigh'
  | 'max'
  | 'ultra';

export type ThinkingEffort = '' | 'auto' | 'off' | CanonicalThinkingEffort;

export interface ModelCapabilities {
  tool_calling: boolean;
  vision: boolean;
  reasoning: boolean;
  max_context: number;
  max_output_tokens?: number;
  thinking_effort?: ThinkingEffort | string;
  thinking_effort_options?: CanonicalThinkingEffort[];
}

export interface ModelConfig {
  id: string;
  name?: string;
  enabled: boolean;
  capabilities: ModelCapabilities;
}

export interface ModelProbeResult {
  provider_id?: string;
  model_id: string;
  vision: boolean;
  tool_calling: boolean;
  reasoning: boolean;
  max_context?: number;
  latency_ms: number;
  detected_by: 'active_probe' | 'ollama_show' | 'heuristic' | string;
  message?: string;
  vision_error?: string;
}

export interface ModelProviderConfig {
  id: string;
  name: string;
  protocol: 'openai_compatible' | 'anthropic' | 'gemini' | 'ollama' | string;
  base_url: string;
  proxy_url?: string;
  extra_headers?: Record<string, string>;
  default_model?: string;
  capabilities: ModelCapabilities;
  models?: ModelConfig[];
  enabled: boolean;
}

export interface ModelProviderView extends ModelProviderConfig {
  has_api_key?: boolean;
  api_key_mask?: string;
  locked?: boolean;
}

export interface ModelRoles {
  primary_provider_id: string;
  primary_model: string;
  light_provider_id?: string;
  light_model?: string;
  quick_ask_provider_id?: string;
  quick_ask_model?: string;
  embedding_provider_id?: string;
  embedding_model?: string;
}

export interface ModelsConfig {
  default_base_url: string;
  allow_custom_providers: boolean;
  proxy_url?: string;
  providers?: ModelProviderConfig[];
  roles: ModelRoles;
}

export interface ApprovalConfig {
  shell_exec: 'always_ask' | 'deny' | string;
}

export interface RuntimeConfig {
  llm_timeout_sec: number;
  llm_first_byte_timeout_sec: number;
  max_retries: number;
  retry_backoff_ms: number;
  max_tool_turns: number;
  default_max_context_tokens: number;
  context_compact_ratio: number;
  shell_sync_wait_sec: number;
  shell_max_timeout_sec: number;
  max_subagent_depth: number;
  max_concurrent_subagents: number;
  memory_enabled: boolean;
  global_memory_enabled: boolean;
  workspace_memory_enabled: boolean;
  memory_mode: 'manual' | 'gated_auto' | string;
  memory_core_token_budget: number;
  memory_daily_retain_days: number;
  memory_require_approval: boolean;
  custom_system_prompt?: string;
  ui_language?: UILanguage | string;
  ui_font_scale?: UIFontScale | string;
  ui_theme_id?: string;
  custom_theme_css?: string;
  ui_show_recent_messages?: boolean;
  log_level: 'debug' | 'info' | 'warn' | 'error' | string;
  debug_dump_llm_io: boolean;
}

export interface RemoteModelMeta {
  id: string;
  name?: string;
  capabilities?: ModelCapabilities;
}

export interface EffectiveConfig {
  app_name: string;
  app_id: string;
  auth: AuthConfig;
  models: ModelsConfig;
  approval: ApprovalConfig;
  runtime: RuntimeConfig;
  builtin_plugins: string[];
  locked_paths: string[];
}

export interface ProviderTestResult {
  ok: boolean;
  latency_ms?: number;
  models?: RemoteModelMeta[];
  error?: string;
}

// ---- Workspaces ----

export type MemoryStorageMode = 'app_data' | 'workspace_dot_owl';

export interface WorkspacePath {
  id: string;
  workspace_id: string;
  path: string;
  readonly: boolean;
  created_at: number;
}

export interface Workspace {
  id: string;
  name: string;
  description: string;
  memory_enabled: boolean;
  memory_storage_mode: MemoryStorageMode;
  sort_order?: number;
  paths?: WorkspacePath[];
  created_at: number;
  updated_at: number;
}

// ---- Version Control (Git & SVN Read-Only) ----

export type VCSKind = 'git' | 'svn';

export interface VCSRepoInfo {
  path_id: string;
  name: string;
  root_path: string;
  repo_root: string;
  kind: VCSKind;
  branch?: string;
  revision?: string;
  upstream?: string;
  ahead?: number;
  behind?: number;
  readonly?: boolean;
  tool_missing?: boolean;
  error?: string;
}

export interface VCSCommitResult {
  hash?: string;
  summary?: string;
}

export interface VCSActionResult {
  summary?: string;
}

export interface VCSChangeEntry {
  path: string;
  orig_path?: string;
  status: string;
  section: 'staged' | 'unstaged' | 'untracked' | 'conflicted' | string;
}

export interface VCSStatusResult {
  repo: VCSRepoInfo;
  changes: VCSChangeEntry[];
}

export interface VCSRefBadge {
  name: string;
  kind: 'head' | 'branch' | 'remote' | 'tag' | string;
}

export interface VCSCommitEntry {
  hash: string;
  short_hash: string;
  parents: string[];
  refs?: VCSRefBadge[];
  author: string;
  author_email?: string;
  timestamp: number;
  subject: string;
  body?: string;
}

export interface VCSHistoryResult {
  repo: VCSRepoInfo;
  commits: VCSCommitEntry[];
  has_more: boolean;
}

export interface VCSCommitFileChange {
  path: string;
  orig_path?: string;
  status: string;
}

export interface VCSCommitDetail {
  commit: VCSCommitEntry;
  files: VCSCommitFileChange[];
  truncated?: boolean;
}

export interface VCSDiffResult {
  path: string;
  diff: string;
  truncated?: boolean;
  is_binary?: boolean;
}

// ---- Sessions & Append-only Event Stream ----

export type SessionMode = 'chat' | 'task';
export type SessionStatus = 'idle' | 'running' | 'waiting_approval' | 'error';
export type SessionApprovalPolicy = 'default' | 'smart' | 'allow_all';

export type EventType =
  | 'user_message'
  | 'assistant_message'
  | 'tool_call'
  | 'tool_result'
  | 'approval_requested'
  | 'approval_resolved'
  | 'job_callback'
  | 'subagent_spawned'
  | 'subagent_completed'
  | 'mode_upgraded'
  | 'context_compacted'
  | 'system_notice';

export interface Session {
  id: string;
  mode: SessionMode;
  workspace_id?: string;
  parent_session_id?: string;
  parent_run_id?: string;
  subagent_role?: string;
  incognito: boolean;
  head_event_id?: string;
  title: string;
  status: SessionStatus;
  model_override?: string;
  thinking_effort?: string;
  approval_policy?: SessionApprovalPolicy;
  runtime_id?: string;
  external_session_id?: string;
  session_kind?: 'standard' | 'lan_group' | string;
  pinned?: boolean;
  pinned_at?: number;
  created_at: number;
  updated_at: number;
}

export interface SessionSearchHit {
  session: Session;
  match_type: 'title' | 'content' | string;
  snippet?: string;
  event_id?: string;
  matched_at: number;
}

export interface ToolCall {
  id: string;
  name: string;
  arguments: unknown;
}

export interface SessionEvent {
  id: string;
  session_id: string;
  seq: number;
  parent_event_id?: string;
  run_id?: string;
  event_type: EventType;
  source_channel: string;
  payload: unknown;
  created_at: number;
}

export interface LANMessageMeta {
  room_id?: string;
  room_seq?: number;
  client_msg_id?: string;
  sender_user_id?: string;
  sender_user_name?: string;
  sender_display_name?: string;
  sender_peer_id?: string;
  sender_agent_handle?: string;
  sender_project_name?: string;
  sender_kind?: 'human' | 'agent' | string;
  mentions?: string[];
  hop_count?: number;
  local_self?: boolean;
}

export interface UserMessagePayload {
  content: string;
  lan_meta?: LANMessageMeta;
}

export interface AssistantMessagePayload {
  content?: string;
  reasoning?: string;
  tool_calls?: ToolCall[];
  finish_reason?: string;
  model?: string;
  provider_id?: string;
  prompt_tokens?: number;
  cached_prompt_tokens?: number;
  output_tokens?: number;
  duration_ms?: number;
  first_token_ms?: number;
  tokens_per_sec?: number;
  context_max_tokens?: number;
  runtime_id?: string;
  observed?: boolean;
  lan_meta?: LANMessageMeta;
}

export interface SessionStats {
  session_id: string;
  context_used_tokens: number;
  context_max_tokens: number;
  context_usage_ratio: number;
  last_prompt_tokens: number;
  last_cached_tokens: number;
  last_output_tokens: number;
  cache_hit_rate: number;
  total_prompt_tokens: number;
  total_cached_tokens: number;
  total_output_tokens: number;
  last_tokens_per_sec: number;
  last_first_token_ms: number;
  last_duration_ms: number;
  assistant_turn_count: number;
}

export interface ToolCallPayload {
  tool_call_id: string;
  tool_name: string;
  arguments: unknown;
  observed?: boolean;
  runtime_id?: string;
  tool_kind?: string;
}

export interface ToolResultPayload {
  tool_call_id: string;
  tool_name: string;
  content: string;
  is_error?: boolean;
  job_id?: string;
  observed?: boolean;
  runtime_id?: string;
}

export interface ApprovalEventPayload {
  approval_id: string;
  session_id: string;
  origin_session_id?: string;
  tool_call_id: string;
  tool_name: string;
  risk_level: RiskLevel;
  status: ApprovalStatus;
  summary?: unknown;
  allow_session?: boolean;
  operator_channel?: string;
  operator_id?: string;
  reject_reason?: string;
}

export interface JobCallbackPayload {
  job_id: string;
  job_type: string;
  status: string;
  description: string;
  exit_code?: number | null;
  duration_ms: number;
  result_summary?: string;
  log_path?: string;
  notify_mode: string;
}

export interface SubagentSpawnedPayload {
  child_session_id: string;
  role: string;
  task: string;
  async: boolean;
  job_id?: string;
  model_override?: string;
  depth: number;
}

export interface SubagentCompletedPayload {
  child_session_id: string;
  role: string;
  async: boolean;
  job_id?: string;
  status: SessionStatus;
  summary?: string;
  pending_approval_id?: string;
  error?: string;
}

export interface ModeUpgradedPayload {
  from_mode: SessionMode;
  to_mode: SessionMode;
  workspace_id: string;
  workspace_name: string;
  paths: string[];
}

export interface SystemNoticePayload {
  level?: 'info' | 'warn' | 'error' | string;
  message: string;
}

export interface ContextCompactedPayload {
  summary: string;
  keep_from_seq: number;
  compacted_event_count: number;
  kept_recent_messages: number;
  estimated_before_tokens: number;
  estimated_after_tokens: number;
  model?: string;
}

export interface UploadedAttachment {
  path: string;
  name: string;
  mime_type: string;
  size_bytes: number;
  is_image: boolean;
}

export interface DroppedFileItem {
  path: string;
  name: string;
  is_dir: boolean;
  is_image: boolean;
}

// ---- Approvals (HITL) ----

export type RiskLevel = 'L1' | 'L2' | 'L3';
export type ApprovalStatus = 'pending' | 'approved' | 'rejected' | 'cancelled';

export interface FSWriteSummary {
  path: string;
  scope?: string;
  is_new_file?: boolean;
  added_lines?: number;
  removed_lines?: number;
  diff?: string;
}

export interface FSEditSummary {
  path: string;
  scope?: string;
  replacements?: number;
  added_lines?: number;
  removed_lines?: number;
  diff?: string;
}

export interface FSDeleteSummary {
  path: string;
  scope?: string;
  is_dir?: boolean;
  affected_files?: number;
}

export interface ShellExecSummary {
  command: string;
  cwd?: string;
  timeout_sec?: number;
}

export interface ApprovalRecord {
  id: string;
  session_id: string;
  origin_session_id?: string;
  run_id: string;
  tool_call_id: string;
  source_type: 'agent' | 'subagent' | 'plugin' | string;
  source_id: string;
  tool_name: string;
  risk_level: RiskLevel;
  summary: unknown;
  args: unknown;
  status: ApprovalStatus;
  allow_session?: boolean;
  operator_channel?: string;
  operator_id?: string;
  reject_reason?: string;
  created_at: number;
  resolved_at?: number | null;
}

// ---- Background Jobs ----

export interface BackgroundJob {
  id: string;
  session_id: string;
  run_id?: string;
  job_type: 'shell' | 'subagent' | 'plugin' | string;
  status: 'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted' | string;
  description: string;
  pid?: number;
  log_path?: string;
  exit_code?: number | null;
  result_summary?: string;
  notify_mode: 'wakeup_agent' | 'notify_only' | string;
  started_at: number;
  finished_at?: number | null;
}

export interface JobLogResponse {
  job_id: string;
  content: string;
  log_path?: string;
}

export interface FilePreviewResult {
  path: string;
  relative_path?: string;
  name: string;
  ext: string;
  language: string;
  media_kind?: 'text' | 'image' | 'video' | 'binary' | string;
  mime_type?: string;
  content: string;
  total_lines: number;
  size_bytes: number;
  truncated?: boolean;
  is_binary?: boolean;
  start_line?: number;
  end_line?: number;
}

export interface FilePreviewTarget {
  path: string;
  startLine?: number;
  endLine?: number;
  sessionId?: string;
  workspaceId?: string;
}

export interface WorkspaceFileEntry {
  path: string;
  relative_path: string;
  name: string;
  is_dir: boolean;
  root_name?: string;
}

export interface CommandNotice {
  id: string;
  command: string;
  reply: string;
  timestamp: number;
}

export type JobPromoteAction = 'promote_now' | 'extend' | 'block_wait';

export interface JobPromotePromptPayload {
  job_id: string;
  session_id: string;
  run_id?: string;
  command: string;
  started_at: number;
  promote_at: number;
  extend_sec: number;
  active: boolean;
}

export interface TerminalSessionMeta {
  id: string;
  workspace_id?: string;
  title: string;
  cwd: string;
  shell: string;
  is_pty?: boolean;
  status: 'running' | 'exited' | string;
  exit_code?: number | null;
  started_at: number;
  exited_at?: number | null;
  output?: string;
}

export interface TerminalOutputPayload {
  terminal_id: string;
  chunk: string;
}

// ---- Phase 3: Unified Plugin System ----

export interface PluginDeclarativeSlotSpec {
  kind: 'button' | 'badge' | 'card' | 'status';
  label: string;
  description?: string;
  icon?: string;
  tone?: 'neutral' | 'accent' | 'success' | 'warn' | 'danger';
  command?: string;
  meta?: Record<string, string>;
}

export interface PluginIframeSlotSpec {
  title: string;
  icon?: string;
  entry?: string;
  url?: string;
  keep_alive?: boolean;
  height?: number;
}

export interface ActivePluginSlot {
  id: string;
  plugin_id: string;
  slot: string;
  tier: 'declarative' | 'iframe';
  key?: string;
  order?: number;
  title?: string;
  declarative?: PluginDeclarativeSlotSpec;
  iframe?: PluginIframeSlotSpec;
}

export interface PluginRecord {
  id: string;
  name: string;
  version: string;
  description?: string;
  author?: string;
  runtime_kind: 'builtin' | 'frontend' | 'subprocess' | string;
  install_path?: string;
  permissions: string[];
  config?: Record<string, unknown>;
  enabled: boolean;
  builtin?: boolean;
  status: 'stopped' | 'starting' | 'running' | 'error' | string;
  last_error?: string;
  pid?: number;
  restart_count?: number;
  registered_tools: string[];
  registered_hooks: string[];
  registered_themes?: string[];
  registered_file_editors?: string[];
  registered_market?: string;
  registered_channel?: string;
  active_slots: ActivePluginSlot[];
  installed_at: number;
  updated_at: number;
}

export interface ActivePluginTheme {
  full_id: string;
  plugin_id: string;
  plugin_name: string;
  id: string;
  name: string;
  base: 'dark' | 'light' | string;
  description?: string;
  preview?: string[];
  tokens?: Record<string, string>;
  css?: string;
}

export interface ActivePluginFileEditor {
  id: string;
  plugin_id: string;
  plugin_name: string;
  title: string;
  extensions: string[];
  url?: string;
  native_key?: string;
  can_edit: boolean;
  priority?: number;
  icon?: string;
}

export interface PluginFileContent {
  path: string;
  relative_path?: string;
  name: string;
  ext: string;
  content?: string;
  base64?: string;
  is_binary: boolean;
  read_only: boolean;
  size_bytes: number;
}

export interface PluginKVEntry {
  key: string;
  value: unknown;
  updated_at: number;
}

export interface PluginToastPayload {
  plugin_id: string;
  level: 'info' | 'success' | 'warn' | 'error' | string;
  title: string;
  description?: string;
}

// ---- Tiered Memory & Prompt Composer ----

export interface MemoryFileResponse {
  path?: string;
  content: string;
  tokens?: number;
  budget?: number;
  scope?: 'global' | 'workspace';
  workspace_id?: string;
  date?: string;
}

export interface MemoryChunk {
  id: string;
  scope: 'global' | 'workspace';
  tier: 'L1_core' | 'L2_daily' | 'knowledge';
  workspace_id?: string;
  file_path?: string;
  file_mtime?: number;
  archived: boolean;
  content: string;
  embedding_model?: string;
  created_at: number;
  updated_at: number;
}

export interface SearchHit {
  chunk: MemoryChunk;
  score: number;
  mode: 'bm25' | 'hybrid_rrf' | string;
}

export interface MemoryCandidate {
  id: string;
  scope: 'global' | 'workspace';
  workspace_id?: string;
  target_tier: 'L1_core' | 'L2_daily';
  source_session_id?: string;
  proposed_content: string;
  conflict_chunk_id?: string;
  conflict_content?: string;
  status: 'pending' | 'accepted' | 'rejected';
  created_at: number;
  resolved_at?: number | null;
}

export interface PromptSection {
  layer: 'P0' | 'P1' | 'P2' | 'P3' | 'P4' | string;
  title: string;
  source: string;
  content: string;
  tokens: number;
  truncated?: boolean;
}

export interface ComposedPrompt {
  full_prompt: string;
  total_tokens: number;
  sections: PromptSection[];
}

// ---- Diagnostics, Portability & Audit ----

export interface ImportDiffEntry {
  path: string;
  old_val?: unknown;
  new_val?: unknown;
}

export interface ImportDiff {
  added: ImportDiffEntry[];
  updated: ImportDiffEntry[];
  skipped_locked: string[];
  has_secret_payload: boolean;
}

export interface LogEntry {
  time: string;
  level: string;
  msg: string;
  component?: string;
  session_id?: string;
  run_id?: string;
  trace_id?: string;
  job_id?: string;
  extra?: Record<string, unknown>;
}

export interface LogFilter {
  level?: string;
  component?: string;
  session_id?: string;
  query?: string;
  limit?: number;
}

export interface AuditEvent {
  id: string;
  actor: string;
  source: string;
  session_id?: string;
  action: string;
  decision: string;
  payload_summary: unknown;
  created_at: number;
}

// ---- Plugins & Slots ----

export interface PluginSlotDescriptor {
  id: string;
  plugin_id: string;
  slot: string;
  tier: 'native' | 'declarative' | 'iframe';
  title?: string;
  label?: string;
  icon?: string;
  url?: string;
  command?: string;
  order?: number;
  keep_alive?: boolean;
  config?: Record<string, unknown>;
}

// ---- Real-time SSE EventBus Frames ----

export type BusEventType =
  | 'session.stream_delta'
  | 'session.event_appended'
  | 'session.approval_updated'
  | 'session.status_changed'
  | 'session.job_log_chunk'
  | 'session.job_updated'
  | 'session.job_promote_prompt'
  | 'session.updated'
  | 'schedule.updated'
  | 'terminal.output'
  | 'terminal.status'
  | 'plugin.updated'
  | 'plugin.toast'
  | 'slots.updated'
  | 'host.status_changed'
  | 'host.event';

export interface BusEvent {
  type: BusEventType | string;
  session_id: string;
  root_session_id?: string;
  payload?: unknown;
  timestamp: number;
}

export interface StreamDeltaPayload {
  session_id: string;
  run_id?: string;
  content_delta?: string;
  reasoning_delta?: string;
  output_tokens?: number;
  first_token_ms?: number;
  tokens_per_sec?: number;
}

export interface StatusChangedPayload {
  session_id: string;
  status: SessionStatus;
  error?: string;
}

export interface JobLogChunkPayload {
  job_id: string;
  session_id: string;
  chunk: string;
}

// ---- UI Overlays ----

export interface ToastItem {
  id: string;
  level: 'info' | 'success' | 'warn' | 'error';
  title: string;
  description?: string;
  source?: string;
}

export interface NotificationItem extends ToastItem {
  createdAt: number;
  read: boolean;
}

export interface ModalRequest {
  id: string;
  title: string;
  body?: string;
  source?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  onConfirm?: () => void;
  onCancel?: () => void;
}

// ---- Phase 2: Scoped Skills, MCP, Tools, Marketplace & Hybrid Retrieval ----

export type ExtensionScope = 'global' | 'workspace';

export interface SkillRecord {
  key: string;
  name: string;
  description: string;
  scope: ExtensionScope;
  workspace_id?: string;
  source_kind: string;
  source_id?: string;
  source_item_id?: string;
  version?: string;
  installed_at?: number;
  dir_path: string;
  file_path: string;
  tags?: string[];
  allowed_tools?: string[];
  disable_model_invocation?: boolean;
  enabled: boolean;
  read_only?: boolean;
  scripts?: string[];
  references?: string[];
  files?: string[];
  content?: string;
  body?: string;
  updated_at: number;
}

export interface SkillImportResult {
  imported: SkillRecord[];
  warnings?: string[];
  source?: string;
}

export interface SaveSkillInput {
  key?: string;
  scope: ExtensionScope;
  workspace_id?: string;
  name?: string;
  description?: string;
  tags?: string[];
  allowed_tools?: string[];
  disable_model_invocation?: boolean;
  body?: string;
  content?: string;
  scripts?: Record<string, string>;
  references?: Record<string, string>;
}

export interface MCPToolSummary {
  name: string;
  registered_name?: string;
  description?: string;
}

export interface MCPServerConfig {
  id?: string;
  scope: ExtensionScope;
  workspace_id?: string;
  name: string;
  description?: string;
  transport: 'stdio' | 'http' | 'sse';
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  risk_level?: RiskLevel;
  allowed_in_chat?: boolean;
  enabled: boolean;
  source_kind?: string;
  source_id?: string;
  source_item_id?: string;
  version?: string;
  installed_at?: number;
  created_at?: number;
  updated_at?: number;
}

export interface MCPServerView extends MCPServerConfig {
  id: string;
  status: 'connected' | 'connecting' | 'disconnected' | 'error';
  last_error?: string;
  tool_count: number;
  tools?: MCPToolSummary[];
  last_connected_at?: number;
}

export interface MCPImportInput {
  raw_json: string;
  scope: ExtensionScope;
  workspace_id?: string;
  conflict_strategy?: 'skip' | 'overwrite';
  auto_connect?: boolean;
}

export interface MCPImportResult {
  created: MCPServerView[];
  updated: MCPServerView[];
  skipped: string[];
  total: number;
}

export interface RuntimeBinaryStatus {
  name: string;
  available: boolean;
  path?: string;
  version?: string;
  install_hint?: string;
}

export interface ToolMetadata {
  name: string;
  description: string;
  category: 'builtin' | 'mcp' | 'skill' | 'subagent' | 'plugin' | string;
  source_id: string;
  source_name: string;
  scope: ExtensionScope;
  workspace_id?: string;
  allowed_in_chat: boolean;
  default_risk: RiskLevel;
  enabled: boolean;
}

export interface MarketSource {
  id: string;
  name: string;
  kind: 'builtin' | 'plugin' | 'http_json' | 'git_raw' | string;
  url: string;
  plugin_id?: string;
  enabled: boolean;
  builtin?: boolean;
  created_at?: number;
  updated_at?: number;
}

export interface MarketSearchResult {
  items: MarketItem[];
  total: number;
  page: number;
  page_size: number;
  has_more: boolean;
}

export interface MarketMCPTemplate {
  name: string;
  description?: string;
  transport: 'stdio' | 'http' | 'sse';
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  risk_level?: RiskLevel;
  allowed_in_chat?: boolean;
  requires_bin?: string;
}

export interface MarketSkillTemplate {
  slug: string;
  content: string;
  scripts?: Record<string, string>;
  references?: Record<string, string>;
}

export interface MarketItem {
  id: string;
  source_id: string;
  source_name?: string;
  kind: 'skill' | 'mcp';
  name: string;
  display_name: string;
  description: string;
  author?: string;
  version?: string;
  tags?: string[];
  homepage?: string;
  skill_template?: MarketSkillTemplate;
  mcp_template?: MarketMCPTemplate;
}

export interface MarketInstallResult {
  kind: 'skill' | 'mcp';
  updated?: boolean;
  skill?: SkillRecord;
  mcp_server?: MCPServerView;
}

export interface SessionCapabilities {
  session_id: string;
  mode: SessionMode;
  workspace_id?: string;
  skills: SkillRecord[];
  mcp_servers: MCPServerView[];
  tools: ToolMetadata[];
}

export interface RetrievalStats {
  mode: 'bm25' | 'hybrid_rrf' | string;
  embedding_model?: string;
  total_chunks: number;
  embedded_chunks: number;
  cached_vectors: number;
}

export interface RetrievalReindexResult {
  embedded_count: number;
  stats: RetrievalStats;
}

// ---- Scheduled Tasks (Manual + Agent-Autonomous) ----

export type ScheduleKind = 'cron' | 'interval' | 'once';
export type ScheduleSessionPolicy = 'dedicated' | 'new_session' | 'existing';
export type ScheduleApprovalPolicy = 'allow_all' | 'smart_deny' | 'ask';

export interface ScheduledTask {
  id: string;
  name: string;
  description?: string;
  kind: ScheduleKind;
  cron_expr?: string;
  interval_sec?: number;
  run_at?: number;
  timezone?: string;
  prompt: string;
  target_mode: SessionMode;
  workspace_id?: string;
  session_policy: ScheduleSessionPolicy;
  session_id?: string;
  approval_policy: ScheduleApprovalPolicy;
  model_override?: string;
  created_by: 'user' | 'agent' | string;
  source_session_id?: string;
  enabled: boolean;
  next_run_at: number;
  last_run_at: number;
  last_status?: string;
  last_error?: string;
  last_session_id?: string;
  run_count: number;
  created_at: number;
  updated_at: number;
}

export interface ScheduledTaskRun {
  id: string;
  task_id: string;
  session_id?: string;
  trigger_type: 'schedule' | 'manual' | string;
  status: 'running' | 'completed' | 'failed' | string;
  summary?: string;
  error?: string;
  started_at: number;
  finished_at: number;
}

export interface CreateScheduledTaskInput {
  name: string;
  description?: string;
  kind: ScheduleKind;
  cron_expr?: string;
  interval_sec?: number;
  run_at?: number;
  timezone?: string;
  prompt: string;
  target_mode?: SessionMode;
  workspace_id?: string;
  session_policy?: ScheduleSessionPolicy;
  session_id?: string;
  approval_policy?: ScheduleApprovalPolicy;
  model_override?: string;
  enabled?: boolean;
}

export interface UpdateScheduledTaskInput {
  name?: string;
  description?: string;
  kind?: ScheduleKind;
  cron_expr?: string;
  interval_sec?: number;
  run_at?: number;
  timezone?: string;
  prompt?: string;
  target_mode?: SessionMode;
  workspace_id?: string;
  session_policy?: ScheduleSessionPolicy;
  session_id?: string;
  approval_policy?: ScheduleApprovalPolicy;
  model_override?: string;
  enabled?: boolean;
}

// ---- Usage Analytics & Token Consumption ----

export type UsageRange = 'today' | '7d' | '30d' | 'all';

export interface ModelUsageStat {
  provider_id: string;
  model: string;
  requests: number;
  prompt_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cache_hit_rate: number;
  avg_tokens_per_sec: number;
  avg_first_token_ms: number;
}

export interface ProviderUsageStat {
  provider_id: string;
  requests: number;
  prompt_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cache_hit_rate: number;
}

export interface DailyUsagePoint {
  date: string;
  requests: number;
  prompt_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  total_tokens: number;
}

export interface WorkspaceUsageStat {
  workspace_id: string;
  workspace_name: string;
  sessions: number;
  requests: number;
  prompt_tokens: number;
  output_tokens: number;
  total_tokens: number;
}

export interface UsageSummary {
  range: UsageRange | string;
  generated_at: number;
  total_requests: number;
  total_prompt_tokens: number;
  total_cached_tokens: number;
  total_output_tokens: number;
  total_tokens: number;
  cache_hit_rate: number;
  avg_tokens_per_sec: number;
  avg_first_token_ms: number;
  total_sessions: number;
  active_sessions: number;
  running_sessions: number;
  pending_approvals: number;
  enabled_schedules: number;
  by_model: ModelUsageStat[];
  by_provider: ProviderUsageStat[];
  daily: DailyUsagePoint[];
  by_workspace: WorkspaceUsageStat[];
}

export interface WorkspaceTreeEntry {
  path: string;
  relative_path: string;
  name: string;
  is_dir: boolean;
  size_bytes?: number;
  readonly?: boolean;
}

export interface TerminalCompletionResult {
  prefix: string;
  completed: string;
  candidates: string[];
}

export interface TraySessionItem {
  id: string;
  title: string;
  status: string;
  workspace_name?: string;
  updated_at: number;
}

export interface TraySnapshot {
  app_name: string;
  today_tokens: number;
  today_prompt_tokens: number;
  today_output_tokens: number;
  total_tokens: number;
  today_requests: number;
  cache_hit_rate: number;
  avg_tokens_per_sec: number;
  total_sessions: number;
  running_sessions: number;
  pending_approvals: number;
  enabled_schedules: number;
  running_jobs: number;
  connected_mcp_count: number;
  total_mcp_count: number;
  enabled_skills_count: number;
  workspace_count: number;
  daily_trend?: DailyUsagePoint[];
  recent_sessions?: TraySessionItem[];
}

// ---- Messaging Channels (Built-in Feishu / Telegram / QQ & External Plugin Channels) ----

export type ChannelHealthState =
  | 'stopped'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'error';

export interface ChannelDescriptor {
  key: string;
  channel_id: string;
  name: string;
  description?: string;
  source: 'builtin' | 'plugin' | string;
  plugin_id?: string;
  capabilities?: string[];
  secret_fields?: string[];
  default_options?: Record<string, unknown>;
  config_schema?: Record<string, unknown>;
}

export interface ChannelPolicy {
  dm_policy?: 'open' | 'allowlist' | string;
  group_policy?: 'open' | 'allowlist' | string;
  dm_disabled?: boolean;
  group_disabled?: boolean;
  require_mention?: boolean;
  allow_from?: string[];
  deny_message?: string;
}

export interface ChannelDisplayOptions {
  bot_prefix?: string;
  show_thinking?: boolean;
  show_tool_calls?: boolean;
  show_tool_results?: boolean;
  tool_call_max_length?: number;
  tool_result_max_length?: number;
  streaming_enabled?: boolean;
}

export interface ChannelStatusSnapshot {
  channel_id: string;
  state: ChannelHealthState;
  last_error?: string;
  bot_id?: string;
  bot_name?: string;
  connected_at?: number;
  last_event_at?: number;
  details?: Record<string, unknown>;
}

export interface ChannelView {
  descriptor: ChannelDescriptor;
  enabled: boolean;
  policy: ChannelPolicy;
  display: ChannelDisplayOptions;
  options: Record<string, unknown>;
  secrets_set: Record<string, boolean>;
  status: ChannelStatusSnapshot;
  binding_count: number;
}

export interface UpdateChannelInput {
  enabled?: boolean;
  policy?: ChannelPolicy;
  display?: ChannelDisplayOptions;
  options?: Record<string, unknown>;
  secrets?: Record<string, string>;
  clear_secrets?: string[];
}

export interface TestChannelInput {
  options?: Record<string, unknown>;
  secrets?: Record<string, string>;
}

export interface TestChannelResult {
  ok: boolean;
  channel_id: string;
  message?: string;
  details?: Record<string, unknown>;
  latency_ms: number;
}

export interface ChannelBindingView {
  channel_id: string;
  external_chat_id: string;
  session_id: string;
  owner_channel_user_id: string;
  created_at: number;
  updated_at: number;
  session_title?: string;
  session_mode?: SessionMode;
  session_status?: SessionStatus;
}

// ---- Phase 5A: Pluggable Agent Runtimes (Native + Pure ACP) ----

export interface RuntimeCommand {
  name: string;
  description?: string;
  input_hint?: string;
}

export interface RuntimeCapabilities {
  supports_multi_root: boolean;
  supports_load_session: boolean;
  supports_fork_session?: boolean;
  supports_mcp_servers: boolean;
  supports_approval_bridge: boolean;
  supports_image?: boolean;
  current_model?: string;
  available_models?: string[];
  available_commands?: RuntimeCommand[];
  agent_name?: string;
  agent_version?: string;
  protocol_version?: number;
}

export interface AgentRuntimeConfig {
  id: string;
  name: string;
  kind: 'native' | 'acp';
  preset?: string;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  add_dir_flag?: string;
  enabled: boolean;
  builtin?: boolean;
  created_at?: number;
  updated_at?: number;
}

export interface AgentRuntimeView extends AgentRuntimeConfig {
  command_available: boolean;
  resolved_path?: string;
  capabilities?: RuntimeCapabilities;
}

export interface RuntimeProbeResult {
  runtime_id: string;
  kind: 'native' | 'acp' | string;
  available: boolean;
  command?: string;
  resolved_path?: string;
  latency_ms?: number;
  capabilities: RuntimeCapabilities;
  error?: string;
}

// ---- Phase 5B: Unified User Identity & LAN Multi-Owl Group Rooms ----

export interface UserProfile {
  user_id: string;
  auth_provider: 'local' | 'oidc' | 'ldap' | 'custom' | string;
  external_subject?: string;
  user_name: string;
  display_name: string;
  email?: string;
  department?: string;
  avatar_url?: string;
  is_local: boolean;
  last_login_at?: number;
  created_at?: number;
  updated_at?: number;
}

export type LANPeerState =
  | 'online'
  | 'thinking'
  | 'waiting_approval'
  | 'draft_pending'
  | 'offline';

export type LANApprovalPolicy = 'allow_all' | 'smart_deny' | 'ask';

export interface LANUserCard {
  user_id: string;
  user_name: string;
  display_name: string;
  department?: string;
  avatar_url?: string;
  auth_provider?: string;
  online?: boolean;
}

export type LANRoomScope = 'local' | 'lan';
export type LANAccessMode = 'readwrite' | 'readonly';
export type LANTrustMode = 'local' | 'managed_fleet' | 'colleague_peer';
export type LANBoardCategory = 'architecture' | 'contract' | 'todo';

export interface LANSeatRecord {
  room_id: string;
  seat_id: string;
  trust_mode: LANTrustMode | string;
  host_id: string;
  user_id: string;
  user_name: string;
  display_name: string;
  agent_handle: string;
  role_hint?: string;
  project_name: string;
  project_summary?: string;
  runtime_label?: string;
  access_mode: LANAccessMode;
  state: LANPeerState | string;
  exec_session_id?: string;
  remote_session_id?: string;
  local_runtime_id?: string;
  local_model_override?: string;
  approval_policy: LANApprovalPolicy;
  last_delivered_seq?: number;
  last_injected_board_rev?: number;
  last_seen_at?: number;
  created_at?: number;
  context_used_tokens?: number;
  context_max_tokens?: number;
  cached_prompt_tokens?: number;
}

export interface LANTopicRecord {
  topic_id: string;
  room_id: string;
  topic_index: number;
  title: string;
  prev_topic_id?: string;
  start_seq: number;
  status: 'active' | 'archived' | 'reverted' | string;
  created_by_name?: string;
  created_at: number;
}

export interface LANBoardItem {
  item_id: string;
  room_id?: string;
  category: LANBoardCategory;
  title: string;
  content: string;
  done?: boolean;
  source_seq?: number;
  rev?: number;
  updated_by_user_id?: string;
  updated_by_name?: string;
  sort_order?: number;
  created_at?: number;
  updated_at?: number;
}

export interface LANBoardMutateInput {
  expected_board_rev: number;
  action: 'create' | 'update' | 'delete' | 'toggle_done';
  item?: Partial<LANBoardItem>;
  item_id?: string;
  done?: boolean;
}

export interface LANBoardSyncResponse {
  room_id: string;
  client_req_id?: string;
  board_rev: number;
  items: LANBoardItem[];
  conflict?: boolean;
  error?: string;
}

export interface LANRoomAttachment {
  kind: 'text' | 'contract' | 'diff' | 'topic_meta' | 'board_diff' | 'image' | 'file' | 'folder' | string;
  name?: string;
  mime_type?: string;
  rel_path?: string;
  local_path?: string;
  is_dir?: boolean;
  content?: string;
}

export interface LANRoomMessage {
  seq: number;
  room_id: string;
  client_msg_id?: string;
  topic_id?: string;
  msg_kind?: 'chat' | 'board_notice' | 'topic_divider' | 'system_notice' | string;
  sender_seat_id?: string;
  sender_user_id: string;
  sender_user_name: string;
  sender_display_name: string;
  sender_agent_handle?: string;
  sender_project_name?: string;
  sender_kind: 'human' | 'agent' | 'system' | string;
  mentions?: string[];
  suppress_mentions?: boolean;
  hop_count: number;
  content: string;
  attachments?: LANRoomAttachment[];
  timestamp: number;
}

export interface LANRoomRecord {
  room_id: string;
  scope: LANRoomScope;
  role: 'host' | 'peer';
  room_name: string;
  workspace_id: string;
  workspace_name?: string;
  anchor_session_id: string;
  local_user_id: string;
  hub_url: string;
  active_topic_id: string;
  board_rev: number;
  auto_hops_paused: boolean;
  max_auto_hops: number;
  latest_seq: number;
  status: 'active' | 'disconnected' | 'ended';
  connected: boolean;
  invite_link?: string;
  seat_count?: number;
  local_seat_count?: number;
  busy_seat_count?: number;
  waiting_approval_seat_count?: number;
  created_at: number;
  updated_at: number;
}

export interface LANPendingDraft {
  id: string;
  room_id: string;
  seat_id: string;
  agent_handle: string;
  session_id: string;
  topic_id: string;
  trigger_seq: number;
  trigger_sender: string;
  hop_count: number;
  content: string;
  reason: 'ask_policy' | 'cross_human_mutated' | string;
  mutated_local: boolean;
  mentions?: string[];
  created_at: number;
}

export interface LANPendingTask {
  id: string;
  room_id: string;
  seat_id: string;
  agent_handle: string;
  session_id: string;
  message: LANRoomMessage;
  created_at: number;
}

export interface LANRoomDetailView {
  room: LANRoomRecord;
  participants: LANUserCard[];
  seats: LANSeatRecord[];
  topics: LANTopicRecord[];
  board_items: LANBoardItem[];
  messages: LANRoomMessage[];
  pending_drafts: LANPendingDraft[];
  pending_tasks: LANPendingTask[];
}

export interface LANSeatCreateSpec {
  agent_handle: string;
  runtime_id?: string;
  model_override?: string;
  access_mode?: LANAccessMode;
  role_hint?: string;
  approval_policy?: LANApprovalPolicy;
}

export interface LANSeatUpdateInput {
  runtime_id?: string;
  model_override?: string;
  access_mode?: LANAccessMode;
  role_hint?: string;
  approval_policy?: LANApprovalPolicy;
}

export interface LANManagedHostInviteSpec {
  host_id: string;
  workspace_id: string;
  seats: LANSeatCreateSpec[];
}

export interface CreateLANRoomInput {
  room_name: string;
  scope?: LANRoomScope;
  workspace_id: string;
  seats?: LANSeatCreateSpec[];
  managed_hosts?: LANManagedHostInviteSpec[];
  max_auto_hops?: number;
  pure_human?: boolean;
}

export interface JoinLANRoomInput {
  invite_link?: string;
  room_id?: string;
  room_name?: string;
  hub_url?: string;
  join_token?: string;
  workspace_id: string;
  seats?: LANSeatCreateSpec[];
  pure_human?: boolean;
}

// ---- Phase 6: LAN Multi-Device Fleet Control (Option B) ----

export type HostContactStatus = 'live' | 'connecting' | 'unverifiable' | 'refused';

export interface LocalRemoteServerConfig {
  enabled: boolean;
  port: number;
  display_name: string;
}

export interface LocalRemoteServerStatus {
  enabled: boolean;
  running: boolean;
  port: number;
  display_name: string;
  hostname: string;
  platform: string;
  lan_urls: string[];
  primary_url?: string;
  pairing_uri?: string;
  token_preview?: string;
  error?: string;
}

export interface RemoteHostView {
  id: string;
  name: string;
  base_url: string;
  platform: string;
  hostname: string;
  app_version: string;
  enabled: boolean;
  sort_order: number;
  last_seen_at: number;
  created_at: number;
  updated_at: number;
  status: HostContactStatus;
  latency_ms?: number;
  last_error?: string;
  has_token: boolean;
}

export interface CreateRemoteHostInput {
  pairing_uri?: string;
  name?: string;
  base_url?: string;
  token?: string;
  skip_probe?: boolean;
}

export interface UpdateRemoteHostInput {
  name?: string;
  base_url?: string;
  token?: string;
  enabled?: boolean;
}

export interface RemoteEventRelay {
  host_id: string;
  event_type: string;
  session_id?: string;
  data: unknown;
}

export interface DirBrowseEntry {
  name: string;
  path: string;
  is_hidden?: boolean;
}

export interface DirBrowseResult {
  current_path: string;
  parent_path?: string;
  home_path?: string;
  platform: string;
  roots?: string[];
  entries: DirBrowseEntry[];
}

export interface HostSidebarSnapshot {
  hostId: string;
  workspaces: Workspace[];
  sessions: Session[];
  agentRuntimes: AgentRuntimeView[];
  pendingApprovals: ApprovalRecord[];
  lanRooms: LANRoomRecord[];
  loadedAt: number;
  loading?: boolean;
  error?: string | null;
}
