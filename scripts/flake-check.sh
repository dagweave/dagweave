#!/usr/bin/env bash
# Asks whether flake.nix and flake.lock still evaluate, which nothing else does.
# direnv cannot be the gate: nix-direnv falls back to the last environment that
# worked and exits 0, so whoever breaks the flake keeps a green `make check`.
set -uo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 1
top="$PWD"

if ! command -v nix >/dev/null 2>&1; then
	echo "flake-check: nix is not on PATH, so nothing here can answer whether the dev shell still evaluates." >&2
	exit 1
fi

# Both systems because nothing here evaluates aarch64; --no-build because without it that costs 49s, not 2.3s.
if out="$(nix flake check --no-build --all-systems 2>&1)"; then
	echo "flake-check: flake.nix and flake.lock evaluate for both systems they declare."
	exit 0
fi

printf '%s\n' "$out" >&2
cat >&2 <<-EOF

	flake-check: the dev shell does not evaluate, and nix printed why above. Nothing
	was removed from this machine and no tool is broken: flake.nix or flake.lock in
	this tree is. Left alone it reaches main green, because no CI node runs nix and
	direnv answers 0 for it by falling back to the shell you already had.

	  git -C $top diff flake.nix flake.lock
EOF
exit 1
