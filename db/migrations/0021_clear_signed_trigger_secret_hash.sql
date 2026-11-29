-- A webhook trigger signed after it was created kept the hash of the bearer
-- secret it had before. Nothing reads it while signing_key is set, which is not
-- the same as it being gone: one edit to the branch in webhookHandler turns it
-- back into a credential its owner last saw in a curl example. The code stopped
-- writing this state in the same commit; these are the rows that already have
-- it. One-way on purpose, because recovering the old secret is the outcome being
-- prevented. updated_at is left alone: nobody edited these triggers, and moving
-- the stamp would put a fake edit in the triggers list. See ADR 0043, ADR 0009.
UPDATE triggers SET secret_hash = '' WHERE signing_key <> '' AND secret_hash <> '';
