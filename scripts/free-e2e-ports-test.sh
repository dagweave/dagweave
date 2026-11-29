#!/usr/bin/env bash
# Covers the --check mode `make web-build` calls: it must refuse while this
# checkout's e2e pair is held, name the port, and never kill what it found. Kill
# mode still kills. A temp tree under $TMPDIR gives the script a cwd of its own,
# so the pair it derives belongs to no other checkout.
# Run it after editing free-e2e-ports.sh.
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
tmp="$(mktemp -d)"
pass=0
fail=0
listener=""

cleanup() {
	[ -n "$listener" ] && kill "$listener" 2>/dev/null
	rm -rf "$tmp"
}
trap cleanup EXIT

ok() {
	pass=$((pass + 1))
	echo "  ok    $1"
}
bad() {
	fail=$((fail + 1))
	echo "  FAIL  $1"
}

box="$tmp/box"
mkdir -p "$box/scripts" "$box/web"
cp "$here/free-e2e-ports.sh" "$box/scripts/"

# The pair the copy will derive, by the derivation the copy itself uses.
base="$(node -e '
  const p = process.argv[1];
  let h = 2166136261;
  for (let i = 0; i < p.length; i++) { h ^= p.charCodeAt(i); h = Math.imul(h, 16777619); }
  console.log(10000 + ((h >>> 0) % 11000) * 2);
' "$box/web")"
web=$((base + 1))

echo "test tree $box, pair $base/$web"

# Nothing is listening yet, so both modes have nothing to say.
if out="$("$box/scripts/free-e2e-ports.sh" --check 2>&1)"; then
	ok "--check passes an idle pair"
else
	bad "--check refused an idle pair: $out"
fi

# A listener on the web half stands in for a gate serving out of web/.next.
node -e 'require("net").createServer().listen(Number(process.argv[1]), "127.0.0.1")' "$web" &
listener=$!
for _ in $(seq 1 40); do
	ss -ltn 2>/dev/null | grep -q ":$web " && break
	sleep 0.25
done
if ! ss -ltn 2>/dev/null | grep -q ":$web "; then
	echo "could not bind :$web: another checkout may already own this pair; rerun" >&2
	exit 2
fi

out="$("$box/scripts/free-e2e-ports.sh" --check 2>&1)"
rc=$?
if [ "$rc" -eq 0 ]; then
	bad "--check let a held pair through"
elif [[ "$out" == *"$web"* ]]; then
	ok "--check refuses a held pair, naming :$web"
else
	bad "--check refused without naming :$web: $out"
fi

# A gate that is running must survive being asked about.
if kill -0 "$listener" 2>/dev/null; then
	ok "--check left the listener alone"
else
	bad "--check killed the listener"
fi

# Kill mode is what `make e2e` calls and it still clears the pair.
"$box/scripts/free-e2e-ports.sh" >/dev/null 2>&1
sleep 0.5
if kill -0 "$listener" 2>/dev/null; then
	bad "kill mode left :$web held"
else
	ok "kill mode still clears the pair"
	listener=""
fi

echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
