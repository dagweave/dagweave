-- Off for every team until somebody ticks it.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS notify_on_approval BOOLEAN NOT NULL DEFAULT false;

-- The Suspend steps of a run that have been seen waiting, by node id, so a step alerts once
-- however often the run is reported, overturned or retried.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS approval_alerted TEXT[] NOT NULL DEFAULT '{}';
