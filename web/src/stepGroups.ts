import type { RunNode } from "./types";

// Argo names the pods of a fan-out "scan-images(0:alpine)" and the tries of a retried step "build(0)", "build(1)".
const FAN_OUT = /^(.+)\(\d+:.*\)$/;
const ATTEMPT = /^(.+)\((\d+)\)$/;

export type StepEntry =
  | { kind: "step"; node: RunNode }
  | { kind: "group"; key: string; label: string; what: "fan-out" | "attempts"; nodes: RunNode[] };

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
    const failed = members.filter(isFailedNode).length;
    const label =
      b.what === "attempts"
        ? b.base + ", " + plural(members.length, "attempt", "attempts") + (failed ? ", " + failed + " failed" : "")
        : b.base + ", " + plural(members.length, "step", "steps") + (failed ? ", " + failed + " failed" : "");
    out.push({ kind: "group", key, label, what: b.what, nodes: members });
  }
  return out;
}
