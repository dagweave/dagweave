// What an expression on one step can see, read off the canvas the way the
// compiler will see it. Edges decide which steps finish first; ports say what
// each one produces.
import { portName, stepTaskNames, TRIGGER_NODE_TYPE, type RFEdge, type RFNode } from "./graph";
import type { ExpressionScope, WorkflowParam } from "./types";

export function expressionScope(
  selectedId: string | null,
  nodes: RFNode[],
  edges: RFEdge[],
  params: WorkflowParam[],
  // Set while drilled into a subflow: the names its steps can read as inputs.
  inputs?: string[],
): ExpressionScope {
  const steps = nodes.filter((n) => n.type !== TRIGGER_NODE_TYPE);
  const byId = new Map(steps.map((n) => [n.id, n]));
  const into = new Map<string, string[]>();
  for (const e of edges) {
    if (!byId.has(e.source) || !byId.has(e.target)) continue;
    into.set(e.target, [...(into.get(e.target) ?? []), e.source]);
  }
  const wiredIds = new Set(selectedId ? (into.get(selectedId) ?? []) : []);
  const before = new Set<string>();
  const walk = [...wiredIds];
  while (walk.length) {
    const id = walk.pop()!;
    if (before.has(id)) continue;
    before.add(id);
    walk.push(...(into.get(id) ?? []));
  }
  const selected = selectedId ? byId.get(selectedId) : undefined;
  const taskNames = stepTaskNames(nodes);
  const stepNameOf = (n: RFNode) => taskNames.get(n.id) ?? n.id;
  return {
    params: params.map((p) => p.name).filter(Boolean),
    steps: steps
      .filter((n) => before.has(n.id))
      .map((n) => {
        const outs = n.data.ports?.outputs ?? [];
        return {
          name: stepNameOf(n),
          parameters: outs.filter((p) => p.type !== "artifact" && !p.autoResult).map((p) => p.name),
          artifacts: outs.filter((p) => p.type === "artifact").map((p) => p.name),
        };
      }),
    later: steps.filter((n) => n.id !== selectedId && !before.has(n.id)).map(stepNameOf),
    wired: steps.filter((n) => wiredIds.has(n.id)).map(stepNameOf),
    loop: !!(selected?.data.forEach || selected?.data.withItems || selected?.data.withSequence),
    ...itemKeys(selected),
    ...(inputs ? { inputs } : {}),
    ...wiredPorts(selectedId, byId, edges, stepNameOf),
  };
}

// What each wire into the step carries, named the way this step's fields read it.
function wiredPorts(
  selectedId: string | null,
  byId: Map<string, RFNode>,
  edges: RFEdge[],
  stepNameOf: (n: RFNode) => string,
): { ports?: Record<string, string> } {
  const ports: Record<string, string> = {};
  for (const e of edges) {
    if (e.target !== selectedId || e.data?.kind !== "data") continue;
    const from = byId.get(e.source);
    const out = from?.data.ports?.outputs.find((p) => p.name === portName(e.sourceHandle));
    if (!from || !out || out.type === "artifact") continue;
    const step = stepNameOf(from);
    ports[portName(e.targetHandle)] = out.autoResult
      ? `tasks.${step}.outputs.result`
      : `tasks.${step}.outputs.parameters.${out.name}`;
  }
  return Object.keys(ports).length ? { ports } : {};
}

// withItems written as JSON objects give item its fields; any other loop's item shape is unknown.
function itemKeys(n: RFNode | undefined): { itemKeys?: string[] } {
  const lines = n?.data.withItems;
  if (n?.data.withSequence) return { itemKeys: [] };
  if (!lines?.length) return {};
  const keys = new Set<string>();
  for (const line of lines) {
    try {
      const v: unknown = JSON.parse(line);
      if (!v || typeof v !== "object" || Array.isArray(v)) return { itemKeys: [] };
      Object.keys(v).forEach((k) => keys.add(k));
    } catch {
      return { itemKeys: [] };
    }
  }
  return { itemKeys: [...keys] };
}
