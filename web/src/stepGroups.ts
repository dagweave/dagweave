import type { RunNode } from "./types";

// Argo names the pods of a fan-out "scan-images(0:alpine)" and the tries of a retried step "build(0)", "build(1)".
const FAN_OUT = /^(.+)\(\d+:.*\)$/;
const ATTEMPT = /^(.+)\((\d+)\)$/;
// The server lists nodes in no order, so tries go by their own number.
const byAttempt = (a: RunNode, b: RunNode) => Number(ATTEMPT.exec(a.name || a.id)?.[2]) - Number(ATTEMPT.exec(b.name || b.id)?.[2]);

export type StepEntry =
  | { kind: "step"; node: RunNode }
  | { kind: "group"; key: string; label: string; what: "fan-out" | "attempts"; nodes: RunNode[] };

// One name for a node wherever it is shown: a retried step reads "build, attempt 2 of 3", anything else keeps its name.
export function stepTitle(nodes: RunNode[], n: RunNode): string {
  const name = n.name || n.id;
  const a = ATTEMPT.exec(name);
  if (!a) return name;
  const tries = nodes.filter((m) => ATTEMPT.exec(m.name || m.id)?.[1] === a[1]).sort(byAttempt);
  return tries.length < 2 ? name : a[1] + ", attempt " + (tries.findIndex((m) => m.id === n.id) + 1) + " of " + tries.length;
}

// Steps that failed and were not retried to success: a step whose last attempt succeeded is not counted,
// and a retried step counts once, by its attempts and not again by the parent over them.
export function failedStepCount(nodes: RunNode[]): number {
  return groupSteps(nodes.filter((n) => n.type !== "Retry")).reduce(
    (c, e) =>
      c +
      (e.kind === "step"
        ? Number(isFailedNode(e.node))
        : e.what === "attempts"
          ? Number(isFailedNode(e.nodes[e.nodes.length - 1]))
          : e.nodes.filter(isFailedNode).length),
    0,
  );
}

export const isFailedNode = (n: RunNode) => n.phase === "FAILED" || n.phase === "ERROR";

const plural = (n: number, one: string, many: string) => n + " " + (n === 1 ? one : many);

// Folds repeated steps into one entry each, at the place of the first, and keeps the run's order otherwise.
// A fan-out reads "scan-images, 214 steps, 3 failed"; the tries of one step read "build, 3 attempts".
export function groupSteps(nodes: RunNode[]): StepEntry[] {
  const baseOf = (n: RunNode): { base: string; what: "fan-out" | "attempts" } | null => {
    const name = n.name || n.id;
    const f = FAN_OUT.exec(name);
    if (f) return { base: f[1], what: "fan-out" };
    const a = ATTEMPT.exec(name);
    if (a) return { base: a[1], what: "attempts" };
    return null;
  };
  const buckets = new Map<string, RunNode[]>();
  for (const n of nodes) {
    const b = baseOf(n);
    if (b) buckets.set(b.what + ":" + b.base, [...(buckets.get(b.what + ":" + b.base) ?? []), n]);
  }
  const out: StepEntry[] = [];
  const done = new Set<string>();
  for (const n of nodes) {
    const b = baseOf(n);
    const key = b ? b.what + ":" + b.base : "";
    const members = key ? buckets.get(key)! : [];
    if (!b || members.length < 2) {
      out.push({ kind: "step", node: n });
      continue;
    }
    if (done.has(key)) continue;
    done.add(key);
    if (b.what === "attempts") members.sort(byAttempt);
    const failed = members.filter(isFailedNode).length;
    const label =
      b.what === "attempts"
        ? b.base + ", " + plural(members.length, "attempt", "attempts") + (failed ? ", " + failed + " failed" : "")
        : b.base + ", " + plural(members.length, "step", "steps") + (failed ? ", " + failed + " failed" : "");
    out.push({ kind: "group", key, label, what: b.what, nodes: members });
  }
  return out;
}

// A running Suspend step waits for a person unless it has a duration, when it only waits on a timer.
export function awaitsApproval(n: RunNode): boolean {
  return n.type === "Suspend" && n.phase === "RUNNING" && !n.suspendDuration;
}

// The steps a run names but has not reached. A fan-out or retry is reached once one of "name(...)" exists.
export function pendingSteps<T extends { name: string }>(planned: T[], nodes: RunNode[]): T[] {
  return planned.filter((p) => !nodes.some((n) => n.name === p.name || n.name.startsWith(p.name + "(")));
}

// Argo's count is of the steps it has created, so the ones still to come are added when their number is known.
export function progressLabel(progress: string | undefined, pending: { pause?: boolean }[], open: boolean): string {
  const [done, made] = (progress || "0/0").split("/").map(Number);
  if (open) return plural(done, "step", "steps") + " done, more may start";
  return done + "/" + (made + pending.filter((p) => !p.pause).length) + " steps";
}
