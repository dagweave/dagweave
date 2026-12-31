# The superadmin dashboard

The dashboard is for whoever runs this dagweave.

## Getting in

Sign in, then open the user menu at the top right. A superadmin sees an **Admin
stats** entry there. Nobody else does. The server answers 404 to every
`/api/admin/*` route for them, so the surface is hidden rather than forbidden.

## Who counts as a superadmin

`ADMIN_EMAILS` is a comma-separated allowlist, read once at startup in
`cmd/server/main.go`. There is no database column, no role and no UI to grant it.
When it is unset, nobody is a superadmin and the routes 404 for everyone.

The Helm chart does not set it. Add it under `server.extraEnv` in the values to turn the dashboard on.

Being on the allowlist does not create an account. A listed address can still have
no user row. Then there is nothing to sign in as, and a password reset sends no mail.
The reset endpoint returns 200 either way, so it never reveals whether an address is
registered. Sign up as normal, and the allowlist applies the moment the account exists.

The address has to be verified. `isSuperadmin` checks that whether or not
`EMAIL_VERIFICATION_ENABLED` is on. Signup also withholds the verified bit from a
listed address, even with the flag off. So a stranger who signs up first on a listed
address does not get the admin surface. The bit comes from the emailed link when
verification is on. It also comes from GitHub, which only hands back an address it
has confirmed. The cap on how many workflows an unverified user may build
(`enforceVerificationGate` in `api/auth.go`) is a separate rule. It is not what
keeps anyone out of here.

A seeded account cannot be a superadmin. `auth.SeedAdmin` returns
`ErrSeededSuperadmin` when the seeded address is on the allowlist, and the server
exits on it. Otherwise the superadmin password would sit in a compose file or a
values file.

## What is in it

The code is `web/src/AdminModal.tsx`. It has headline tiles and a team
leaderboard, which can sort by log volume.

The Teams section finds a team by name or id, or by a member's whole email address.
Every search writes `admin.teams.view` to the audit trail. An opened team lists its
members. From there you can impersonate a member, remove the team's SSO override, or
end one of its runs by hand.

A team in an organisation can be locked out by the organisation's single sign-on
instead of its own. `GET /api/admin/teams/{id}` names the team's organisation, with the
domain of its connection and whether it is required. `DELETE
/api/admin/organisations/{id}/sso` removes that connection, and each team goes back to
its own. It writes `admin.sso.override` to the audit trail of every team in the
organisation, with the organisation as the target.

Impersonation needs a fresh MFA code or a passkey. While it lasts, a banner sits
across the top of the app. `requireNotImpersonating` blocks the routes that should
never be reachable while you wear somebody else's account.

## Letting someone in

With `PUBLIC_SIGNUP_ENABLED=false`, nobody can sign up alone, and this is how a new
person gets an account. Use the **Let someone in** form. Type the address, name
their team if you want to, and submit. Left blank, the team name comes from the
address: Acme for ana@acme.test, or the part before the @ for a gmail address.

That makes the account and its first team, and writes `admin.account.let_in` to the
audit trail. It then mails the address a link that signs them in once. The link
lasts a week.

If they lose the link or it runs out, do it again. An account nobody has signed
into yet gets a fresh link. An address that already signs in gets a 409, and
nothing changes.

The api logs `sign-in link sent: user=... email=...` when the mail provider took
the message. A mail failure shows on the form, and the account stays in place for
the retry. After the link, they can come back with Continue with GitHub on the same
address. Or they can set a password through the reset mail, which the landing page
offers them.

People they invite can make their own accounts from the invite and join their team.
