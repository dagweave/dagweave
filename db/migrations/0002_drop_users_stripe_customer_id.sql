-- Retired in 80e.7: billing is a team property (teams.stripe_customer_id) and
-- nothing in this repo has read or written the users column since. Until now
-- there was no ordered step to drop it in. Re-running this fails, which is the
-- difference between a migration and the IF NOT EXISTS files it replaces.
ALTER TABLE users DROP COLUMN stripe_customer_id;
