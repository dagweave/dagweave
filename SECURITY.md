# Security

## Reporting a vulnerability

Email **security@dagweave.com**. Please do not open a public issue for anything exploitable.
Tell us what you did, what happened, and what you think it gets an attacker; a request or a
short script is better than a description. You will get an acknowledgement, and we will tell
you when it is fixed.

This address is also what `web/public/.well-known/security.txt` publishes, so the two have to
change together. That file carries an `Expires` date, and an e2e test fails once the date has
passed.

## Dependency scanning: `make security`

```bash
make security   # govulncheck ./...  +  npm audit --audit-level=high (web/)
```

- `govulncheck ./...` reports Go standard library and module vulnerabilities that are
  reachable from dagweave's code. `npm audit --audit-level=high` runs in `web/`; moderate and
  low findings do not fail it.
- The gate fails on high or critical findings only. For Go, a finding counts only when the
  vulnerable symbol is actually called, and only when it is not on the accepted baseline below.
- `make security-go` and `make security-web` run one half each. `scripts/security-scan.sh`
  does the work.
- The scan is not part of `make check`, because new advisories fail it without any change in
  this repo. It is part of `make preflight`, and CI runs it as its own `security` job in
  `.github/workflows/check.yml`, so a new advisory shows there as a red job on its own.
- The nix dev shell ships go and node but not govulncheck or jq, so the script falls back to
  nixpkgs for those two.

A new finding is a bug: file it and triage it by severity; do not silence it.

### Go version

For a standard library finding, the Go version is the whole answer. govulncheck reads the
toolchain the `go` command re-execs into, which `go.mod` sets with its `toolchain` line. Bumping
the Go in the dev shell does not change what govulncheck scans against.

### Accepted baseline (the govulncheck allowlist)

Some reachable findings are known, currently unfixable, and carry no real risk for dagweave.
They are accepted, with a reason each, in
[`.security/govulncheck-allowlist.txt`](.security/govulncheck-allowlist.txt), so they do not turn
the gate red on every run.

`scripts/security-scan.sh` runs `govulncheck -json`, extracts the reachable findings, and
subtracts the allowlisted IDs before it decides pass or fail. Allowlisted findings are still
printed as informational. A reachable finding that is not on the list fails the gate. To check
that the gate still bites, delete a line from the allowlist and re-run: that finding fails
the gate.

- To add an entry, confirm the finding cannot be fixed or does not apply, then add a line
  `GO-YYYY-NNNN  # <reason> | re-review: <trigger>`. The ID comes first. Give a concrete
  re-review trigger.
- To remove an entry, delete its line once the trigger has fired (an upstream fix, a
  dependency bump). If the fix landed the gate stays green. If not, it goes red.

The allowlist is currently empty.

### npm and Next.js advisories

`npm audit` in `web/` is clean. Do not wave away a Next.js advisory because it only affects
server rendering: this app is not a static export. `next.config.ts` sets
`output: "standalone"`, `web/Dockerfile` runs `node server.js`, and `/` and `/runs/[id]` are
rendered on demand. `next.config.ts` also proxies `/api/:path*` to `API_INTERNAL_BASE`. That
destination is set by the operator and never derived from the request.

Write the lockfile with npm 11. The dev shell's npm 10 drops every `libc` field, which turns
a patch bump into a diff of the whole platform-binary list.

## Tenant isolation tests

The most important security property is that one owner cannot reach another owner's data.
The isolation tests cover connector scoping on run-status writes, and that actor A cannot
read, write, delete or probe actor B's resources across workflows, workflow templates,
workflow template refs, connectors, runs and triggers. They run as part of `make check`
(`go test ./...`) and must stay green. Extend them when ownership rules change.

## Audit log

Set `AUDIT_ENABLED` to turn the audit log on. It is off by default.

- `audit_events` is append-only. `db/migrations/0064_audit_events_refuse_rewrites.sql` raises
  on UPDATE, DELETE and TRUNCATE. Both triggers are `ENABLE ALWAYS`, so
  `session_replication_role = replica` does not bypass them. They do not stop someone who holds
  the connection string from dropping or disabling a trigger. `compose.yaml` connects as a
  superuser, which ignores privileges, so a `REVOKE` would not help there. A separate
  non-superuser application role is worth setting up in production.
- `api/audit.go` holds the action set and the record helpers. Calls cover authentication,
  resource changes, team and RBAC changes and superadmin actions. A superadmin acting under
  impersonation is attributed to the real admin. Refusals are recorded once, at the
  authorisation check, not in each handler.
- Reads and CSV export are in `api/audit_query.go`, behind `GET /api/audit` and
  `GET /api/v1/audit`.
- Authentication events (login, logout, signup, MFA) are recorded against the user id, since
  no team is resolved at login. The team-scoped audit view therefore also includes the
  reader's own personal rows; the extra owner comes from the session, never from a parameter.
  A failed login for an address that matches no account is recorded under
  `store.GlobalOwner`, which no session can read.
- `actor_ip` comes from `TRUSTED_PROXIES`. Behind a reverse proxy, set it, or every row holds
  the proxy's address. When a peer outside `TRUSTED_PROXIES` sends `X-Forwarded-For`, the
  row's details carry `unverifiedForwardedFor` with the chain as it arrived, cut at 256
  bytes. A row without that key holds the address the server observed.
- Nothing deletes from `audit_events`. A retention window has to be done by dropping partitions,
  because the migration refuses `DELETE`.
