-- A workflow can track one file on one branch of a repo, and a run records the
-- commit it went out at. docs/adr/0342-a-workflowtemplate-that-lives-in-git.md
CREATE TABLE IF NOT EXISTS git_links (
    workflow_id  TEXT        PRIMARY KEY REFERENCES workflows (id) ON DELETE CASCADE,
    owner_id     TEXT        NOT NULL,
    repo         TEXT        NOT NULL,
    ref          TEXT        NOT NULL,
    path         TEXT        NOT NULL,
    commit_sha   TEXT        NOT NULL DEFAULT '',
    content_hash TEXT        NOT NULL DEFAULT '',
    name         TEXT        NOT NULL DEFAULT '',
    kind         TEXT        NOT NULL DEFAULT '',
    state        TEXT        NOT NULL DEFAULT 'ok',
    error        TEXT        NOT NULL DEFAULT '',
    synced_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One file is linked once per team. GitHub treats repo names case-insensitively.
CREATE UNIQUE INDEX IF NOT EXISTS git_links_one_per_file
    ON git_links (owner_id, lower(repo), ref, path);

ALTER TABLE runs ADD COLUMN IF NOT EXISTS git_source JSONB;
