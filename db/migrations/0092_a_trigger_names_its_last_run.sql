-- The triggers list opens each trigger's newest run, so that lookup gets an index of
-- its own rather than a walk of the team's whole run history.
CREATE INDEX idx_runs_trigger_newest
    ON runs (trigger_id, created_at DESC)
    WHERE trigger_id <> '';
