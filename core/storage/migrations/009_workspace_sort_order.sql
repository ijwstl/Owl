-- 009: Persistent user-defined sort order for workspaces (decoupled from updated_at)
ALTER TABLE workspaces ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;

WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (ORDER BY updated_at DESC, created_at DESC, id ASC) - 1 AS rn
    FROM workspaces
)
UPDATE workspaces
SET sort_order = (SELECT rn FROM ranked WHERE ranked.id = workspaces.id);

CREATE INDEX IF NOT EXISTS idx_workspaces_sort_order ON workspaces(sort_order ASC, created_at DESC);
