-- What an sns or s3 trigger last heard from SNS and what came of it, so its row can say why
-- nothing ran. Empty for every trigger until a signed message arrives.
ALTER TABLE triggers
    ADD COLUMN last_event_at      TIMESTAMPTZ,
    ADD COLUMN last_event_outcome TEXT NOT NULL DEFAULT '',
    ADD COLUMN last_event_detail  TEXT NOT NULL DEFAULT '';
