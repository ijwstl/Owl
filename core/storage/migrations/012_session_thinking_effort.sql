-- 012_session_thinking_effort.sql
-- Persist per-session thinking effort override (e.g. "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", or "" to inherit model default).

ALTER TABLE sessions ADD COLUMN thinking_effort TEXT NOT NULL DEFAULT '';
