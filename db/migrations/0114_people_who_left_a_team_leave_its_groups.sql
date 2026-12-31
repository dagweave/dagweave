-- Leaving a team now drops the person's places in its groups. Clear the places left behind before that.
DELETE FROM group_members gm
USING groups g
WHERE g.id = gm.group_id
  AND NOT EXISTS (
    SELECT 1 FROM team_members tm WHERE tm.team_id = g.team_id AND tm.user_id = gm.user_id
  );
