-- Argo reports neither a person's stop nor a workflow-level suspend, so the run keeps both.
ALTER TABLE runs ADD COLUMN stopped_by TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN suspended BOOLEAN NOT NULL DEFAULT false;
-- A retried step keeps its node id, so its earlier starts are kept here for its log.
ALTER TABLE runs ADD COLUMN node_starts JSONB;
