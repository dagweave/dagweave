"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useReactFlow } from "@xyflow/react";
import { api } from "./api";
import type { RunEvent, RunNode, RunPhase, RunQueueWait, RunDecision } from "./types";
import { TRIGGER_NODE_TYPE, WORKFLOW_TEMPLATE_REF_TYPE, type RFNode } from "./graph";
import { mapRunNodes, type RunOverlay } from "./runOverlay";
import { abandonedNodeIds, countRetriesOnce } from "./stepGroups";
import { phaseTitle, phaseWord, startedBy, stoppedBy, type Viewer } from "./runWords";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { causeMessage } from "./causeMessage";
import { VIEW_ONLY_NOTE } from "./useCan";

type Props = {
  runId: string;
  // How the run was fired, for the rail's "Started by" line. The canvas overlay is
  // only opened for a run the user dispatched from the Run CTA, so it is "manual".
  source: string;
  machine?: string;
  // Who is signed in, so the rail can say "you" on the run they started.
  me: Viewer;
  // The live canvas nodes, so a status frame can be projected onto the right cards.
  nodes: RFNode[];
  // The whole workflow's nodes, whichever level is on screen, for the step total.
  steps: RFNode[];
  // Lifts the projected per-node phases up to the editor, which feeds them to the
  // node cards through RunOverlayContext. Must be stable (useCallback).
  onOverlay: (overlay: RunOverlay) => void;
  // Dismiss the overlay and return to editing.
  onClose: () => void;
  // Open the run-detail view (logs, artifacts, timeline), the secondary debug surface.
  onOpenDetail: (runId: string) => void;
  // Reopen the "test with sample data" panel to tweak the sample and re-test. Set
  // only for a test run (source "test"); undefined otherwise.
  onEditSample?: () => void;
  // Called once a queued run has been cancelled, instead of leaving a rail for a run that is gone.
  onCancelled: () => void;
  // Whether the caller may not run the open workflow, which a grant on it can change from their role.
  viewOnly: boolean;
};

// A queued run publishes no frames, so its place in line is read on the queue sweep's cadence.
const QUEUE_POLL_MS = 5000;

// The latest run status the rail renders, from either the SSE frame or the poll
// fallback. A superset of both RunEvent and RunDetail's overlapping fields.
type LiveRun = {
  phase: RunPhase;
  progress?: string;
  nodes?: RunNode[];
  startedAt?: string;
  finishedAt?: string;
  rootCauseNode?: string;
  rootCauseMessage?: string;
  etaSeconds?: number;
  rejection?: RunDecision;
  stopped?: { by: string };
};

const TERMINAL: RunPhase[] = ["SUCCEEDED", "FAILED", "ERROR", "SUPERSEDED"];
const isTerminal = (p?: string): boolean => !!p && TERMINAL.includes(p as RunPhase);

// CanvasRun is the live-run surface: it streams GET /api/runs/{id}/events,
// projects each frame onto the real canvas nodes (tinting them by phase, pulling
// focus to a failure), and shows a compact side rail with overall phase, elapsed,
// ETA and the trigger source. If the stream errors (a buffering proxy), it falls
// back to a slow GET poll so the canvas never stalls mid-run.
export function CanvasRun({
  runId,
  source,
  machine,
  me,
  viewOnly,
  nodes,
  steps,
  onOverlay,
  onClose,
  onOpenDetail,
  onEditSample,
  onCancelled,
}: Props) {
  const { setCenter } = useReactFlow();
  const [run, setRun] = useState<LiveRun | null>(null);
  const [nowTs, setNowTs] = useState(() => Date.now());

  const nodesRef = useRef(nodes);
  nodesRef.current = nodes;
  const focusedRef = useRef<string | null>(null);
  // The canvas node id of the current focus (a failure, or the running frontier),
  // so the rail's cause line can re-center the canvas on demand if the user panned
  // away.
  const [focusId, setFocusId] = useState<string | null>(null);

  // centerOn pans+zooms the canvas to a node by id (the card is ~280x120, so nudge
  // to its middle). Shared by the auto-focus effect and the clickable cause.
  const centerOn = useCallback(
    (id: string) => {
      const n = nodesRef.current.find((x) => x.id === id);
      if (n) setCenter(n.position.x + 140, n.position.y + 60, { zoom: 1.1, duration: 500 });
    },
    [setCenter],
  );

  // --- Live stream with a poll fallback ---------------------------------
  useEffect(() => {
    let stopped = false;
    let es: EventSource | null = null;
    let poll: number | undefined;

    const startPoll = () => {
      if (stopped || poll !== undefined) return;
      console.info(`run ${runId}: live stream unavailable, polling for updates`);
      const tick = () => {
        api
          .getRun(runId)
          .then((r) => {
            if (stopped) return;
            setRun({
              phase: r.phase,
              progress: r.progress,
              nodes: r.nodes,
              startedAt: r.startedAt,
              finishedAt: r.finishedAt,
              rejection: r.rejection,
              stopped: r.stopped,
            });
            if (isTerminal(r.phase)) {
              stopped = true;
              return;
            }
            poll = window.setTimeout(tick, 3000);
          })
          .catch(() => {
            if (!stopped) poll = window.setTimeout(tick, 3000);
          });
      };
      tick();
    };

    try {
      es = new EventSource(api.runEventsUrl(runId), { withCredentials: true });
    } catch {
      startPoll();
      return () => {
        stopped = true;
      };
    }
    const onRun = (m: MessageEvent) => {
      let ev: RunEvent;
      try {
        ev = JSON.parse(m.data as string) as RunEvent;
      } catch {
        return;
      }
      setRun(ev);
      // A terminal run has nothing more to stream. Close cleanly so the browser's
      // native reconnect and our error fallback never fire on the normal close.
      if (isTerminal(ev.phase)) {
        stopped = true;
        es?.close();
      }
    };
    es.addEventListener("run", onRun as EventListener);
    es.onerror = () => {
      if (stopped) return;
      // The stream errored before the run finished (proxy buffering, a dropped
      // connection). Take over reconnection with a slow poll so a buffering proxy
      // never leaves the canvas stuck mid-run (design section 5).
      es?.close();
      startPoll();
    };
    return () => {
      stopped = true;
      es?.removeEventListener("run", onRun as EventListener);
      es?.close();
      if (poll !== undefined) window.clearTimeout(poll);
    };
  }, [runId]);

  // --- Tick the elapsed clock until the run is terminal ------------------
  const terminal = isTerminal(run?.phase);
  useEffect(() => {
    if (terminal) return;
    const h = window.setInterval(() => setNowTs(Date.now()), 1000);
    return () => window.clearInterval(h);
  }, [terminal]);

  // --- Project each frame onto the canvas + pull focus to a failure ------
  useEffect(() => {
    const { phaseByNodeId, focusNodeId } = mapRunNodes(nodesRef.current, run?.nodes);
    onOverlay({ active: true, phaseByNodeId, focusNodeId });
    setFocusId(focusNodeId ?? null);
    if (focusNodeId && focusNodeId !== focusedRef.current) {
      focusedRef.current = focusNodeId;
      centerOn(focusNodeId);
    }
  }, [run, onOverlay, centerOn]);

  // asks names what the open dialog is about, so it can close when that stops being true.
  const [confirming, setConfirming] = useState<(Confirmation & { asks: "cancel" | "stop" }) | null>(null);
  const [stopSent, setStopSent] = useState(false);
  const [stopError, setStopError] = useState<string | null>(null);

  const queued = run?.phase === "QUEUED";
  const [queueWait, setQueueWait] = useState<RunQueueWait | undefined>();
  useEffect(() => {
    if (!queued) return;
    const read = () =>
      void api
        .getRun(runId)
        .then((r) => setQueueWait(r.queueWait))
        .catch(() => undefined);
    read();
    const t = window.setInterval(read, QUEUE_POLL_MS);
    return () => window.clearInterval(t);
  }, [queued, runId]);
  const askCancel = () =>
    setConfirming({
      asks: "cancel",
      title: "Cancel this queued run?",
      body: "It hasn't reached a cluster yet. It comes out of the queue and won't count against this month's runs.",
      action: "Cancel run",
      dismiss: "Keep it queued",
      run: async () => {
        setStopError(null);
        try {
          await api.cancelRun(runId);
          onCancelled();
        } catch (e) {
          setStopError(e instanceof Error ? e.message : String(e));
        }
      },
    });
  // Same words as the Stop run button in RunViewer, so stopping from here needs no trip into Logs.
  const askStop = () =>
    setConfirming({
      asks: "stop",
      title: "Stop this run?",
      body: "Steps in progress are stopped and the run is marked Failed. Exit handlers still run. You can re-run it afterwards.",
      action: "Stop run",
      dismiss: "Keep running",
      run: async () => {
        setStopError(null);
        try {
          await api.stopRun(runId);
          setStopSent(true);
        } catch (e) {
          setStopError(e instanceof Error ? e.message : String(e));
        }
      },
    });

  const phase: RunPhase = run?.phase ?? "PENDING";
  const failed = phase === "FAILED" || phase === "ERROR";
  const stoppable = !run?.rejection && (phase === "PENDING" || phase === "RUNNING");
  const asks = confirming?.asks;
  const stale = asks === "cancel" ? !queued : asks === "stop" && !stoppable;
  useEffect(() => {
    if (!stale) return;
    setConfirming(null);
    if (asks === "cancel" && (phase === "PENDING" || phase === "RUNNING"))
      setStopError("The run has started, so it was not cancelled. Use Stop run.");
  }, [stale, asks, phase]);
  const elapsedSec = run?.startedAt
    ? ((run.finishedAt ? new Date(run.finishedAt).getTime() : nowTs) -
        new Date(run.startedAt).getTime()) /
      1000
    : 0;
  const progressLabel = progressOf(run?.progress || nodeProgress(run?.nodes), steps, run?.nodes, !terminal);
  const etaLabel = !terminal && run?.etaSeconds != null ? fmtClock(run.etaSeconds) : null;
  const failedNode = run?.nodes?.find((n) => n.phase === "FAILED" || n.phase === "ERROR");
  const causeNode = run?.rootCauseNode || failedNode?.name;
  const causeMsg = run?.stopped ? stoppedBy(run.stopped, me) : causeMessage(causeNode, run?.rootCauseMessage || failedNode?.message);

  return (
    <>
      <div className="canvas-run-rail" data-phase={run?.rejection ? "SUPERSEDED" : phase}>
        <div className="crr-main">
          <span className="crr-title">Live run</span>
          {source === "test" && <span className="crr-test-badge">TEST</span>}
          <span className={`phase-badge phase-${run?.rejection ? "SUPERSEDED" : phase}`} title={run?.rejection ? undefined : phaseTitle(phase)}>
            {run?.rejection ? "Rejected" : phaseWord(phase)}
          </span>
          {progressLabel && <span className="crr-metric">{progressLabel}</span>}
          <span className="crr-metric">elapsed {fmtClock(elapsedSec)}</span>
          {etaLabel && <span className="crr-metric">ETA ~{etaLabel}</span>}
          <span className="crr-spacer" />
          <span className="crr-source">
            {machine
              ? `${terminal ? "Ran" : "Running"} on ${machine}`
              : source === "test"
                ? "Test run"
                : startedBy(source, me.status === "authed" ? me.email : undefined, me)}
          </span>
          {onEditSample && (
            <button className="crr-detail" onClick={onEditSample}>
              Edit sample &amp; re-test
            </button>
          )}
          {queued && (
            <button
              className="crr-detail danger"
              onClick={viewOnly ? undefined : askCancel}
              aria-disabled={viewOnly ? true : undefined}
              title={viewOnly ? VIEW_ONLY_NOTE : undefined}
            >
              Cancel run
            </button>
          )}
          {run && stoppable && (
            <button
              className="crr-detail danger"
              onClick={viewOnly ? undefined : askStop}
              disabled={stopSent}
              aria-disabled={viewOnly ? true : undefined}
              title={viewOnly ? VIEW_ONLY_NOTE : undefined}
            >
              {stopSent ? "Stopping…" : "Stop run"}
            </button>
          )}
          <button className="crr-detail" onClick={() => onOpenDetail(runId)}>
            Logs
          </button>
          <button className="crr-close" aria-label="Close run view" onClick={onClose}>
            ✕
          </button>
        </div>

        {failed && !run?.rejection && (causeNode || causeMsg) && (
          <div className="crr-cause">
            <span className="crr-cause-mark" aria-hidden="true">
              ✗
            </span>
            {causeNode && !run?.stopped &&
              (focusId ? (
                // Click the failing node's name to jump the canvas to it.
                <button
                  type="button"
                  className="crr-cause-node crr-cause-link"
                  onClick={() => centerOn(focusId)}
                  title="Show this step on the canvas"
                >
                  {causeNode}
                </button>
              ) : (
                <strong className="crr-cause-node">{causeNode}</strong>
              ))}
            {causeMsg && <span className="crr-cause-msg">{causeMsg}</span>}
          </div>
        )}

        {queued && <div className="crr-queue">{queueLine(queueWait)}</div>}

        {stopError && <div className="crr-degraded">{stopError}</div>}
      </div>
      {/* On the body: the banner column is its own stacking layer and ignores the pointer, which would trap the backdrop. */}
      {confirming &&
        createPortal(<ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />, document.body)}
    </>
  );
}

// The rail's short form of the run view's queue line: where it stands, not why.
function queueLine(wait: RunQueueWait | undefined): string {
  if (wait?.reason === "no-cluster") return "Waiting in Dagweave's queue for one of the clusters you ranked.";
  const ahead = wait?.position ? wait.position - 1 : null;
  if (ahead === null) return "Waiting in Dagweave's queue.";
  if (ahead === 0) return "Waiting in Dagweave's queue. It is next in line.";
  return `Waiting in Dagweave's queue. ${ahead} of your team's runs ${ahead === 1 ? "is" : "are"} ahead of it.`;
}

// nodeProgress summarizes "N/M steps" from the frame's node list when the server
// sends no progress string, so the rail always shows how far along a run is.
function nodeProgress(nodes: RunNode[] | undefined): string {
  if (!nodes || nodes.length === 0) return "";
  const done = nodes.filter((n) => n.phase === "SUCCEEDED").length;
  return `${done}/${nodes.length}`;
}

// Argo counts a step once it has started (pods and suspends alike) and never a
// skipped one, so add both: the total then stays put or grows while a run is live, unless a
// retried group starts over. Argo also counts every try of a retried step, so only the last is kept.
const GROUP_TYPES = new Set(["DAG", "Steps", "StepGroup", "TaskGroup", "Retry"]);

export function progressOf(progress: string, steps: RFNode[], nodes: RunNode[] | undefined, live: boolean): string {
  const m = /^(\d+)\/(\d+)$/.exec(countRetriesOnce(progress, nodes));
  if (!m) return progress;
  const abandoned = abandonedNodeIds(nodes ?? []);
  const skipped = (nodes ?? []).filter((n) => n.type === "Skipped" && !abandoned.has(n.id));
  const omitted = skipped.filter((n) => n.message?.startsWith("omitted")).length;
  const started = mapRunNodes(steps, nodes).phaseByNodeId;
  // A group that has no child yet counts nothing in Argo's total.
  const empty = new Set((nodes ?? []).filter((n) => GROUP_TYPES.has(n.type ?? "") && !n.children?.length).map((n) => n.id));
  // A template reference is a picture of steps this canvas does not hold.
  const toCome = live
    ? steps.filter((n) => {
        if (n.type === TRIGGER_NODE_TYPE || n.data.typeId === WORKFLOW_TEMPLATE_REF_TYPE) return false;
        const s = started[n.id];
        return !s || empty.has(s.runNodeId ?? "");
      }).length
    : 0;
  return `${Number(m[1]) + skipped.length - omitted}/${Number(m[2]) + skipped.length + toCome} steps`;
}

// mm:ss from seconds (h:mm:ss past an hour), for the elapsed + ETA readouts.
function fmtClock(sec: number): string {
  const s = Math.max(0, Math.round(sec));
  const m = Math.floor(s / 60);
  const rs = s % 60;
  if (m < 60) return `${String(m).padStart(2, "0")}:${String(rs).padStart(2, "0")}`;
  const h = Math.floor(m / 60);
  const rm = m % 60;
  return `${h}:${String(rm).padStart(2, "0")}:${String(rs).padStart(2, "0")}`;
}
