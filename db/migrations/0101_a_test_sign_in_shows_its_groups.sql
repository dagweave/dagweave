-- The group claim the last verification sign-in carried, so an admin setting up
-- OpenID Connect sees the exact strings a mapping has to match before anybody is
-- synced by it. Google sends no groups on a token and leaves this empty. ADR 0359.
ALTER TABLE sso_connections ADD COLUMN IF NOT EXISTS test_groups TEXT[] NOT NULL DEFAULT '{}';
