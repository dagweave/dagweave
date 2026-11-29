-- The trace Argo put the workflow's own span in, so a trace link can open that
-- trace rather than a search for it. Empty until the connector reports it.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS trace_id text NOT NULL DEFAULT '';
