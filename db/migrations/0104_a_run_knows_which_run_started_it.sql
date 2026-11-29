-- The run whose step started this one, for a workflow that starts other workflows.
-- Empty for a run nobody's step started. Not a foreign key: the parent can be pruned
-- or removed before its children, and the child keeps its own record.
ALTER TABLE runs ADD COLUMN parent_run_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_runs_parent ON runs (owner_id, parent_run_id) WHERE parent_run_id <> '';
