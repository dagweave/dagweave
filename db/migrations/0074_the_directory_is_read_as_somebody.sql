-- Two columns the group sync needs. admin_subject is the address in the
-- customer's domain that a service account impersonates, because domain-wide
-- delegation reads a directory as somebody rather than as itself. It has no
-- sensible default, so a blank one means the sync is not configured and does not
-- run. sessions.groups_checked_at is when that session last had its membership
-- reconciled, mirroring last_seen_at: a stale one costs one Admin SDK call on the
-- next request, and a fresh one costs nothing. ADR 0322.
ALTER TABLE sso_connections ADD COLUMN IF NOT EXISTS admin_subject TEXT NOT NULL DEFAULT '';

-- Null on every existing session, so the first request after this rechecks and then settles.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS groups_checked_at TIMESTAMPTZ;
