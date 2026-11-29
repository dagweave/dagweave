-- Which team a GitHub App installation belongs to. There was no answer before this
-- table, so the webhook receiver matched a delivery to a trigger on git_repo alone
-- and any tenant could bind a trigger to any repo the App could reach. The key is
-- GitHub's own installation id: an installation belongs to exactly one team and the
-- first claim wins. No row means unclaimed, and an unclaimed installation grants
-- nobody anything, so github triggers created before this stop firing until somebody
-- claims the installation they belong to. No IF NOT EXISTS; 0001 was the last one.
-- See docs/adr/0015-binding-a-github-installation-to-a-team.md and ADR 0009.
CREATE TABLE github_installations (
    installation_id BIGINT      PRIMARY KEY,
    owner_id        TEXT        NOT NULL,
    -- The account the App is installed on, which is the owner segment of every repo that installation reaches.
    account_login   TEXT        NOT NULL,
    claimed_by      TEXT        NOT NULL,
    claimed_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The trigger-create path lists one team's installations; neither read is by the key.
CREATE INDEX idx_github_installations_owner ON github_installations (owner_id);
-- The authz owner resolver maps a repo's owner segment back to a team, and GitHub logins are case-insensitive.
CREATE INDEX idx_github_installations_account ON github_installations (lower(account_login));
