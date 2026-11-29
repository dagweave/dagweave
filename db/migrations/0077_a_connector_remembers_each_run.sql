-- The runs heart-beating as a connector, by session: when each last beat and
-- whether it said goodbye. A goodbye only marks the connector disconnected when no
-- other run is on record without one. It replaces goodbye_session, which stays
-- because the build before this one still writes it.
-- docs/adr/0327-a-machine-that-says-goodbye.md.
ALTER TABLE connectors ADD COLUMN heartbeat_sessions JSONB NOT NULL DEFAULT '{}';
