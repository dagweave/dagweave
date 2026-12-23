-- When the workflow row was last written. NULL for a row that predates this
-- column: no default and no backfill, so the API omits the key rather than guess.
ALTER TABLE workflows ADD COLUMN updated_at TIMESTAMPTZ;
