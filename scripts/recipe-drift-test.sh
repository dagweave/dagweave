#!/usr/bin/env bash
# The connector's enrol test is read at the commit the Makefile pins, so neither the
# commit a connector checkout sits on nor anything saved there and not committed
# changes the answer. Case 2 is the checkout on another commit, case 4 an uncommitted
# edit, case 5 someone asking for the working tree. Run it after editing
# recipe-drift.sh.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
log="$tmp/out"
rc=0
pass=0
fail=0

ok() {
	pass=$((pass + 1))
	echo "  ok    $1"
}
bad() {
	fail=$((fail + 1))
	echo "  FAIL  $1"
}
accepts() {
	if [ "$rc" = 0 ]; then ok "$1"; else bad "$1, but it exited $rc: $(head -3 "$log" | tr '\n' ' ')"; fi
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
	if grep -qF "$1" "$log"; then ok "$2"; else bad "$2 (nothing about \"$1\" in: $(head -3 "$log" | tr '\n' ' '))"; fi
}

box="$tmp/box"
mkdir -p "$box/scripts" "$box/web/src"
# A symlink, so the thing under test cannot drift from the thing the make target runs.
ln -sfn "$here/recipe-drift.sh" "$box/scripts/recipe-drift.sh"
modal() {
	printf 'const recipe = "https://github.com/argoproj/argo-workflows/releases/download/%s/quick-start-minimal.yaml";\n' "$1" >"$box/web/src/ConnectorsModal.tsx"
}

g() { git -c user.name=agent -c user.email=agent@example.invalid -c commit.gpgsign=false "$@"; }
origin="$tmp/origin"
mkdir -p "$origin/hack"
git init --quiet -b main "$origin"
# shellcheck disable=SC2016 # the enrol test's own parameter expansion, copied as written
enrol() {
	printf 'argo_version="${ENROL_TEST_ARGO_VERSION:-%s}"\n' "$1" >"$origin/hack/enrol-cluster-test.sh"
	g -C "$origin" add -A
	g -C "$origin" commit --quiet -m "$2"
	g -C "$origin" rev-parse HEAD
}
older_sha="$(enrol v4.0.9 'the tag before')"
pinned_sha="$(enrol v4.1.0 'the tag the pin names')"
conn="$tmp/connector"
git clone --quiet "$origin" "$conn"

ref="$pinned_sha"
run() {
	rc=0
	(cd "$box" && env "${@:2}" ./scripts/recipe-drift.sh "$1" "$ref") >"$log" 2>&1 || rc=$?
}
modal v4.1.0

echo "1. a connector at the pin whose enrol test installs the tag the recipe names"
run "$conn"
accepts "agreed, which is the everyday answer"
says "read in connector $pinned_sha" "and named the commit it read"

echo "2. the connector checkout sitting on another commit than the pin"
g -C "$conn" checkout --quiet "$older_sha"
run "$conn"
accepts "answered from the pin while the checkout sat on an older tag"
g -C "$conn" checkout --quiet main

echo "3. the pinned commit disagreeing with the recipe"
modal v4.2.0
run "$conn"
refuses "only proved to enrol against v4.1.0" "refused, naming the tag the pinned commit installs"
says "in connector $pinned_sha" "and the commit it read that tag from"
modal v4.1.0

echo "4. an uncommitted edit to the enrol test in the checkout"
# shellcheck disable=SC2016 # the enrol test's own parameter expansion, copied as written
printf 'argo_version="${ENROL_TEST_ARGO_VERSION:-v9.9.9}"\n' >"$conn/hack/enrol-cluster-test.sh"
run "$conn"
accepts "answered from the commit, so what is saved over there and not committed decides nothing"

echo "5. asking for the working tree by name"
run "$conn" RECIPE_DRIFT_ALLOW_DIRTY=1
refuses "only proved to enrol against v9.9.9" "read the uncommitted tag, which is what was asked for"
says "in the working tree at" "and said it read the working tree and not the pin"
g -C "$conn" checkout --quiet -- hack/enrol-cluster-test.sh

echo "6. a pin the clone has never fetched, and one no origin has"
fresh_sha="$(enrol v4.1.1 'a tag the clone has not seen')"
modal v4.1.1
ref="$fresh_sha"
run "$conn"
accepts "fetched the commit from the clone's origin and answered"
ref=0000000000000000000000000000000000000000
run "$conn"
refuses "is not in the history of" "a commit no origin has is a refusal, not a pass"
ref="$pinned_sha"
modal v4.1.0

echo "7. no connector checkout, and no commit to read"
run "$tmp/nowhere"
accepts "no checkout still exits 0"
says "so nothing was compared" "and still says nothing was compared"
ref=""
run "$conn"
refuses "no connector commit to read" "a checkout with no commit named and no working tree asked for is a refusal"
ref="$pinned_sha"

echo "8. the target that runs it, because a check nothing runs proves nothing"
real="$(cd "$here/.." && pwd -P)"
# shellcheck disable=SC2016 # the Makefile's own text, which make expands and this must not
if grep -qF './scripts/recipe-drift.sh "$(CONNECTOR_DIR)" "$(CONNECTOR_REF)"' "$real/Makefile"; then
	ok "the recipe-drift target passes the pinned commit"
else
	bad "the recipe-drift target no longer passes CONNECTOR_REF to scripts/recipe-drift.sh"
fi

echo
echo "$pass passed, $fail failed"
[ "$fail" = 0 ]
