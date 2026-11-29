#!/usr/bin/env bash
# Quickstart gate. Run via `make smoke`. Local only, not run in CI: it needs a docker
# daemon and a multi-minute image build. No daemon is a failure, not a skip.
# Brings compose.yaml up, curls the api, the web root, and /api through web, then
# tears down. Check 3 is the one that matters: app/page.tsx renders the editor even
# with a dead backend, so a 200 on the web root proves nothing.
# Self-test: put back the 5173:80 mapping and check 2 fails; drop the
# API_INTERNAL_BASE build arg and check 2 still passes while check 3 500s.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Its own project name, so a dev stack you already have up survives the teardown.
project="dagweave-smoke"
web_url="http://localhost:5173"
api_url="http://localhost:8080"

if ! docker info >/dev/null 2>&1; then
  echo "smoke: FAIL. No docker daemon. This gate does not skip; start docker and re-run." >&2
  exit 1
fi

compose() { docker compose -p "$project" -f "$repo_root/compose.yaml" "$@"; }

cleanup() {
  echo
  echo "== tearing down =="
  compose down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== docker compose up --build =="
compose up --build -d --wait

# api and web have no healthcheck, so --wait returns as soon as they are running.
wait_for() {
  local what="$1" url="$2" code=""
  for _ in $(seq 1 60); do
    code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$url" || true)"
    if [ "$code" = "200" ]; then
      echo "  $what OK  ($url)"
      return 0
    fi
    sleep 2
  done
  echo "smoke: FAIL: $what never answered 200 at $url (last: $code)" >&2
  echo "---- logs ----" >&2
  compose logs --tail 40 >&2
  return 1
}

echo
echo "== checks =="
wait_for "api" "$api_url/api/node-types"
wait_for "web" "$web_url/"
wait_for "web -> api" "$web_url/api/node-types"

# An empty 200 would satisfy every check above.
types="$(curl -fsS --max-time 10 "$web_url/api/node-types")"
if ! grep -q 'git-checkout' <<<"$types"; then
  echo "smoke: FAIL: /api/node-types answered but has no node types in it:" >&2
  head -c 400 <<<"$types" >&2
  exit 1
fi

echo
echo "smoke: PASS. The quickstart serves the app and the app reaches the api."
