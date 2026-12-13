-- 0. Schema version tracking
CREATE TABLE IF NOT EXISTS schema_migrations (
    version     INTEGER PRIMARY KEY,
    applied_at  INTEGER NOT NULL
);

-- 1. Workspaces (multi-root projects with per-project memory toggle & storage mode)
CREATE TABLE IF NOT EXISTS workspaces (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    memory_enabled      INTEGER NOT NULL DEFAULT 1,
    memory_storage_mode TEXT NOT NULL DEFAULT 'app_data'
                        CHECK (memory_storage_mode IN ('app_data', 'workspace_dot_owl')),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

-- 2. Workspace root paths (1 or more canonicalized local paths)
CREATE TABLE IF NOT EXISTS workspace_paths (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    path         TEXT NOT NULL,
    readonly     INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    UNIQUE(workspace_id, path)
);
CREATE INDEX IF NOT EXISTS idx_workspace_paths_ws ON workspace_paths(workspace_id);

-- 3. Sessions (Chat/Task dual mode, in-place upgrade, branch head, subagent hierarchy, incognito)
CREATE TABLE IF NOT EXISTS sessions (
    id                TEXT PRIMARY KEY,
    mode              TEXT NOT NULL CHECK (mode IN ('chat', 'task')),
    workspace_id      TEXT REFERENCES workspaces(id) ON DELETE SET NULL,
    parent_session_id TEXT REFERENCES sessions(id) ON DELETE CASCADE,
    parent_run_id     TEXT NOT NULL DEFAULT '',
    subagent_role     TEXT NOT NULL DEFAULT '',
    incognito         INTEGER NOT NULL DEFAULT 0,
    head_event_id     TEXT,
    title             TEXT NOT NULL DEFAULT '新对话',
    status            TEXT NOT NULL DEFAULT 'idle'
                      CHECK (status IN ('idle', 'running', 'waiting_approval', 'error')),
    model_override    TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_ws ON sessions(workspace_id);
CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id);
CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC);

-- 4. Channel-to-session bindings (Desktop UI and IM channels)
CREATE TABLE IF NOT EXISTS channel_bindings (
    channel_id            TEXT NOT NULL,
    external_chat_id      TEXT NOT NULL,
    session_id            TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    owner_channel_user_id TEXT NOT NULL DEFAULT '',
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    PRIMARY KEY (channel_id, external_chat_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_bindings_session ON channel_bindings(session_id);

-- 5. Append-only session event stream (supports replay, fork, and JSONL/Markdown export)
CREATE TABLE IF NOT EXISTS session_events (
    id              TEXT PRIMARY KEY,
    session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    parent_event_id TEXT,
    run_id          TEXT NOT NULL DEFAULT '',
    event_type      TEXT NOT NULL CHECK (event_type IN (
        'user_message',
        'assistant_message',
        'tool_call',
        'tool_result',
        'approval_requested',
        'approval_resolved',
        'job_callback',
        'subagent_spawned',
        'subagent_completed',
        'mode_upgraded',
        'system_notice'
    )),
    source_channel  TEXT NOT NULL DEFAULT 'channel:desktop',
    payload_json    TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    UNIQUE(session_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_session_events_session_seq ON session_events(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_session_events_parent ON session_events(parent_event_id);

-- 6. Persistent suspended approval tickets (restart-safe, atomic cross-channel resolution)
CREATE TABLE IF NOT EXISTS approvals (
    id                TEXT PRIMARY KEY,
    session_id        TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    origin_session_id TEXT NOT NULL DEFAULT '',
    run_id            TEXT NOT NULL,
    tool_call_id      TEXT NOT NULL,
    source_type       TEXT NOT NULL CHECK (source_type IN ('agent', 'subagent', 'plugin')),
    source_id         TEXT NOT NULL DEFAULT 'core',
    tool_name         TEXT NOT NULL,
    risk_level        TEXT NOT NULL CHECK (risk_level IN ('L1', 'L2', 'L3')),
    summary_json      TEXT NOT NULL,
    args_json         TEXT NOT NULL,
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    allow_session     INTEGER NOT NULL DEFAULT 0,
    operator_channel  TEXT NOT NULL DEFAULT '',
    operator_id       TEXT NOT NULL DEFAULT '',
    reject_reason     TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    resolved_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_approvals_session_status ON approvals(session_id, status);

-- 7. Per-session L2 grants ("do not ask again in this session")
CREATE TABLE IF NOT EXISTS session_l2_grants (
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    tool_name   TEXT NOT NULL,
    granted_at  INTEGER NOT NULL,
    PRIMARY KEY (session_id, tool_name)
);

-- 8. Memory & knowledge derived search index (Markdown files are the source of truth)
CREATE TABLE IF NOT EXISTS memory_chunks (
    id              TEXT PRIMARY KEY,
    scope           TEXT NOT NULL CHECK (scope IN ('global', 'workspace')),
    tier            TEXT NOT NULL DEFAULT 'L2_daily'
                    CHECK (tier IN ('L1_core', 'L2_daily', 'knowledge')),
    workspace_id    TEXT,
    file_path       TEXT NOT NULL DEFAULT '',
    file_mtime      INTEGER NOT NULL DEFAULT 0,
    archived        INTEGER NOT NULL DEFAULT 0,
    content         TEXT NOT NULL,
    tokenized_text  TEXT NOT NULL,
    embedding_blob  BLOB,
    embedding_dim   INTEGER NOT NULL DEFAULT 0,
    embedding_model TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memory_chunks_scope_ws ON memory_chunks(scope, workspace_id, tier, archived);
CREATE INDEX IF NOT EXISTS idx_memory_chunks_file ON memory_chunks(file_path);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_chunks_fts USING fts5(
    chunk_id UNINDEXED,
    tokenized_text,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ai AFTER INSERT ON memory_chunks BEGIN
    INSERT INTO memory_chunks_fts(chunk_id, tokenized_text) VALUES (new.id, new.tokenized_text);
END;
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ad AFTER DELETE ON memory_chunks BEGIN
    DELETE FROM memory_chunks_fts WHERE chunk_id = old.id;
END;
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_au AFTER UPDATE OF tokenized_text ON memory_chunks BEGIN
    DELETE FROM memory_chunks_fts WHERE chunk_id = old.id;
    INSERT INTO memory_chunks_fts(chunk_id, tokenized_text) VALUES (new.id, new.tokenized_text);
END;

-- 9. Unified audit logs (enforced across Agent, subagents, and all plugins/mini-apps)
CREATE TABLE IF NOT EXISTS audit_logs (
    id              TEXT PRIMARY KEY,
    actor           TEXT NOT NULL DEFAULT 'local',
    source          TEXT NOT NULL,
    session_id      TEXT NOT NULL DEFAULT '',
    action          TEXT NOT NULL,
    decision        TEXT NOT NULL,
    payload_summary TEXT NOT NULL,
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_time ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_source ON audit_logs(source, created_at DESC);

-- 10. Isolated per-plugin KV store
CREATE TABLE IF NOT EXISTS plugin_kv (
    plugin_id  TEXT NOT NULL,
    key        TEXT NOT NULL,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (plugin_id, key)
);

-- 11. Local non-sensitive app settings
CREATE TABLE IF NOT EXISTS app_settings (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

-- 12. Long-running asynchronous background jobs & callbacks
CREATE TABLE IF NOT EXISTS background_jobs (
    id              TEXT PRIMARY KEY,
    session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    run_id          TEXT NOT NULL DEFAULT '',
    job_type        TEXT NOT NULL CHECK (job_type IN ('shell', 'subagent', 'plugin')),
    status          TEXT NOT NULL DEFAULT 'running'
                    CHECK (status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')),
    description     TEXT NOT NULL,
    pid             INTEGER NOT NULL DEFAULT 0,
    log_path        TEXT NOT NULL DEFAULT '',
    exit_code       INTEGER,
    result_summary  TEXT NOT NULL DEFAULT '',
    notify_mode     TEXT NOT NULL DEFAULT 'wakeup_agent'
                    CHECK (notify_mode IN ('wakeup_agent', 'notify_only')),
    started_at      INTEGER NOT NULL,
    finished_at     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_background_jobs_session ON background_jobs(session_id, status);

-- 13. Memory Staging Inbox (prevents low-quality chats from polluting MEMORY.md)
CREATE TABLE IF NOT EXISTS memory_candidates (
    id                TEXT PRIMARY KEY,
    scope             TEXT NOT NULL CHECK (scope IN ('global', 'workspace')),
    workspace_id      TEXT,
    target_tier       TEXT NOT NULL DEFAULT 'L1_core'
                      CHECK (target_tier IN ('L1_core', 'L2_daily')),
    source_session_id TEXT NOT NULL DEFAULT '',
    proposed_content  TEXT NOT NULL,
    conflict_chunk_id TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'accepted', 'rejected')),
    created_at        INTEGER NOT NULL,
    resolved_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_memory_candidates_status ON memory_candidates(status, created_at DESC);
