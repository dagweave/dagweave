-- A team's Google connection. One row per team, because there is one dagweave
-- OAuth client and a team is told apart by the hd claim on the way back.
-- hd_domain is unique across every team: the login screen turns an email domain
-- into exactly one team, and two teams claiming acme.co.uk would have no answer.
-- The check makes prove-it-works-then-enforce a database invariant rather than
-- only an API rule. Nothing can set enforced while verified_at is null, so a
-- typo in the domain cannot lock a company out of its own account. ADR 0322.
CREATE TABLE IF NOT EXISTS sso_connections (
    team_id     TEXT        PRIMARY KEY REFERENCES teams(id) ON DELETE CASCADE,
    provider    TEXT        NOT NULL DEFAULT 'google',
    hd_domain   TEXT        NOT NULL,
    verified_at TIMESTAMPTZ,
    enforced    BOOLEAN     NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT sso_enforced_needs_verified CHECK (NOT enforced OR verified_at IS NOT NULL)
);

-- Lowercased, so two teams cannot claim one domain in different case.
CREATE UNIQUE INDEX IF NOT EXISTS sso_connections_domain_idx
    ON sso_connections(lower(hd_domain));

-- groups already carries source and idp_group_id; the role a mapped member gets in the team is all it lacked.
ALTER TABLE groups ADD COLUMN IF NOT EXISTS sso_role TEXT NOT NULL DEFAULT '';

-- One dagweave group per Google group per team. Manual groups keep an empty idp_group_id and are exempt.
CREATE UNIQUE INDEX IF NOT EXISTS groups_team_idp_idx
    ON groups(team_id, idp_group_id) WHERE idp_group_id <> '';
