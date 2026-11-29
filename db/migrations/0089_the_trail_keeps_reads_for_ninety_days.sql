-- Successful reads now go in the trail, one row each, and a CI token polling once
-- a second writes 86,400 of them a day. 0064 made every row permanent, which is
-- right for a change and wrong at that rate, so a read row may now be deleted once
-- it is 90 days old. Nothing else can be: the check is here rather than in Go so
-- a handler cannot widen it. store.AuditReadRetention is the same 90 days.
-- No IF NOT EXISTS, per ADR 0009. See docs/adr/0340-every-read-in-the-trail.md.

ALTER TABLE audit_events ADD COLUMN is_read BOOLEAN NOT NULL DEFAULT false;

CREATE OR REPLACE FUNCTION audit_events_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- Nested, because OLD is null under the statement-level TRUNCATE trigger.
    IF TG_OP = 'DELETE' THEN
        IF OLD.is_read AND OLD.occurred_at < now() - interval '90 days' THEN
            RETURN OLD;
        END IF;
    END IF;
    RAISE EXCEPTION 'audit_events is append-only: % refused', TG_OP;
END
$$;

-- The page with reads hidden, which idx_audit_owner would reach only by walking past every read.
CREATE INDEX idx_audit_owner_changes ON audit_events (owner_id, occurred_at DESC) WHERE NOT is_read;

-- The action filter, and the walk ListAuditActions takes one distinct action at a time.
CREATE INDEX idx_audit_owner_action ON audit_events (owner_id, action, occurred_at DESC);

-- The sweep, which reads across every owner by age.
CREATE INDEX idx_audit_reads_age ON audit_events (occurred_at) WHERE is_read;
