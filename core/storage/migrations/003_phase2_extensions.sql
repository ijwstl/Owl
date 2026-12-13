-- Owl Phase 2 Extensions: Scoped MCP Servers, Skill States, Tool Toggles, and Pluggable Market Sources

CREATE TABLE IF NOT EXISTS mcp_servers (
    id              TEXT PRIMARY KEY,
    scope           TEXT NOT NULL DEFAULT 'global' CHECK (scope IN ('global', 'workspace')),
    workspace_id    TEXT REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    transport       TEXT NOT NULL CHECK (transport IN ('stdio', 'http', 'sse')),
    command         TEXT NOT NULL DEFAULT '',
    args_json       TEXT NOT NULL DEFAULT '[]',
    env_json        TEXT NOT NULL DEFAULT '{}',
    url             TEXT NOT NULL DEFAULT '',
    headers_json    TEXT NOT NULL DEFAULT '{}',
    risk_level      TEXT NOT NULL DEFAULT 'L2_session' CHECK (risk_level IN ('L1_auto', 'L2_session', 'L3_always')),
    allowed_in_chat INTEGER NOT NULL DEFAULT 0,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mcp_servers_scope_ws ON mcp_servers(scope, workspace_id);

-- Persists per-skill enable/disable toggles for both global skills and workspace-scoped skills
-- (scope='global', workspace_id='' OR scope='workspace', workspace_id='<ws-id>').
CREATE TABLE IF NOT EXISTS skill_states (
    skill_key    TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT 'global' CHECK (scope IN ('global', 'workspace')),
    workspace_id TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (skill_key, scope, workspace_id)
);

-- Persists optional user disable overrides for built-in or extension tools (global or per-workspace).
CREATE TABLE IF NOT EXISTS tool_states (
    tool_name    TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT 'global' CHECK (scope IN ('global', 'workspace')),
    workspace_id TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (tool_name, scope, workspace_id)
);

-- Persists user-configured marketplace sources (built-in curated catalog + external Git/HTTP JSON registries).
CREATE TABLE IF NOT EXISTS market_sources (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL DEFAULT 'http_json' CHECK (kind IN ('builtin', 'http_json', 'git_raw')),
    url         TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
