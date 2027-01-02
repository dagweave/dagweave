-- The cookies whose sessions a sign-on requirement ended, so the sign-in page can say why.
-- Rows older than a session can live are removed as new ones are written.
CREATE TABLE ended_sessions (
    token_hash   TEXT PRIMARY KEY,
    provider     TEXT NOT NULL,
    organisation BOOLEAN NOT NULL,
    ended_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
