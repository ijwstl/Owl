-- Phase 5A: Pluggable Agent Runtime registry and session runtime bindings

CREATE TABLE IF NOT EXISTS agent_runtimes (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('native', 'acp')),
    preset          TEXT NOT NULL DEFAULT '',
    command         TEXT NOT NULL DEFAULT '',
    args_json       TEXT NOT NULL DEFAULT '[]',
    env_json        TEXT NOT NULL DEFAULT '{}',
    add_dir_flag    TEXT NOT NULL DEFAULT '',
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

ALTER TABLE sessions ADD COLUMN runtime_id TEXT NOT NULL DEFAULT 'owl-native';
ALTER TABLE sessions ADD COLUMN external_session_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_sessions_runtime ON sessions(runtime_id);
