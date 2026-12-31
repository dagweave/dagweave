import { stepTaskNames, TRIGGER_NODE_TYPE, type RFEdge, type RFNode } from "./graph";

export type DependsChoice = "success" | "failed" | "finished" | "custom";

const failed = (s: string) => `(${s}.Failed || ${s}.Errored)`;
const finished = (s: string) => `(${s}.Succeeded || ${s}.Failed || ${s}.Errored || ${s}.Skipped || ${s}.Omitted)`;

// Argo wants every connected step named. Blank is its own default: all succeeded or were skipped.
export function dependsFor(choice: "success" | "failed" | "finished", wired: string[]): string {
  const names = [...wired].sort();
  if (choice === "failed") return names.map(failed).join(" || ");
  if (choice === "finished") return names.map(finished).join(" && ");
  return "";
}

// Which choice wrote this text, whichever steps it was written for.
export function dependsChoice(text: string): DependsChoice {
  if (!text.trim()) return "success";
  const names = [...new Set([...text.matchAll(/([A-Za-z0-9-]+)\.Failed\b/g)].map((m) => m[1]))];
  for (const choice of ["failed", "finished"] as const) {
    const parts = names.map(choice === "failed" ? failed : finished);
    const written = text.split(choice === "failed" ? " || (" : " && ").map((p) => (p.startsWith("(") ? p : `(${p}`));
    if (parts.length > 0 && written.sort().join() === parts.sort().join()) return choice;
  }
  return "custom";
}

// A condition is rewritten only when the names wired into its step change, so one being typed is left alone.
// lastWired holds those names per step from the last pass, under scope so another canvas starts afresh.
export function rewireDepends(nodes: RFNode[], edges: RFEdge[], lastWired: Map<string, string>, scope: string): RFNode[] {
  const names = stepTaskNames(nodes);
  let changed = false;
  const next = nodes.map((n) => {
    const sources = new Set(
      edges.filter((e) => e.target === n.id).map((e) => nodes.find((s) => s.id === e.source && s.type !== TRIGGER_NODE_TYPE)),
    );
    const wired = [...sources].flatMap((s) => (s ? [names.get(s.id) ?? s.id] : [])).sort();
    const key = `${scope}:${n.id}`;
    const last = lastWired.get(key);
    lastWired.set(key, wired.join());
    // With no line left the text stays, so the choice is rewritten for the next line drawn.
    if (last === undefined || last === wired.join() || wired.length === 0) return n;
    const choice = n.data.depends ? dependsChoice(n.data.depends) : "custom";
    if (choice === "custom" || choice === "success") return n;
    const depends = dependsFor(choice, wired);
    if (depends === n.data.depends) return n;
    changed = true;
    return { ...n, data: { ...n.data, depends } };
  });
  return changed ? next : nodes;
}
