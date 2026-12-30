"use client";

import { useEffect, useState } from "react";
import type { TeamsState } from "./TeamMenu";

// Says once that a team has gone from somebody's list. The browser remembers the names, since
// the server no longer tells a person anything about a team they are not in.
export function RemovedNotice({ userId, teams }: { userId: string; teams: TeamsState }) {
  const [message, setMessage] = useState<string | null>(null);
  useEffect(() => {
    if (!userId || teams.status !== "ready") return;
    const key = `dagweave.teams.${userId}`;
    const now = teams.teams.map((t) => ({ id: t.id, name: t.name }));
    try {
      const before = JSON.parse(localStorage.getItem(key) ?? "[]") as { id: string; name?: string }[];
      const gone = before.find((b) => !now.some((t) => t.id === b.id));
      localStorage.setItem(key, JSON.stringify(now));
      if (gone) {
        setMessage(
          gone.name
            ? `You are no longer in ${gone.name}. Ask one of its admins if that is a mistake.`
            : "You were removed from a team. Ask one of its admins if that is a mistake.",
        );
      }
    } catch {
      // Storage that is blocked or garbled means no notice, not a broken page.
    }
  }, [userId, teams]);
  if (!message) return null;
  return (
    <div className="verify-banner" role="status">
      <span>{message}</span>
      <button type="button" className="verify-banner-btn" onClick={() => setMessage(null)}>
        Dismiss
      </button>
    </div>
  );
}
