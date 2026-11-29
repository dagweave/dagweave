-- A connector is either a team's cluster or one person's machine running Dagweave
-- Local. A machine belongs to the user who signed it in, and only they may send it
-- runs; a cluster belongs to the team and owner_user_id stays empty.
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'cluster'
    CHECK (kind IN ('cluster', 'local'));
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS owner_user_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS connectors_owner_user_idx ON connectors(owner_user_id) WHERE kind = 'local';
