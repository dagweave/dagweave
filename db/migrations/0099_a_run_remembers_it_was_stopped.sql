-- A stop or terminate is a server-side apply from the connector's one field manager,
-- and a later apply from that manager drops what the earlier one set. So a suspend
-- sent after a stop would clear spec.shutdown and un-stop the run. The run row now
-- remembers that a stop or terminate was accepted, which is what the suspend handler
-- reads. The audit trail used to be the only record, and it is off by default.
ALTER TABLE runs ADD COLUMN stop_requested BOOLEAN NOT NULL DEFAULT false;
