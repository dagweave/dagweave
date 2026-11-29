#!/usr/bin/env bash
# Standing dependency-scan gate. Run via `make security`; SECURITY.md is the writeup.
#
# Fails on HIGH/CRITICAL findings only:
#   - govulncheck ./...                    Go stdlib + module CVEs actually reachable from our code
#   - npm audit --audit-level=high (web/)  JS deps; moderate and low findings do not fail the gate
#
# govulncheck runs in -json mode and the script parses it: a finding gates the build
# only when it is reachable (the vulnerable symbol is called, so its trace has a
# top frame with a function), which is what govulncheck's text mode reports as
# "Vulnerability #N". Reachable findings whose IDs are listed in
# .security/govulncheck-allowlist.txt are an accepted baseline: they are
# printed as informational but subtracted before deciding pass/fail. Anything
# reachable and not allowlisted fails the gate. See SECURITY.md for the allowlist
# mechanism.
#
# Self-test: remove any single ID from the allowlist and re-run. The now-unaccepted
# reachable finding lands in the "new" set and the script exits non-zero. Restore
# the line to go green again.
#
# Kept out of `make check`: dependency advisories move independently of our code,
# so folding them into the fast pre-push gate would make it flaky. When this gate
# surfaces a new finding, triage it by severity.
#
# govulncheck/jq are resolved from PATH and fall back to nixpkgs for the local nix
# dev shell, which ships go but not these tools.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
allowlist="$repo_root/.security/govulncheck-allowlist.txt"
status=0

# No CI image carries both toolchains, so each half runs alone too.
half="${1:-both}"
ran="Go and npm halves"
clean="no new HIGH/CRITICAL beyond the accepted baseline"
case "$half" in
  go) ran="Go half" ;;
  web) ran="npm half"; clean="no HIGH/CRITICAL" ;;
  both) ;;
  *) echo "usage: ${0##*/} [go|web]" >&2; exit 2 ;;
esac

# Tool resolvers: use PATH if present, else `nix run nixpkgs#<pkg>`.
# nixpkgs pins govulncheck 1.1.4, too old to read go.mod's go 1.26.5 directive.
run_govulncheck() {
  if command -v govulncheck >/dev/null 2>&1; then govulncheck "$@";
  else go run golang.org/x/vuln/cmd/govulncheck@latest "$@"; fi
}
run_jq() {
  if command -v jq >/dev/null 2>&1; then jq "$@";
  else nix run nixpkgs#jq -- "$@"; fi
}

if [ "$half" != web ]; then
echo "== govulncheck ./... =="
gv_json="$(mktemp)"
gv_err="$(mktemp)"
trap 'rm -f "$gv_json" "$gv_err"' EXIT
# -json exits 0 even when vulns are found; a non-zero exit here means the TOOL failed.
if ! run_govulncheck -json ./... >"$gv_json" 2>"$gv_err"; then
  echo "govulncheck failed to run:"
  cat "$gv_err" >&2
  exit 2
fi

# Reachable findings = those whose trace top frame names a called function. This is the
# set govulncheck's text mode reports as actionable "Vulnerability #N" entries.
reachable="$(run_jq -rs '[.[]|select(.finding)|.finding|select(.trace[0].function!=null)|.osv]|unique|.[]' "$gv_json" | sort -u)"

# Accepted baseline = first GO-YYYY-NNNN token on each non-comment allowlist line.
accepted="$(grep -vE '^[[:space:]]*#' "$allowlist" 2>/dev/null | grep -oE 'GO-[0-9]{4}-[0-9]+' | sort -u)"

# New/actionable = reachable minus accepted; informational = reachable AND accepted.
new_ids="$(comm -23 <(printf '%s\n' "$reachable" | grep -E '^GO-') <(printf '%s\n' "$accepted"))"
accepted_present="$(comm -12 <(printf '%s\n' "$reachable" | grep -E '^GO-') <(printf '%s\n' "$accepted"))"

if [ -n "$accepted_present" ]; then
  echo "accepted baseline (informational, allowlisted in .security/govulncheck-allowlist.txt):"
  # shellcheck disable=SC2086 # splitting on whitespace is how one id per line happens
  printf '  %s\n' $accepted_present
fi
if [ -n "$new_ids" ]; then
  echo "NEW reachable vulnerabilities (NOT allowlisted):"
  # shellcheck disable=SC2086 # same as above, one id per line
  printf '  %s\n' $new_ids
  echo "  -> run 'govulncheck ./...' for call stacks; SECURITY.md says how to triage."
  status=1
else
  echo "no new reachable Go vulnerabilities beyond the accepted baseline."
fi
echo
fi

if [ "$half" != go ]; then
echo "== npm audit --audit-level=high (web/) =="
( cd "$repo_root/web" && npm audit --audit-level=high ) || status=1
echo
fi

if [ "$status" -ne 0 ]; then
  echo "security gate: FAIL. The $ran found new HIGH/CRITICAL above. SECURITY.md says how to triage."
else
  echo "security gate: PASS. The $ran found $clean."
fi
exit "$status"
