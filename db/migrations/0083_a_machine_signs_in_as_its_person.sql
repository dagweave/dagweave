-- Which provider issued a session, so a team that signs in with Google can tell a
-- Google session from the password one its owner kept when enforcement went on.
-- Blank is a password, a link or a passkey.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS sign_in_provider TEXT NOT NULL DEFAULT '';

-- One dagweave login in flight, in the shape of RFC 8628. The device code is the
-- CLI's secret and is kept as its SHA-256. The user code is what a person types.
CREATE TABLE IF NOT EXISTS device_authorizations (
    device_code_hash TEXT        PRIMARY KEY,
    user_code        TEXT        NOT NULL UNIQUE,
    machine_name     TEXT        NOT NULL,
    status           TEXT        NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'approved', 'denied', 'no_account', 'spent')),
    user_id          TEXT        NOT NULL DEFAULT '',
    team_id          TEXT        NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at       TIMESTAMPTZ NOT NULL
);
