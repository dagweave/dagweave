-- The session named by the goodbye that stored a connector as disconnected. A beat
-- from that session arriving later was sent before the goodbye and is ignored.
-- Empty matches nothing. docs/adr/0327-a-machine-that-says-goodbye.md.
ALTER TABLE connectors ADD COLUMN goodbye_session TEXT NOT NULL DEFAULT '';
