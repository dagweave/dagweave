-- Per-token API request counters. The limiter keys on user and team, keeps one
-- minute of it in process memory and counts no outcomes, so nothing today can
-- say what one token did yesterday. A row per token per hour per endpoint per
-- outcome, added to by a batched flush and swept after a month.
--
-- No foreign key to api_tokens: the flush lands after the request is over, so a
-- token deleted in between would fail a batch of unrelated counters. Orphans go
-- with the sweep. No IF NOT EXISTS either; 0001 was the last one. See ADR 0009.
CREATE TABLE api_token_usage (
    token_id     TEXT        NOT NULL,
    bucket_start TIMESTAMPTZ NOT NULL,
    endpoint     TEXT        NOT NULL,
    outcome      TEXT        NOT NULL,
    requests     BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (token_id, bucket_start, endpoint, outcome)
);

-- The sweep deletes by age across every token, which the primary key cannot serve: its leading column is the token.
CREATE INDEX idx_api_token_usage_bucket ON api_token_usage (bucket_start);
