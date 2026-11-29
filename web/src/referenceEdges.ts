// Lines for what a step's expressions read from other steps. They are worked out
// from the text on every render and never stored, so editing the text moves the line.
import { MarkerType } from "@xyflow/react";
import {
  CATALOG_REF_TYPE,
  handleId,
  stepTaskNames,
  SUBFLOW_TYPE,
  TRIGGER_NODE_TYPE,
  type RFEdge,
  type RFNode,
} from "./graph";
import { CONTROL_HANDLE } from "./types";

export const REFERENCE_EDGE_TYPE = "reference";

// Every task-level text on a step that Argo resolves before the step runs, with
// the field it sits in. A raw step's template body is not one: it runs inside.
function taskExpressions(n: RFNode): { field: string; text: string }[] {
  const d = n.data;
  const out: { field: string; text: string }[] = [];
  if (d.when) out.push({ field: "Only run this when", text: d.when });
  if (d.forEach?.items) out.push({ field: "Repeat over", text: d.forEach.items });
  for (const line of d.withItems ?? []) if (line) out.push({ field: "Repeat over", text: line });
  const cfg = (d.config ?? {}) as Record<string, unknown>;
  if (d.raw !== undefined || d.typeId === SUBFLOW_TYPE) {
    const ps = (d.arguments as { parameters?: { name?: string; value?: unknown }[] } | undefined)?.parameters;
    for (const p of ps ?? []) {
      if (typeof p?.value === "string") out.push({ field: `Argument ${p.name ?? ""}`, text: p.value });
    }
  } else if (d.typeId === CATALOG_REF_TYPE) {
    for (const [k, v] of Object.entries((cfg.params ?? {}) as Record<string, unknown>)) {
      if (typeof v === "string") out.push({ field: `Argument ${k}`, text: v });
    }
  } else {
    // A typed step's config becomes its task arguments.
    for (const [k, v] of Object.entries(cfg)) if (typeof v === "string") out.push({ field: k, text: v });
  }
  return out;
}

// The step names a text reads inside its {{...}} tags, as tasks.x or tasks['x'].
export function referencedSteps(text: string): string[] {
  const names = new Set<string>();
  for (const tag of text.matchAll(/\{\{([\s\S]*?)\}\}/g)) {
    for (const m of tag[1].matchAll(/tasks\.([A-Za-z0-9][-\w]*)|tasks\[\s*['"]([^'"]+)['"]\s*\]/g)) {
      names.add(m[1] ?? m[2]);
    }
  }
  return [...names];
}

// One line per pair of steps where the second reads the first. A pair already
// joined by an edge gets its line drawn beside that edge, and a step that isn't
// upstream is marked late, because Argo won't have its outputs yet.
export function referenceEdges(nodes: RFNode[], edges: RFEdge[]): RFEdge[] {
  const names = stepTaskNames(nodes);
  const idOf = new Map<string, string>();
  for (const [id, name] of names) idOf.set(name, id);
  const into = new Map<string, string[]>();
  const joined = new Set<string>();
  for (const e of edges) {
    into.set(e.target, [...(into.get(e.target) ?? []), e.source]);
    joined.add(`${e.source}>${e.target}`);
  }
  const upstream = (id: string) => {
    const seen = new Set<string>();
    const walk = [...(into.get(id) ?? [])];
    while (walk.length) {
      const next = walk.pop()!;
      if (seen.has(next)) continue;
      seen.add(next);
      walk.push(...(into.get(next) ?? []));
    }
    return seen;
  };
  const out: RFEdge[] = [];
  for (const b of nodes) {
    if (b.type === TRIGGER_NODE_TYPE) continue;
    const reads = new Map<string, string[]>();
    for (const { field, text } of taskExpressions(b)) {
      for (const name of referencedSteps(text)) {
        const a = idOf.get(name);
        if (!a || a === b.id) continue;
        reads.set(a, [...(reads.get(a) ?? []), `${field}: ${text}`]);
      }
    }
    if (!reads.size) continue;
    const before = upstream(b.id);
    for (const [a, lines] of reads) {
      const late = !before.has(a);
      const who = `${names.get(b.id)} reads ${names.get(a)}`;
      const title = late
        ? `${who}, which doesn't run first, so its outputs won't be ready yet:\n${lines.join("\n")}`
        : `${who} in:\n${lines.join("\n")}`;
      out.push({
        id: `ref:${a}>${b.id}`,
        type: REFERENCE_EDGE_TYPE,
        source: a,
        target: b.id,
        sourceHandle: handleId("out", CONTROL_HANDLE),
        targetHandle: handleId("in", CONTROL_HANDLE),
        className: `wf-edge-ref${late ? " wf-edge-ref-late" : ""}`,
        markerEnd: { type: MarkerType.ArrowClosed, width: 12, height: 12, color: late ? "#d08a00" : "#4d8dff" },
        selectable: false,
        deletable: false,
        focusable: false,
        data: { kind: "control", title, late, beside: joined.has(`${a}>${b.id}`) },
      });
    }
  }
  return out;
}
