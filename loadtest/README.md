# loadtest: dagweave API load harness

A stdlib-only load generator for the dagweave API's hot read and compute paths.
It is a fixed harness you can re-run as the corpus and feature set grow, to
catch a latency regression early. It is not a micro-benchmark.

## What it exercises

Round-robin across N concurrent workers for a fixed duration:

| Endpoint | Why |
| --- | --- |
| `GET /api/workflows` | workflow list (full) |
| `GET /api/workflows?limit=50` | workflow list, first page; exercises the opt-in pagination |
| `GET /api/runs` | owner run list |
| `POST /api/compile` | compile a small IR to Argo YAML (CPU path) |
| `POST /api/decompile` | decompile a small WorkflowTemplate to IR (CPU path) |
| `POST /api/workflows/{id}/run` | run dispatch, only when `-workflow-id` and `-connector-id` are given |

It reports, per endpoint: request count, error count (transport failures +
non-2xx), throughput (req/s), and latency min / avg / p50 / p95 / max.

## Running it

It needs a running dagweave API. The default auth-off server needs no
credentials:

```bash
# terminal 1: start the API (auth off by default)
make sync-catalog   # once per clone: the build embeds catalog/bundle.json
go run ./cmd/server

# terminal 2:
make loadtest                                   # defaults: localhost:8080, 15s, 8 workers
go run ./loadtest -base http://localhost:8080 -duration 30s -concurrency 16
```

To also load the run-dispatch path, pass a real workflow id and an **enrolled**
connector id (dispatch against a non-enrolled connector returns 400, which the
harness records as an error):

```bash
go run ./loadtest -workflow-id <wf> -connector-id <conn> -namespace argo
```

For an auth-enabled server, pass a session cookie:

```bash
go run ./loadtest -cookie "session=<value>"
```

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `-base` | `http://localhost:8080` | API base URL |
| `-duration` | `15s` | total run time |
| `-concurrency` | `8` | concurrent workers |
| `-cookie` | `""` | `Cookie` header value for an authed server |
| `-workflow-id` | `""` | enables run dispatch (with `-connector-id`) |
| `-connector-id` | `""` | connector for run dispatch |
| `-namespace` | `argo` | namespace for run dispatch |

## Not part of `make check`

The harness needs a live server, so `make check` and `make all` do not run it.
It is a `main` package under the module, so `go build ./...` and `go vet ./...`
still compile it. Run it with `make loadtest` or `go run ./loadtest`.
