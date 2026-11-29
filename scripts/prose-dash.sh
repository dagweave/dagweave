#!/usr/bin/env bash
# No em dash inside a Go string a user reads.
#
# Go only. straight-quotes.sh does not ban em dashes in web source, because the
# empty-cell glyph in tables and the separator in dropdown labels are typography.
# Go has no such case: every em dash in a Go string is prose punctuation in an
# error or a notification, so the rule needs no allowlist, and a rule with no
# exceptions is one nobody switches off.
#
# What this cannot see: JSX text, where the legitimate separators live; the React
# string literals, ungated for the same reason; and _test.go, where assertion
# messages are not user-facing. fidelity/ is also out: its sentences are guidance
# for whoever runs the report, not product copy.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

# registry is checked with api and cmd because the palette's own prose lives there:
# node descriptions returned straight from a method, such as "Pause the workflow
# for manual approval or a fixed duration.", read by a user picking a node.
roots=(api cmd registry)
for r in "${roots[@]}"; do
	[ -d "$r" ] || {
		echo "prose-dash: $r is missing, so this checked nothing." >&2
		exit 2
	}
done

em=$'—'

# A positive control against the same search the sweep runs, for the reason
# straight-quotes.sh gives: a probe that exercises a replica proves the replica.
probe="errors.New(\"connector is offline ${em} is it running?\")"
if ! printf '%s' "$probe" | grep -qF "$em"; then
	echo "prose-dash: the control did not match, so the search is broken and a" >&2
	echo "       clean report would mean nothing." >&2
	exit 2
fi
# And a negative control: a comment is not user-facing text, and the sweep must
# not call one a defect.
if printf '%s' "// the PR head commit ${em} what a CI workflow tests" |
	grep -vE '^[[:space:]]*(//|\*|/\*)' | grep -qF "$em"; then
	echo "prose-dash: the control matched a comment line, so the search would fail" >&2
	echo "       every file that explains itself." >&2
	exit 2
fi

# Comment lines out, test files out. Then keep only lines where the dash is
# inside a double-quoted or backquoted literal rather than in a trailing comment.
hits="$(grep -rnF "$em" --include='*.go' "${roots[@]}" 2>/dev/null |
	grep -vE '^[^:]+_test\.go:' |
	grep -vE '^[^:]+:[0-9]+:[[:space:]]*(//|\*|/\*)' |
	grep -E "\"[^\"]*${em}|\`[^\`]*${em}" |
	grep -vE "//[^\"\`]*${em}" || true)"

if [ -n "$hits" ]; then
	echo "prose-dash: an em dash in a Go string somebody reads on screen:" >&2
	printf '%s\n' "$hits" | sed 's/^/  /' >&2
	echo >&2
	echo "       A full stop or a colon reads the same and survives a screenshot." >&2
	echo "       \"is offline ${em} is it running?\" wants \"is offline. Is it running?\"." >&2
	exit 1
fi

skipped="$(grep -rlF "$em" --include='*_test.go' "${roots[@]}" 2>/dev/null | wc -l | tr -d ' ')"
echo "prose-dash: no em dash in a Go string in ${roots[*]}."
echo "prose-dash: not looked at: JSX text, web/src literals, and ${skipped} test files."
