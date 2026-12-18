-- A fingerprint of the workflow as it was when the run was queued, so release can
-- tell that someone edited it while the run waited. Empty for a run that never
-- queued and for one already queued when this arrived, which release refuses.
ALTER TABLE runs ADD COLUMN start_fingerprint TEXT NOT NULL DEFAULT '';
