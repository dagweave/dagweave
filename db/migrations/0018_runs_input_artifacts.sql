-- The files a person attached when they started this run, artifact name -> the
-- file's text, merged into the submitted Workflow's spec.arguments.artifacts as
-- Argo raw artifacts. docs/adr/0039-a-file-that-rides-the-manifest.md is why.
-- Its own column rather than a corner of params: the two have different limits,
-- and a parameter is echoed back on the run view and in the audit detail where
-- an uploaded file is not. A queued run merges this when it is released and a
-- re-run replays it, so it has to outlive the request the way params does. NULL
-- is a run that carried no upload. No IF NOT EXISTS; see ADR 0009.
ALTER TABLE runs ADD COLUMN input_artifacts JSONB;
