"use client";

import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { DependentTriggers, runPlace, shareTaker, TakerOptions, ViewerNote, type Taker } from "./ShareTaker";
import type { WaitingPermission } from "./types";

// Run permissions kept after a group sync removed their holder, because triggers still
// run with them. Shows nothing when there are none.
export function WaitingPermissions({
  teamId,
  waiting,
  loadError,
  takers,
  onChanged,
}: {
  teamId: string;
  waiting: WaitingPermission[];
  loadError: string;
  takers: Taker[];
  // Reads the list again, after a hand-over and after a refused one.
  onChanged: () => void;
}) {
  const [choices, setChoices] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const doneLine = useRef<HTMLParagraphElement>(null);

  // The button that was pressed goes with its card.
  useEffect(() => {
    if (done) doneLine.current?.focus();
  }, [done]);

  async function handOver(w: WaitingPermission, key: string, taker: Taker) {
    setBusy(key);
    setError("");
    setDone("");
    try {
      await api.handOverWaitingPermission(teamId, { scopeId: w.scopeId, fromUserId: w.userId, ...shareTaker(taker.value) });
      setDone(`${runPlace(w)} is handed over to ${taker.label}.`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    setBusy("");
    onChanged();
  }

  if (waiting.length === 0 && !loadError && !error && !done) return null;
  return (
    <section className="waiting-permissions" aria-label="Permissions waiting for a new holder">
      {waiting.length > 0 && (
        <>
          <h4>Choose who takes over ({waiting.length})</h4>
          <p className="modal-hint">
            These people left the team, and triggers still run with their permission. Hand it over to
            someone else, or pause or delete what uses it.
          </p>
        </>
      )}
      {loadError && (
        <p className="modal-error" role="alert">
          Couldn&apos;t read which permissions need a new holder. {loadError}{" "}
          <button onClick={onChanged}>Try again</button>
        </p>
      )}
      {error && <p className="modal-error" role="alert">{error}</p>}
      {done && (
        <p className="modal-success" role="status" tabIndex={-1} ref={doneLine}>
          {done}
        </p>
      )}
      {waiting.length > 0 && (
        <ul>
          {waiting.map((w) => {
            const key = `${w.scopeId}/${w.userId}`;
            const taker = takers.find((t) => t.value === choices[key]);
            return (
              <li key={key} className="removal-row">
                <span className="removal-name">{runPlace(w)}</span>
                <span className="team-card-meta">{w.email || "Someone whose account is gone"} left the team</span>
                {w.triggers.length > 0 ? (
                  <DependentTriggers triggers={w.triggers} />
                ) : (
                  <span className="team-card-meta">No trigger needs it any more.</span>
                )}
                <div className="waiting-actions">
                  <select
                    aria-label={`Hand over permission to run in ${runPlace(w)} from ${w.email || "someone who left"} to`}
                    value={taker?.value ?? ""}
                    disabled={busy !== ""}
                    onChange={(e) => setChoices({ ...choices, [key]: e.target.value })}
                  >
                    <option value="" disabled>
                      Choose who takes over…
                    </option>
                    <TakerOptions takers={takers} />
                  </select>
                  <button disabled={!taker || busy !== ""} onClick={() => taker && void handOver(w, key, taker)}>
                    {busy === key ? "Handing over…" : "Hand over"}
                  </button>
                </div>
                <ViewerNote taker={taker} triggers={w.triggers.length > 0} />
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
