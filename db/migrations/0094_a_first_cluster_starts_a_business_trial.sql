-- When the team's one Business trial ends. Connecting its first cluster writes it
-- seven days out, and teams.plan never changes: the entitlements engine reads the
-- team as Business until this passes. Paying for Production or Business sets it to
-- the moment of payment, which ends a running trial and spends one never taken.
-- NULL is a team that can still have one.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS business_trial_ends_at TIMESTAMPTZ;

-- A team that has already connected a cluster, or is on Production or Business, or
-- was ever moved to either by Stripe, has had its first connect or paid.
UPDATE teams SET business_trial_ends_at = now()
WHERE business_trial_ends_at IS NULL
  AND (plan IN ('pro', 'business')
       OR EXISTS (SELECT 1 FROM connectors c
                  WHERE c.owner_id = teams.id AND c.kind = 'cluster' AND c.enrolled)
       OR EXISTS (SELECT 1 FROM audit_events a
                  WHERE a.owner_id = teams.id AND a.action = 'billing.plan.changed'
                    AND a.details ->> 'plan' IN ('pro', 'business')));
