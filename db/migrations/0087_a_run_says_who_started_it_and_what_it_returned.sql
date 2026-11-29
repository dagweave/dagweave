-- Who or what started a run, the caller's own annotations for it, and the output
-- parameters its workflow returned. The first two are written at dispatch and
-- stamped onto the Workflow when the run goes out; outputs arrive from the
-- connector. All three are NULL on every run written before this.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS triggered_by JSONB;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS annotations JSONB;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS outputs JSONB;
