import { test, expect } from "@playwright/test";
import {
  carriedFrom,
  cleanAdvanced,
  cleanSettings,
  edgesForNewStep,
  fromIR,
  toIR,
  stepDisplayName,
  makeTriggerNode,
  handleId,
  synthesizePorts,
  availableOutputs,
  declaredPortsFromConfig,
  classifyConnection,
  sanitizeStepName,
  stepTaskNames,
  subflowInnerGraph,
  collapseDrill,
  TRIGGER_NODE_TYPE,
  SUBFLOW_TYPE,
  type DrillFrame,
  type RFNode,
} from "../src/graph";
import type { IR, Ports } from "../src/types";

const stepNode: RFNode = {
  id: "s1",
  type: "workflow",
  position: { x: 0, y: 0 },
  data: {
    typeId: "run-script",
    label: "Run script",
    ports: { inputs: [], outputs: [] },
    config: {},
  },
};

// Pure-logic unit test (no page/browser): a decompile-shaped IR with two
// raw-template nodes and a data edge between them must produce React Flow nodes
// whose handles match the edge's sourceHandle/targetHandle. Without the port
// synthesis in fromIR the raw nodes expose zero data ports, so React Flow would
// silently drop the edge and the imported workflow would look disconnected.

// Mirrors what decompiling corpus/upstream/artifact-passing.yaml yields: two raw
// nodes (no registry meta) and one data edge on named artifact ports.
const artifactPassingIR: IR = {
  workflowId: "wf",
  name: "artifact-passing",
  nodes: [
    { id: "generate-artifact", typeId: "raw-template", position: { x: 0, y: 0 }, raw: {} },
    { id: "consume-artifact", typeId: "raw-template", position: { x: 300, y: 0 }, raw: {} },
  ],
  edges: [
    {
      id: "e1",
      kind: "data",
      from: { nodeId: "generate-artifact", port: "hello-art" },
      to: { nodeId: "consume-artifact", port: "message" },
    },
  ],
};

test("fromIR gives raw nodes the handles their data edges reference", () => {
  // No registry meta for raw-template, so any handles must come from synthesis.
  const { nodes, edges } = fromIR(artifactPassingIR, {});

  expect(edges).toHaveLength(1);
  const edge = edges[0];

  const source = nodes.find((n) => n.id === edge.source);
  const target = nodes.find((n) => n.id === edge.target);
  expect(source).toBeDefined();
  expect(target).toBeDefined();

  // The edge's endpoints are direction-prefixed handle ids; the matching port
  // must exist on the node so React Flow renders the edge.
  const outHandles = source!.data.ports.outputs.map((p) => handleId("out", p.name));
  const inHandles = target!.data.ports.inputs.map((p) => handleId("in", p.name));
  expect(outHandles).toContain(edge.sourceHandle);
  expect(inHandles).toContain(edge.targetHandle);

  // And nothing spurious: only the referenced ports are synthesized.
  expect(source!.data.ports.outputs.map((p) => p.name)).toEqual(["hello-art"]);
  expect(target!.data.ports.inputs.map((p) => p.name)).toEqual(["message"]);
});

test("a raw node offers every output its template declares, wired or not", () => {
  // A when condition can read an output no edge carries, so it has to be in scope too.
  const ir = {
    nodes: [
      {
        id: "shift-traffic",
        typeId: "raw-template",
        raw: {
          name: "shift",
          outputs: {
            parameters: [
              { name: "requests", valueFrom: { path: "/tmp/requests" } },
              { name: "window", valueFrom: { path: "/tmp/window" } },
            ],
          },
          container: { image: "alpine:3.20" },
        },
        position: { x: 0, y: 0 },
      },
    ],
    edges: [],
  } as unknown as IR;
  const { nodes } = fromIR(ir, {});
  expect(nodes[0].data.ports.outputs.map((p) => p.name)).toEqual(["requests", "window"]);
});

test("toIR persists the entry trigger and fromIR restores it (dyb.6)", () => {
  const trigger = makeTriggerNode("manual", { x: -280, y: 40 });
  const ir = toIR("wf", "demo", [trigger, stepNode], []);

  // The trigger is captured as UI-only metadata and stripped from the compiled
  // nodes (so the DAG the compiler sees is unchanged).
  expect(ir.trigger).toEqual({ kind: "manual", position: { x: -280, y: 40 } });
  expect(ir.nodes.map((n) => n.id)).toEqual(["s1"]);

  // A reload restores the exact trigger node: the only way a manual/webhook
  // trigger survives, since neither leaves any other IR trace.
  const { nodes } = fromIR(ir, {});
  const restored = nodes.find((n) => n.type === TRIGGER_NODE_TYPE);
  expect(restored).toBeDefined();
  expect(restored!.data.triggerKind).toBe("manual");
  expect(restored!.position).toEqual({ x: -280, y: 40 });
});

test("a restored trigger is joined to the steps it fires, and the edge does not compile", () => {
  const trigger = makeTriggerNode("manual", { x: -280, y: 40 });
  const ir = toIR("wf", "demo", [trigger, stepNode], []);

  const { nodes, edges } = fromIR(ir, {});
  const restored = nodes.find((n) => n.type === TRIGGER_NODE_TYPE)!;
  const drawn = edges.filter((e) => e.source === restored.id);
  expect(drawn.map((e) => e.target)).toEqual(["s1"]);
  expect(drawn[0].data!.kind).toBe("control");

  // Saving again drops the synthesized edge, so the compiled DAG is untouched.
  expect(toIR("wf", "demo", nodes, edges).edges).toEqual([]);
});

test("stepDisplayName tells sibling subflow tasks apart by their task name", () => {
  // B and C both run echo-thrice, so the label alone named them identically.
  const label = "echo-thrice";
  expect(stepDisplayName("B", { label }, "subflow")).toBe("B");
  expect(stepDisplayName("C", { label }, "subflow")).toBe("C");

  expect(stepDisplayName("B", { name: "renamed", label }, "subflow")).toBe("renamed");
  // A generated id is not a name anyone chose, so the label is all that is left.
  expect(stepDisplayName("node_abc123_1", { label }, "subflow")).toBe(label);
  expect(stepDisplayName(undefined, undefined, "subflow")).toBe("subflow");
});

test("a trigger-less workflow round-trips without gaining a trigger (dyb.6)", () => {
  // The semantic guard: a step-first workflow with no trigger must
  // stay trigger-less on reload, and never synthesize one it didn't have.
  const ir = toIR("wf", "demo", [stepNode], []);
  expect(ir.trigger).toBeUndefined();

  const { nodes } = fromIR(ir, {});
  expect(nodes.some((n) => n.type === TRIGGER_NODE_TYPE)).toBe(false);
});

test("declaredPortsFromConfig derives typed ports from config I/O", () => {
  const ports = declaredPortsFromConfig({
    inputs: { parameters: [{ name: "msg" }], artifacts: [{ name: "src" }] },
    outputs: {
      parameters: [{ name: "sha", valueFrom: { path: "/tmp/sha" } }],
      artifacts: [{ name: "bin" }],
    },
  });
  expect(ports.inputs).toEqual([
    { name: "msg", type: "parameter" },
    { name: "src", type: "artifact" },
  ]);
  expect(ports.outputs).toEqual([
    { name: "sha", type: "parameter" },
    { name: "bin", type: "artifact" },
  ]);
  // Empty/absent config yields empty lanes, never throws.
  expect(declaredPortsFromConfig(undefined)).toEqual({ inputs: [], outputs: [] });
});

test("a script's declared params are wireable parameter inputs", () => {
  expect(declaredPortsFromConfig({ params: ["rows"] }).inputs).toEqual([
    { name: "rows", type: "parameter" },
  ]);

  const types = {
    "http-request": {
      typeId: "http-request",
      ports: {
        inputs: [],
        outputs: [{ name: "result", type: "parameter", autoResult: true }],
      },
    },
    "run-script": {
      typeId: "run-script",
      ports: {
        inputs: [{ name: "repo", type: "artifact" }],
        outputs: [
          { name: "repo", type: "artifact" },
          { name: "result", type: "parameter", autoResult: true },
        ],
      },
    },
  } as unknown as Parameters<typeof classifyConnection>[1];

  const nodes: RFNode[] = [
    {
      id: "fetch",
      type: "workflow",
      position: { x: 0, y: 0 },
      data: { typeId: "http-request", label: "HTTP", ports: { inputs: [], outputs: [] }, config: {} },
    },
    {
      id: "reshape",
      type: "workflow",
      position: { x: 0, y: 100 },
      data: {
        typeId: "run-script",
        label: "Script",
        ports: { inputs: [], outputs: [] },
        config: { language: "python", source: "print(1)", params: ["rows"] },
      },
    },
  ];

  expect(
    classifyConnection(nodes, types, "fetch", handleId("out", "result"), "reshape", handleId("in", "rows")),
  ).toBe("data");
  // An artifact output into the same parameter port stays refused.
  expect(
    classifyConnection(nodes, types, "reshape", handleId("out", "repo"), "reshape", handleId("in", "rows")),
  ).toBeNull();
});

test("sanitizeStepName mirrors the compiler's task-name rule", () => {
  expect(sanitizeStepName("Build Image")).toBe("build-image");
  expect(sanitizeStepName("deploy: prod, now")).toBe("deploy-prod-now");
  expect(sanitizeStepName("")).toBe("workflow");
});

// The same two strings come out of compiler.TestTaskNamesPastTheLimitMatchTheCanvas, so the
// canvas and the compiler cannot drift on a name Argo would refuse at 128 characters.
test("stepTaskNames cuts a long name the way the compiler does", () => {
  const long = "a".repeat(200);
  const mk = (id: string): RFNode => ({ ...stepNode, id, data: { ...stepNode.data, name: long } });
  const names = stepTaskNames([mk("n1"), mk("n2")]);
  expect(names.get("n1")).toBe(`${"a".repeat(115)}-c2a908d98f5d`);
  expect(names.get("n2")).toBe(`${"a".repeat(113)}-c2a908d98f5d-2`);
});

test("availableOutputs lists upstream outputs as insertable tokens", () => {
  // A container producer with a declared output parameter, an http-request whose
  // result is auto-result (stdout), plus the selected node itself (excluded) and
  // a trigger (excluded).
  const nodes: RFNode[] = [
    makeTriggerNode("manual", { x: -280, y: 0 }),
    {
      id: "n1",
      type: "workflow",
      position: { x: 0, y: 0 },
      data: {
        typeId: "container",
        label: "Plain container",
        name: "Build Image",
        ports: {
          inputs: [],
          outputs: [
            { name: "sha", type: "parameter" },
            { name: "bin", type: "artifact" },
          ],
        },
        config: {},
      },
    },
    {
      id: "n2",
      type: "workflow",
      position: { x: 300, y: 0 },
      data: {
        typeId: "http-request",
        label: "HTTP request",
        ports: {
          inputs: [],
          outputs: [{ name: "result", type: "parameter", autoResult: true }],
        },
        config: {},
      },
    },
    {
      id: "sel",
      type: "workflow",
      position: { x: 600, y: 0 },
      data: {
        typeId: "container",
        label: "Consumer",
        ports: { inputs: [], outputs: [{ name: "self", type: "parameter" }] },
        config: {},
      },
    },
  ];

  const outs = availableOutputs("sel", nodes);
  // The selected node and the trigger contribute nothing.
  expect(outs.map((o) => o.token)).toEqual([
    "{{tasks.build-image.outputs.parameters.sha}}",
    "{{tasks.build-image.outputs.artifacts.bin}}",
    "{{tasks.n2.outputs.result}}",
  ]);
  expect(outs[0].fieldLabel).toBe("Build Image → sha");
  // An unnamed node falls back to its id as the task name.
  expect(outs[2].stepName).toBe("n2");
});

// A decompile-shaped IR carrying one subflow node: a nested DAG template whose
// inner graph is a single editable node. Mirrors what the decompiler produces
// for a task that references a DAG/steps template (ir.SubflowConfig in config).
const subflowIR: IR = {
  workflowId: "wf",
  name: "has-subflow",
  nodes: [
    {
      id: "sf1",
      typeId: SUBFLOW_TYPE,
      position: { x: 0, y: 0 },
      config: {
        shell: { name: "inner-dag", inputs: { parameters: [{ name: "msg" }] } },
        kind: "dag",
        nodes: [
          {
            id: "a",
            typeId: "run-script",
            position: { x: 10, y: 20 },
            config: { script: "echo hi" },
          },
        ],
        edges: [],
      },
    },
  ],
  edges: [],
};

test("a subflow node round-trips its inner graph through fromIR/toIR untouched", () => {
  // No registry meta for "subflow"; the inner nodes/edges ride verbatim in config.
  const { nodes } = fromIR(subflowIR, {});
  const sf = nodes.find((n) => n.id === "sf1");
  expect(sf).toBeDefined();
  // Labeled from the nested template's shell name, not the bare typeId.
  expect(sf!.data.label).toBe("inner-dag");

  const ir = toIR("wf", "has-subflow", nodes, []);
  const cfg = ir.nodes.find((n) => n.id === "sf1")!.config as {
    shell: { name: string };
    kind: string;
    nodes: { id: string; config: { script: string } }[];
    edges: unknown[];
  };
  // The shell, kind and inner graph survive a load->save untouched.
  expect(cfg.shell.name).toBe("inner-dag");
  expect(cfg.kind).toBe("dag");
  expect(cfg.nodes).toHaveLength(1);
  expect(cfg.nodes[0].config.script).toBe("echo hi");
});

test("editing an inner node while drilled in serializes back into SubflowConfig", () => {
  // 1. Load the workflow, get the root canvas graph.
  const { nodes: rootNodes, edges: rootEdges } = fromIR(subflowIR, {});

  // 2. Drill into the subflow: build its inner canvas graph, and record the
  //    parent level on the stack (exactly what enterSubflow does in App.tsx).
  const sf = rootNodes.find((n) => n.id === "sf1")!;
  const inner = subflowInnerGraph(sf.data.config, {});
  const stack: DrillFrame[] = [
    { nodeId: "sf1", nodes: rootNodes, edges: rootEdges },
  ];
  expect(inner.nodes.map((n) => n.id)).toEqual(["a"]);

  // 3. Edit an inner node, as an Inspector config change on the nested canvas.
  const editedInner = inner.nodes.map((n) =>
    n.id === "a"
      ? { ...n, data: { ...n.data, config: { script: "echo bye" } } }
      : n,
  );

  // 4. Exit the drill-in: fold the edited inner graph back up into the root.
  const rootGraph = collapseDrill(stack, editedInner, inner.edges);

  // 5. Save/compile serializes the root; the subflow's inner node reflects the edit.
  const ir = toIR("wf", "has-subflow", rootGraph.nodes, rootGraph.edges);
  const cfg = ir.nodes.find((n) => n.id === "sf1")!.config as {
    shell: { name: string };
    kind: string;
    nodes: { id: string; config: { script: string } }[];
  };
  expect(cfg.nodes[0].config.script).toBe("echo bye");
  // The nested template shell and kind are preserved across the edit.
  expect(cfg.shell.name).toBe("inner-dag");
  expect(cfg.kind).toBe("dag");
});

test("a subflow nested inside a subflow persists an edit at arbitrary depth", () => {
  // Root subflow "sf1" whose inner graph is itself a subflow "sf2" whose inner
  // graph is a single leaf node.
  const nestedIR: IR = {
    workflowId: "wf",
    name: "nested",
    nodes: [
      {
        id: "sf1",
        typeId: SUBFLOW_TYPE,
        position: { x: 0, y: 0 },
        config: {
          shell: { name: "outer" },
          kind: "dag",
          nodes: [
            {
              id: "sf2",
              typeId: SUBFLOW_TYPE,
              position: { x: 0, y: 0 },
              config: {
                shell: { name: "middle" },
                kind: "dag",
                nodes: [
                  {
                    id: "leaf",
                    typeId: "run-script",
                    position: { x: 0, y: 0 },
                    config: { script: "old" },
                  },
                ],
                edges: [],
              },
            },
          ],
          edges: [],
        },
      },
    ],
    edges: [],
  };

  const { nodes: rootNodes, edges: rootEdges } = fromIR(nestedIR, {});
  const sf1 = rootNodes.find((n) => n.id === "sf1")!;
  const lvl1 = subflowInnerGraph(sf1.data.config, {});
  const sf2 = lvl1.nodes.find((n) => n.id === "sf2")!;
  const lvl2 = subflowInnerGraph(sf2.data.config, {});

  // Drill two levels deep, edit the leaf, then collapse both frames at once.
  const stack: DrillFrame[] = [
    { nodeId: "sf1", nodes: rootNodes, edges: rootEdges },
    { nodeId: "sf2", nodes: lvl1.nodes, edges: lvl1.edges },
  ];
  const editedLeaf = lvl2.nodes.map((n) =>
    n.id === "leaf"
      ? { ...n, data: { ...n.data, config: { script: "new" } } }
      : n,
  );
  const rootGraph = collapseDrill(stack, editedLeaf, lvl2.edges);

  const ir = toIR("wf", "nested", rootGraph.nodes, rootGraph.edges);
  const outer = ir.nodes.find((n) => n.id === "sf1")!.config as {
    nodes: { id: string; config: { nodes: { config: { script: string } }[] } }[];
  };
  // The two-levels-deep leaf edit made it all the way back into the root IR.
  expect(outer.nodes[0].config.nodes[0].config.script).toBe("new");
});

test("cleanAdvanced keeps the exponential-backoff knobs (6as.7)", () => {
  // The form renders a box per nodeAdvanced schema property, so a field skipped here is typed in and thrown away.
  const adv = cleanAdvanced({
    retryLimit: 3,
    retryBackoffDuration: "10s",
    retryBackoffFactor: 2,
    retryBackoffMaxDuration: "5m",
  });
  expect(adv).toEqual({
    retryLimit: 3,
    retryBackoffDuration: "10s",
    retryBackoffFactor: 2,
    retryBackoffMaxDuration: "5m",
  });
});

test("backoff settings on a node survive toIR and come back on fromIR (6as.7)", () => {
  const advanced = {
    retryLimit: 3,
    retryBackoffDuration: "10s",
    retryBackoffFactor: 2,
    retryBackoffMaxDuration: "5m",
  };
  const node: RFNode = { ...stepNode, data: { ...stepNode.data, advanced } };

  const ir = toIR("wf", "demo", [node], []);
  expect(ir.nodes[0].advanced).toEqual(advanced);

  const { nodes } = fromIR(ir, {});
  expect(nodes[0].data.advanced).toEqual(advanced);
});

test("cleanSettings keeps an imported archiveLogs flag (6as.7)", () => {
  // Nothing in the UI sets it, but an import can, and a re-save must keep it.
  expect(cleanSettings({ archiveLogs: true })).toEqual({ archiveLogs: true });
  expect(cleanSettings({ archiveLogs: false })).toEqual({ archiveLogs: false });
});

test("cleanSettings keeps the manifest's own labels and annotations (vtr.23)", () => {
  // Where Argo's UI reads a workflow's title and description from, so losing them is visible to a user.
  expect(
    cleanSettings({
      labels: { "workflows.argoproj.io/creator": "tim" },
      annotations: { "workflows.argoproj.io/description": "nightly build" },
    }),
  ).toEqual({
    labels: { "workflows.argoproj.io/creator": "tim" },
    annotations: { "workflows.argoproj.io/description": "nightly build" },
  });

  // They are the object's own metadata, distinct from the pod's and the CronWorkflow child's.
  expect(
    cleanSettings({
      labels: { tier: "own" },
      podMetadata: { labels: { tier: "pod" } },
      workflowMetadata: { labels: { tier: "child" } },
    }),
  ).toEqual({
    labels: { tier: "own" },
    podMetadata: { labels: { tier: "pod" } },
    workflowMetadata: { labels: { tier: "child" } },
  });

  // A blank key is a half-filled form row, and an all-blank map serializes to nothing.
  expect(cleanSettings({ labels: { "  ": "x" }, annotations: {} })).toBeUndefined();
});

test("an imported manifest's labels and annotations survive a canvas save (vtr.23)", () => {
  const settings = {
    labels: { env: "prod" },
    annotations: { "workflows.argoproj.io/title": "Nightly" },
  };
  const withMetadata: IR = { ...subflowIR, settings };

  const { nodes, edges } = fromIR(withMetadata, {});
  const ir = toIR(
    withMetadata.workflowId,
    withMetadata.name,
    nodes,
    edges,
    [],
    withMetadata.settings,
    undefined,
    undefined,
    undefined,
    carriedFrom(withMetadata),
  );

  expect(ir.settings?.labels).toEqual({ env: "prod" });
  expect(ir.settings?.annotations).toEqual({
    "workflows.argoproj.io/title": "Nightly",
  });
});

// An import-shaped IR carrying every field the canvas has no editor for.
const importedIR: IR = {
  workflowId: "wf",
  name: "imported",
  entrypoint: "loop",
  entrypointShape: "steps",
  rawTemplates: [{ name: "cleanup", container: { image: "alpine" } }],
  specExtras: { podResources: { limits: { cpu: "2" } } },
  templateExtras: {
    "say-hello": { pendingTimeout: "30s" },
    cleanup: { pendingTimeout: "10s" },
    loop: { pendingTimeout: "5s" },
  },
  settings: { onExit: "cleanup" },
  nodes: [
    {
      id: "hello",
      typeId: "run-script",
      position: { x: 0, y: 0 },
      config: { script: "echo hi" },
      sourceTemplate: "say-hello",
    },
  ],
  edges: [],
};

test("an imported workflow keeps its non-canvas fields across a canvas save (vtr.9)", () => {
  const { nodes, edges } = fromIR(importedIR, {});
  const ir = toIR(
    importedIR.workflowId,
    importedIR.name,
    nodes,
    edges,
    importedIR.params ?? [],
    importedIR.settings,
    importedIR.kind,
    importedIR.cron,
    importedIR.generateName,
    carriedFrom(importedIR),
  );

  expect(ir.entrypoint).toBe("loop");
  expect(ir.entrypointShape).toBe("steps");
  expect(ir.rawTemplates).toEqual(importedIR.rawTemplates);
  expect(ir.specExtras).toEqual(importedIR.specExtras);
  expect(ir.templateExtras).toEqual(importedIR.templateExtras);
  // Lose this and the onExit/hook/raw-body refs the compiler rewrites by it dangle.
  expect(ir.nodes[0].sourceTemplate).toBe("say-hello");
});

test("deleting a node drops the template extras keyed to it (vtr.9)", () => {
  // Keeping it would outlive its template and land on whatever claims that name.
  const { edges } = fromIR(importedIR, {});
  const ir = toIR(
    importedIR.workflowId,
    importedIR.name,
    [],
    edges,
    [],
    importedIR.settings,
    undefined,
    undefined,
    undefined,
    carriedFrom(importedIR),
  );

  expect(ir.templateExtras).toEqual({
    // Still emitted as a passthrough template.
    cleanup: { pendingTimeout: "10s" },
    // Still the name of the synthesized entrypoint wrapper.
    loop: { pendingTimeout: "5s" },
  });
});

test("a subflow's inner node keeps its template extras alive (vtr.9)", () => {
  const ir: IR = {
    workflowId: "wf",
    name: "has-subflow",
    templateExtras: { "inner-leaf": { pendingTimeout: "30s" } },
    nodes: [
      {
        id: "sf1",
        typeId: SUBFLOW_TYPE,
        position: { x: 0, y: 0 },
        config: {
          shell: { name: "inner-dag" },
          kind: "dag",
          nodes: [
            {
              id: "a",
              typeId: "run-script",
              position: { x: 0, y: 0 },
              config: {},
              sourceTemplate: "inner-leaf",
            },
          ],
          edges: [],
        },
      },
    ],
    edges: [],
  };

  const { nodes } = fromIR(ir, {});
  const out = toIR("wf", "has-subflow", nodes, [], [], undefined, undefined, undefined, undefined, carriedFrom(ir));
  expect(out.templateExtras).toEqual({ "inner-leaf": { pendingTimeout: "30s" } });
});

// An imported CronWorkflow whose spec carries a key ir.CronConfig has no field for.
const cronExtrasIR: IR = {
  ...importedIR,
  kind: "CronWorkflow",
  cron: { schedule: "0 * * * *" },
  cronExtras: { futureCronKnob: { deep: ["value"] } },
};

test("switching the kind away from CronWorkflow drops the cron spec's extras (mf6b)", () => {
  // They belong to a level a plain Workflow does not have, so the compiler would merge them onto spec itself.
  const { nodes, edges } = fromIR(cronExtrasIR, {});
  const ir = toIR(
    cronExtrasIR.workflowId,
    cronExtrasIR.name,
    nodes,
    edges,
    [],
    cronExtrasIR.settings,
    "Workflow",
    undefined,
    undefined,
    carriedFrom(cronExtrasIR),
  );

  expect(ir.cronExtras).toBeUndefined();
});

test("a workflow that stays a CronWorkflow keeps the cron spec's extras (mf6b)", () => {
  // Dropping them on the kind that does own them would trade a stale key for a lost one.
  const { nodes, edges } = fromIR(cronExtrasIR, {});
  const ir = toIR(
    cronExtrasIR.workflowId,
    cronExtrasIR.name,
    nodes,
    edges,
    [],
    cronExtrasIR.settings,
    "CronWorkflow",
    cronExtrasIR.cron,
    undefined,
    carriedFrom(cronExtrasIR),
  );

  expect(ir.cronExtras).toEqual({ futureCronKnob: { deep: ["value"] } });
});

test("an IR key the canvas has never heard of survives a canvas save (vtr.18)", () => {
  // The property and not today's field list: folder is a real key, the invented one stands in for every field still to come.
  const futureIR = {
    ...importedIR,
    folder: "nightly",
    someFieldNobodyHasWrittenYet: { deep: ["value"] },
  } as unknown as IR;

  const { nodes, edges } = fromIR(futureIR, {});
  const ir = toIR(
    futureIR.workflowId,
    futureIR.name,
    nodes,
    edges,
    futureIR.params ?? [],
    futureIR.settings,
    futureIR.kind,
    futureIR.cron,
    futureIR.generateName,
    carriedFrom(futureIR),
  );

  const out = ir as unknown as Record<string, unknown>;
  expect(out.someFieldNobodyHasWrittenYet).toEqual({ deep: ["value"] });
  expect(out.folder).toBe("nightly");
  // The canvas still owns what it draws, so the nodes come from it and not from the import.
  expect(ir.nodes.map((n) => n.id)).toEqual(["hello"]);
});

test("the carried remainder never overwrites a canvas edit (vtr.18)", () => {
  // Keeping unknown keys is only safe while the known ones still lose to the canvas.
  const cronIR: IR = {
    ...importedIR,
    kind: "CronWorkflow",
    cron: { schedule: "0 * * * *" },
    trigger: { kind: "schedule", position: { x: -280, y: 0 } },
    params: [{ name: "env", value: "prod" }],
    settings: { namespace: "argo" },
  };

  // Save a canvas that has had the trigger, kind, cron, params and settings all cleared.
  const { nodes, edges } = fromIR(cronIR, {});
  const ir = toIR(
    cronIR.workflowId,
    "renamed",
    nodes.filter((n) => n.type !== TRIGGER_NODE_TYPE),
    edges,
    [],
    undefined,
    "WorkflowTemplate",
    undefined,
    undefined,
    carriedFrom(cronIR),
  );

  expect(ir.name).toBe("renamed");
  expect(ir.kind).toBeUndefined();
  expect(ir.cron).toBeUndefined();
  expect(ir.trigger).toBeUndefined();
  // Cleared params are left out, and the carry doesn't bring the old ones back.
  expect(ir.params).toBeUndefined();
  expect(ir.settings).toBeUndefined();
  // The genuinely un-modelled fields still ride along.
  expect(ir.entrypoint).toBe("loop");
});

// An IR whose node carries keys the canvas has no editor for: continueOn is a real ir.Node field types.ts has never modelled, the invented one stands in for every node field still to come.
const futureNodeIR = {
  ...importedIR,
  nodes: [
    {
      ...importedIR.nodes[0],
      continueOn: { failed: true },
      nodeKeyNobodyHasWrittenYet: { deep: ["value"] },
    },
  ],
} as unknown as IR;

test("a node key the canvas has never heard of survives a canvas save (vtr.25)", () => {
  const { nodes, edges } = fromIR(futureNodeIR, {});
  const ir = toIR(
    futureNodeIR.workflowId,
    futureNodeIR.name,
    nodes,
    edges,
    [],
    undefined,
    undefined,
    undefined,
    undefined,
    carriedFrom(futureNodeIR),
  );

  const out = ir.nodes[0] as unknown as Record<string, unknown>;
  expect(out.continueOn).toEqual({ failed: true });
  expect(out.nodeKeyNobodyHasWrittenYet).toEqual({ deep: ["value"] });
  // The canvas still owns what it draws.
  expect(out.id).toBe("hello");
  expect(out.config).toEqual({ script: "echo hi" });
});

test("a node's carried remainder never overwrites a canvas edit (vtr.25)", () => {
  const { nodes, edges } = fromIR(futureNodeIR, {});
  // Rename the node and retype it, the way the Inspector would.
  const edited = nodes.map((n) => ({
    ...n,
    id: "hello-renamed",
    data: { ...n.data, name: "Hello again", config: { script: "echo bye" } },
  }));
  const ir = toIR(
    futureNodeIR.workflowId,
    futureNodeIR.name,
    edited,
    edges,
    [],
    undefined,
    undefined,
    undefined,
    undefined,
    carriedFrom(futureNodeIR),
  );

  const out = ir.nodes[0] as unknown as Record<string, unknown>;
  expect(out.id).toBe("hello-renamed");
  expect(out.name).toBe("Hello again");
  expect(out.config).toEqual({ script: "echo bye" });
  // The remainder rides on the node, so a rename takes it along and does not strand it.
  expect(out.continueOn).toEqual({ failed: true });
});

test("deleting a node takes its carried remainder with it (vtr.25)", () => {
  const twoNodes = {
    ...futureNodeIR,
    nodes: [
      ...futureNodeIR.nodes,
      {
        id: "bye",
        typeId: "run-script",
        position: { x: 200, y: 0 },
        config: {},
        continueOn: { error: true },
      },
    ],
  } as unknown as IR;

  const { nodes, edges } = fromIR(twoNodes, {});
  const ir = toIR(
    twoNodes.workflowId,
    twoNodes.name,
    nodes.filter((n) => n.id !== "bye"),
    edges,
    [],
    undefined,
    undefined,
    undefined,
    undefined,
    carriedFrom(twoNodes),
  );

  // No id-keyed side table to go stale, so the deleted node's remainder cannot outlive it.
  expect(ir.nodes.map((n) => n.id)).toEqual(["hello"]);
  const out = ir.nodes[0] as unknown as Record<string, unknown>;
  expect(out.continueOn).toEqual({ failed: true });
});

test("a subflow's inner node keeps the keys the canvas has never heard of (vtr.25)", () => {
  const ir = {
    workflowId: "wf",
    name: "has-subflow",
    nodes: [
      {
        id: "sf1",
        typeId: SUBFLOW_TYPE,
        position: { x: 0, y: 0 },
        config: {
          shell: { name: "inner-dag" },
          kind: "dag",
          nodes: [
            {
              id: "a",
              typeId: "run-script",
              position: { x: 0, y: 0 },
              config: {},
              continueOn: { failed: true },
              nodeKeyNobodyHasWrittenYet: "deep",
            },
          ],
          edges: [],
        },
      },
    ],
    edges: [],
  } as unknown as IR;

  // Drill into the subflow and back out: the inner graph goes through the same fromIR/toIR pair at every depth.
  const { nodes } = fromIR(ir, {});
  const inner = subflowInnerGraph(nodes[0].data.config, {});
  const stack: DrillFrame[] = [{ nodeId: "sf1", nodes, edges: [] }];
  const collapsed = collapseDrill(stack, inner.nodes, inner.edges);
  const out = toIR("wf", "has-subflow", collapsed.nodes, collapsed.edges);

  const innerNode = (
    out.nodes[0].config as { nodes: Record<string, unknown>[] }
  ).nodes[0];
  expect(innerNode.continueOn).toEqual({ failed: true });
  expect(innerNode.nodeKeyNobodyHasWrittenYet).toBe("deep");
});

test("only the Required toggle drops a parameter's default, never an empty box", () => {
  const ir = toIR("wf", "params", [], [], [
    { name: "required", value: undefined },
    { name: "blank", value: "" },
    { name: "set", value: "prod" },
  ]);

  // An absent key is the whole signal, so a present-but-undefined value would still declare a default of "" over the wire.
  const emitted = (ir.params ?? []) as Record<string, unknown>[];
  expect("value" in emitted[0]).toBe(false);
  expect(emitted[1].value).toBe("");
  expect(emitted[2].value).toBe("prod");
  expect(JSON.parse(JSON.stringify(ir.params))).toEqual([
    { name: "required" },
    { name: "blank", value: "" },
    { name: "set", value: "prod" },
  ]);
});

// Ports as the registry declares them for the two nodes in the CI shape everybody
// builds first. Picking Git checkout and then Container off its "+" must not leave
// Run blocked on "needs a source connected to its repo input": the picker
// draws the run-after edge and ValidateRunnable counts only data edges.
const GIT_CHECKOUT_PORTS: Ports = {
  inputs: [],
  outputs: [{ name: "repo", type: "artifact" }],
};
const RUN_CONTAINER_PORTS: Ports = {
  inputs: [{ name: "repo", type: "artifact" }],
  outputs: [
    { name: "repo", type: "artifact" },
    { name: "result", type: "parameter" },
  ],
};

function pickedNode(id: string, typeId: string, ports: Ports): RFNode {
  return {
    id,
    type: "workflow",
    position: { x: 0, y: 0 },
    data: { typeId, label: typeId, ports, config: {} },
  };
}

test("a step added from a checkout's + gets the repo artifact wired, not just run-after", () => {
  const wired = edgesForNewStep("n1", "n2", GIT_CHECKOUT_PORTS, RUN_CONTAINER_PORTS);
  expect(wired.map((e) => e.data!.kind)).toEqual(["control", "data"]);

  const data = wired.find((e) => e.data!.kind === "data")!;
  expect(data.sourceHandle).toBe(handleId("out", "repo"));
  expect(data.targetHandle).toBe(handleId("in", "repo"));

  // The saved IR is what the run path validates, so repo -> repo has to reach it.
  const ir = toIR("wf", "ci", [
    pickedNode("n1", "git-checkout", GIT_CHECKOUT_PORTS),
    pickedNode("n2", "run-container", RUN_CONTAINER_PORTS),
  ], wired);
  expect(ir.edges.filter((e) => e.kind === "data")).toEqual([
    { id: data.id, kind: "data", from: { nodeId: "n1", port: "repo" }, to: { nodeId: "n2", port: "repo" } },
  ]);
});

test("the + wires no data edge when the port match is ambiguous", () => {
  const kinds = (source: Ports, target: Ports) =>
    edgesForNewStep("n1", "n2", source, target).map((e) => e.data!.kind);

  // Two artifact outputs: which one feeds the repo input is the author's call.
  const twoOutputs: Ports = {
    inputs: [],
    outputs: [
      { name: "repo", type: "artifact" },
      { name: "dist", type: "artifact" },
    ],
  };
  expect(kinds(twoOutputs, RUN_CONTAINER_PORTS)).toEqual(["control"]);

  // Same at the other end: two artifact inputs to choose between.
  const twoInputs: Ports = {
    inputs: [
      { name: "repo", type: "artifact" },
      { name: "cache", type: "artifact" },
    ],
    outputs: [],
  };
  expect(kinds(GIT_CHECKOUT_PORTS, twoInputs)).toEqual(["control"]);

  // A catalog-ref target has no ports at all, so there is nothing to wire.
  expect(kinds(GIT_CHECKOUT_PORTS, { inputs: [], outputs: [] })).toEqual(["control"]);

  // A parameter output cannot satisfy an artifact input.
  const paramOnly: Ports = { inputs: [], outputs: [{ name: "result", type: "parameter" }] };
  expect(kinds(paramOnly, RUN_CONTAINER_PORTS)).toEqual(["control"]);
});

test("synthesizePorts ignores the run-after control port", () => {
  const ir: IR = {
    ...artifactPassingIR,
    edges: [
      { id: "c1", kind: "control", from: { nodeId: "a", port: "run-after" }, to: { nodeId: "b", port: "run-after" } },
    ],
  };
  // Control edges use the always-rendered CONTROL_HANDLE, so no data port is
  // synthesized for them.
  expect(synthesizePorts(ir).size).toBe(0);
});
