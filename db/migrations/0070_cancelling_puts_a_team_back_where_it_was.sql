-- Cancelling put every team on 'free', which for the cohort 0059 grandfathered is
-- worse than never having paid: legacy caps nothing and Free's executions_month is
-- 0, so runs that dispatched all through a paid month stop the day the money does.
-- This is what the webhook reads instead: the plan held when the subscription was
-- taken out, written once while still NULL and never cleared, so an upgrade does
-- not overwrite it and a redelivered deletion converges. NULL, every row today,
-- reads as 'free'. It cannot smuggle a team past teams_grandfathering_closed: the
-- only writer copies teams.plan off this same row.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS plan_before_subscription TEXT;
