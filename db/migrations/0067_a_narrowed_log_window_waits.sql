-- Log retention is per-tenant and the writer regenerates it every minute, so a
-- team whose window narrowed lost the difference within the minute, applied to
-- logs already written and already paid for, with nothing sent to anybody first.
-- This column is until when that team is left out of the per-tenant file entirely,
-- which is the writer's existing decline path: no entry means the deployment's
-- global window, and over-retention costs disk where the other direction costs a
-- customer their history. NULL, the usual state, means cut at the window the team
-- holds. See docs/adr/0224-the-allowance-that-outlived-its-month.md.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS log_retention_hold_until TIMESTAMPTZ;
