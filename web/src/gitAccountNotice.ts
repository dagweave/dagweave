// What the four screens that read GET /api/git/repos say when the list they got
// is not the whole list. It is one function so the screens agree about what an
// empty list means.

import type { UnreachableAccount } from "./types";

// repoLoadFailedNotice covers the whole failure: nothing came back, so nothing
// is known. Callers must not render this as an empty list, which would read
// as a fact about the user's GitHub and not a failure on the way to it.
export const repoLoadFailedNotice =
  "Couldn't load your repositories from GitHub. The problem is on our side, so try again in a minute.";

// unreachableAccountNotice names the connected accounts missing from a list that
// otherwise worked, and says what to do about each kind. Null when nothing is
// missing, so a caller can render it or not without a length check.
export function unreachableAccountNotice(
  unreachable: UnreachableAccount[],
): string | null {
  const gone = unreachable
    .filter((u) => u.reason === "uninstalled")
    .map((u) => u.account);
  const slow = unreachable
    .filter((u) => u.reason === "timeout")
    .map((u) => u.account);
  // Refused stays the catch-all, so a reason nobody here knows yet still lands somewhere.
  const refused = unreachable
    .filter((u) => u.reason !== "uninstalled" && u.reason !== "timeout")
    .map((u) => u.account);

  const parts: string[] = [];
  if (gone.length > 0) {
    parts.push(
      `The Dagweave app is no longer installed on ${gone.join(", ")}, ` +
        `so ${gone.length === 1 ? "its" : "their"} repositories aren't listed. ` +
        `Reconnect ${gone.length === 1 ? "it" : "them"} under Git integration.`,
    );
  }
  if (refused.length > 0) {
    parts.push(
      `GitHub didn't answer for ${refused.join(", ")} (usually a rate limit or a ` +
        `suspended installation), so ${refused.length === 1 ? "its" : "their"} repositories ` +
        `aren't listed. Try again in a minute.`,
    );
  }
  if (slow.length > 0) {
    parts.push(
      `Reading ${slow.join(", ")} took too long, so ` +
        `${slow.length === 1 ? "its" : "their"} repositories aren't listed. ` +
        `Try again in a minute.`,
    );
  }
  return parts.length > 0 ? parts.join(" ") : null;
}
