-- Spent signed-webhook nonces, moved out of one process's memory into the one
-- place two app instances can both read. A map behind a mutex meant a replay
-- landing on the other instance met an empty set and fired the workflow twice,
-- so the guard was not loose across the pair, it was absent. A row is written
-- only after the delivery's HMAC verifies, which is what keeps a table nobody
-- sweeps by key safe: no stranger can mint one. Bounded by the 300s signing
-- window and swept on the run reaper's tick, the way spent connector jtis are.
-- No IF NOT EXISTS; 0001 was the last one. See ADR 0021, ADR 0009.
CREATE TABLE webhook_nonces (
    -- The trigger id and the canonical lowercase hex of the signature, newline-joined.
    nonce     TEXT        PRIMARY KEY,
    -- The instant the signature's own timestamp falls out of the window, after which nothing can present it again.
    not_after TIMESTAMPTZ NOT NULL
);

-- Prune hot path: rows whose signature is too stale to be accepted anyway.
CREATE INDEX idx_webhook_nonces_not_after ON webhook_nonces (not_after);
