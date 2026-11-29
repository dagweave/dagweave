# Contributing

This covers the licence agreement, the dev setup, what CI runs on a pull request, and the rules a review holds a change to.

## Sign the CLA first

Every pull request needs its author to have signed [CLA.md](CLA.md). To sign, add your GitHub login on a line of its own to `.github/cla-signers.txt` in your first pull request. The `cla` check fails until the login is there. It skips the repository's own members and bots.

The code is AGPL-3.0 (see [LICENSE](LICENSE)). The AGPL makes anyone who runs a changed dagweave as a service publish their changes, or buy an exception from the maintainer. The CLA exists so the maintainer holds the rights to offer that exception for code that includes contributions.

## Security problems

Report them as [SECURITY.md](SECURITY.md) says, not in a public issue.

## Dev environment

Go, Node and the rest of the tooling are pinned in the Nix flake. With direnv, run `direnv allow` once and the shell loads when you `cd` into the repo. Without it, prefix commands with `nix develop --command`.

## What to run

CI runs these on every pull request:

```sh
make check              # gofmt, vet, Go tests, shellcheck, the web build and lint
make integration-test   # Postgres and OpenFGA suites in containers; needs docker
make e2e                # the browser suites
```

`make preflight` runs all three plus `make security`. `make smoke` checks the compose quickstart, so run it when you change `compose.yaml`, a Dockerfile or the ports.

## Rules a review holds you to

- Never edit a file in `db/migrations`. Add a new migration, and add its sha256 to `db/migrate_test.go` in the same commit. The test fails otherwise.
- The connector protos under `proto/` are a copy of the connector repo's. The Go bindings come from the `github.com/dagweave/connector` module, so a contract change moves that require in `go.mod` too.
- Commit subjects start with `feat:`, `fix:` or `chore:`, and the body says why.
