-- Artifact bytes come off their own registrable domain, so the browser sends no
-- session cookie with them and the URL has to carry its own authority. A row per
-- capability: 256 bits of randomness stored as its SHA-256, exactly what sessions
-- and connector enrollment tokens do, so a copy of this table is not a set of
-- working URLs. Bucket and key rather than the artifact's name, because a name is
-- only unique within the node that declared it. Minutes, not an hour: a URL leaks
-- through history and logs. Swept on the run reaper's tick like webhook_nonces.
-- See ADR 0098 for the object columns, ADR 0010 for the origin, and ADR 0009.
CREATE TABLE artifact_tokens (
    -- The hex SHA-256 of the token in the URL. The token itself is never stored.
    token_hash TEXT        PRIMARY KEY,
    -- The tenant whose run this is: the redeeming request has no session to scope its read by.
    owner_id   TEXT        NOT NULL,
    -- Gone with the run, since a capability naming a row nobody can load is only a stale answer waiting to be given.
    run_id     TEXT        NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    -- The one object this token opens, spelled the way ArtifactRef spells it.
    s3_bucket  TEXT        NOT NULL,
    s3_key     TEXT        NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The prune's hot path: everything already too old to open anything.
CREATE INDEX idx_artifact_tokens_expires_at ON artifact_tokens (expires_at);
