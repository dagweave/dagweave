#!/usr/bin/env bash
# Writes catalog/bundle.json from the dagweave/catalog commit catalog/PINNED_SHA
# names. The bundle is never committed, so a Renovate bump of the pin is the whole
# change and nobody regenerates anything by hand.
# --if-stale leaves a bundle already written from this pin alone, so a CI step with
# no catalog clone can run make after the step that wrote it.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

if_stale=
case "${1:-}" in
'') ;;
--if-stale) if_stale=1 ;;
*)
	echo "catalog-bundle: usage: catalog-bundle.sh [--if-stale]" >&2
	exit 2
	;;
esac

pin="$(tr -d '[:space:]' <catalog/PINNED_SHA)"
if [ -n "$if_stale" ] && grep -qs "\"catalogSha\": \"$pin\"" catalog/bundle.json; then
	exit 0
fi

# In the git dir, where git keeps a submodule's repo, so every worktree shares one clone.
repo="${CATALOG_REPO:-$(git rev-parse --path-format=absolute --git-common-dir)/catalog}"
if [ ! -e "$repo" ]; then
	tmp="$(mktemp -d "$repo.XXXXXX")"
	git clone --quiet --no-checkout https://github.com/dagweave/catalog.git "$tmp"
	# Another worktree may have cloned it meanwhile, and either clone will do.
	mv -T "$tmp" "$repo" 2>/dev/null || rm -rf "$tmp"
fi
# A pin Renovate just moved is usually newer than the clone. sync-catalog names it if this misses.
git -C "$repo" cat-file -e "$pin^{commit}" 2>/dev/null || git -C "$repo" fetch --quiet origin || true

go run ./cmd/sync-catalog -repo "$repo"
