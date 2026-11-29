-- The OpenID Connect client an instance admin sets up in the app, in place of the OIDC_*
-- variables. One row for the whole deployment. The client secret sits here in the clear,
-- the way the database already holds session tokens' hashes and OAuth refresh tokens,
-- so the database needs the protection a secret store would give it.
-- tested_fingerprint names the issuer, client and scopes a test sign-in succeeded against, so
-- enforcing is refused after the fields change until the sign-in is run again.
CREATE TABLE IF NOT EXISTS instance_oidc (
  singleton          BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
  issuer             TEXT NOT NULL,
  client_id          TEXT NOT NULL,
  client_secret      TEXT NOT NULL,
  name               TEXT NOT NULL DEFAULT '',
  scopes             TEXT NOT NULL DEFAULT '',
  groups_claim       TEXT NOT NULL DEFAULT '',
  tested_at          TIMESTAMPTZ,
  tested_fingerprint TEXT NOT NULL DEFAULT '',
  tested_email       TEXT NOT NULL DEFAULT '',
  test_groups        TEXT[] NOT NULL DEFAULT '{}',
  enforced           BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT instance_oidc_enforced_needs_test CHECK (NOT enforced OR tested_at IS NOT NULL)
);
