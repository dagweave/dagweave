-- Which replica is serving a connector's Commands stream, and until when. A
-- connector opens one stream and it lands on one replica, but any replica can
-- dispatch to it, and the three paths that block on a connector ack asked a
-- process-local map whether it was connected. On the replica without the stream
-- that map is empty, so a run needing an ephemeral namespace or a run identity
-- was refused with "the connector is not connected" while it was connected to
-- the other replica. Holder plus expiry, the shape the command lease in 0001
-- already uses. No IF NOT EXISTS; 0001 was the last one. See ADR 0030, ADR 0009.
ALTER TABLE connectors ADD COLUMN stream_holder TEXT;

-- Nullable and in the past both read as "nobody is holding it": a replica that
-- dies stops renewing and the lease lapses without anyone tidying up after it.
ALTER TABLE connectors ADD COLUMN stream_expires_at TIMESTAMPTZ;
