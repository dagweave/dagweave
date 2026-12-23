"use client";

import { useContext, useSyncExternalStore } from "react";
import { MiniMap, type Node } from "@xyflow/react";
import { canvasMiniMapProps } from "./canvasTheme";
import { RunOverlayContext } from "./runOverlay";

// The main canvas's map. It carries run state: a failed or running card stands out on a
// graph too large to read, which is what the map is for. Colours are the same theme tokens
// the cards use, so both themes follow.
const PHASE_COLOR: Record<string, string> = {
  RUNNING: "var(--accent)",
  SUCCEEDED: "var(--success)",
  FAILED: "var(--danger)",
  ERROR: "var(--danger)",
  PENDING: "var(--warn)",
};

const NO_PHASES: Record<string, { phase: string }> = {};

export function CanvasMiniMap() {
  const store = useContext(RunOverlayContext);
  const overlay = useSyncExternalStore(store.subscribe, store.get, store.get);
  const phaseById = overlay.active ? overlay.phaseByNodeId : NO_PHASES;
  return (
    <MiniMap
      {...canvasMiniMapProps}
      className="canvas-main-minimap"
      style={{ width: 160, height: 110 }}
      ariaLabel="Graph overview"
      nodeColor={(n: Node) => PHASE_COLOR[phaseById[n.id]?.phase ?? ""] ?? "var(--border-strong)"}
      maskColor="var(--minimap-mask-main)"
      maskStrokeColor="var(--accent)"
      maskStrokeWidth={2}
    />
  );
}
