-- How long a team's members can go without signing in through its single sign-on
-- before their machines are refused. The default starts every existing member's
-- clock at the upgrade and a new member's at joining. A limit of 0 means never.
ALTER TABLE team_members ADD COLUMN sso_signed_in_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE sso_connections ADD COLUMN sign_in_limit_days INTEGER NOT NULL DEFAULT 7 CHECK (sign_in_limit_days BETWEEN 0 AND 30);
