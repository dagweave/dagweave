-- A dwk_ token used to be a person's, so it broke when they left and every run it
-- started read as theirs. A team token belongs to the team: user_id is NULL, the
-- kind says so, and created_by keeps who made it without a foreign key, so the
-- token outlives the account. A github token is the same row minted by an OIDC
-- exchange, named after the job and dead fifteen minutes later.
ALTER TABLE api_tokens ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS kind       TEXT NOT NULL DEFAULT 'personal';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS created_by TEXT NOT NULL DEFAULT '';

ALTER TABLE api_tokens DROP CONSTRAINT IF EXISTS api_tokens_kind_owner;
ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_kind_owner CHECK (
    (kind = 'personal' AND user_id IS NOT NULL)
 OR (kind IN ('team', 'github') AND user_id IS NULL AND team_id <> '')
);

CREATE INDEX IF NOT EXISTS idx_api_tokens_team_kind ON api_tokens(team_id, kind);

-- Which GitHub Actions jobs may swap their OIDC ID token for a github token on
-- this team. repository is matched exactly; ref and environment narrow it when set.
CREATE TABLE IF NOT EXISTS github_trust_rules (
    id          TEXT        PRIMARY KEY,
    team_id     TEXT        NOT NULL,
    repository  TEXT        NOT NULL,
    ref         TEXT        NOT NULL DEFAULT '',
    environment TEXT        NOT NULL DEFAULT '',
    scopes      TEXT[]      NOT NULL DEFAULT '{}',
    created_by  TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_github_trust_rules_team ON github_trust_rules(team_id);
