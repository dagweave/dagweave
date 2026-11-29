-- An owner can put somebody in a group before they have an account. The row waits
-- on the invite and becomes a group_members row in the transaction that accepts
-- it. Revoking the invite or dropping the group drops the row with it, and an
-- expired invite can never be accepted, so its rows never land anywhere.
CREATE TABLE IF NOT EXISTS team_invite_groups (
    invite_id  TEXT        NOT NULL REFERENCES team_invites(id) ON DELETE CASCADE,
    group_id   TEXT        NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (invite_id, group_id)
);

CREATE INDEX IF NOT EXISTS team_invite_groups_group_idx ON team_invite_groups(group_id);

-- The link in the email is a second token. The owner is handed the first, so only
-- this one proves the person holding it reads the invited mailbox. NULL on every
-- invite written before it existed, which then has only the owner's link.
ALTER TABLE team_invites ADD COLUMN IF NOT EXISTS mail_token_hash TEXT UNIQUE;
