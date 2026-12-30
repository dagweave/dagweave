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

export function rewireDepends(nodes: RFNode[], edges: RFEdge[]): RFNode[] {
  if (!nodes.some((n) => n.data.depends)) return nodes;
  const names = stepTaskNames(nodes);
  let changed = false;
  const next = nodes.map((n) => {
    const choice = n.data.depends ? dependsChoice(n.data.depends) : "custom";
    if (choice === "custom" || choice === "success") return n;
    const wired = new Set(
      edges.filter((e) => e.target === n.id).map((e) => nodes.find((s) => s.id === e.source && s.type !== TRIGGER_NODE_TYPE)),
    );
    const depends = dependsFor(choice, [...wired].flatMap((s) => (s ? [names.get(s.id) ?? s.id] : []))) || undefined;
    if (depends === n.data.depends) return n;
    changed = true;
    return { ...n, data: { ...n.data, depends } };
  });
  return changed ? next : nodes;
}
