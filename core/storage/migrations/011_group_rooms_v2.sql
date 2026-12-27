-- Phase 5B/v2: Multi-seat project-anchored group rooms, Pinned Board (SSOT),
-- reversible Topics (non-destructive per-seat session snapshots), and authoritative group_messages.

-- Clean upgrade during self-testing development phase: retire legacy 1:1 lan_rooms tables.
DROP TABLE IF EXISTS lan_room_peers;
DROP TABLE IF EXISTS lan_rooms;

-- 1. Group rooms (every Owl instance anchors each room to 1 local project workspace & 1 lan_group anchor session)
CREATE TABLE IF NOT EXISTS group_rooms (
    room_id            TEXT PRIMARY KEY,
    scope              TEXT NOT NULL DEFAULT 'lan' CHECK (scope IN ('local', 'lan')),
    role               TEXT NOT NULL CHECK (role IN ('host', 'peer')),
    room_name          TEXT NOT NULL,
    workspace_id       TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    anchor_session_id  TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    local_user_id      TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    hub_url            TEXT NOT NULL DEFAULT '',
    join_token_ref     TEXT NOT NULL DEFAULT '',
    active_topic_id    TEXT NOT NULL DEFAULT '',
    board_rev          INTEGER NOT NULL DEFAULT 1,
    auto_hops_paused   INTEGER NOT NULL DEFAULT 0,
    max_auto_hops      INTEGER NOT NULL DEFAULT 3,
    latest_seq         INTEGER NOT NULL DEFAULT 0,
    status             TEXT NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active', 'disconnected', 'ended')),
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_group_rooms_ws ON group_rooms(workspace_id);
CREATE INDEX IF NOT EXISTS idx_group_rooms_anchor ON group_rooms(anchor_session_id);

-- 2. Group seats (1 Owl instance may hold 0..N agent seats; at most 1 local readwrite seat per room)
CREATE TABLE IF NOT EXISTS group_seats (
    room_id                 TEXT NOT NULL REFERENCES group_rooms(room_id) ON DELETE CASCADE,
    seat_id                 TEXT NOT NULL,
    trust_mode              TEXT NOT NULL CHECK (trust_mode IN ('local', 'managed_fleet', 'colleague_peer')),
    host_id                 TEXT NOT NULL DEFAULT 'local',
    user_id                 TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    user_name               TEXT NOT NULL,
    display_name            TEXT NOT NULL,
    agent_handle            TEXT NOT NULL,
    role_hint               TEXT NOT NULL DEFAULT '',
    project_name            TEXT NOT NULL DEFAULT '',
    project_summary         TEXT NOT NULL DEFAULT '',
    runtime_label           TEXT NOT NULL DEFAULT '',
    access_mode             TEXT NOT NULL DEFAULT 'readwrite'
                            CHECK (access_mode IN ('readwrite', 'readonly')),
    state                   TEXT NOT NULL DEFAULT 'online'
                            CHECK (state IN ('online', 'thinking', 'waiting_approval', 'draft_pending', 'offline')),
    -- Local/controller-only execution fields (NEVER broadcast over group room protocol to colleagues):
    exec_session_id         TEXT NOT NULL DEFAULT '',
    remote_session_id       TEXT NOT NULL DEFAULT '',
    local_runtime_id        TEXT NOT NULL DEFAULT '',
    local_model_override    TEXT NOT NULL DEFAULT '',
    approval_policy         TEXT NOT NULL DEFAULT 'smart_deny'
                            CHECK (approval_policy IN ('allow_all', 'smart_deny', 'ask')),
    last_delivered_seq      INTEGER NOT NULL DEFAULT 0,
    last_injected_board_rev INTEGER NOT NULL DEFAULT 0,
    last_seen_at            INTEGER NOT NULL,
    created_at              INTEGER NOT NULL,
    PRIMARY KEY (room_id, seat_id),
    UNIQUE (room_id, agent_handle)
);
CREATE INDEX IF NOT EXISTS idx_group_seats_user ON group_seats(room_id, user_id);
CREATE INDEX IF NOT EXISTS idx_group_seats_exec_session ON group_seats(exec_session_id);

-- Hard DB invariant: at most 1 locally hosted readwrite seat per room on the same machine/workspace.
CREATE UNIQUE INDEX IF NOT EXISTS idx_group_seats_single_local_writer
    ON group_seats(room_id)
    WHERE trust_mode = 'local' AND access_mode = 'readwrite';

-- 3. Reversible Topics (segment long multi-interface discussions cleanly without losing human history)
CREATE TABLE IF NOT EXISTS group_topics (
    topic_id           TEXT PRIMARY KEY,
    room_id            TEXT NOT NULL REFERENCES group_rooms(room_id) ON DELETE CASCADE,
    topic_index        INTEGER NOT NULL,
    title              TEXT NOT NULL,
    prev_topic_id      TEXT NOT NULL DEFAULT '',
    start_seq          INTEGER NOT NULL DEFAULT 1,
    status             TEXT NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active', 'archived', 'reverted')),
    created_by_name    TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_group_topics_room ON group_topics(room_id, topic_index ASC);

-- 4. Per-seat, per-topic execution session snapshot map (enables 100% lossless Topic undo/restore)
CREATE TABLE IF NOT EXISTS group_seat_topic_sessions (
    room_id                 TEXT NOT NULL,
    seat_id                 TEXT NOT NULL,
    topic_id                TEXT NOT NULL REFERENCES group_topics(topic_id) ON DELETE CASCADE,
    exec_session_id         TEXT NOT NULL DEFAULT '',
    remote_session_id       TEXT NOT NULL DEFAULT '',
    last_delivered_seq      INTEGER NOT NULL DEFAULT 0,
    last_injected_board_rev INTEGER NOT NULL DEFAULT 0,
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL,
    PRIMARY KEY (room_id, seat_id, topic_id),
    FOREIGN KEY (room_id, seat_id) REFERENCES group_seats(room_id, seat_id) ON DELETE CASCADE
);

-- 5. Pinned Room Board (SSOT never subject to /compact lossy summarization)
CREATE TABLE IF NOT EXISTS group_board_items (
    item_id            TEXT PRIMARY KEY,
    room_id            TEXT NOT NULL REFERENCES group_rooms(room_id) ON DELETE CASCADE,
    category           TEXT NOT NULL CHECK (category IN ('architecture', 'contract', 'todo')),
    title              TEXT NOT NULL,
    content            TEXT NOT NULL DEFAULT '',
    done               INTEGER NOT NULL DEFAULT 0,
    source_seq         INTEGER NOT NULL DEFAULT 0,
    rev                INTEGER NOT NULL DEFAULT 1,
    updated_by_user_id TEXT NOT NULL DEFAULT '',
    updated_by_name    TEXT NOT NULL DEFAULT '',
    sort_order         INTEGER NOT NULL DEFAULT 0,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_group_board_room ON group_board_items(room_id, category, sort_order ASC);

-- 6. Authoritative sequenced public group message log (decoupled from private per-seat session_events)
CREATE TABLE IF NOT EXISTS group_messages (
    room_id             TEXT NOT NULL REFERENCES group_rooms(room_id) ON DELETE CASCADE,
    seq                 INTEGER NOT NULL,
    client_msg_id       TEXT NOT NULL DEFAULT '',
    topic_id            TEXT NOT NULL DEFAULT '',
    msg_kind            TEXT NOT NULL DEFAULT 'chat'
                        CHECK (msg_kind IN ('chat', 'board_notice', 'topic_divider', 'system_notice')),
    sender_seat_id      TEXT NOT NULL DEFAULT '',
    sender_user_id      TEXT NOT NULL,
    sender_user_name    TEXT NOT NULL DEFAULT '',
    sender_display_name TEXT NOT NULL DEFAULT '',
    sender_agent_handle TEXT NOT NULL DEFAULT '',
    sender_project_name TEXT NOT NULL DEFAULT '',
    sender_kind         TEXT NOT NULL CHECK (sender_kind IN ('human', 'agent', 'system')),
    mentions_json       TEXT NOT NULL DEFAULT '[]',
    suppress_mentions   INTEGER NOT NULL DEFAULT 0,
    hop_count           INTEGER NOT NULL DEFAULT 0,
    content             TEXT NOT NULL,
    attachments_json    TEXT NOT NULL DEFAULT '[]',
    created_at          INTEGER NOT NULL,
    PRIMARY KEY (room_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_group_messages_topic ON group_messages(room_id, topic_id, seq ASC);
CREATE INDEX IF NOT EXISTS idx_group_messages_client_id ON group_messages(room_id, client_msg_id);
