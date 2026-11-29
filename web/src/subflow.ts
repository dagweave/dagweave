import type { Edge, Node } from "@xyflow/react";
import type { RFNode } from "./graph";

export type SubNodeData = {
  label: string;
  template: string;
  when: string;
  depends: string;
  continueOnFailed: boolean;
  // withParam expression, if this child loops over a list (editable).
  withParam: string;
  // A read-only summary when the child loops another way (withItems/withSequence).
  loopSummary: string;
  // Parameter arguments this child passes to its template (name + literal value).
  args: Array<{ name: string; value: string }>;
  // Path into the parent raw template: steps use [groupIdx, stepIdx], dag [taskIdx].
  path: number[];
  // Layout is left-to-right for dag (edges enter left / leave right), else top-down.
  horizontal: boolean;
  // Set by the modal: this child runs another steps/dag template you can drill into.
  drillable?: boolean;
  // The WorkflowTemplate this child calls through templateRef, if it calls one.
  templateRef?: { name: string; template: string };
  [key: string]: unknown;
};
export type SubNode = Node<SubNodeData>;

// Find the canvas node that carries the raw template named `template` AND is
// itself a steps/dag sub-workflow (so it's worth drilling into). Imported
// templates are flattened to separate raw nodes, so a child references its body
// by name. Returns the node id, or null if it's a leaf or not found.
export function resolveSubflowNode(
  nodes: RFNode[],
  template: string,
): string | null {
  if (!template) return null;
  for (const n of nodes) {
    const raw = n.data.raw;
    if (
      raw &&
      typeof raw === "object" &&
      (raw as Record<string, unknown>).name === template &&
      subflowGraph(raw) !== null
    )
      return n.id;
  }
  return null;
}

// Patch one child (step/task) inside a raw steps/dag template, returning a new
// raw object. Shared by the Steps/Tasks overlay and the drill-in canvas so both
// edit the verbatim manifest the same way.
export function patchChild(
  raw: unknown,
  kind: "steps" | "dag",
  path: number[],
  mutate: (child: Record<string, unknown>) => void,
): Record<string, unknown> {
  const next = structuredClone(raw) as Record<string, unknown>;
  const child =
    kind === "steps"
      ? ((next.steps as Record<string, unknown>[][])[path[0]][
          path[1]
        ] as Record<string, unknown>)
      : ((next.dag as Record<string, unknown>).tasks as Record<
          string,
          unknown
        >[])[path[0]];
  mutate(child);
  return next;
}

// Build a read-only node/edge graph from a raw steps or dag template so an
// imported sub-workflow can be viewed as its own canvas. Nodes are laid out in
// dependency order (dag) or group order (steps); edges show what runs after what.
export function subflowGraph(
  raw: unknown,
): { nodes: SubNode[]; edges: Edge[]; kind: "steps" | "dag" } | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  const field = (o: unknown, k: string) =>
    o && typeof o === "object"
      ? String((o as Record<string, unknown>)[k] ?? "")
      : "";
  const contOnFailed = (o: unknown) => {
    const c =
      o && typeof o === "object"
        ? (o as Record<string, unknown>).continueOn
        : undefined;
    return !!(
      c &&
      typeof c === "object" &&
      (c as Record<string, unknown>).failed === true
    );
  };
  const loopSummaryOf = (o: unknown): string => {
    if (!o || typeof o !== "object") return "";
    const r = o as Record<string, unknown>;
    if (Array.isArray(r.withItems)) return `${r.withItems.length} inline items`;
    if (r.withSequence && typeof r.withSequence === "object") return "a sequence";
    return "";
  };
  const templateRefOf = (o: unknown): SubNodeData["templateRef"] => {
    const t = o && typeof o === "object" ? (o as Record<string, unknown>).templateRef : undefined;
    const name = field(t, "name");
    return name ? { name, template: field(t, "template") } : undefined;
  };
  const argsOf = (o: unknown): Array<{ name: string; value: string }> => {
    const a =
      o && typeof o === "object"
        ? (o as Record<string, unknown>).arguments
        : undefined;
    const params =
      a && typeof a === "object"
        ? (a as Record<string, unknown>).parameters
        : undefined;
    if (!Array.isArray(params)) return [];
    return params.map((p) => ({ name: field(p, "name"), value: field(p, "value") }));
  };

  if (Array.isArray(r.steps)) {
    const nodes: SubNode[] = [];
    const edges: Edge[] = [];
    let prevIds: string[] = [];
    (r.steps as unknown[]).forEach((group, gi) => {
      const ids: string[] = [];
      if (Array.isArray(group))
        group.forEach((step, si) => {
          const name = field(step, "name") || `step-${gi}-${si}`;
          const id = `${gi}:${si}:${name}`;
          nodes.push({
            id,
            position: { x: 60 + si * 210, y: 40 + gi * 120 },
            data: {
              label: name,
              template: field(step, "template"),
              when: field(step, "when"),
              depends: "",
              continueOnFailed: contOnFailed(step),
              withParam: field(step, "withParam"),
              loopSummary: loopSummaryOf(step),
              args: argsOf(step),
              templateRef: templateRefOf(step),
              path: [gi, si],
              horizontal: false,
            },
            type: "subflow",
          });
          ids.push(id);
        });
      // A step group only starts once the previous group finishes, so every
      // node in the previous group precedes every node in this one.
      for (const p of prevIds)
        for (const c of ids) edges.push({ id: `e-${p}-${c}`, source: p, target: c });
      prevIds = ids;
    });
    return { nodes, edges, kind: "steps" };
  }

  const dag = r.dag;
  if (
    dag &&
    typeof dag === "object" &&
    Array.isArray((dag as Record<string, unknown>).tasks)
  ) {
    const tasks = (dag as Record<string, unknown>).tasks as unknown[];
    const names = tasks.map((t, i) => field(t, "name") || `task-${i}`);
    const nameSet = new Set(names);
    // Argo `depends` is a boolean expr over task names (with .Succeeded etc.);
    // pull out the referenced task names by splitting on non-identifier chars.
    const depsOf = (t: unknown): string[] => {
      const d = field(t, "depends");
      if (!d) return [];
      return d.split(/[^A-Za-z0-9_-]+/).filter((tok) => nameSet.has(tok));
    };
    // Layer each task by its longest dependency chain for a left-to-right graph.
    const depth: Record<string, number> = {};
    const calc = (name: string, seen: Set<string>): number => {
      if (name in depth) return depth[name];
      if (seen.has(name)) return 0; // guard against cyclic depends
      seen.add(name);
      const deps = depsOf(tasks[names.indexOf(name)]);
      const d = deps.length ? 1 + Math.max(...deps.map((x) => calc(x, seen))) : 0;
      depth[name] = d;
      return d;
    };
    names.forEach((n) => calc(n, new Set()));
    const rowAt: Record<number, number> = {};
    const nodes: SubNode[] = tasks.map((t, i) => {
      const name = names[i];
      const d = depth[name] ?? 0;
      const row = rowAt[d] ?? 0;
      rowAt[d] = row + 1;
      return {
        id: name,
        position: { x: 60 + d * 230, y: 40 + row * 110 },
        data: {
          label: name,
          template: field(t, "template"),
          when: field(t, "when"),
          depends: field(t, "depends"),
          continueOnFailed: contOnFailed(t),
          withParam: field(t, "withParam"),
          loopSummary: loopSummaryOf(t),
          args: argsOf(t),
          templateRef: templateRefOf(t),
          path: [i],
          horizontal: true,
        },
        type: "subflow",
      };
    });
    const edges: Edge[] = [];
    tasks.forEach((t, i) => {
      for (const dep of depsOf(t))
        edges.push({ id: `e-${dep}-${names[i]}`, source: dep, target: names[i] });
    });
    return { nodes, edges, kind: "dag" };
  }
  return null;
}
