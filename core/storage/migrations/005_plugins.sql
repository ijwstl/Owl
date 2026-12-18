-- 005_plugins.sql: Unified Plugin Registry (Phase 3 M3.1)
-- Tracks installed runtime plugins (frontend micro-apps & external JSON-RPC subprocesses),
-- their manifest metadata, declared permissions, configuration, enabled toggle, and runtime status.

CREATE TABLE IF NOT EXISTS plugins (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    version          TEXT NOT NULL DEFAULT '0.1.0',
    description      TEXT NOT NULL DEFAULT '',
    author           TEXT NOT NULL DEFAULT '',
    runtime_kind     TEXT NOT NULL DEFAULT 'frontend'
                     CHECK (runtime_kind IN ('builtin', 'frontend', 'subprocess')),
    install_path     TEXT NOT NULL DEFAULT '',
    manifest_json    TEXT NOT NULL DEFAULT '{}',
    permissions_json TEXT NOT NULL DEFAULT '[]',
    config_json      TEXT NOT NULL DEFAULT '{}',
    enabled          INTEGER NOT NULL DEFAULT 1,
    status           TEXT NOT NULL DEFAULT 'stopped'
                     CHECK (status IN ('stopped', 'starting', 'running', 'error')),
    last_error       TEXT NOT NULL DEFAULT '',
    installed_at     INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_plugins_enabled_status ON plugins(enabled, status);
