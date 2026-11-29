-- The refresh token an OpenID Connect sign-in was given, so the request path can
-- read the groups again every fifteen minutes instead of only at sign-in. It is
-- useless without the client secret, which lives in the deployment and not here.
-- Empty for every other kind of session. ADR 0359.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS oidc_refresh_token TEXT NOT NULL DEFAULT '';
