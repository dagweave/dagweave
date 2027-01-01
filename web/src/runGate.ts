// Why the Run / Test actions are unavailable, if they are.
//
// The core loop (Run it, watch it, debug the failure) is gated on a saved
// workflow, and a save is itself gated on a verified email. When those gates
// bite, the buttons must say why instead of sitting dead; this derives the one
// reason to surface, from the real state.

import { viewOnlyNote } from "./useCan";

export type RunGateState = {
  // Whether the server enforces email verification at all (off → never a reason).
  emailVerificationEnabled: boolean;
  // The signed-in user's verified flag; undefined when auth is off / anonymous.
  emailVerified: boolean | undefined;
  // The persisted workflow id, empty until the first autosave lands.
  workflowId: string;
  // Whether an autosave is in flight right now (so we can say "Saving…" not "Save").
  saving: boolean;
  // Whether the root graph holds no steps. A new canvas with none is never saved
  // (App.tsx), so "save" is not a thing the reader can go and do.
  canvasEmpty: boolean;
  // The server says this caller may not run this workflow (a viewer). Absent means ask nothing of it.
  viewOnly?: boolean;
};

// Returns the highest-priority reason Run/Test are disabled, or null when the
// workflow is runnable. An unverified email blocks the save that mints the id,
// and after that a not-yet-saved canvas just needs its autosave to land.
//
// A missing online connector is not a reason here: clicking Run
// with no connector opens the just-in-time "connect your cluster" flow, which is
// more useful than a dead button, so that case stays enabled.
export function runDisabledReason(s: RunGateState): string | null {
  if (s.viewOnly) return viewOnlyNote("run this workflow");
  if (s.emailVerificationEnabled && s.emailVerified === false) {
    return "Verify your email to run";
  }
  // A saved workflow emptied of its steps has nothing to run.
  if (s.canvasEmpty && s.workflowId) return "Add a step first";
  if (!s.workflowId) {
    if (s.saving) {
      return "Saving your workflow…";
    }
    // An empty canvas is not an unsaved one. Autosave refuses a root with no
    // nodes, so telling somebody who has just arrived to save first names an
    // action they cannot take and would not help if they could: there is nothing
    // to save yet. Name the step that unblocks them, which is the same
    // one the empty state on the canvas is already offering.
    return s.canvasEmpty ? "Add a step to run this" : "Save your workflow first";
  }
  return null;
}
