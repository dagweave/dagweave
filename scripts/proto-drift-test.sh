#!/usr/bin/env bash
# Case 3 is a connector checkout a commit behind the protos dagweave just copied.
# The check reads the commit the Makefile pins, so where a working tree sits, and
# what is half edited in it, must change nothing. Case 6 asks for the working tree
# by name. Case 8 is the hand-off to the connector's CI, which exits 0 and so has
# to be read for its words. Case 9 asks the real script about a clone of the real
# connector.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
log="$tmp/out"
rc=0
pass=0
fail=0
skipped=0

ok() {
	pass=$((pass + 1))
	echo "  ok    $1"
}
bad() {
	fail=$((fail + 1))
	echo "  FAIL  $1"
}
skip() {
	skipped=$((skipped + 1))
	echo "  skip  $1"
}

# The script roots itself off its own path, so it has to be run from a tree, not called.
ref=""
run() {
	rc=0
	(cd "$2" && env "${@:3}" ./scripts/proto-drift.sh "$1" "$ref") >"$log" 2>&1 || rc=$?
}

accepts() {
	if [ "$rc" = 0 ]; then
		ok "$1"
	else
		bad "$1, but it exited $rc: $(head -2 "$log" | tr '\n' ' ')"
	fi
}
refuses() {
	if [ "$rc" = 0 ]; then
		bad "$2, but it let it through"
	elif grep -qF "$1" "$log"; then
		ok "$2"
	else
		bad "$2: refused for the wrong reason: $(head -3 "$log" | tr '\n' ' ')"
	fi
}
says() {
	if grep -qF "$1" "$log"; then ok "$2"; else bad "$2 (nothing about \"$1\" in: $(head -2 "$log" | tr '\n' ' '))"; fi
}
printed_a_diff() { grep -q '^--- ' "$log"; }

v1=proto/dagweave/connector/v1
box="$tmp/box"
mkdir -p "$box/scripts" "$box/$v1"
# A symlink, so the thing under test cannot drift from the thing the make target runs.
ln -sfn "$here/proto-drift.sh" "$box/scripts/proto-drift.sh"

g() { git -c user.name=agent -c user.email=agent@example.invalid -c commit.gpgsign=false "$@"; }

# The connector's origin, and the clone of it a developer has beside dagweave.
origin="$tmp/origin"
mkdir -p "$origin/$v1" "$origin/internal"
git init --quiet -b main "$origin"
echo 'module github.com/dagweave/connector' >"$origin/go.mod"
echo 'package internal' >"$origin/internal/run.go"

older='message Ack { string run_id = 1; }'
pinned='message Ack { string run_id = 1; bool accepted = 2; }'
newer='message Ack { string run_id = 1; bool accepted = 2; string why = 3; }'
commit() {
	printf '%s\n' "$1" >"$origin/$v1/connector.proto"
	g -C "$origin" add -A
	g -C "$origin" commit --quiet -m "$2"
	g -C "$origin" rev-parse HEAD
}
older_sha="$(commit "$older" 'the contract before the change')"
pinned_sha="$(commit "$pinned" 'the contract dagweave copied')"

conn="$tmp/connector"
git clone --quiet "$origin" "$conn"

vendor() { printf '%s\n' "$1" >"$box/$v1/connector.proto"; }
vendor "$pinned"
ref="$pinned_sha"

echo "1. a connector at the pin, and a vendored copy that matches it"
run "$conn" "$box"
accepts "said nothing wrong, which is the everyday answer"
says "matches connector $pinned_sha" "and named the commit it compared against"

echo "2. a vendored copy that is not what the pinned commit holds"
vendor "$older"
run "$conn" "$box"
refuses "differs from connector $pinned_sha" "refused, naming the commit, and this is the drift the check exists for"
if printed_a_diff; then
	ok "printed the diff, because there is something to read"
else
	bad "refused real drift without showing it"
fi
says "CONNECTOR_REF" "and said which line moves when the copy was deliberate"
vendor "$pinned"

echo "3. the connector's working tree sitting on another commit than the pin"
g -C "$conn" checkout --quiet "$older_sha"
run "$conn" "$box"
accepts "answered from the pinned commit while the checkout sat behind it, which is 11 September"
newer_sha="$(commit "$newer" 'a later contract nobody has copied')"
g -C "$conn" fetch --quiet origin
g -C "$conn" checkout --quiet "$newer_sha"
run "$conn" "$box"
accepts "and while it sat ahead of it"
g -C "$conn" checkout --quiet "$pinned_sha"

echo "4. somebody mid-edit in the connector's protos"
printf '%s\n' "$newer" >"$conn/$v1/connector.proto"
run "$conn" "$box"
accepts "answered from the commit, so what is saved over there and not committed decides nothing"
if printed_a_diff; then
	bad "printed a diff of somebody's work in progress"
else
	ok "printed no diff of it"
fi
g -C "$conn" checkout --quiet -- "$v1/connector.proto"

echo "5. a pin the connector clone has never fetched"
ahead="$tmp/ahead"
g clone --quiet "$origin" "$ahead"
fresh_sha="$(commit "$newer
// fresh" 'a commit made after the clone')"
printf '%s\n' "$newer" '// fresh' >"$box/$v1/connector.proto"
ref="$fresh_sha"
run "$ahead" "$box"
accepts "fetched it from the clone's origin and answered"
ref="0000000000000000000000000000000000000000"
run "$ahead" "$box"
refuses "is not in the history of" "and a commit no origin has is a refusal, not a pass"
ref="$pinned_sha"
vendor "$pinned"

echo "6. asking for the working tree by name, which is the middle of a copy-back"
printf '%s\n' "$newer" >"$conn/$v1/connector.proto"
run "$conn" "$box" PROTO_DRIFT_ALLOW_DIRTY=1
refuses "differs from the working tree at" "got the diff against the uncommitted tree, which is what they asked for"
says "as it stands rather than connector $pinned_sha" "and said it read the working tree and not the pin"
vendor "$newer"
run "$conn" "$box" PROTO_DRIFT_ALLOW_DIRTY=1
accepts "and green once the copy back is done"
run "$conn" "$box"
refuses "differs from connector $pinned_sha" "while without asking, the same copy is drift from the pin until CONNECTOR_REF moves"
vendor "$pinned"
g -C "$conn" checkout --quiet -- "$v1/connector.proto"

echo "7. an exported tree, which is a directory with no .git anywhere in it"
exported="$tmp/exported"
mkdir -p "$exported"
g -C "$conn" archive "$pinned_sha" | tar -x -C "$exported"
run "$exported" "$box"
refuses "A tree" "without history there is no commit to read, and it says how to read the tree instead"
run "$exported" "$box" PROTO_DRIFT_ALLOW_DIRTY=1
accepts "which it then answers"
vendor "$older"
run "$exported" "$box" PROTO_DRIFT_ALLOW_DIRTY=1
refuses "differs from the working tree at" "and still refuses real drift there"
vendor "$pinned"

echo "8. the hand-off to the connector's CI, and the errors that come before it"
vendor "$older"
run "$conn" "$box" PROTO_DRIFT_GATED_BY_CONNECTOR_CI=1
accepts "stood down where the connector's CI is the gate"
if grep -qF "not run here, and not skipped" "$log"; then
	ok "said it did not run, in the one place a skip would have said nothing"
else
	bad "exited 0 without saying the check moved: $(cat "$log")"
fi
if grep -qF "make proto-drift DAGWEAVE_DIR=../dagweave" "$log"; then
	ok "named the command the other repo runs, so the claim can be checked"
else
	bad "did not name what runs over there: $(cat "$log")"
fi
if printed_a_diff; then
	bad "printed a diff of a comparison it just said it had not made"
else
	ok "printed no diff, having compared nothing"
fi
run "$conn" "$box" PROTO_DRIFT_GATED_BY_CONNECTOR_CI=0
refuses "differs from" "any other value is not an exemption, so a truthiness test cannot creep in"
run "$conn" "$box" SKIP_PROTO_DRIFT=1
refuses "differs from" "and the old silent exemption exempts nothing now"
vendor "$pinned"
run "$tmp/nowhere" "$box"
refuses "no connector checkout" "a missing tree is still the first thing it says"
run "$tmp" "$box"
refuses "is not a connector checkout" "and a tree that is not the connector is still the second"

real="$(cd "$here/.." && pwd -P)"
pin="$(sed -nE 's/^CONNECTOR_REF \?= ([0-9a-f]+)$/\1/p' "$real/Makefile")"

echo "9. the real script in this repo, against a clone of the real connector at the Makefile's pin"
# The same tree the Makefile resolves: beside the main checkout, not beside a worktree.
shared="$(cd "$here" && cd "$(git rev-parse --git-common-dir 2>/dev/null)" 2>/dev/null && cd .. && pwd -P)"
upstream="$shared/../connector"
if [ ! -d "$upstream/.git" ]; then
	skip "no connector checkout beside $real, so there is nothing real to clone"
else
	clone="$tmp/real-connector"
	git clone --quiet --no-hardlinks "$upstream" "$clone"
	# Fetches go where the shared checkout's own would, and nothing here touches that checkout.
	git -C "$clone" remote set-url origin "$(git -C "$upstream" remote get-url origin)"
	rc=0
	"$here/proto-drift.sh" "$clone" "$pin" >"$log" 2>&1 || rc=$?
	accepts "the vendored protos match the real connector at the pin"
	# The real proto files, not a two-line stand-in, edited and not committed.
	printf '\n// wip\n' >>"$clone/$v1/connector.proto"
	rc=0
	"$here/proto-drift.sh" "$clone" "$pin" >"$log" 2>&1 || rc=$?
	accepts "and still match with a real proto file edited in the clone's working tree"
fi

echo "10. the target that runs it, because a check nothing runs proves nothing"
# shellcheck disable=SC2016 # the Makefile's own text, which make expands and this must not
if grep -qF './scripts/proto-drift.sh "$(CONNECTOR_DIR)" "$(CONNECTOR_REF)"' "$real/Makefile"; then
	ok "the proto-drift target runs this script with the pinned commit"
else
	bad "the proto-drift target no longer passes CONNECTOR_REF to scripts/proto-drift.sh"
fi
if [ "${#pin}" = 40 ]; then
	ok "and CONNECTOR_REF is a whole commit, which cannot move under anybody"
else
	bad "CONNECTOR_REF is '$pin', and anything but a full commit is a pin that can move"
fi

echo
echo "$pass passed, $fail failed, $skipped skipped"
[ "$fail" = 0 ]
