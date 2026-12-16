#!/usr/bin/env bash
# Drives scripts/catalog-drift.sh against stub catalog repos, one per case, so
# every branch it exists to take is shown taking it. The two that matter are 8
# and 9: an advisory id in a commit that vendors nothing, and the bare word CVE
# in a commit about the gate. Both are the noise that would have made this red
# on ordinary days, and both must stay green. Run it after editing the script.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
pass=0
fail=0

ok() {
	pass=$((pass + 1))
	echo "  ok    $1"
}
bad() {
	fail=$((fail + 1))
	echo "  FAIL  $1"
	[ -n "${2:-}" ] && printf '        %s\n' "$2"
}

git_quiet() { git -c init.defaultBranch=main -c user.name=t -c user.email=t@t "$@" >/dev/null 2>&1; }

# A dagweave checkout holding only what the script reads.
build_repo() {
	rm -rf "$tmp/repo"
	mkdir -p "$tmp/repo/scripts" "$tmp/repo/catalog"
	cp "$here/catalog-drift.sh" "$tmp/repo/scripts/"
}

# A catalog clone whose origin/main is ahead of its first commit by the commits
# named in $@, each "path|subject". The first commit's sha becomes the pin.
build_catalog() {
	rm -rf "$tmp/cat" "$tmp/remote"
	mkdir -p "$tmp/remote"
	git_quiet init "$tmp/remote"
	mkdir -p "$tmp/remote/catalog"
	echo base >"$tmp/remote/catalog/item.yaml"
	git_quiet -C "$tmp/remote" add -A
	git_quiet -C "$tmp/remote" commit -m "base"
	pin="$(git -C "$tmp/remote" rev-parse HEAD)"
	for spec in "$@"; do
		path="${spec%%|*}"
		subject="${spec#*|}"
		mkdir -p "$tmp/remote/$(dirname "$path")"
		echo "$RANDOM" >>"$tmp/remote/$path"
		git_quiet -C "$tmp/remote" add -A
		git_quiet -C "$tmp/remote" commit -m "$subject"
	done
	git_quiet clone "$tmp/remote" "$tmp/cat"
	echo "$pin" >"$tmp/repo/catalog/PINNED_SHA"
}

run() { CATALOG_REPO="$tmp/cat" "$tmp/repo/scripts/catalog-drift.sh" >"$tmp/out" 2>&1; echo $?; }

expect() {
	name="$1"
	want_exit="$2"
	want_text="$3"
	got_exit="$4"
	if [ "$got_exit" != "$want_exit" ]; then
		bad "$name" "exit $got_exit, wanted $want_exit: $(head -1 "$tmp/out")"
		return
	fi
	if ! grep -q "$want_text" "$tmp/out"; then
		bad "$name" "no line matching '$want_text' in: $(head -3 "$tmp/out" | tr '\n' ' ')"
		return
	fi
	ok "$name"
}

echo "catalog-drift-test:"

# 1. Nothing to compare against.
build_repo
echo deadbeef >"$tmp/repo/catalog/PINNED_SHA"
rm -rf "$tmp/cat"
expect "no clone is not a pass" 0 "nothing was compared" "$(run)"

# 2. A clone whose remote has gone.
build_repo
build_catalog "catalog/item.yaml|fix: something"
rm -rf "$tmp/remote"
expect "no network is not a pass" 0 "nothing was compared" "$(run)"

# 3. A clone that has never seen the pin.
build_repo
build_catalog "catalog/item.yaml|fix: something"
echo "0000000000000000000000000000000000000000" >"$tmp/repo/catalog/PINNED_SHA"
expect "an unknown pin is not a pass" 0 "never seen" "$(run)"

# 4. The healthy day.
build_repo
build_catalog
expect "the pin is origin/main" 0 "nothing to vendor" "$(run)"

# 5. Ahead, but nothing an item body would notice.
build_repo
build_catalog "README.md|docs: reword the readme"
expect "behind on prose only" 0 "current in substance" "$(run)"

# 6. Ahead over item bodies, which is the normal state.
build_repo
build_catalog "catalog/item.yaml|feat: a new item"
expect "behind over items is a listing" 0 "normal state" "$(run)"

# 7. The one escalation.
build_repo
build_catalog "catalog/item.yaml|fix: repin off CVE-2026-14456, a HIGH openssl advisory"
expect "an unvendored security repin is red" 1 "sitting unvendored" "$(run)"

# 8. The same id, in a commit that vendors nothing.
build_repo
build_catalog "hack/scan.sh|fix: record CVE-2026-14456 as accepted until upstream rebuilds"
expect "an advisory outside catalog/ stays green" 0 "current in substance" "$(run)"

# 9. The word without an id, which is how commits about the gate read.
build_repo
build_catalog "catalog/item.yaml|feat: the CVE gate grades a branch again"
expect "the bare word CVE stays green" 0 "normal state" "$(run)"

# 10. The other identifier.
build_repo
build_catalog "catalog/item.yaml|fix: bump past GHSA-abcd-1234-wxyz"
expect "a GHSA id is red too" 1 "sitting unvendored" "$(run)"

# 11 and 12. A pin this cannot grade at all.
build_repo
build_catalog
rm -f "$tmp/repo/catalog/PINNED_SHA"
expect "a missing pin is a repo error" 2 "is missing" "$(run)"

build_repo
build_catalog
: >"$tmp/repo/catalog/PINNED_SHA"
expect "an empty pin is a repo error" 2 "is empty" "$(run)"

echo "catalog-drift-test: $pass passed, $fail failed."
[ "$fail" -eq 0 ]
