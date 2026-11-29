-- 0001_baseline.sql calls audit_events immutable by construction, and the
-- construction was Go: store.AuditStore exposes append and list and nothing else,
-- so the table was append-only because nobody had yet written a handler that was
-- not. Nothing in the database agreed. A REVOKE was the cheaper answer and does
-- nothing here, because compose.yaml connects as the role POSTGRES_USER creates,
-- which is a superuser, and a superuser bypasses every privilege check: measured
-- on postgres:18, an UPDATE after REVOKE UPDATE reported UPDATE 1. See
-- docs/adr/0162-none-of-them-is-a-missing-trail.md and ADR 0009.

CREATE OR REPLACE FUNCTION audit_events_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_events is append-only: % refused', TG_OP;
END
$$;

CREATE OR REPLACE TRIGGER audit_events_no_rewrite
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION audit_events_append_only();

-- Its own statement-level trigger, because TRUNCATE empties the table without firing a row trigger once.
CREATE OR REPLACE TRIGGER audit_events_no_truncate
    BEFORE TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION audit_events_append_only();

-- ALWAYS, not the default: an ordinary trigger is skipped while session_replication_role is replica, which is one SET away for the superuser above.
ALTER TABLE audit_events ENABLE ALWAYS TRIGGER audit_events_no_rewrite;
ALTER TABLE audit_events ENABLE ALWAYS TRIGGER audit_events_no_truncate;
