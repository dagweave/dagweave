# Workflow builder for Argo Workflows

A visual builder that compiles a canvas graph into Argo `WorkflowTemplate` YAML,
then publishes it into your own git repo. Steps run on your cluster, never here:
dagweave dispatches a run to a connector agent you install there and reads status
and logs back over the same channel.

## Layout

Not exhaustive; these are the packages you are most likely to need.

| Path | What |
|---|---|
| `ir/` | Graph IR: Go structs + JSON Schema (source of truth) + validator |
| `registry/` | Node types (Go blueprints), one Go file and one JSON config schema each. `registry/schemas/` is the current set |
| `compiler/` | Pure `IR → wfv1.WorkflowTemplate → YAML` (built on Argo's own types) |
| `decompiler/` | The other direction: existing Argo YAML back into the IR |
| `store/` | Persistence. In-memory unless `DATABASE_URL` is set, which selects Postgres and applies the `db/migrations` sequence on boot |
| `git/` | Publish path: `Publisher` interface + GitHub implementation |
| `ghapp/` | GitHub App client: install tokens, accessible repos, importing YAML from a branch |
| `auth/` | Users, sessions, email verification, MFA |
| `authz/` | Authorization seam: an embedded checker, or OpenFGA when `RBAC_BACKEND=fga` |
| `proto/`, `gen/` | ConnectRPC contract with the cluster connector, and its generated Go |
| `api/` | HTTP API. `api/server.go` registers every route |
| `cmd/server/` | The API server binary |
| `web/` | Next.js 16 / React 19 app, built to a standalone Node SSR server on :3000. The canvas is React Flow (`@xyflow/react`) |

## Develop

Tooling comes from the nix flake via direnv (Go, Node, git). `cd` into the repo
to load it, or prefix commands with `direnv exec . `.

```sh
go test ./...            # the pure-Go suite; the Postgres and OpenFGA suites are build-tagged out of it
make integration-test    # those suites against real containers; a missing service or a skip is a failure
go run ./cmd/server      # API on :8080 (ADDR overrides), in-memory store, every feature flag off
cd web && npm install && npm run dev    # Next dev server on :3000, rewriting /api to :8080
```

## Run the whole stack

One compose file, built from source, everything published on the host:

```sh
docker compose up --build     # api on :8080, web on :5173, postgres behind them
make smoke                    # the same thing, curled and torn down again
```

`make smoke` is the gate on that quickstart. It needs a docker daemon and fails without one. It curls the api on :8080, the web root on :5173, and `/api/node-types` through web. That last one matters because the editor renders even when the API is unreachable, so a 200 from the web root proves nothing.

## API

The core routes:

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/node-types` | palette + config schemas |
| POST | `/api/compile` | IR JSON → `{ yaml }` (or `400 { error }`) |
| GET/POST | `/api/workflows` | list / save |
| GET/PUT | `/api/workflows/{id}` | load / update |
| POST | `/api/workflows/{id}/publish` | `{repo,path,branch,mode,token,decompose}` → `{ url }` (token is the user's PAT, never stored) |

`api/server.go` registers every route. Most of those not listed above sit
behind auth, teams or RBAC.

## Deploy

To run dagweave on your own Kubernetes cluster, install `charts/dagweave`. Its README lists what the cluster needs, the Secrets to create and the values.

A `v*` tag on the public repo runs `.github/workflows/release.yml`. It builds the api and web images and pushes them to `ghcr.io/dagweave/oss/api` and `ghcr.io/dagweave/oss/web`, tagged with the version. It signs each image with cosign keyless, then pushes the chart to `oci://ghcr.io/dagweave/oss/dagweave`.

The only path a deployment has to expose beyond the app is `/api/webhooks/github`, which its
handler HMAC-verifies.

## Status

You can author a graph, watch the YAML preview and publish a pull request.

Postgres, auth and the rest each sit behind a flag: Postgres (`DATABASE_URL`), auth and sessions (`AUTH_ENABLED`), teams (`TEAMS_ENABLED`), RBAC via OpenFGA (`RBAC_ENABLED` plus `RBAC_BACKEND=fga`), audit logging (`AUDIT_ENABLED`), MFA (`MFA_ENABLED`) and email verification (`EMAIL_VERIFICATION_ENABLED`). Every flag defaults to off, so `go run ./cmd/server` with a bare environment is the small in-memory build.

Only GitHub is supported as a git provider.

## Licence

The server and the web app in this repo are licensed under the GNU Affero General Public License, version 3. The full text is in `LICENSE`. The connector lives in its own repo and keeps the Apache License 2.0.

The catalogue templates are under the Apache License 2.0, the same as in the catalogue repo. That covers `catalog/bundle.json` and the website and Helm chart built from it. The text is in `catalog/LICENSE-templates`. People copy these templates into their own workflows, and AGPL terms would follow them there.

## Contributing

Pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers signing the CLA, the dev setup and what CI runs on a pull request.
