-- Every users row on the live box reads 0001-01-01, and the admin dashboard's
-- signups-over-time chart is one bar in year 1 holding all of them.
--
-- The column has DEFAULT now() and always has. It never applied, because
-- auth/postgres.go names created_at in the INSERT and passes u.CreatedAt, and no
-- caller ever set it: signup, the GitHub OAuth path and the admin seed all build
-- a User without it, so Go's zero time was written over the default every time.
-- The stores stamp it now, which fixes every row from here on.
--
-- This is the rows already written. The audit trail knows when they acted, so it
-- dates them: an auth.signup row where one exists, and otherwise the earliest
-- event of any kind, which is a lower bound rather than a guess. A user with no
-- audit evidence at all keeps 0001-01-01, because inventing a date for them would
-- be the same mistake in the other direction.

UPDATE users u
SET created_at = COALESCE(
      (SELECT min(a.occurred_at) FROM audit_events a
        WHERE a.actor_user_id = u.id AND a.action = 'auth.signup'),
      (SELECT min(a.occurred_at) FROM audit_events a
        WHERE a.actor_user_id = u.id))
WHERE u.created_at = TIMESTAMPTZ '0001-01-01 00:00:00+00'
  AND EXISTS (SELECT 1 FROM audit_events a WHERE a.actor_user_id = u.id);
