-- 006_schedule_approval_policy.sql: Independent per-task tool approval policy for scheduled tasks
-- Decouples unattended scheduled execution from interactive session approval mode.
ALTER TABLE scheduled_tasks ADD COLUMN approval_policy TEXT NOT NULL DEFAULT 'allow_all';
