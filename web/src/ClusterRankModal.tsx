// Rank the clusters a run may go to: first choice, second, third. The run goes to
// the highest-ranked one that can take it when it goes out, or past it to one whose
// pods are getting nodes far quicker, and if none of them can, it waits and does
// not land somewhere nobody chose.
//
// Clusters that cannot take a run are shown, greyed, with the reason. Hiding them
// would leave a reader unable to tell a cluster that is down from one they never
// connected, and "the connector cannot reach it" is something they can go and fix.
"use client";

import { useCallback, useEffect, useState } from "react";
import { api } from "./api";
import { useDialog, usePane } from "./useDialog";
import type { RunClusterOption, RunClusterTarget } from "./types";

// What the server's reason tokens say out loud; an unknown one is left unworded.
const UNAVAILABLE_REASON: Record<string, string> = {
  gone: "this cluster was removed",
  "not-enrolled": "this cluster hasn't finished connecting",
  offline: "we haven't heard from this cluster",
  "not-served": "this cluster no longer runs workflows in this namespace",
  unhealthy: "Dagweave can't reach Argo here",
  "not-permitted": "you don't have permission to run here",
  full: "already running as much as this team runs at once",
  "argo-too-old": "runs an Argo older than this workflow's settings need",
  "no-cluster-templates":
    "Argo here only watches one namespace, so it can't use the ClusterWorkflowTemplate this workflow needs",
  "no-dra":
    "this cluster doesn't serve the resource.k8s.io API, so it can't give this workflow its device",
  "missing-template": "a WorkflowTemplate this workflow needs isn't in this namespace",
};

function key(t: RunClusterTarget): string {
  return `${t.connectorId}|${t.argoInstanceId ?? ""}|${t.namespace}`;
}

function label(o: RunClusterOption): string {
  const inst = o.argoInstanceId ? ` · ${o.argoInstanceId}` : "";
  return `${o.connectorName}${inst} · ${o.namespace}`;
}

// The ranking a listing carries, first choice first; null when it ranks nothing.
export function rankedTargets(options: RunClusterOption[]): RunClusterTarget[] | null {
  const ranked = options
    .filter((c) => (c.rank ?? 0) > 0)
    .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0))
    .map((c) => ({
      connectorId: c.connectorId,
      argoInstanceId: c.argoInstanceId,
      namespace: c.namespace,
    }));
  return ranked.length > 0 ? ranked : null;
}

// Where a run goes first: the first entry of the order the listing does not rule out.
// nowhere says why when there is none, over the whole listing for a team with no order.
export function placeRun(order: RunClusterTarget[] | null, options: RunClusterOption[]) {
  const listed = (t: RunClusterTarget) => options.find((o) => key(o) === key(t));
  const first = order?.find((t) => listed(t)?.available !== false);
  const none = order ? !first : options.length > 0 && options.every((o) => !o.available);
  const nowhere = none
    ? (order ? order.map(listed).filter((o): o is RunClusterOption => !!o) : options)
        .map((o) => `${label(o)}: ${(o.reason && UNAVAILABLE_REASON[o.reason]) || "unavailable"}`)
        .join("; ")
    : null;
  return { first, nowhere };
}

// why is the unavailable sentence, or "" for a reason this build cannot word.
function why(o: RunClusterOption): string {
  const worded = o.reason ? UNAVAILABLE_REASON[o.reason] : undefined;
  return worded ? `: ${worded}` : "";
}

// Why a cluster can't take the run, and the way to the page where that is fixed.
function Unavailable({ o, onOpenConnectors }: { o: RunClusterOption; onOpenConnectors?: () => void }) {
  return (
    <span className="cluster-rank-why">
      Unavailable{why(o)}
      {onOpenConnectors && (
        <>
          {" "}
          <button type="button" className="link-button" onClick={onOpenConnectors}>
            Clusters
          </button>
        </>
      )}
    </span>
  );
}

// Load is reported, never enforced: a cluster whose scheduler is turning pods
// away is still offered, because the reader is better placed than we are to say
// whether that matters.
//
// Two readings, and the copy above promises both. The stuck count is trouble now
// and is 0 on every cluster where nothing is wrong; the pod wait is what separates
// two that both work, and it is the one a run can be moved on, so it comes with
// the number of waits behind it and not as a bare median.
function Load({ o }: { o: RunClusterOption }) {
  const stuck = o.unschedulable ?? 0;
  const wait = o.podWaitSeconds;
  const parts: string[] = [];
  if (stuck > 0) {
    parts.push(`${stuck} ${stuck === 1 ? "run" : "runs"} here can't get a node`);
  }
  if (wait !== null && wait !== undefined) {
    parts.push(
      `pods usually wait ${wait}s for a node (median of ${o.podWaitSamples})`,
    );
  }
  if (parts.length === 0) return null;
  return <span className="cluster-rank-load">{parts.join(" · ")}</span>;
}

type RankProps = {
  embedded?: boolean;
  workflowId: string;
  onSave: (ranking: RunClusterTarget[]) => void;
  onClose: () => void;
  onOpenConnectors?: () => void;
  machines?: { id: string; name: string; online: boolean }[];
  onRunOnMachine?: (id: string) => void;
  machineRunBlockedReason?: string | null;
};

export function ClusterRankModal(props: Omit<RankProps, "embedded">) {
  return <RankBody {...props} dialog={useDialog(props.onClose)} />;
}

// The same ranking, laid into the Clusters pane: no backdrop, no Escape, no focus trap.
export function ClusterRankSection(props: Omit<RankProps, "embedded" | "onClose">) {
  const pane = usePane();
  return <RankBody {...props} onClose={() => {}} embedded dialog={{ ...pane, backdrop: {} }} />;
}

function RankBody({
  workflowId,
  onSave,
  onClose,
  onOpenConnectors,
  machines = [],
  onRunOnMachine,
  machineRunBlockedReason = null,
  embedded = false,
  dialog,
}: RankProps & {
  dialog: { panel: React.RefObject<HTMLDivElement | null>; backdrop: React.HTMLAttributes<HTMLDivElement> };
}) {
  const [options, setOptions] = useState<RunClusterOption[] | null>(null);
  const [ranking, setRanking] = useState<RunClusterTarget[]>([]);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    api
      .listRunClusters(workflowId)
      .then((res) => {
        if (!alive) return;
        setOptions(res.clusters);
        setRanking(rankedTargets(res.clusters) ?? []);
      })
      .catch((e) => {
        if (alive) setError(e instanceof Error ? e.message : String(e));
      });
    return () => {
      alive = false;
    };
  }, [workflowId]);

  const toggle = useCallback((o: RunClusterOption) => {
    const t = {
      connectorId: o.connectorId,
      argoInstanceId: o.argoInstanceId,
      namespace: o.namespace,
    };
    setRanking((prev) =>
      prev.some((r) => key(r) === key(t))
        ? prev.filter((r) => key(r) !== key(t))
        : [...prev, t],
    );
  }, []);

  const move = useCallback((index: number, by: number) => {
    setRanking((prev) => {
      const to = index + by;
      if (to < 0 || to >= prev.length) return prev;
      const next = [...prev];
      [next[index], next[to]] = [next[to], next[index]];
      return next;
    });
  }, []);

  const ranked = ranking
    .map((t) => options?.find((o) => key(o) === key(t)))
    .filter((o): o is RunClusterOption => !!o);
  const unranked = (options ?? []).filter(
    (o) => !ranking.some((r) => key(r) === key(o)),
  );

  return (
    <div className={embedded ? undefined : "modal-backdrop"} {...dialog.backdrop}>
      <div
        className={embedded ? "cluster-rank-embedded" : "modal cluster-rank"}
        data-testid={embedded ? "cluster-rank-pane" : undefined}
        role={embedded ? "group" : "dialog"}
        aria-modal={embedded ? undefined : "true"}
        aria-label="Where this runs"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          {embedded ? <h3 className="connector-step">Where this runs</h3> : <h2>Where this runs</h2>}
          {!embedded && <button onClick={onClose}>Close</button>}
        </div>
        <p className="connector-meta">
          Runs go to your first choice. If it can&apos;t take them, or its pods are waiting much
          longer for a node, they go to the next one down. If none can, the run waits rather
          than going somewhere you didn&apos;t pick.
        </p>
        {error && <p className="yaml-error">{error}</p>}
        {options === null && !error && <p className="empty">Loading…</p>}

        {ranked.length > 0 && (
          <ol className="cluster-rank-list" data-testid="cluster-ranking">
            {ranked.map((o, i) => (
              <li key={key(o)} className="cluster-rank-row">
                <span className="cluster-rank-n">{i + 1}</span>
                <span className="cluster-rank-name">{label(o)}</span>
                {!o.available && <Unavailable o={o} onOpenConnectors={onOpenConnectors} />}
                <Load o={o} />
                <button
                  aria-label={`Move ${label(o)} up`}
                  disabled={i === 0}
                  onClick={() => move(i, -1)}
                >
                  ↑
                </button>
                <button
                  aria-label={`Move ${label(o)} down`}
                  disabled={i === ranked.length - 1}
                  onClick={() => move(i, 1)}
                >
                  ↓
                </button>
                <button aria-label={`Remove ${label(o)}`} onClick={() => toggle(o)}>
                  Remove
                </button>
              </li>
            ))}
          </ol>
        )}
        {options !== null && options.length === 0 && (
          <p className="empty">
            Connect a cluster to choose where runs go.
            {onOpenConnectors && (
              <>
                {" "}
                <button type="button" className="link-button" onClick={onOpenConnectors}>
                  Connect a cluster
                </button>
              </>
            )}
          </p>
        )}
        {options !== null && options.length > 0 && ranked.length === 0 && (
          <p className="empty">Nothing ranked yet. Add a cluster below.</p>
        )}

        {unranked.length > 0 && (
          <ul
            className="cluster-rank-list cluster-rank-rest"
            data-testid="cluster-unranked"
          >
            {unranked.map((o) => (
              <li
                key={key(o)}
                className={
                  "cluster-rank-row" + (o.available ? "" : " cluster-rank-out")
                }
              >
                <span className="cluster-rank-name">{label(o)}</span>
                {!o.available && <Unavailable o={o} onOpenConnectors={onOpenConnectors} />}
                <Load o={o} />
                {o.available && <button onClick={() => toggle(o)}>Add</button>}
              </li>
            ))}
          </ul>
        )}

        {machines.length > 0 && onRunOnMachine && (
          <div data-testid="rank-machines">
            <h3 className="cluster-rank-heading">Your machines</h3>
            <p className="connector-meta">
              Your own computers running Dagweave Local. Only you can run here, one run at a time.
            </p>
            <ul className="cluster-rank-list cluster-rank-rest">
              {machines.map((m) => (
                <li key={m.id} className={"cluster-rank-row" + (m.online ? "" : " cluster-rank-out")}>
                  <span className="cluster-rank-name">{m.name}</span>
                  {!m.online && (
                    <span className="cluster-rank-why">Offline. Run dagweave listen on it to bring it back.</span>
                  )}
                  <button
                    disabled={!m.online || machineRunBlockedReason !== null}
                    title={machineRunBlockedReason ?? undefined}
                    onClick={() => {
                      onRunOnMachine(m.id);
                      onClose();
                    }}
                  >
                    Run here
                  </button>
                </li>
              ))}
            </ul>
          </div>
        )}

        {options?.length !== 0 && (
          <>
            {/* Nothing is stored until a run goes out with it, so the button says what it does. */}
            <p className="connector-meta">
              Run and Deploy schedule use this order from here on. Triggers keep the cluster each
              one was set up with.
            </p>
            <div className="modal-actions">
              <button
                className="primary"
                disabled={ranking.length === 0}
                onClick={() => {
                  onSave(ranking);
                  if (!embedded) onClose();
                }}
              >
                Use for my next run
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
