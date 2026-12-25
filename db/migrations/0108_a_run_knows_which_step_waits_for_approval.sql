-- The Suspend steps a live run is paused at, joined by ", ", so the run list can show which runs
-- need an approval without decoding nodes per row. Kept up to date by every status report.
ALTER TABLE runs ADD COLUMN awaiting_step TEXT NOT NULL DEFAULT '';

-- A suspend sends no further node update, so a run already paused would read as running until
-- it finished. Backfill from nodes the way the app derives it.
UPDATE runs r SET awaiting_step = w.names
FROM (
  SELECT id, string_agg(coalesce(nullif(n->>'name', ''), n->>'id'), ', ') AS names
  FROM runs, jsonb_array_elements(CASE WHEN jsonb_typeof(nodes) = 'array' THEN nodes ELSE '[]'::jsonb END) AS n
  WHERE upper(phase) IN ('RUNNING', 'PENDING') AND n->>'type' = 'Suspend' AND upper(n->>'phase') = 'RUNNING'
  GROUP BY id
) w
WHERE r.id = w.id;
