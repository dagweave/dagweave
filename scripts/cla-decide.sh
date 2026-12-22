#!/bin/sh
# Decides the cla commit status for a pull request.
# Usage: cla-decide.sh PR_JSON_FILE
# Reads a pull request as the REST API returns it and prints {"state": ..., "description": ...}.
# success: the author can already push here (owner, member, collaborator, a branch in this repository)
# or is a bot, or the description has the CLA box ticked. pending: anything else, never a failure.
# The description is untrusted input. It is read only from the file, by jq, and never reaches a shell.
# A box counts only as a task list line at the start of a line, so one inside an HTML comment, a code
# fence or a block quote, or one in the middle of a sentence, does not.
set -eu
jq -c '
  def ticked:
    (. // "")
    | gsub("\r"; "")
    | gsub("<!--[\\s\\S]*?(-->|\\z)"; "")
    | gsub("(^|\n) {0,3}(```|~~~)[\\s\\S]*?(\n {0,3}\\2[^\n]*|\\z)"; "\n")
    | test("(^|\n) {0,3}[-*+] +\\[x\\] +I agree to CLA\\.md for this contribution and every later one"; "i");
  (.user.login // "") as $login
  | if ((.author_association // "") | IN("OWNER", "MEMBER", "COLLABORATOR"))
       or ($login | endswith("[bot]")) or ((.user.type // "") == "Bot")
       or ((.head.repo.full_name // "head") == (.base.repo.full_name // "base"))
    then {state: "success", description: "No CLA tick needed: \($login) can already push here or is a bot"}
    elif (.body | ticked) then {state: "success", description: "CLA accepted by ticking the box"}
    else {state: "pending", description: "Tick the CLA box in the pull request description"} end
' "$1"
