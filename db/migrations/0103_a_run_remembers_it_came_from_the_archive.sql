-- A run read out of Argo's workflow archive is stored as an adopted run, since dagweave
-- never started it, and this marks the ones whose workflow is no longer on the cluster.
ALTER TABLE runs ADD COLUMN archived BOOLEAN NOT NULL DEFAULT false;
