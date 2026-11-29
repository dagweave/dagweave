-- A cron trigger can skip a firing, or stop the last run first, while its last run is still going.
-- firing_until is a lease on the trigger. The window claim and the run row are two writes, so without
-- it a second app box could claim the next window, look for the last run and not find it yet.
-- Existing triggers keep Allow, which is what they always did. No IF NOT EXISTS, per ADR 0009.
ALTER TABLE triggers ADD COLUMN concurrency_policy TEXT NOT NULL DEFAULT 'Allow'
    CHECK (concurrency_policy IN ('Allow', 'Forbid', 'Replace'));
ALTER TABLE triggers ADD COLUMN firing_until TIMESTAMPTZ;

CREATE INDEX idx_runs_live_trigger
    ON runs (trigger_id)
    WHERE trigger_id <> '' AND upper(phase) NOT IN ('SUCCEEDED', 'FAILED', 'ERROR');
