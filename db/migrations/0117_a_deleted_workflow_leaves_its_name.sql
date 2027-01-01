-- Runs outlive the workflow they ran, so a deleted workflow keeps its name for them.
CREATE TABLE deleted_workflows (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL,
    name       TEXT NOT NULL,
    deleted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_deleted_workflows_owner ON deleted_workflows (owner_id);
