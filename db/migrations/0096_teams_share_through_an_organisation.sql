-- An organisation is a named set of teams, and a team is in at most one, which
-- teams.organisation_id holds. Its admins invite teams, and a team joins when its
-- owner accepts. Listings at the organisation visibility reach every member of
-- every team in it. docs/adr/0346-teams-share-through-an-organisation.md
CREATE TABLE IF NOT EXISTS organisations (
    id         TEXT        PRIMARY KEY,
    name       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS organisation_admins (
    organisation_id TEXT NOT NULL REFERENCES organisations(id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (organisation_id, user_id)
);

ALTER TABLE teams ADD COLUMN IF NOT EXISTS organisation_id TEXT REFERENCES organisations(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_teams_organisation ON teams (organisation_id) WHERE organisation_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS organisation_invites (
    organisation_id TEXT        NOT NULL REFERENCES organisations(id) ON DELETE CASCADE,
    team_id         TEXT        NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (organisation_id, team_id)
);
CREATE INDEX IF NOT EXISTS idx_organisation_invites_team ON organisation_invites (team_id);
