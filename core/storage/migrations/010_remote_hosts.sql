-- 010: LAN Multi-Device Fleet Control (paired remote Owl hosts)
CREATE TABLE IF NOT EXISTS remote_hosts (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    platform     TEXT NOT NULL DEFAULT '',
    hostname     TEXT NOT NULL DEFAULT '',
    app_version  TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    sort_order   INTEGER NOT NULL DEFAULT 0,
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_remote_hosts_sort ON remote_hosts(sort_order ASC, created_at ASC);
