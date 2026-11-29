-- A link keeps the last pull request a push opened and the file version it was opened against.
-- The banner says it's open until the file changes. No IF NOT EXISTS, per ADR 0009.
ALTER TABLE git_links ADD COLUMN pr_url TEXT NOT NULL DEFAULT '';
ALTER TABLE git_links ADD COLUMN pr_content_hash TEXT NOT NULL DEFAULT '';
