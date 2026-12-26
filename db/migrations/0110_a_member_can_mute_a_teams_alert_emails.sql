-- One member leaving a team's alert emails. Stored as the mute and not the
-- subscription, so false is what every existing membership and every insert that
-- does not name the column already means.
ALTER TABLE team_members ADD COLUMN mute_alerts BOOLEAN NOT NULL DEFAULT false;
