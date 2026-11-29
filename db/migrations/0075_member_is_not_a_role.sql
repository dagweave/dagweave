-- team_members.role has been unconstrained TEXT since 0001, and the four names
-- that mean anything live only in Go: auth/models.go, authz/model.go and
-- validRole in api/teams.go. On 10 September 2026 the live box held one row
-- outside them, 'member' on the Dagweave team's CI account, which no API path
-- can write and which that account cannot clear either: requireTeamManager reads
-- the caller's OWN role and 'member' holds nothing, so it cannot PATCH itself
-- out. Repair that row, refuse any other, then make the four names the
-- database's rule as well. ADR 0001, ADR 0009 §4.

-- editor because the account runs CI workflows and triggers and has never managed members; the role predicate leaves it alone if an owner has already moved it by hand.
UPDATE team_members
   SET role = 'editor'
 WHERE team_id = 'e40ed8655382d4a1afb69759df1bb0af'
   AND user_id = '298dc6accf280df17da47943cfae287b'
   AND role = 'member';

-- Any other row is a role nobody can account for, and a bare CHECK reports its own name rather than the rows, so ask first and refuse rather than guess which of the four somebody meant.
DO $$
DECLARE offending TEXT;
BEGIN
    SELECT string_agg(format('(team %s, user %s, role %L)', team_id, user_id, role), ', ' ORDER BY team_id, user_id)
      INTO offending
      FROM team_members
     WHERE role NOT IN ('owner', 'admin', 'editor', 'viewer');
    IF offending IS NOT NULL THEN
        RAISE EXCEPTION 'team_members holds roles this system does not define: %', offending
            USING HINT = 'an owner of that team can PATCH /api/teams/{team}/members/{user} to owner, admin, editor or viewer, or UPDATE the row, and then this starts';
    END IF;
END
$$;

-- The previous release still boots against this: validRole and roleRank between them stop every writer it has from producing anything else.
ALTER TABLE team_members ADD CONSTRAINT team_members_role_is_a_role
    CHECK (role IN ('owner', 'admin', 'editor', 'viewer'));
