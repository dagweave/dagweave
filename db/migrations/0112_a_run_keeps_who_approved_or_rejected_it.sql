-- Who approved or rejected a run, so the run page and list can say so without the audit trail.
ALTER TABLE runs ADD COLUMN decisions JSONB;

-- Approvals made so far are only in the audit trail. A request through an untrusted proxy or
-- an impersonation nests the details one level down each.
UPDATE runs r SET decisions = a.list
FROM (
  SELECT object_id, owner_id,
         jsonb_agg(jsonb_build_object('kind', 'approved', 'by', actor_email, 'at', occurred_at, 'steps', steps)
                   ORDER BY occurred_at) AS list
  FROM (
    SELECT object_id, owner_id, actor_email, occurred_at,
           coalesce(details->>'steps', details->'details'->>'steps', details->'details'->'details'->>'steps') AS steps
    FROM audit_events
    WHERE action = 'run.resume' AND outcome = 'success' AND object_type = 'run'
  ) e
  WHERE steps <> ''
  GROUP BY object_id, owner_id
) a
WHERE r.id = a.object_id AND r.owner_id = a.owner_id;
