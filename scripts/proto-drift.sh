#!/usr/bin/env bash
# Diffs this repo's vendored connector protos against the connector repo, which
# owns them (proto/README.md), and fails on any difference. `make proto-drift` runs
# it; `make check` and this repo's workflows do not, and the gate is in the
# connector's CI. It reads the connector at the commit the Makefile pins, out of
# that clone's history, so the commit a shared checkout happens to sit on decides
# nothing. A missing connector fails instead of skipping, because a green run
# without the other tree hid a divergence. Where the connector's CI runs the diff,
# this one exits 0 and says so.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root" || exit 1

dir="${1:?usage: $0 <connector-dir> <connector-commit>}"
ref="${2:?usage: $0 <connector-dir> <connector-commit>}"

fail() {
  echo "proto-drift: $1" >&2
  exit 1
}

# Set only in a CI that runs the diff from the connector's side.
if [ "${PROTO_DRIFT_GATED_BY_CONNECTOR_CI:-}" = "1" ]; then
  echo "proto-drift: not run here, and not skipped. The gate is in the connector's CI:
       dagweave/connector .github/workflows/check.yml is the file, and its 'proto-drift'
       job, which clones this repo, is where the diff runs, with
       'make proto-drift DAGWEAVE_DIR=../dagweave'. That side has both trees and a
       token for this one while this runner has neither." >&2
  exit 0
fi

[ -d "$dir" ] || fail "no connector checkout at $dir.
       Clone github.com/dagweave/connector beside this repo, or pass CONNECTOR_DIR=<path>."

abs="$(cd "$dir" && pwd -P)"
module="$(awk '$1 == "module" { print $2; exit }' "$abs/go.mod" 2>/dev/null)"
[ "$module" = github.com/dagweave/connector ] ||
  fail "$abs is not a connector checkout: its go.mod declares module '$module'."

if [ "${PROTO_DRIFT_ALLOW_DIRTY:-}" = "1" ]; then
  # Asked for by name, for the middle of a copy-back when the edits are not committed yet.
  echo "proto-drift: reading $abs/proto/dagweave as it stands rather than connector $ref, because PROTO_DRIFT_ALLOW_DIRTY=1." >&2
  theirs="$abs/proto/dagweave"
  what="the working tree at $abs"
else
  # Fetched when this clone has not seen the commit.
  git -C "$abs" cat-file -e "$ref^{commit}" 2>/dev/null || git -C "$abs" fetch --quiet origin
  git -C "$abs" cat-file -e "$ref^{commit}" 2>/dev/null ||
    fail "connector commit $ref is not in the history of $abs, even after fetching its origin.
       CONNECTOR_REF in the Makefile names the commit proto/dagweave was copied from. A tree
       with no git history can only be read as it stands, with PROTO_DRIFT_ALLOW_DIRTY=1."
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  git -C "$abs" archive "$ref" proto/dagweave | tar -x -C "$tmp" ||
    fail "could not read proto/dagweave out of connector $ref in $abs."
  theirs="$tmp/proto/dagweave"
  what="connector $ref"
fi

diff -ru proto/dagweave "$theirs" ||
  fail "proto/dagweave differs from $what (diff above).
       The connector repo owns these files. Edit them there, copy the tree back
       here, and move the github.com/dagweave/connector require in go.mod and
       CONNECTOR_REF in the Makefile to the connector commit you copied from, in
       the same commit as the copy."

echo "proto-drift: proto/dagweave matches $what."
