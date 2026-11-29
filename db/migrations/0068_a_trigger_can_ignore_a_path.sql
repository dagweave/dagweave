-- A github trigger could match a repo, a branch and an event and nothing else, so
-- a push that touched only docs/ ran every gate a code push runs. The filter is a
-- typed column beside git_repo/git_branch/git_event rather than a key in config,
-- which the store reads as map[string]string and cannot hold a list of globs in.
-- The shape is {"include":[...],"exclude":[...]}; NULL, which is every row today,
-- means no filter and matches every push. Only a push trigger may carry one: a
-- pull_request delivery names no files, so a filter there would never fire.
-- See docs/adr/0233-a-push-that-touched-only-docs.md.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS git_paths JSONB;
