-- When this connector last had a message refused for exceeding the channel's
-- read limit. connect-go compares the declared length and discards the body, so
-- nothing is unmarshalled and the refused message carries no command id. This is
-- the only trace it leaves, and a request that waits out its timeout reads it
-- rather than asking the user whether the connector is connected.
-- On connectors for 0011's reason: same identity, same lifetime, nothing to
-- sweep. Nothing clears it either; a reader compares it against how long it just
-- waited, so an old refusal is already out of range. See ADR 0049, ADR 0040.
ALTER TABLE connectors ADD COLUMN oversized_report_at TIMESTAMPTZ;
