-- teams.plan has said 'free' for every account on the box since 0001, and not one
-- of those rows was a choice: the column defaults to it, SeedTeams stamps it at
-- every boot, and nothing has ever enforced it, so what these teams have actually
-- had is everything. Turn ENTITLEMENTS_ENABLED on against that and the Free
-- tier's own numbers land on the whole user base at once — QuotaExecutionsMonth
-- is 0, so no run dispatches again until somebody pays. DEFAULT_PLAN cannot
-- rescue them either: planFor consults it only for a blank plan name or one the
-- catalog cannot resolve, and 'free' is neither. See ADR 0110, ADR 0108, ADR 0009.

-- The users with no personal team yet. SeedTeams backfills at boot only, so
-- everyone who signed up since the last restart is still waiting for a row and
-- the UPDATE below cannot see them; left alone they would be minted on 'free' at
-- the next boot and be the one cohort the flip still breaks. Migrate runs before
-- SeedTeams in the same boot, so these land first and its ON CONFLICT DO NOTHING
-- leaves them standing. created_at is the user's: a personal team is exactly as
-- old as the person, and it has to sit behind the cutoff below to survive it.
INSERT INTO teams (id, name, plan, personal, created_at)
SELECT id, email, 'legacy', true, created_at
  FROM users
 WHERE created_at < TIMESTAMPTZ '2026-08-11 00:00:00+00'
    ON CONFLICT (id) DO NOTHING;

-- Only 'free' moves. Any other name in this column was written deliberately, by
-- the Stripe webhook against a subscription somebody is paying for, and enforcing
-- what they bought is the point of turning the engine on.
UPDATE teams
   SET plan = 'legacy'
 WHERE plan = 'free'
   AND created_at < TIMESTAMPTZ '2026-08-11 00:00:00+00';

-- The cutoff, kept by the database rather than by whoever reads this file next.
-- Grandfathering is a one-off for the teams that were already here; a signup
-- tomorrow is a Free team and has to be enforceable as one. The hazard is not
-- this migration, which runs once, but SeedTeams handing DEFAULT_PLAN to
-- BackfillPersonalTeams at every boot: point DEFAULT_PLAN at 'legacy' and every
-- future personal team would be minted on the widest tier we have, for nothing,
-- silently, forever. This makes that insert fail instead of succeed. It can never
-- refuse a real sale, because 'legacy' has no Stripe price and no checkout path
-- can ask for it.
ALTER TABLE teams ADD CONSTRAINT teams_grandfathering_closed
    CHECK (plan <> 'legacy' OR created_at < TIMESTAMPTZ '2026-08-11 00:00:00+00');
