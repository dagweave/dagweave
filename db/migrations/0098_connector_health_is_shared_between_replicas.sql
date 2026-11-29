-- Connector health counters used to live in each API process, so with two replicas
-- every read saw only the streams that replica held. They are rows now: a stream
-- is written when it opens and again when it ends, call counts are folded in as
-- per-minute deltas every few seconds, and a replica re-stamps renewed_at on its
-- open streams in the same flush so a replica that dies stops counting as holding
-- one. The mail watcher claims each alert with one INSERT ... ON CONFLICT, the shape
-- 0097 gave the trial reminders. See ADR 0348.

-- One row per connector: when it was first seen and the counts that never expire.
CREATE TABLE connector_health (
    connector_id  TEXT PRIMARY KEY,
    first_seen_at TIMESTAMPTZ NOT NULL,
    opens_total   BIGINT NOT NULL DEFAULT 0,
    ended_by      JSONB NOT NULL DEFAULT '{}',
    short_runs    INT NOT NULL DEFAULT 0
);

-- One row per Commands stream, kept for an hour after it ends.
CREATE TABLE connector_streams (
    id           BIGSERIAL PRIMARY KEY,
    connector_id TEXT NOT NULL,
    holder       TEXT NOT NULL,
    opened_at    TIMESTAMPTZ NOT NULL,
    renewed_at   TIMESTAMPTZ NOT NULL,
    ended_at     TIMESTAMPTZ,
    end_reason   TEXT
);
CREATE INDEX connector_streams_connector_idx ON connector_streams (connector_id, opened_at DESC);

-- Calls a connector made in each minute, ReportStatus apart from the rest.
CREATE TABLE connector_call_minutes (
    connector_id TEXT NOT NULL,
    minute       BIGINT NOT NULL,
    idle         INT NOT NULL DEFAULT 0,
    status       INT NOT NULL DEFAULT 0,
    PRIMARY KEY (connector_id, minute)
);

-- When each alert was last claimed for mailing.
CREATE TABLE connector_alerts (
    connector_id TEXT NOT NULL,
    problem      TEXT NOT NULL,
    sent_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (connector_id, problem)
);
