-- How far a team's Business trial notices have got: 1 once the reminder two days
-- out is claimed, 2 the one on the last day, 3 the end. The api claims each with
-- one UPDATE ... RETURNING, so every replica can sweep and each still goes once.
-- Extending a trial puts it back to 0.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS business_trial_notice SMALLINT NOT NULL DEFAULT 0;

-- A trial that has already ended, or was spent by paying, needs neither a reminder
-- nor a row saying it ended.
UPDATE teams SET business_trial_notice = 3 WHERE business_trial_ends_at <= now();
