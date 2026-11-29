-- A personal team used to take its owner's address as its name, so every screen
-- read like a login form. New ones are called Tim's team (auth.PersonalTeamName).
-- This renames the old ones, but only where the name is still exactly the owner's
-- address: a team somebody renamed keeps the name they gave it.
UPDATE teams t
   SET name = COALESCE(
         upper(left(substring(split_part(u.email, '@', 1) from '^[._+-]*([^._+-]+)'), 1))
         || substr(substring(split_part(u.email, '@', 1) from '^[._+-]*([^._+-]+)'), 2)
         || '''s team',
         t.name)
  FROM team_members m
  JOIN users u ON u.id = m.user_id
 WHERE m.team_id = t.id
   AND m.role = 'owner'
   AND t.name = u.email;
