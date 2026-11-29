// What a run from somebody's own machine (Dagweave Local) looks like: the Local
// badge with the machine's name, the share action its owner gets, and what shows
// where a step's logs would be. The server decides who sees the run at all.
import { useEffect, useState } from "react";
import { api } from "./api";
import type { NodeLogResult, RunLocal } from "./types";

function machineName(local: RunLocal): string {
  return local.machine || "a removed machine";
}

function badgeTitle(local: RunLocal): string {
  const where = `Ran on ${machineName(local)} with Dagweave Local.`;
  if (local.mine) {
    return local.sharedAt
      ? `${where} You have shared it with your team.`
      : `${where} Only you can see it until you share it with your team.`;
  }
  return `${where} A teammate shared it with the team.`;
}

// The badge and machine name, for the run header.
export function LocalBadge({ local }: { local: RunLocal }) {
  return (
    <span className="local-run-label" title={badgeTitle(local)}>
      <span className="src-badge src-local">LOCAL</span>
      <span className="local-run-machine">{machineName(local)}</span>
      {local.sharedAt && local.mine && <span className="local-run-shared">Shared</span>}
    </span>
  );
}

// A list row's badge, beside the run's name.
export function LocalTag({ local }: { local: RunLocal }) {
  return (
    <span className="src-badge src-local" title={badgeTitle(local)}>
      Local
    </span>
  );
}

// A list row's machine, where a dispatched run names who started it.
export function LocalMachine({ local }: { local: RunLocal }) {
  return (
    <span className="local-run-machine" title={badgeTitle(local)}>
      {machineName(local)}
    </span>
  );
}

// Share with team, or stop sharing, for the machine's owner only. A failure goes
// to onError so the run view shows it where its other errors go.
export function ShareRunButton({
  runId,
  local,
  onChange,
  onError,
}: {
  runId: string;
  local: RunLocal;
  onChange: (next: RunLocal) => void;
  onError: (message: string | null) => void;
}) {
  const [busy, setBusy] = useState(false);
  if (!local.mine) return null;
  const shared = !!local.sharedAt;

  const toggle = async () => {
    setBusy(true);
    onError(null);
    try {
      onChange(await api.setRunShared(runId, !shared));
    } catch (e) {
      const why = e instanceof Error ? e.message : String(e);
      onError(shared ? `Couldn't stop sharing this run: ${why}` : `Couldn't share this run: ${why}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <button
      className="run-share-btn"
      onClick={() => void toggle()}
      disabled={busy}
      title={
        shared
          ? "Make this run private again. Your team will no longer see it."
          : "Let everyone in your team see this run. Only this run is shared, not your machine."
      }
    >
      {busy ? (shared ? "Unsharing…" : "Sharing…") : shared ? "Stop sharing" : "Share with team"}
    </button>
  );
}

// The node logs endpoint answers a local run from the machine itself: content
// while it listens, offline with its name while it doesn't, none with its reason.

// The step may still be printing while the row is open, so this asks again.
const LOCAL_LOG_POLL_MS = 3000;

export function LocalRunLogs({
  runId,
  nodeId,
  local,
}: {
  runId: string;
  nodeId: string;
  local: RunLocal;
}) {
  const [result, setResult] = useState<NodeLogResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    let timer = 0;
    const load = () =>
      api
        .getNodeLogs(runId, nodeId, { tail: 1000 })
        .then((r) => {
          if (!alive) return;
          setResult(r);
          setError(null);
          if (r.kind === "content" || r.kind === "offline") {
            timer = window.setTimeout(load, LOCAL_LOG_POLL_MS);
          }
        })
        .catch((e: unknown) => alive && setError(e instanceof Error ? e.message : String(e)));
    void load();
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [runId, nodeId]);

  if (error) return <p className="connector-meta local-run-logs">{error}</p>;
  if (!result) {
    return (
      <p className="connector-meta local-run-logs">Asking {machineName(local)} for this step&apos;s logs…</p>
    );
  }
  if (result.kind === "content") {
    return <pre className="run-log-content local-run-logs">{result.content}</pre>;
  }
  return <p className="connector-meta local-run-logs">{result.message}</p>;
}
