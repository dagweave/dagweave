-- An organisation can hold one single sign-on connection for all of its teams,
-- with the settings a team's own has. While it is enforced it replaces the
-- connections of the teams, which keep their rows and use them again afterwards.
-- No existing row changes, so an upgrade changes nobody's sign-in.
CREATE TABLE organisation_sso_connections (
    organisation_id    TEXT        PRIMARY KEY REFERENCES organisations(id) ON DELETE CASCADE,
    provider           TEXT        NOT NULL DEFAULT 'google',
    hd_domain          TEXT        NOT NULL,
    admin_subject      TEXT        NOT NULL DEFAULT '',
    verified_at        TIMESTAMPTZ,
    enforced           BOOLEAN     NOT NULL DEFAULT false,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    test_groups        TEXT[]      NOT NULL DEFAULT '{}',
    sign_in_limit_days INTEGER     NOT NULL DEFAULT 7 CHECK (sign_in_limit_days BETWEEN 0 AND 30),
    CONSTRAINT organisation_sso_enforced_needs_verified CHECK (NOT enforced OR verified_at IS NOT NULL)
);

-- One organisation per domain. A team may hold the same one, which the store checks when either is saved.
CREATE UNIQUE INDEX organisation_sso_connections_domain_idx ON organisation_sso_connections (lower(hd_domain));

-- Null is a mapping the team made for its own connection; otherwise it is for that organisation's.
ALTER TABLE groups ADD COLUMN organisation_id TEXT REFERENCES organisations(id) ON DELETE CASCADE;

-- A team can map one provider group once for itself and once for each organisation.
DROP INDEX groups_team_idp_idx;
CREATE UNIQUE INDEX groups_team_idp_idx
    ON groups (team_id, idp_group_id, COALESCE(organisation_id, '')) WHERE idp_group_id <> '';
