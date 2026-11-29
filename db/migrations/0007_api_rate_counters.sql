-- The /api/v1 budget's counter, moved out of one process's memory into the one
-- place two app instances can both read. A map behind a mutex gave each instance
-- its own budget, so a customer on a 1200/minute plan got 1200 from each one
-- behind the load balancer. Both key shapes, "team:<id>" and "user:<id>", name an
-- identity the request already authenticated, which the login email and the
-- webhook trigger id do not, and which is why those two stayed in memory. Rows
-- track users rather than traffic, so there is no sweep. No IF NOT EXISTS; 0001
-- was the last one. See docs/adr/0019-the-limits-two-instances-share.md, ADR 0009.
CREATE TABLE api_rate_counters (
    bucket_key   TEXT        PRIMARY KEY,
    -- A charge arriving a whole window or later resets both columns at once.
    window_start TIMESTAMPTZ NOT NULL,
    -- Counts refused requests too: an unconditional increment keeps this one statement.
    requests     BIGINT      NOT NULL
);
