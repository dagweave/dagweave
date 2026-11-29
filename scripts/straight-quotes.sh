#!/usr/bin/env bash
# No curly quotation marks in the source users read.
#
# Curly apostrophes get into user-visible strings by paste: the same sentence
# template existed in both flavours, and nothing stops them coming back one paste
# at a time.
#
# This bans the four characters outright instead of judging context, because there
# is no correct use of a curly quote in this codebase and a rule with no exceptions
# needs no allowlist. Em dashes are not banned here: the empty-cell glyph in tables
# and the separator in some dropdown labels are typography, so banning them would
# need a judgement call per line.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

# Source a person reads on screen. Docs are excluded: they are prose for
# maintainers, not copy for users.
roots=(web/src api)
for r in "${roots[@]}"; do
	[ -d "$r" ] || { echo "straight-quotes: $r is missing, so this checked nothing." >&2; exit 2; }
done

# Alternation of whole sequences, not a bracket of bytes, and LC_ALL=C so every
# environment reads it the same way. Written as [\xe2\x80\x98...], the bracket means
# the four characters under a UTF-8 locale but any one of those bytes under a C
# locale, where it matches every em dash, ellipsis and arrow in the tree. Three
# bytes at a time cannot be misread by either.
export LC_ALL=C
pattern="$(printf '\xe2\x80\x98|\xe2\x80\x99|\xe2\x80\x9c|\xe2\x80\x9d')"

# A positive control run against the same $pattern the search below uses. Probing
# a separate copy of the expression would prove the copy works and say nothing
# about the search: with $pattern broken to match nothing, the tree would read
# clean. The bytes are spelled out so no editor can straighten them.
probe="$(printf 'it\xe2\x80\x99s')"
if ! printf '%s' "$probe" | grep -qE "$pattern"; then
	echo "straight-quotes: the pattern no longer matches a known curly apostrophe," >&2
	echo "       so it would have found nothing and called the tree clean." >&2
	exit 2
fi
hits="$(grep -rnE "$pattern" "${roots[@]}" 2>/dev/null || true)"

if [ -z "$hits" ]; then
	echo "straight-quotes: no curly quotation marks in ${roots[*]}."
	exit 0
fi

echo "straight-quotes: curly quotation marks are back." >&2
echo >&2
printf '%s\n' "$hits" | head -20 >&2
cat >&2 <<-EOF

	These arrive by pasting from somewhere that straightens quotes for you, and
	they read as a different hand from the text around them. Replace with ' and ".
EOF
exit 1
