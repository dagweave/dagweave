"use client";

import {
  createContext,
  useCallback,
  useContext,
  useRef,
  useSyncExternalStore,
} from "react";
import type { RunNode, RunPhase } from "./types";
import { TRIGGER_NODE_TYPE, stepTaskNames, type RFNode } from "./graph";

// One canvas node's live run status, painted onto its card during a run.
// duration is a pre-formatted per-node run time, present only when the
// reporting connector sent node timestamps and the node has actually started.
export type NodeRunState = {
  phase: RunPhase;
  message?: string;
  duration?: string;
  // The run's own id for this step, which the run view opens on.
  runNodeId?: string;
};

// elapsedSpan formats a run's or node's time from its start/finish timestamps:
// the finished span for a done one, else the elapsed-so-far for a live one.
// Returns undefined when no start timestamp is available (older connector, or a
// node that has not started), so callers render nothing and not "0s".
export function elapsedSpan(
  startedAt: string | undefined,
  finishedAt: string | undefined,
): string | undefined {
  if (!startedAt) return undefined;
  const start = Date.parse(startedAt);
  if (Number.isNaN(start)) return undefined;
  const end = finishedAt ? Date.parse(finishedAt) : Date.now();
  if (Number.isNaN(end) || end < start) return undefined;
  return fmtDuration((end - start) / 1000);
}

// fmtDuration renders seconds as a compact human span (41s, 2m14s, 1h02m). The
// one span formatter: the run list, the run header and the timeline all use it.
export function fmtDuration(sec: number): string {
  const s = Math.max(0, Math.round(sec));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h${String(m % 60).padStart(2, "0")}m`;
}

// The live-run layer the canvas reads. `active` gates the whole overlay so a node
// only tints while a run is streaming; phaseByNodeId is keyed by CANVAS node id
// (not the Argo task name) so WorkflowNode can look itself up directly; focusNodeId
// is the failing node the run pulled focus to, or null.
export type RunOverlay = {
  active: boolean;
  phaseByNodeId: Record<string, NodeRunState>;
  focusNodeId: string | null;
};

export const EMPTY_OVERLAY: RunOverlay = {
  active: false,
  phaseByNodeId: {},
  focusNodeId: null,
};

// Carried through React context, like CanvasActionsContext, so WorkflowNode reads
// its live phase without threading a per-node prop through React Flow. Kept out of
// node.data: mutating node data on every SSE frame would re-fire the
// debounced compile + autosave + draft-persist effects, which key on `nodes`.
//
// What rides in the context is a store, not the overlay. A frame replaces the whole
// overlay object, and every reader of a changed context value re-renders, so passing
// the overlay itself would redraw every card on the canvas. A store's identity never
// changes, so the provider is inert and each card subscribes below for its own node.
export type RunOverlayStore = {
  get(): RunOverlay;
  subscribe(onChange: () => void): () => void;
  publish(next: RunOverlay): void;
};

export function createRunOverlayStore(): RunOverlayStore {
  let overlay = EMPTY_OVERLAY;
  const listeners = new Set<() => void>();
  return {
    get: () => overlay,
    subscribe(onChange) {
      listeners.add(onChange);
      return () => {
        listeners.delete(onChange);
      };
    },
    publish(next) {
      overlay = next;
      for (const notify of [...listeners]) notify();
    },
  };
}

// A canvas rendered outside the editor still needs something to read; nothing ever
// publishes to this one.
export const RunOverlayContext = createContext<RunOverlayStore>(createRunOverlayStore());

// One card's whole share of the overlay. `active` gates the card's blocked-field hint,
// which the overlay owns while a run streams.
export type NodeRunOverlay = {
  active: boolean;
  state?: NodeRunState;
  focused: boolean;
  waiting: boolean;
};

const IDLE: NodeRunOverlay = { active: false, focused: false, waiting: false };

function sameNodeOverlay(a: NodeRunOverlay, b: NodeRunOverlay): boolean {
  return (
    a.active === b.active &&
    a.focused === b.focused &&
    a.waiting === b.waiting &&
    a.state?.phase === b.state?.phase &&
    a.state?.message === b.state?.message &&
    a.state?.duration === b.state?.duration
  );
}

// The card's view of the live run. useSyncExternalStore re-renders only when the
// snapshot comes back a different object, so a frame that did not move this node
// hands back the previous one and the card stands as drawn.
export function useNodeRunOverlay(id: string): NodeRunOverlay {
  const store = useContext(RunOverlayContext);
  const cached = useRef<NodeRunOverlay>(IDLE);
  const read = useCallback(() => {
    const o = store.get();
    const state = o.active ? o.phaseByNodeId[id] : undefined;
    const next: NodeRunOverlay = o.active
      ? { active: true, state, focused: o.focusNodeId === id, waiting: !state }
      : IDLE;
    if (sameNodeOverlay(cached.current, next)) return cached.current;
    cached.current = next;
    return next;
  }, [store, id]);
  return useSyncExternalStore(store.subscribe, read, read);
}

// The nodes a blocked run attempt named, keyed by canvas node id -> a short inline
// hint ("Add image"). Populated only while a run/test attempt is blocked by a
// required-field validity error (App gates it): the same nodes the top run-error
// pill names, but painted on their cards so the offending step is obvious on a big
// canvas.
// Kept in context, not node.data, for the same reason as the run overlay: a data
// mutation would re-fire the debounced compile / autosave / draft effects.
export type RunBlock = Record<string, string>;

export const EMPTY_RUN_BLOCK: RunBlock = {};

export const RunBlockContext = createContext<RunBlock>(EMPTY_RUN_BLOCK);

export function useRunBlock(): RunBlock {
  return useContext(RunBlockContext);
}

// Argo names a loop-expanded child "task(0:item)"; strip that suffix so a fan-out
// step's children still resolve back to the one canvas node that spawned them.
function baseName(argoName: string): string {
  const i = argoName.indexOf("(");
  return i >= 0 ? argoName.slice(0, i) : argoName;
}

// podLogNodes drops the run's orchestration nodes so only the pod nodes that
// actually ran a container, and therefore have logs, are shown as clickable log
// rows. Argo reports a DAG/steps workflow's root orchestration node
// alongside its pod nodes; that root is named after the workflow instance, so its
// id equals its name (e.g. id === name === "hello-world-abcde"), while a pod node's
// id is a hash distinct from its step name. The root has no pod, so its logs are
// always empty. A degenerate run whose only node is the orchestration node still
// shows it (better than an empty list).
export function podLogNodes(nodes: RunNode[]): RunNode[] {
  const pods = nodes.filter((n) => n.id !== n.name);
  return pods.length > 0 ? pods : nodes;
}

// runHasShape reports whether the connector sent where each node sits.
// Older connectors don't, and then everything falls back to matching by name.
export function runHasShape(nodes: RunNode[]): boolean {
  return nodes.some((n) => n.parentId !== undefined || (n.children?.length ?? 0) > 0);
}

// topLevelIds is the nodes that run directly inside the run's root, or null when
// the run carries no shape to tell.
export function topLevelIds(nodes: RunNode[]): Set<string> | null {
  if (!runHasShape(nodes)) return null;
  const roots = new Set(nodes.filter((n) => !n.parentId).map((n) => n.id));
  return new Set(nodes.filter((n) => n.parentId && roots.has(n.parentId)).map((n) => n.id));
}

// mapRunNodes projects a run event's node statuses onto the canvas: it returns the
// phase for each canvas node it can correlate (by predicted task name, or by raw
// node id both ways) plus the first failing node, which the rail pans to. Nodes it
// cannot correlate are absent (rendered "waiting"). Trigger nodes are never
// tasks, so they are skipped.
export function mapRunNodes(
  canvasNodes: RFNode[],
  evNodes: RunNode[] | undefined,
): { phaseByNodeId: Record<string, NodeRunState>; focusNodeId: string | null } {
  const byName = new Map<string, RunNode>();
  const byId = new Map<string, RunNode>();
  const top = topLevelIds(evNodes ?? []);
  for (const rn of evNodes ?? []) {
    // A step inside a nested WorkflowTemplate can share a name with one up here.
    if (rn.name && (!top || top.has(rn.id))) byName.set(baseName(rn.name), rn);
    if (rn.id) byId.set(rn.id, rn);
  }
  const phaseByNodeId: Record<string, NodeRunState> = {};
  let focusNodeId: string | null = null;
  const taskNames = stepTaskNames(canvasNodes);
  for (const n of canvasNodes) {
    if (n.type === TRIGGER_NODE_TYPE) continue;
    const rn = byName.get(taskNames.get(n.id) ?? n.id) ?? byId.get(n.id) ?? byName.get(n.id);
    if (!rn) continue;
    phaseByNodeId[n.id] = {
      phase: rn.phase,
      message: rn.message,
      duration: elapsedSpan(rn.startedAt, rn.finishedAt),
      runNodeId: rn.id,
    };
    if ((rn.phase === "FAILED" || rn.phase === "ERROR") && !focusNodeId) {
      focusNodeId = n.id;
    }
  }
  return { phaseByNodeId, focusNodeId };
}
