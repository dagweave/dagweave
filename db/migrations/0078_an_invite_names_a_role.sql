-- team_invites.role has been unconstrained TEXT since 0001, while 0075 put the four
-- role names on team_members. So a bad invite was refused only when somebody
-- accepted it, by team_members, and not when it was written. NOT VALID holds every
-- write from here on to the four names without rescanning old rows: an accepted
-- invite's role is history, a boot that fails on it helps nobody, and scanInvite
-- refuses a pending one it cannot parse. ADR 0001, ADR 0009 §4.
ALTER TABLE team_invites ADD CONSTRAINT team_invites_role_is_a_role
    CHECK (role IN ('owner', 'admin', 'editor', 'viewer')) NOT VALID;
