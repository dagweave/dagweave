#!/usr/bin/env bash
# Says whether catalog/PINNED_SHA is behind the catalog repo, and goes red on one
# thing only: a commit in the gap that changed an item and names an advisory, so
# a security repin is sitting unvendored. Behind is the normal state, the pin has
# moved seven times in eight weeks, so age and commit count are a listing and
# never a verdict. Read-only; it fetches and never writes to either repo.
# Nightly rather than check, because the event happens in another repo on its own
# schedule and no per-commit gate can see it: .github/workflows/catalog-drift.yml runs it
# every night.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root" || exit 1

catalog="${CATALOG_REPO:-../catalog}"
pin_file="catalog/PINNED_SHA"

# An advisory id rather than the word CVE. The word appears in commits about the
# gate itself, and those vendor nothing.
advisory='CVE-[0-9]{4}-[0-9]+|GHSA-'

if [ ! -f "$pin_file" ]; then
	echo "catalog-drift: $pin_file is missing from this checkout." >&2
	exit 2
fi
pin="$(tr -d '[:space:]' <"$pin_file")"
if [ -z "$pin" ]; then
	echo "catalog-drift: $pin_file is empty, so there is no pin to grade." >&2
	exit 2
fi

# House doctrine: no clone and no network means nothing was compared, not a pass.
if [ ! -d "$catalog/.git" ]; then
	echo "catalog-drift: no catalog clone at $catalog, so nothing was compared."
	echo "               git clone https://github.com/dagweave/catalog.git $catalog"
	exit 0
fi

if ! git -C "$catalog" fetch --quiet origin 2>/dev/null; then
	echo "catalog-drift: cannot reach the catalog remote, so nothing was compared."
	exit 0
fi

if ! git -C "$catalog" cat-file -e "$pin^{commit}" 2>/dev/null; then
	echo "catalog-drift: $catalog has never seen $pin, so nothing was compared." >&2
	echo "               A shallow clone or a different repo would both look like this." >&2
	exit 0
fi

behind="$(git -C "$catalog" rev-list --count "$pin..origin/main" 2>/dev/null)"
if [ -z "$behind" ]; then
	echo "catalog-drift: $catalog has no origin/main, so nothing was compared." >&2
	exit 0
fi

if [ "$behind" -eq 0 ]; then
	echo "catalog-drift: the pin is origin/main, nothing to vendor."
	exit 0
fi

pinned_at="$(git -C "$catalog" log -1 --format=%ct "$pin")"
days=$(( ($(date +%s) - pinned_at) / 86400 ))

# The gap over the item bodies only. A commit touching hack/ or the README moves
# origin/main and vendors nothing.
mapfile -t items < <(git -C "$catalog" log --format='%h %ad %s' --date=short "$pin..origin/main" -- catalog/ 2>/dev/null)

echo "catalog-drift: the pin is $behind commit(s) and $days day(s) behind origin/main."
echo "               $pin pinned $(git -C "$catalog" log -1 --format=%ad --date=short "$pin")"
if [ "${#items[@]}" -eq 0 ]; then
	echo "               None of them changed an item body, so the bundle is current in substance."
else
	echo "               ${#items[@]} of them changed an item body:"
	printf '                 %s\n' "${items[@]}"
fi

mapfile -t risky < <(git -C "$catalog" log --format='%h %ad %s' --date=short -E \
	--grep="$advisory" "$pin..origin/main" -- catalog/ 2>/dev/null)

if [ "${#risky[@]}" -eq 0 ]; then
	echo "catalog-drift: behind is the normal state and nothing in the gap names an advisory."
	exit 0
fi

echo "catalog-drift: ${#risky[@]} commit(s) in the gap changed an item and name an advisory, so a" >&2
echo "       security repin is sitting unvendored and every build ships the old image:" >&2
printf '         %s\n' "${risky[@]}" >&2
echo "       Vendor it: set $pin_file to origin/main and commit that. The build writes the bundle." >&2
exit 1
