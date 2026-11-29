-- Every row here names a person by email, and a call on an API token names the
-- person who minted it, so an assistant and that same person clicking wrote rows
-- nothing could tell apart. These columns are the difference: how the caller
-- authenticated, and which token when it was one. The name sits beside the id
-- rather than being joined at read time, because a row should say what the token
-- was called when it acted and a revoked token still has to render. Defaulted
-- rather than bare NOT NULL per ADR 0009 section 6, so the rows already here keep
-- the empty string and gain no claim by backfill. See ADR 0273.

ALTER TABLE audit_events ADD COLUMN IF NOT EXISTS actor_credential TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN IF NOT EXISTS actor_token_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN IF NOT EXISTS actor_token_name TEXT NOT NULL DEFAULT '';
