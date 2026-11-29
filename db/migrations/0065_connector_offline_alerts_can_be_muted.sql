-- The connector-offline alert has had no off switch since it started sending, and
-- clearing notify_email does not make one: the notifier falls back to the team
-- owner's address. notify_on_failure is not the switch either and must not become
-- it, for the reason ADR 0124 section 2 gives. This column is the switch. It is
-- stored as the mute rather than the subscription so that false, which is both the
-- column default and the Go zero value, leaves the alert firing: a team that never
-- opens the settings panel keeps the reaper it has today, and only a deliberate
-- click turns it off. See docs/adr/0215-the-second-toggle-that-defaults-to-on.md.

ALTER TABLE teams ADD COLUMN IF NOT EXISTS mute_connector_offline BOOLEAN NOT NULL DEFAULT false;
