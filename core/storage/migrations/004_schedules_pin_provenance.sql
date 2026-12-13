-- Owl Pre-Phase 3 Enhancements: Session Pinning, Skill/MCP Source & Version Provenance, and Scheduled Tasks

-- 1. Session Pinning (top-pinned sessions per group)
ALTER TABLE sessions ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN pinned_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_sessions_pinned_updated ON sessions(pinned DESC, pinned_at DESC, updated_at DESC);

-- 2. MCP Server Source & Version Provenance (for market installed status & future updates)
ALTER TABLE mcp_servers ADD COLUMN source_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_servers ADD COLUMN source_item_id TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_servers ADD COLUMN version TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_servers ADD COLUMN installed_at INTEGER NOT NULL DEFAULT 0;

-- 3. Skill Source & Version Provenance
CREATE TABLE IF NOT EXISTS skill_provenance (
    skill_key      TEXT NOT NULL,
    scope          TEXT NOT NULL DEFAULT 'global' CHECK (scope IN ('global', 'workspace')),
    workspace_id   TEXT NOT NULL DEFAULT '',
    source_id      TEXT NOT NULL DEFAULT '',
    source_item_id TEXT NOT NULL DEFAULT '',
    version        TEXT NOT NULL DEFAULT '',
    installed_at   INTEGER NOT NULL DEFAULT 0,
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (skill_key, scope, workspace_id)
);

-- 4. Agent & User Scheduled Tasks (cron / interval / once)
CREATE TABLE IF NOT EXISTS scheduled_tasks (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL DEFAULT 'cron' CHECK (kind IN ('cron', 'interval', 'once')),
    cron_expr         TEXT NOT NULL DEFAULT '',
    interval_sec      INTEGER NOT NULL DEFAULT 0,
    run_at            INTEGER NOT NULL DEFAULT 0,
    timezone          TEXT NOT NULL DEFAULT '',
    prompt            TEXT NOT NULL,
    target_mode       TEXT NOT NULL DEFAULT 'chat' CHECK (target_mode IN ('chat', 'task')),
    workspace_id      TEXT NOT NULL DEFAULT '',
    session_policy    TEXT NOT NULL DEFAULT 'dedicated' CHECK (session_policy IN ('dedicated', 'new_session', 'existing')),
    session_id        TEXT NOT NULL DEFAULT '',
    model_override    TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL DEFAULT 'user' CHECK (created_by IN ('user', 'agent')),
    source_session_id TEXT NOT NULL DEFAULT '',
    enabled           INTEGER NOT NULL DEFAULT 1,
    next_run_at       INTEGER NOT NULL DEFAULT 0,
    last_run_at       INTEGER NOT NULL DEFAULT 0,
    last_status       TEXT NOT NULL DEFAULT '',
    last_error        TEXT NOT NULL DEFAULT '',
    last_session_id   TEXT NOT NULL DEFAULT '',
    run_count         INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_next_run ON scheduled_tasks(enabled, next_run_at);

-- 5. Scheduled Task Run History
CREATE TABLE IF NOT EXISTS scheduled_task_runs (
    id           TEXT PRIMARY KEY,
    task_id      TEXT NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE,
    session_id   TEXT NOT NULL DEFAULT '',
    trigger_type TEXT NOT NULL DEFAULT 'schedule' CHECK (trigger_type IN ('schedule', 'manual')),
    status       TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed', 'failed')),
    summary      TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT '',
    started_at   INTEGER NOT NULL,
    finished_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_scheduled_task_runs_task ON scheduled_task_runs(task_id, started_at DESC);
