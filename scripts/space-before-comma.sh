#!/usr/bin/env bash
# No space in front of a comma in the source users read.
#
# A stray space before a comma is what an em-dash removal leaves behind: strings
# shipped reading "patch the verbatim manifest , and it still round-trips." Neither
# straight-quotes.sh, gofmt nor oxlint catches it: gofmt reads no JSX text and
# oxlint has no opinion about English.
#
# Only the comma. A space before a full stop looks like the same defect and is
# not: web/src carries CSS selectors (".cm-focused .cm-selectionBackground") and
# prose about file extensions where " ." is correct, so banning it would need a
# judgement call per line.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

roots=(web/src api)
for r in "${roots[@]}"; do
	[ -d "$r" ] || {
		echo "space-before-comma: $r is missing, so this checked nothing." >&2
		exit 2
	}
done

# The character before the space must be one a word or expression ends with. That
# is what separates the defect from a JSX continuation line that opens with a
# comma, where the comma is preceded by indentation and nothing else.
# ] must be first in the bracket: anywhere else it closes the expression and the
# rest of the pattern silently becomes literal text. The control below checks that.
pattern='[]A-Za-z0-9)}"] ,'

# A positive control against THE SAME $pattern the search uses, for the reason
# straight-quotes.sh gives: a probe that exercises a replica proves the replica.
probe='the manifest , and'
if ! printf '%s' "$probe" | grep -qE "$pattern"; then
	echo "space-before-comma: the control did not match, so the search is broken and" >&2
	echo "       a clean report would mean nothing." >&2
	exit 2
fi
# And a negative control, because a pattern that matches everything also passes
# the one above. This is the shape the gate must NOT call a defect.
if printf '%s' '          , latest v3' | grep -qE "$pattern"; then
	echo "space-before-comma: the control matched a continuation line, so the search" >&2
	echo "       would fail every file that has one." >&2
	exit 2
fi

# Comment lines are not user-facing copy.
hits="$(grep -rnE "$pattern" --include='*.go' --include='*.ts' --include='*.tsx' "${roots[@]}" 2>/dev/null |
	grep -vE '^[^:]+:[0-9]+:[[:space:]]*(//|\*|/\*)' || true)"

if [ -n "$hits" ]; then
	echo "space-before-comma: a comma with a space in front of it, in copy somebody reads:" >&2
	printf '%s\n' "$hits" | sed 's/^/  /' >&2
	echo >&2
	echo "       This is what an em dash leaves behind when only the dash is deleted." >&2
	echo "       \"here , and the manifest\" wants to be \"here, and the manifest\"." >&2
	exit 1
fi

echo "space-before-comma: no comma is preceded by a space in ${roots[*]}."
