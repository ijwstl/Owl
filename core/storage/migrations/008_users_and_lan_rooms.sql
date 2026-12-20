-- Phase 5B: Unified user identity table and LAN multi-Owl group chat rooms

-- 1. Unified users table (local zero-login + enterprise OIDC/LDAP + cached remote peers)
CREATE TABLE IF NOT EXISTS users (
    user_id          TEXT PRIMARY KEY,
    auth_provider    TEXT NOT NULL DEFAULT 'local'
                     CHECK (auth_provider IN ('local', 'oidc', 'ldap', 'custom')),
    external_subject TEXT NOT NULL DEFAULT '',
    user_name        TEXT NOT NULL,
    display_name     TEXT NOT NULL,
    email            TEXT NOT NULL DEFAULT '',
    department       TEXT NOT NULL DEFAULT '',
    avatar_url       TEXT NOT NULL DEFAULT '',
    is_local         INTEGER NOT NULL DEFAULT 0,
    last_login_at    INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_users_local ON users(is_local);
CREATE INDEX IF NOT EXISTS idx_users_username ON users(user_name);

-- 2. LAN group chat rooms (1:1 bound to a local workspace and dedicated lan_group session)
CREATE TABLE IF NOT EXISTS lan_rooms (
    room_id             TEXT PRIMARY KEY,
    session_id          TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    workspace_id        TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    local_user_id       TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    role                TEXT NOT NULL CHECK (role IN ('host', 'peer')),
    room_name           TEXT NOT NULL,
    hub_url             TEXT NOT NULL DEFAULT '',
    join_token_ref      TEXT NOT NULL DEFAULT '',
    local_peer_id       TEXT NOT NULL,
    local_agent_handle  TEXT NOT NULL,
    approval_policy     TEXT NOT NULL DEFAULT 'smart_deny'
                        CHECK (approval_policy IN ('allow_all', 'smart_deny', 'ask')),
    max_auto_hops       INTEGER NOT NULL DEFAULT 3,
    last_synced_seq     INTEGER NOT NULL DEFAULT 0,
    status              TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active', 'disconnected', 'ended')),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

-- 3. Room peers snapshot cache (bound to user_id for multi-device disambiguation & offline history)
CREATE TABLE IF NOT EXISTS lan_room_peers (
    room_id         TEXT NOT NULL REFERENCES lan_rooms(room_id) ON DELETE CASCADE,
    peer_id         TEXT NOT NULL,
    user_id         TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    user_name       TEXT NOT NULL,
    display_name    TEXT NOT NULL,
    agent_handle    TEXT NOT NULL,
    project_name    TEXT NOT NULL DEFAULT '',
    project_summary TEXT NOT NULL DEFAULT '',
    runtime_label   TEXT NOT NULL DEFAULT '',
    state           TEXT NOT NULL DEFAULT 'offline',
    last_seen_at    INTEGER NOT NULL,
    PRIMARY KEY (room_id, peer_id)
);
CREATE INDEX IF NOT EXISTS idx_lan_room_peers_user ON lan_room_peers(room_id, user_id);

-- 4. Extend sessions with session_kind ('standard' | 'lan_group')
ALTER TABLE sessions ADD COLUMN session_kind TEXT NOT NULL DEFAULT 'standard'
    CHECK (session_kind IN ('standard', 'lan_group'));
CREATE INDEX IF NOT EXISTS idx_sessions_kind ON sessions(session_kind);
