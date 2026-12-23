#!/bin/sh
# release-chart.sh both ways: a chart whose version, appVersion and rendered images are the tag passes,
# and every way of disagreeing with the tag, or of naming a tag that is not vMAJOR.MINOR.PATCH, fails.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0

# expect WANT NAME CMD...: WANT is pass or fail.
expect() {
  want=$1 name=$2
  shift 2
  if "$@" >"$tmp/out" 2>&1; then got=pass; else got=fail; fi
  [ "$got" = "$want" ] || { echo "release-chart-test: $name: want $want, got $got"; cat "$tmp/out"; fail=1; }
}

pkg() { helm package charts/dagweave --version "$1" --app-version "$2" --destination "$tmp/$3" >/dev/null; }

pkg v0.1.4 v0.1.4 ok
expect pass "version, appVersion and images are the tag" scripts/release-chart.sh check "$tmp/ok/dagweave-v0.1.4.tgz" v0.1.4
expect fail "tag differs from the chart" scripts/release-chart.sh check "$tmp/ok/dagweave-v0.1.4.tgz" v0.1.5
pkg 0.1.4 v0.1.4 bare
expect fail "chart version without the v" scripts/release-chart.sh check "$tmp/bare/dagweave-0.1.4.tgz" v0.1.4
pkg v0.1.4 v0.1.3 app
expect fail "appVersion, and so the images, differ" scripts/release-chart.sh check "$tmp/app/dagweave-v0.1.4.tgz" v0.1.4
expect fail "tag with no v" env DIST="$tmp/d" scripts/release-chart.sh release 0.1.4
expect fail "branch name as tag" env DIST="$tmp/d" scripts/release-chart.sh release main

[ "$fail" = 0 ] && echo "release-chart-test: ok"
exit "$fail"
