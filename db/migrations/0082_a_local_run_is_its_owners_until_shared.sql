-- A run on somebody's own machine is theirs alone until they share it with the team.
-- local_owner_user_id is copied off the connector when the run is written, so the
-- run stays private after the machine is revoked and its connector row is gone.
-- Empty on every run that went to a team's cluster.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS local_owner_user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS shared_at TIMESTAMPTZ;

UPDATE runs SET local_owner_user_id = c.owner_user_id
  FROM connectors c
 WHERE runs.connector_id = c.id AND c.kind = 'local' AND runs.local_owner_user_id = '';
