-- Somebody taken off a team by another person or by a directory sync is told so until
-- they dismiss it, which deletes the row. The id is a hash that lets a return to the
-- team take the notice away; apart from the name, nothing about the team is kept.
CREATE TABLE removal_notices (
    id        TEXT PRIMARY KEY,
    user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    team_name TEXT NOT NULL
);

CREATE INDEX removal_notices_user_idx ON removal_notices (user_id);
