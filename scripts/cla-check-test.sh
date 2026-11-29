#!/bin/sh
# cla-check.sh both ways: a listed login passes, an unlisted or commented-out one fails.
set -eu
cd "$(dirname "$0")/.."
f=$(mktemp)
trap 'rm -f "$f"' EXIT
printf '# a comment\nana-dev\n# bob\n' > "$f"
fail=0
./scripts/cla-check.sh ana-dev "$f" >/dev/null || { echo "cla-check-test: a listed login was refused"; fail=1; }
./scripts/cla-check.sh Ana-Dev "$f" >/dev/null || { echo "cla-check-test: a login in another case was refused"; fail=1; }
! ./scripts/cla-check.sh bob "$f" 2>/dev/null || { echo "cla-check-test: a commented-out login passed"; fail=1; }
! ./scripts/cla-check.sh ana "$f" 2>/dev/null || { echo "cla-check-test: a prefix of a login passed"; fail=1; }
[ "$fail" = 0 ] && echo "cla-check-test: 4 passed"
exit "$fail"
