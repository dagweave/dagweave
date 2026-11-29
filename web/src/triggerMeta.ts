// Trigger-first authoring metadata: the trigger types offered on an empty canvas
// and a static "likely next step" ranking for the step picker.

import type { TriggerKind } from "./types";

export type TriggerMeta = {
  kind: TriggerKind;
  label: string;
  sub: string;
  hint: string;
};

// Offered on the empty canvas, ranked most-to-least common. "Manually" is the
// default (a plain workflow), so it needs no config.
export const TRIGGER_TYPES: TriggerMeta[] = [
  {
    kind: "schedule",
    label: "On a schedule",
    sub: "cron",
    hint: "Run this workflow on a cron schedule.",
  },
  {
    kind: "webhook",
    label: "On a webhook",
    sub: "webhook",
    hint: "Run this workflow when an external service POSTs to a URL.",
  },
  {
    kind: "manual",
    label: "Manually",
    sub: "default",
    hint: "Run this workflow on demand from the app, the API, or a Run button.",
  },
];

export function triggerMeta(kind: TriggerKind): TriggerMeta {
  return TRIGGER_TYPES.find((t) => t.kind === kind) ?? TRIGGER_TYPES[2];
}

// Static heuristic: given the node a "+" was clicked on, which step types are the
// likely next ones. Keyed by typeId; "trigger" is the pseudo-source used when the
// "+" sits on the entry trigger node. Unlisted sources fall back to registry
// order.
const LIKELY_NEXT: Record<string, string[]> = {
  trigger: ["git-checkout", "run-script", "run-container", "http-request"],
  "git-checkout": ["run-script", "run-container", "http-request", "git-commit-push"],
  "run-script": ["run-container", "http-request", "git-commit-push", "approval"],
  "run-container": ["run-script", "http-request", "git-commit-push", "approval"],
  "http-request": ["run-script", "approval", "k8s-resource"],
  "k8s-resource": ["approval", "http-request", "run-script"],
  approval: ["run-script", "run-container", "git-commit-push"],
  "git-commit-push": ["approval", "http-request"],
};

// rankSteps returns a copy of `types` ordered by the likely-next heuristic for
// `sourceTypeId`. A stable sort keeps the registry order among equally-ranked
// (unlisted) types.
export function rankSteps<T extends { typeId: string }>(
  sourceTypeId: string,
  types: T[],
): T[] {
  const order = LIKELY_NEXT[sourceTypeId] ?? [];
  const rank = (t: T) => {
    const i = order.indexOf(t.typeId);
    return i < 0 ? order.length : i;
  };
  return types
    .map((t, i) => ({ t, i }))
    .sort((a, b) => rank(a.t) - rank(b.t) || a.i - b.i)
    .map((x) => x.t);
}
