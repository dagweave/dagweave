"use client";

// Undo/redo for canvas edits: a bounded stack of whole-graph snapshots.
// Selection, measured size and drag state are view state, so they never make
// an entry. An undo is an ordinary edit as far as autosave is concerned.
import { useCallback, useEffect, useRef } from "react";
import { portName, stepDisplayName, type RFEdge, type RFNode } from "./graph";

export type GraphSnapshot = { nodes: RFNode[]; edges: RFEdge[] };

export type History = {
  past: GraphSnapshot[];
  present: GraphSnapshot | null;
  presentKey: string;
  future: GraphSnapshot[];
};

export const HISTORY_LIMIT = 100;

// Edits landing within this window (typing, a burst of port updates) are one step.
export const COALESCE_MS = 300;

export function emptyHistory(): History {
  return { past: [], present: null, presentKey: "", future: [] };
}

function strip<T extends object>(o: T, keys: string[]): Partial<T> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(o)) if (!keys.includes(k)) out[k] = v;
  return out as Partial<T>;
}

const NODE_VIEW_KEYS = ["selected", "dragging", "measured", "width", "height", "resizing"];
const EDGE_VIEW_KEYS = ["selected"];

export function graphKey(s: GraphSnapshot): string {
  return JSON.stringify([
    s.nodes.map((n) => strip(n, NODE_VIEW_KEYS)),
    s.edges.map((e) => strip(e, EDGE_VIEW_KEYS)),
  ]);
}

// Makes `snap` the present, pushing the old present onto the undo stack when
// the graph really changed. A new edit clears the redo stack.
export function record(h: History, snap: GraphSnapshot, limit = HISTORY_LIMIT): History {
  const key = graphKey(snap);
  if (h.present === null) return { ...h, present: snap, presentKey: key };
  if (key === h.presentKey) return { ...h, present: snap };
  const past = h.past.concat([h.present]);
  return {
    past: past.length > limit ? past.slice(past.length - limit) : past,
    present: snap,
    presentKey: key,
    future: [],
  };
}

// Starts a fresh history whose present is `snap`: a load, import or drill swap.
export function resetTo(snap: GraphSnapshot): History {
  return record(emptyHistory(), snap);
}

export function undo(h: History): History | null {
  if (!h.past.length || !h.present) return null;
  const prev = h.past[h.past.length - 1];
  return {
    past: h.past.slice(0, -1),
    present: prev,
    presentKey: graphKey(prev),
    future: [h.present, ...h.future],
  };
}

export function redo(h: History): History | null {
  if (!h.future.length || !h.present) return null;
  const next = h.future[0];
  return {
    past: h.past.concat([h.present]),
    present: next,
    presentKey: graphKey(next),
    future: h.future.slice(1),
  };
}

// Puts deleted steps and their wires back without touching anything edited
// since, so the toast's Undo can't also revert a later change.
export function restoreDeleted(
  nodes: RFNode[],
  edges: RFEdge[],
  deletedNodes: RFNode[],
  deletedEdges: RFEdge[],
): GraphSnapshot {
  const nodeIds = new Set(nodes.map((n) => n.id));
  const back = deletedNodes
    .filter((n) => !nodeIds.has(n.id))
    .map((n) => ({ ...n, selected: false, dragging: false }));
  const all = new Set([...nodeIds, ...back.map((n) => n.id)]);
  const edgeIds = new Set(edges.map((e) => e.id));
  const wires = deletedEdges.filter(
    (e) => !edgeIds.has(e.id) && all.has(e.source) && all.has(e.target),
  );
  return { nodes: nodes.concat(back), edges: edges.concat(wires) };
}

// What the delete left unfed: each surviving step that read a deleted step's value or file.
export function lostInputs(
  deleted: { nodes: RFNode[]; edges: RFEdge[] },
  left: RFNode[],
): string {
  const name = (n: RFNode) => stepDisplayName(n.id, n.data, "step");
  return deleted.edges
    .filter((e) => e.data?.kind === "data")
    .map((e) => {
      const from = deleted.nodes.find((n) => n.id === e.source);
      const to = left.find((n) => n.id === e.target);
      if (!from || !to || deleted.nodes.some((n) => n.id === to.id)) return "";
      const whose = deleted.nodes.length === 1 ? "its" : `${name(from)}'s`;
      return ` ${name(to)} used ${whose} ${portName(e.sourceHandle)} as ${portName(e.targetHandle)}, and now gets nothing.`;
    })
    .join("");
}

export type UndoKey = "undo" | "redo" | null;

// Ctrl/Cmd+Z undoes; Shift+Ctrl/Cmd+Z and Ctrl+Y redo.
export function undoKey(e: {
  key: string;
  ctrlKey: boolean;
  metaKey: boolean;
  shiftKey: boolean;
  altKey: boolean;
}): UndoKey {
  if (!(e.ctrlKey || e.metaKey) || e.altKey) return null;
  const k = e.key.toLowerCase();
  if (k === "z") return e.shiftKey ? "redo" : "undo";
  if (k === "y" && e.ctrlKey && !e.shiftKey) return "redo";
  return null;
}

// Text fields and the code editor keep their own undo.
function isTextEntry(t: EventTarget | null): boolean {
  if (!(t instanceof HTMLElement)) return false;
  if (t.isContentEditable || t.closest(".cm-editor")) return true;
  const tag = t.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

// Keeps a history of the canvas graph and binds the undo/redo keys. `resetKey`
// changes when the canvas is swapped wholesale, which starts a fresh history.
export function useGraphHistory(
  nodes: RFNode[],
  edges: RFEdge[],
  setNodes: (n: RFNode[]) => void,
  setEdges: (e: RFEdge[]) => void,
  resetKey: string,
  // A ref because the editor works out whether a modal is up well after its hooks run.
  keysEnabled: { current: boolean },
): { undo: () => void; redo: () => void; reset: () => void } {
  const hist = useRef<History>(emptyHistory());
  const latest = useRef<GraphSnapshot>({ nodes, edges });
  latest.current = { nodes, edges };
  const timer = useRef<number | undefined>(undefined);
  const resetPending = useRef(true);

  const flush = useCallback(() => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    if (resetPending.current) {
      resetPending.current = false;
      hist.current = resetTo(latest.current);
    } else {
      hist.current = record(hist.current, latest.current);
    }
  }, []);

  const reset = useCallback(() => {
    resetPending.current = true;
  }, []);

  useEffect(() => {
    resetPending.current = true;
  }, [resetKey]);

  useEffect(() => {
    // A drag settles into one entry when it ends.
    if (nodes.some((n) => n.dragging)) return;
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(flush, resetPending.current ? 0 : COALESCE_MS);
    return () => window.clearTimeout(timer.current);
  }, [nodes, edges, flush]);

  const apply = useCallback(
    (h: History | null) => {
      if (!h?.present) return;
      hist.current = h;
      // Keep what is selected now, so an undo does not also move the selection.
      const selected = new Set(latest.current.nodes.filter((n) => n.selected).map((n) => n.id));
      setNodes(h.present.nodes.map((n) => ({ ...n, selected: selected.has(n.id) })));
      setEdges(h.present.edges);
    },
    [setNodes, setEdges],
  );

  const doUndo = useCallback(() => {
    flush();
    apply(undo(hist.current));
  }, [flush, apply]);
  const doRedo = useCallback(() => {
    flush();
    apply(redo(hist.current));
  }, [flush, apply]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const which = undoKey(e);
      if (!which || !keysEnabled.current || e.defaultPrevented || isTextEntry(e.target)) return;
      e.preventDefault();
      if (which === "undo") doUndo();
      else doRedo();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [keysEnabled, doUndo, doRedo]);

  return { undo: doUndo, redo: doRedo, reset };
}
