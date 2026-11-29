-- When a machine was first seen connecting from a team whose plan no longer
-- connects Dagweave Local. It keeps working for 14 days from then, so a beta
-- machine is told before it is refused rather than refused out of the blue.
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS local_grace_from TIMESTAMPTZ;
