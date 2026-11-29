-- Logs are kept by size now: for the retention a team picks, or until its storage
-- is full, oldest first. log_retention_hours is the team's pick, and NULL means
-- the default of a year, which is never written into the column. The extra
-- storage is what the team bought past its plan, a copy of the quantity on its
-- Stripe storage subscription. docs/adr/0344-logs-are-kept-by-size.md.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS log_retention_hours INT
    CHECK (log_retention_hours > 0);
ALTER TABLE teams ADD COLUMN IF NOT EXISTS log_storage_extra_gb INT NOT NULL DEFAULT 0
    CHECK (log_storage_extra_gb >= 0);

-- A retention staff set by override becomes the team's own setting, so the team
-- can see it and change it. The override goes, or it would stay a ceiling the
-- team could not pick past. A team that already has a setting keeps it.
UPDATE teams
SET log_retention_hours = LEAST((quota_overrides ->> 'log_retention_hours')::int, 87600),
    quota_overrides = NULLIF(quota_overrides - 'log_retention_hours', '{}'::jsonb)
WHERE log_retention_hours IS NULL
  AND (quota_overrides ->> 'log_retention_hours')::int > 0;
