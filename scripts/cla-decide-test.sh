#!/bin/sh
# cla-decide.sh both ways: a ticked box or an exempt author passes, everything else stays pending.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
n=0

# check WANT NAME BODY [ASSOC] [LOGIN] [TYPE] [HEADREPO]: builds a fork PR unless told otherwise.
check() {
  want=$1 name=$2 body=$3 assoc=${4:-CONTRIBUTOR} login=${5:-ana-dev} type=${6:-User} head=${7:-ana-dev/repo}
  n=$((n + 1))
  jq -n --arg body "$body" --arg assoc "$assoc" --arg login "$login" --arg type "$type" --arg head "$head" \
    '{body: (if $body == "NULL" then null else $body end), author_association: $assoc,
      user: {login: $login, type: $type}, head: {repo: {full_name: $head}}, base: {repo: {full_name: "org/repo"}}}' > "$tmp/pr.json"
  got=$(scripts/cla-decide.sh "$tmp/pr.json" | jq -r .state)
  [ "$got" = "$want" ] || { echo "cla-decide-test: $name: want $want, got $got"; fail=1; }
}

box='I agree to CLA.md for this contribution and every later one, and it is my own work or I have the right to submit it.'
nl='
'

check success "ticked" "## Contributor licence agreement$nl$nl- [x] $box"
check success "ticked with capital X" "- [X] $box"
check success "ticked, box typed in lower case" "- [x] i agree to cla.md for this contribution and every later one"
check success "ticked, CRLF line endings" "$(printf 'intro\r\n\r\n- [x] %s\r\n' "$box")"
check success "ticked with a star bullet after other text" "Fixes a bug.$nl* [x] $box$nl- [ ] other"
check pending "unticked" "- [ ] $box"
check pending "box missing" "Fixes a bug."
check pending "empty body" ""
check pending "null body" "NULL"
check pending "another item ticked" "- [x] Unit tests$nl- [ ] $box"
check pending "ticked line that is only quoted" "> - [x] $box"
check pending "ticked box mid sentence" "I said - [x] $box"
check pending "ticked box in an HTML comment" "<!-- - [x] $box -->$nl- [ ] $box"
check pending "ticked box in a multi-line HTML comment" "<!--$nl- [x] $box$nl-->"
check pending "ticked box in an unclosed HTML comment" "<!-- hidden$nl- [x] $box"
check pending "ticked box in a code fence" "\`\`\`$nl- [x] $box$nl\`\`\`"
check pending "ticked box in a tilde fence" "~~~$nl- [x] $box$nl~~~"
check pending "ticked box in an unclosed code fence" "\`\`\`$nl- [x] $box"
check success "ticked box after a closed comment and fence" "<!-- note -->$nl\`\`\`$nl code$nl\`\`\`$nl- [x] $box"
check success "owner" "" OWNER maintainer
check success "member" "- [ ] $box" MEMBER maintainer
check success "collaborator" "" COLLABORATOR maintainer
check success "renovate bot by login" "" NONE "renovate[bot]"
check success "bot by type" "" NONE some-app Bot
check success "branch in this repository" "" CONTRIBUTOR owner-private User org/repo
check pending "first-time contributor, unticked" "" FIRST_TIME_CONTRIBUTOR
check pending "login that only looks like a bot" "" NONE "robot-bot"

[ "$fail" = 0 ] && echo "cla-decide-test: $n passed"
exit "$fail"
