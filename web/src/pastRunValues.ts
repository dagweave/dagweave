// A past run's real values, keyed the way an expression names them, for Try it.
import { api } from "./api";
import type { RunDetail } from "./types";

export type PastRun = { label: string; values: Record<string, string> };

// Argo names a DAG task's node <workflow>.<task>, and a loop child <task>(0:item).
export function stepOf(nodeName: string): string {
  const last = nodeName.split(".").pop() ?? nodeName;
  return last.replace(/\(.*\)$/, "");
}

// Argo's own words for a node phase, which is what tasks.x.status holds.
const ARGO_PHASE: Record<string, string> = { SUCCEEDED: "Succeeded", FAILED: "Failed", ERROR: "Error" };

export function pastRunValues(run: RunDetail): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(run.params ?? {})) out[`workflow.parameters.${k}`] = v;
  for (const n of run.outputs?.nodes ?? []) {
    const step = stepOf(n.nodeName ?? "");
    if (!step) continue;
    for (const p of n.parameters) {
      if (p.redacted) continue;
      const key = p.name === "result" ? `tasks.${step}.outputs.result` : `tasks.${step}.outputs.parameters.${p.name}`;
      out[key] ??= p.value;
    }
  }
  for (const n of run.nodes ?? []) {
    const step = stepOf(n.name);
    const phase = ARGO_PHASE[n.phase];
    if (step && phase) out[`tasks.${step}.status`] ??= phase;
  }
  if (run.argoName) out["workflow.name"] = run.argoName;
  if (run.argoNamespace) out["workflow.namespace"] = run.argoNamespace;
  return out;
}

// The latest finished run of a saved workflow, or null when it has none.
export async function loadPastRun(workflowId: string): Promise<PastRun | null> {
  if (!workflowId) return null;
  const runs = await api.listWorkflowRuns(workflowId, { limit: 5 });
  const done = runs.find((r) => r.phase === "SUCCEEDED" || r.phase === "FAILED") ?? runs[0];
  if (!done) return null;
  const run = await api.getRun(done.id);
  const values = pastRunValues(run);
  if (!Object.keys(values).length) return null;
  const when = run.finishedAt ?? run.startedAt ?? run.createdAt;
  return { label: when ? `the run on ${new Date(when).toLocaleString("en-GB")}` : "the last run", values };
}
