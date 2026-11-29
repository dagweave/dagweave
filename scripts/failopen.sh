#!/usr/bin/env bash
# Refuses a new fail-open. The pass reports every decision returned from an
# error-or-absence guard; the baseline holds the known ones, keyed by file and
# message so an edit above them does not churn it. A malformed, pasted or stale
# allow fails whatever the baseline says. Regenerate with `make failopen-baseline`.
set -euo pipefail

cd "$(dirname "$0")/.."

base=internal/failopen/baseline.txt
raw="$(mktemp)"
trap 'rm -f "$raw" "$raw.now" "$raw.bad"' EXIT

go run ./cmd/failopen ./... >"$raw" 2>&1 || true

# A finding carries the advice line; anything else is an allow that does not hold up.
sed "s#^$PWD/##" "$raw" | sed -n 's#^\(.*\.go\):[0-9]*:[0-9]*: failopen: \(.*\), and has no error result.*#\1: \2#p' | sort >"$raw.now"
grep 'failopen: ' "$raw" | grep -v ', and has no error result' >"$raw.bad" || true

if [ -s "$raw.bad" ]; then
	echo "failopen: an allow does not hold up, and no baseline excuses one:" >&2
	sed 's/^/  /' "$raw.bad" >&2
	exit 1
fi

if [ ! -f "$base" ]; then
	echo "failopen: $base is missing; run make failopen-baseline" >&2
	exit 1
fi

new="$(comm -23 "$raw.now" <(sort "$base") || true)"
if [ -n "$new" ]; then
	cat >&2 <<EOF
failopen: a decision below answers a store fault or a missing seam, and the
function has no error result to report the failure through, so whatever it
returns there is what every caller reads as the answer:

$(printf '%s\n' "$new" | sed 's/^/  /')

Which of the two legal answers is the permissive one is not something the pass
can work out, so it is asking rather than guessing. Either propagate the failure,
or record the verdict on the line above the return:

  //failopen:allow <func> open=<value> <adr>.md -- <why this branch stays>
EOF
	exit 1
fi

gone="$(comm -13 "$raw.now" <(sort "$base") || true)"
if [ -n "$gone" ]; then
	cat >&2 <<EOF
failopen: the baseline still lists $(printf '%s\n' "$gone" | wc -l) site(s) the pass no longer finds. It only
ever shrinks, so this is good news, but a baseline that outlives what it records
is the next stale list. Run make failopen-baseline and commit the diff.

$(printf '%s\n' "$gone" | sed 's/^/  /')
EOF
	exit 1
fi

echo "failopen: $(wc -l <"$raw.now" | tr -d ' ') known decision sites, none new; $(grep -rhco '^[[:space:]]*//failopen:allow' --include='*.go' --exclude-dir=failopen --exclude-dir=.claude . | awk -F: '{n+=$NF} END {print n+0}') recorded deliberately."
