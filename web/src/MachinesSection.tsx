"use client";

// The machines half of Settings, Clusters. A machine is one person's Dagweave
// Local: everyone sees their own, and a team owner or admin also sees everyone's
// so they can revoke one. Each row links to that machine's runs.
import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { timeAgo } from "./timeAgo";
import type { ConnectorStatus, Machine, MachinesResponse } from "./types";

const DOCS_URL = "https://docs.dagweave.com/local/";

// A sign-in this young may still be in progress.
const SIGN_IN_MS = 2 * 60_000;
const signingIn = (m: Machine) => m.status === "pending" && Date.now() - Date.parse(m.createdAt) < SIGN_IN_MS;

// An idle laptop is not a fault, so offline is grey here and not the cluster list's red.
const STATE: Record<ConnectorStatus, { mark: string; className: string; word: string }> = {
  online: { mark: "◉", className: "row-state-on", word: "ONLINE" },
  pending: { mark: "◷", className: "row-state-wait", word: "PENDING" },
  offline: { mark: "○", className: "", word: "OFFLINE" },
};

function MachineRows({
  machines,
  everyone,
  ownIds,
  busy,
  onRemove,
  onRuns,
}: {
  machines: Machine[];
  everyone: boolean;
  // The caller's own machines, which the team list holds too.
  ownIds: Set<string>;
  busy: boolean;
  onRemove: (m: Machine) => void;
  onRuns?: (id: string) => void;
}) {
  return (
    <ul className={`workflow-list data-list machine-list${everyone ? " machine-list-everyone" : ""}`}>
      <li className="data-head">
        <span className="conn-state">State</span>
        <span className="conn-name">Machine</span>
        {everyone && <span className="machine-owner">Person</span>}
        <span className="conn-versions">Version</span>
        <span className="conn-seen">Last seen</span>
        <span className="row-acts" />
      </li>
      {machines.map((m) => {
        const s = STATE[m.status];
        return (
          <li key={m.id} className="connector-item data-row machine-item">
            <span className={`conn-state row-state ${s.className}`}>
              <span className="row-state-mark" aria-hidden="true">
                {s.mark}
              </span>
              {s.word}
            </span>
            <span className="conn-name row-name" title={m.name}>
              {m.name}
            </span>
            {everyone && (
              <span className="machine-owner row-mono" title={m.ownerEmail}>
                {m.ownerEmail || "—"}
              </span>
            )}
            <span className="conn-versions row-mono">{m.version || (m.status === "pending" ? "" : "—")}</span>
            <span className="conn-seen row-mono">
              {m.lastSeenAt ? timeAgo(m.lastSeenAt) : m.status === "pending" ? "" : "—"}
            </span>
            <div className="row-acts">
              {onRuns && <button onClick={() => onRuns(m.id)}>Runs</button>}
              <button className="danger" onClick={() => onRemove(m)} disabled={busy}>
                {everyone ? "Revoke" : "Remove"}
              </button>
            </div>
            {m.status === "pending" && (
              <div className="connector-hint">
                <p className="modal-hint">
                  {signingIn(m)
                    ? "Waiting for sign-in to finish."
                    : ownIds.has(m.id)
                      ? "Sign-in did not finish. Run dagweave login again on this machine, then remove this row."
                      : "Sign-in did not finish. Its owner can run dagweave login again."}
                </p>
              </div>
            )}
          </li>
        );
      })}
    </ul>
  );
}

export function MachinesSection({
  onRuns,
}: {
  // Opens Runs filtered to one machine.
  onRuns?: (id: string) => void;
}) {
  const [data, setData] = useState<MachinesResponse | null>(null);
  const [failed, setFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  // everyone says which list the action was on, so the error sits under that heading.
  const [error, setError] = useState<{ text: string; everyone: boolean } | null>(null);
  const errorRef = useRef<HTMLParagraphElement>(null);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  const [reloads, setReloads] = useState(0);
  useEffect(() => {
    if (error) errorRef.current?.focus();
  }, [error]);

  useEffect(() => {
    let alive = true;
    api
      .listMachines()
      .then((d) => {
        if (!alive) return;
        setData(d);
        setFailed(false);
      })
      .catch(() => {
        if (alive) setFailed(true);
      });
    return () => {
      alive = false;
    };
  }, [reloads]);

  // Looks again while a sign-in is in progress, so the row changes on its own.
  useEffect(() => {
    if (![...(data?.mine ?? []), ...(data?.everyone ?? [])].some(signingIn)) return;
    const timer = setTimeout(() => setReloads((n) => n + 1), 10_000);
    return () => clearTimeout(timer);
  }, [data]);

  const ownIds = new Set(data?.mine.map((m) => m.id));

  async function remove(id: string, everyone: boolean) {
    setBusy(true);
    setError(null);
    try {
      await api.deleteMachine(id);
      setReloads((n) => n + 1);
    } catch (e) {
      setError({ text: e instanceof Error ? e.message : String(e), everyone });
    } finally {
      setBusy(false);
    }
  }

  function askRemove(m: Machine) {
    setConfirming({
      title: `Remove ${m.name}?`,
      body: "It disconnects from Dagweave and its runs stop showing under Runs. Nothing on the machine is deleted, and you can reconnect it with dagweave login only while your role in this team lets you run workflows.",
      action: "Remove",
      run: () => remove(m.id, false),
    });
  }

  function askRevoke(m: Machine) {
    setConfirming({
      title: `Revoke ${m.name}${m.ownerEmail ? ` for ${m.ownerEmail}` : ""}?`,
      body: "It disconnects from Dagweave straight away. Nothing on the machine is deleted, and its owner can reconnect it with dagweave login only while their role in this team lets them run workflows.",
      action: "Revoke",
      run: () => remove(m.id, true),
    });
  }

  const failure = (
    <p className="modal-error" role="alert" tabIndex={-1} ref={errorRef}>
      {error?.text}
    </p>
  );

  return (
    <>
      <section className="machines-section" data-testid="your-machines">
        <h3 className="connector-step">Your machines</h3>
        {error && !error.everyone && failure}
        {failed ? (
          <p className="modal-error">Your machines couldn't be loaded. Reload to try again.</p>
        ) : data === null ? (
          <p className="modal-hint">Loading your machines…</p>
        ) : data.mine.length > 0 ? (
          <MachineRows machines={data.mine} everyone={false} ownIds={ownIds} busy={busy} onRemove={askRemove} onRuns={onRuns} />
        ) : (
          <p className="modal-hint" data-testid="machines-empty">
            No machines yet. Install Dagweave Local, then run <code>dagweave login</code> on
            the computer you want to connect. Its runs show up under Runs, visible only to you.{" "}
            <a href={DOCS_URL} target="_blank" rel="noreferrer">
              How to install Dagweave Local
            </a>
          </p>
        )}
      </section>

      {data?.everyone && (
        <section className="machines-section" data-testid="everyones-machines">
          <h3 className="connector-step">Everyone's machines</h3>
          {error?.everyone && failure}
          <p className="modal-hint">
            Each person's own Dagweave Local. You can revoke one here, but the runs on it
            stay private to its owner.
          </p>
          {data.everyone.length === 0 ? (
            <p className="modal-hint">Nobody in this team has connected a machine yet.</p>
          ) : (
            <MachineRows machines={data.everyone} everyone ownIds={ownIds} busy={busy} onRemove={askRevoke} onRuns={onRuns} />
          )}
        </section>
      )}

      {confirming && <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />}
    </>
  );
}
