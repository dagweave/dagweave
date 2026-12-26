#!/usr/bin/env bash
# Kills whatever is still listening on this checkout's e2e port pair.
#
# Playwright's webServer children outlive a `make e2e` that dies, which happens
# often when several checkouts share a machine. The next run then fails with
# "already used, make sure that nothing is running on the port". Ports derive from
# the checkout path, so this only reaches processes belonging to this working tree.
# --check asks instead.
set -uo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 1

# The same FNV-1a over cwd that web/playwright.config.ts uses to pick its pair.
fnv() {
	node -e '
  const p = process.argv[1];
  let h = 2166136261;
  for (let i = 0; i < p.length; i++) { h ^= p.charCodeAt(i); h = Math.imul(h, 16777619); }
  console.log(10000 + ((h >>> 0) % 11000) * 2);
' "$1"
}

base="$(fnv "$PWD/web")"
# The signed-in suite runs a second pair, seeded the way e2e-authed/authed.ts
# seeds it: the same cwd with ":authed" after it. An orphan there wedges the next
# run exactly as one on the first pair does.
authed_base="$(fnv "$PWD/web:authed")"
# And the usage pair, seeded in e2e-usage/usage.ts.
usage_base="$(fnv "$PWD/web:usage")"

# --check asks the question instead of answering it, for `make web-build`.
if [ "${1:-}" = "--check" ]; then
	# Fail open: a gate that cannot derive the pair must not block every build.
	case "$base" in '' | *[!0-9]*) exit 0 ;; esac
	for port in "$base" $((base + 1)) "$authed_base" $((authed_base + 1)) "$usage_base" $((usage_base + 1)); do
		ss -ltn 2>/dev/null | grep -q ":$port " || continue
		cat >&2 <<-EOF
			free-e2e-ports: :$port is this checkout's e2e pair and something is on it.
			Building web/ now would replace .next under a running gate, which leaves the
			page answering 200 while every JS chunk turns 500. Every test after that point
			fails at the 5s expect timeout, which reads like contention and is not.

			Wait for \`make e2e\` to finish. If it is left over from a run that was killed:
			  ./scripts/free-e2e-ports.sh
		EOF
		exit 1
	done
	exit 0
fi

for port in "$base" $((base + 1)) "$authed_base" $((authed_base + 1)) "$usage_base" $((usage_base + 1)); do
	pid="$(ss -ltnp 2>/dev/null | grep ":$port " | grep -oP 'pid=\K[0-9]+' | head -1)"
	[ -n "$pid" ] || continue
	echo "free-e2e-ports: killing $pid, still on :$port from an earlier run"
	kill "$pid" 2>/dev/null || true
done

for _ in $(seq 1 10); do
	ss -ltn 2>/dev/null | grep -qE ":($base|$((base + 1))|$authed_base|$((authed_base + 1))|$usage_base|$((usage_base + 1))) " || exit 0
	sleep 0.5
done

echo "free-e2e-ports: one of :$base :$((base + 1)) :$authed_base :$((authed_base + 1)) :$usage_base :$((usage_base + 1)) is still held; look before rerunning" >&2
exit 1
