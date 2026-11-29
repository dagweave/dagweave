-- The files attached to this run that could not ride the manifest, artifact name
-- -> the file's bytes (base64 in JSON). They go into the customer's own object
-- store at dispatch and the workflow reads the key, so the bytes sit here only
-- until then: the cluster and namespace that decide where they land are settled
-- when the run goes out, not when it is accepted, so a queued run has nowhere to
-- put them yet. Its own column rather than input_artifacts, whose values are the
-- file's text and cannot hold a byte that is not valid UTF-8. NULL is a run whose
-- files rode the manifest. docs/adr/0111-a-file-too-big-for-the-manifest.md.
ALTER TABLE runs ADD COLUMN upload_artifacts JSONB;
