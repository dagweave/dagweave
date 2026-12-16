#!/usr/bin/env bash
# The suites that need real services, run against real services. Via `make
# integration-test`. Missing services are a failure, not a skip: go test exits 0
# on a skip, so `ok .../store` would report a pass having reached no database.
# A run that skipped anything is red, and -count=1 stops a cached ok from standing
# in for a run. A service that dies partway is neither a skip nor a failure, so
# both are read either side of the run and a death is named. Self-test: hide
# docker, or add a bare t.Skip -> red.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root" || exit 1

# Every container this run starts carries this label; the epoch in it dates the run.
DAGWEAVE_ITEST_RUN="$(date +%s)-$$"
export DAGWEAVE_ITEST_RUN
log=""

# Empty when this run was given its services, in which case there is no daemon to sweep with.
started_containers=""

# go test returns even after a panic or its own timeout, which is where t.Cleanup misses.
sweep_run() {
  if [ -n "$started_containers" ]; then
    # -v takes the anonymous data volume with the container; without it docker orphans one.
    docker ps -aq --filter "label=dagweave-itest=$DAGWEAVE_ITEST_RUN" |
      xargs -r docker rm -f -v >/dev/null 2>&1
  fi
  [ -n "$log" ] && rm -f "$log"
  return 0
}

# A run killed with SIGKILL runs no trap, so every run reaps what a dead one left.
reap_stale_runs() {
  local cutoff
  # Two hours is well past the 30m go test timeout, so nothing this old is still in use.
  cutoff="$(( $(date +%s) - 7200 ))"
  docker ps -a --filter label=dagweave-itest --format '{{.ID}} {{.Label "dagweave-itest"}}' |
    awk -v c="$cutoff" '{split($2, p, "-"); if (p[1] + 0 > 0 && p[1] + 0 < c) print $1}' |
    xargs -r docker rm -f -v >/dev/null 2>&1
  return 0
}

# host:port out of a DSN or a URL, which is all a TCP probe needs.
hostport_of() {
  local rest="${1#*://}"
  rest="${rest##*@}"
  rest="${rest%%/*}"
  rest="${rest%%\?*}"
  case "$rest" in
  *:*) printf '%s' "$rest" ;;
  esac
}

# Something is accepting there. bash opens the socket itself; golang:1.26 carries no nc.
service_up() {
  [ -n "$1" ] || return 1
  timeout 5 bash -c "exec 3<>/dev/tcp/${1%:*}/${1##*:}" >/dev/null 2>&1
}

# A service started beside the step can take minutes to answer on a slow disk.
wait_up() {
  [ -n "$1" ] || return 1
  for _ in $(seq 1 "${INTEGRATION_WAIT_SECONDS:-600}"); do
    service_up "$1" && return 0
    sleep 1
  done
  return 1
}

# The counter covers the whole machine, and inside a pod the whole node.
oom_kills() {
  awk '$1 == "oom_kill" { print $2; exit }' /proc/vmstat 2>/dev/null
}

# The address is what keeps a unit test's fake DSN out of a count of real refusals.
count_refusals() {
  if [ -z "$1" ]; then
    echo 0
    return 0
  fi
  grep -F "$1" "$log" | grep -cE 'connection refused|ECONNREFUSED'
  return 0
}

# Nothing in these packages calls t.Parallel, so the last name announced is the right one.
first_refused_under() {
  awk -v addr="$1" '
    /^=== RUN/ { run = $3 }
    index($0, addr) && (/connection refused/ || /ECONNREFUSED/) { print run; exit }
  ' "$log"
}

# One line of the pair, in the words the block prints.
pair_line() {
  local said
  case "$3$4" in
  upup) said="answering before the run and still answering" ;;
  updown) said="answering before the run, NOT ANSWERING NOW" ;;
  downup) said="not answering before the run, answering now" ;;
  *) said="not answering before the run and not answering now" ;;
  esac
  printf '    %-22s %-9s %s\n' "$1" "$2" "$said"
}

# Zero is the useful direction day to day: a run that rules memory out says look elsewhere.
oom_line() {
  if [ -z "$oom_before" ] || [ -z "$oom_after" ]; then
    echo "  This kernel exposes no oom_kill counter, so memory is neither ruled in nor out."
  elif [ "$oom_after" -gt "$oom_before" ]; then
    echo "  /proc/vmstat counted $((oom_after - oom_before)) oom kill(s) on this box while the run was going, so"
    echo "  memory is the likely cause. In a pod that counter is the node's, so it stays inference."
  else
    echo "  /proc/vmstat counted no oom kill while the run was going, so this was not the box"
    echo "  out of memory."
  fi
}

# What the refusals in the log say about one service, when there are any.
refusal_lines() {
  local n="$1" addr="$2" name="$3" first
  [ "$n" -gt 0 ] || return 0
  echo "  $n lines in the output carry a connection refusal naming $addr, this run's"
  echo "  own $name, which is not a thing a query can produce."
  first="$(first_refused_under "$addr")"
  if [ -n "$first" ]; then
    echo "  The first landed while $first was running. go test flushes each package"
    echo "  whole and in the order given, so an ok below that one may predate it."
  fi
  echo
  return 0
}

trap sweep_run EXIT
trap 'sweep_run; exit 130' INT TERM

TAGS="pg_integration,fga_integration"
# ./auth/ holds the Postgres team and group suites; a run without it would pass past its own regression.
# ./db/ holds the upgrade-path suites: an old database with rows in it, migrated. Same rule.
# ./internal/pgtest/ is where the two addresses are read, so its own tests run under this gate too.
PKGS=(./api/ ./auth/ ./db/ ./store/ ./internal/pgtest/)
# The two images this gate starts. api/fga_integration_test.go and internal/pgtest/pgtest.go
# pin their own copies for a run with no script, and internal/renovatecfg checks all three agree.
# renovate: datasource=docker depName=postgres
POSTGRES_IMAGE=postgres:18
# renovate: datasource=docker depName=openfga/openfga
OPENFGA_IMAGE=openfga/openfga:v1.18.1
IMAGES=("$POSTGRES_IMAGE" "$OPENFGA_IMAGE")

if [ -n "${DAGWEAVE_TEST_POSTGRES:-}" ] && [ -n "${DAGWEAVE_TEST_OPENFGA:-}" ]; then
  echo "== both services were given to this run, so nothing here needs a daemon =="
  # Host and port only: a DSN carries a password and this line goes into a CI log.
  pg_where="${DAGWEAVE_TEST_POSTGRES##*@}"
  echo "  postgres  ${pg_where%%\?*}"
  echo "  openfga   $DAGWEAVE_TEST_OPENFGA"
else
  # Half given and half started here is a shape nobody meant, so it is refused.
  if [ -n "${DAGWEAVE_TEST_POSTGRES:-}" ] || [ -n "${DAGWEAVE_TEST_OPENFGA:-}" ]; then
    echo "integration-test: FAIL. Set both of DAGWEAVE_TEST_POSTGRES and DAGWEAVE_TEST_OPENFGA, or neither." >&2
    exit 1
  fi

  echo "== preflight: docker =="
  if ! command -v docker >/dev/null 2>&1; then
    echo "integration-test: FAIL. No docker on PATH and no DAGWEAVE_TEST_POSTGRES. This gate does not skip." >&2
    exit 1
  fi
  if ! docker info >/dev/null 2>&1; then
    echo "integration-test: FAIL. Docker is on PATH but the daemon is unreachable." >&2
    exit 1
  fi

  # Pull up front so a registry outage is an error here rather than a t.Skipf later.
  for img in "${IMAGES[@]}"; do
    echo "-- docker pull $img"
    if ! docker pull -q "$img"; then
      echo "integration-test: FAIL. Could not pull $img." >&2
      df -h / >&2
      exit 1
    fi
  done

  echo
  started_containers=1
  reap_stale_runs
  echo "== postgres =="
  cid="$(docker run -d --rm -p 127.0.0.1::5432 \
    --label "dagweave-itest=$DAGWEAVE_ITEST_RUN" \
    -e POSTGRES_USER=dagweave -e POSTGRES_PASSWORD=dagweave -e POSTGRES_DB=dagweave \
    "$POSTGRES_IMAGE")" || {
    echo "integration-test: FAIL. Could not start postgres." >&2
    df -h / >&2
    exit 1
  }
  addr="$(docker port "$cid" 5432/tcp | head -1)"

  ready=""
  for _ in $(seq 1 60); do
    if docker exec "$cid" pg_isready -U dagweave -d dagweave >/dev/null 2>&1; then ready=1; break; fi
    sleep 1
  done
  if [ -z "$ready" ]; then
    echo "integration-test: FAIL. That postgres never became ready in 60s." >&2
    # A host out of disk resets connections rather than reporting ENOSPC, so print df first.
    df -h / >&2
    docker system df >&2
    docker logs --tail 40 "$cid" >&2
    exit 1
  fi
  export DAGWEAVE_TEST_POSTGRES="postgres://dagweave:dagweave@$addr/dagweave?sslmode=disable"
  echo "  ready on $addr"

  echo
  echo "== openfga =="
  fgacid="$(docker run -d --rm -p 127.0.0.1::8080 \
    --label "dagweave-itest=$DAGWEAVE_ITEST_RUN" \
    "$OPENFGA_IMAGE" run)" || {
    echo "integration-test: FAIL. Could not start openfga." >&2
    df -h / >&2
    exit 1
  }
  fgaaddr="$(docker port "$fgacid" 8080/tcp | head -1)"
  # No health poll here: the image is distroless, and startOpenFGA waits on /healthz anyway.
  export DAGWEAVE_TEST_OPENFGA="http://$fgaaddr"
  echo "  starting on $fgaaddr"
fi

pg_addr="$(hostport_of "$DAGWEAVE_TEST_POSTGRES")"
fga_addr="$(hostport_of "$DAGWEAVE_TEST_OPENFGA")"
pg_before=down
fga_before=down
wait_up "$pg_addr" && pg_before=up
wait_up "$fga_addr" && fga_before=up
oom_before="$(oom_kills)"

echo
echo "== go test -tags $TAGS ${PKGS[*]} =="
log="$(mktemp)"
set -o pipefail
# CI can raise this: wall-clock time frozen by the IO guard counts against it.
go test -tags "$TAGS" -count=1 -timeout "${INTEGRATION_TEST_TIMEOUT:-30m}" -v "${PKGS[@]}" 2>&1 | tee "$log"
status="${PIPESTATUS[0]}"

# This script outlives what it started, so after go test is still in time to ask.
pg_after=down
fga_after=down
service_up "$pg_addr" && pg_after=up
service_up "$fga_addr" && fga_after=up
oom_after="$(oom_kills)"

pg_refusals="$(count_refusals "$pg_addr")"
fga_refusals="$(count_refusals "$fga_addr")"
# Either half is enough: the pair says a service is gone now, the log says one already was.
died=""
[ "$pg_before$pg_after" = updown ] && died=1
[ "$fga_before$fga_after" = updown ] && died=1
[ "$pg_refusals" -gt 0 ] && died=1
[ "$fga_refusals" -gt 0 ] && died=1

# go test prints one "--- SKIP: Name" per skipped test and still exits 0.
skipped="$(grep -E '^[[:space:]]*--- SKIP: ' "$log" || true)"

echo
if [ -n "$skipped" ]; then
  echo "integration-test: FAIL. These tests skipped instead of running:"
  printf '%s\n' "$skipped"
  echo "  A skip here means a service was missing, which this gate treats as a failure."
  exit 1
fi
if [ "$status" -ne 0 ]; then
  if [ -n "$died" ]; then
    echo "=============================================================================="
    echo "INTEGRATION: A SERVICE DIED DURING THIS RUN. Do not bisect the diff."
    echo "=============================================================================="
    echo "  The pair, read after go test returned and before either was torn down:"
    pair_line "$pg_addr" postgres "$pg_before" "$pg_after"
    pair_line "$fga_addr" openfga "$fga_before" "$fga_after"
    echo
    refusal_lines "$pg_refusals" "$pg_addr" postgres
    refusal_lines "$fga_refusals" "$fga_addr" openfga
    if [ "$pg_refusals" -gt 0 ] || [ "$fga_refusals" -gt 0 ]; then
      echo "  Refusals are the countable half. A connection already open when the service"
      echo "  went says 'unexpected EOF' and then 'conn closed', which is word for word what"
      echo "  a query against a pool somebody closed says, so those lines settle nothing."
      echo
    fi
    oom_line
    echo
    echo "=============================================================================="
  else
    echo "  Both services were still answering when go test returned, and no line in the"
    echo "  output was refused by either address, so this is the tests and not the pair."
    oom_line
    echo
  fi
  echo "integration-test: FAIL. Go test exited $status."
  exit "$status"
fi
echo "integration-test: PASS. The tagged suites ran against a real postgres and openfga, none skipped."
