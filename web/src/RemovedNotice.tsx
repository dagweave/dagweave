"use client";

import { useEffect, useState } from "react";
import { api, type RemovalNotice } from "./api";
import type { TeamsState } from "./TeamMenu";

// Says that somebody else took the user off a team. The server keeps each notice until it is
// dismissed here, so it shows on whichever browser they use next.
export function RemovedNotice({ userId, teams }: { userId: string; teams: TeamsState }) {
  const [unread, setUnread] = useState<RemovalNotice[]>([]);
  // A list read before a dismissal can land after it.
  const [dismissed, setDismissed] = useState<string[]>([]);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    // Also waits out a server with teams off, which has no such route.
    if (!userId || teams.status !== "ready") return;
    try {
      // Written by versions that compared team lists in the browser.
      localStorage.removeItem(`dagweave.teams.${userId}`);
    } catch {
      // Blocked storage holds nothing to remove.
    }
    let stale = false;
    api
      .listRemovalNotices()
      .then((got) => {
        if (!stale) setUnread(got);
      })
      // The notice stays on the server, so the next page load shows it.
      .catch(() => {});
    return () => {
      stale = true;
    };
  }, [userId, teams]);

  const notices = unread.filter((n) => !dismissed.includes(n.id));

  async function dismiss() {
    setBusy(true);
    const done = await Promise.allSettled(notices.map((n) => api.dismissRemovalNotice(n.id)));
    setDismissed((ids) => [...ids, ...notices.filter((_, i) => done[i].status === "fulfilled").map((n) => n.id)]);
    setFailed(done.some((d) => d.status === "rejected"));
    setBusy(false);
  }

  if (notices.length === 0) return null;
  return (
    <div className="verify-banner" role="status">
      <span>
        {`You are no longer in ${notices.map((n) => n.teamName).join(" or ")}. Ask one of its admins if that is a mistake.`}
        {failed && " Could not dismiss this. Try again."}
      </span>
      <button type="button" className="verify-banner-btn" onClick={() => void dismiss()} disabled={busy}>
        Dismiss
      </button>
    </div>
  );
}
