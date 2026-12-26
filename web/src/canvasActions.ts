"use client";

import { createContext, useContext } from "react";

// Actions canvas node components (WorkflowNode, TriggerNode) invoke on the
// editor. Passing them through React context keeps the node components free of
// per-node callback plumbing while still reaching the editor's state.
export type CanvasActions = {
  // Open the step picker to add a step after the given node (the "+" affordance).
  onAddStep: (nodeId: string) => void;
  // Drill into a subflow node's inner graph (the "Open" affordance). Optional so
  // node components render fine without a handler (e.g. the drill-in modal canvas).
  onEnterSubflow?: (nodeId: string) => void;
  // Look inside the WorkflowTemplate a reference step calls.
  onOpenWorkflowTemplate?: (nodeId: string) => void;
  // True for a WorkflowTemplate already on screen, which a step calling it can't open again.
  isWorkflowTemplateOpen?: (name: string) => boolean;
  // True for someone who may look but not change: cards drop their add and delete buttons.
  readOnly?: boolean;
};

export const CanvasActionsContext = createContext<CanvasActions>({
  onAddStep: () => {},
});

export function useCanvasActions(): CanvasActions {
  return useContext(CanvasActionsContext);
}
