import { MarkerType, type Edge, type Node } from "@xyflow/react";
import type {
  AvailableOutput,
  CarriedNode,
  CronConfig,
  EdgeKind,
  IR,
  IRNode,
  NodeAdvanced,
  NodeType,
  PodResources,
  Port,
  Ports,
  PortType,
  ResourceClaim,
  Sequence,
  Synchronization,
  TriggerKind,
  WorkflowEdgeData,
  WorkflowKind,
  WorkflowNodeData,
  WorkflowParam,
  WorkflowSettings,
} from "./types";
import { CONTROL_HANDLE, NODE_CANVAS_OWNED_KEYS } from "./types";
import { sha256Hex } from "./sha256";

export type RFNode = Node<WorkflowNodeData>;
export type RFEdge = Edge<WorkflowEdgeData>;

export type NodeTypeMap = Record<string, NodeType>;

// The React Flow node.type used for entry trigger nodes. They are UI-only:
// stripped from the IR by toIR and re-synthesized by fromIR for a CronWorkflow.
export const TRIGGER_NODE_TYPE = "trigger";

// The node typeId of a catalog-ref node: one that references an external,
// dagweave-authored catalog WorkflowTemplate. Unlike a registry node type it has
// no blueprint in nodeTypeList; its label and config form come from the catalog
// item named by config.itemId (see /api/catalog). Mirrors registry.CatalogRefTypeID.
export const CATALOG_REF_TYPE = "catalog-ref";

// The node typeId of a subflow node: one that stands in for a nested DAG/Steps
// template. Its config is an ir.SubflowConfig (the nested template's verbatim
// "shell" plus the recursively-decompiled inner graph, its own nodes and edges),
// so every inner node is editable via drill-in. Like a raw/catalog node it has
// no registry blueprint; the canvas special-cases it. Mirrors registry.SubflowTypeID.
export const SUBFLOW_TYPE = "subflow";

// The node typeId of a workflow-template-ref node: the single display node a
// workflow whose spec is just a spec.workflowTemplateRef decompiles to. Its config
// is an ir.WorkflowTemplateRefConfig (referenced template name, cluster scope,
// entrypoint, passed arguments). Like a raw/catalog node it has no registry
// blueprint; the canvas renders it read-only. Mirrors registry.WorkflowTemplateRefTypeID.
export const WORKFLOW_TEMPLATE_REF_TYPE = "workflow-template-ref";

// A WorkflowTemplate named by a step: a catalog item id, or the resource's own name.
export type WftRef = { name: string; itemId?: string };

// The WorkflowTemplate a reference step calls, or null for any other step.
export function wftRefOf(d: RFNode["data"]): WftRef | null {
  const cfg = (d.config ?? {}) as { itemId?: string; wftName?: string; name?: string };
  if (d.typeId === CATALOG_REF_TYPE) {
    const name = cfg.wftName || cfg.itemId;
    return name ? { name, itemId: cfg.itemId } : null;
  }
  if (d.typeId === WORKFLOW_TEMPLATE_REF_TYPE) return cfg.name ? { name: cfg.name } : null;
  return null;
}

// makeTriggerNode builds an entry trigger node. Trigger nodes are never
// serialized into the IR; they carry only their subtype and canvas position.
export function makeTriggerNode(
  triggerKind: TriggerKind,
  position: { x: number; y: number },
  id?: string,
): RFNode {
  return {
    id: id ?? genId("trigger"),
    type: TRIGGER_NODE_TYPE,
    position,
    data: {
      typeId: TRIGGER_NODE_TYPE,
      label: "Trigger",
      ports: { inputs: [], outputs: [] },
      config: {},
      triggerKind,
    },
  };
}

// Shared visual treatment for an edge, keyed on its kind, so imported edges
// (fromIR) and user-drawn edges (onConnect) render identically. Data edges are
// solid accent-blue "wires"; control (run-after) edges are muted, dashed and
// animated to read as ordering, not data. Stroke colour comes from CSS via the
// className; the arrow marker takes a fixed hue that reads on both themes.
const EDGE_MARKER_COLOR: Record<EdgeKind, string> = {
  data: "#4d8dff",
  control: "#7b8494",
};

export function edgeVisual(kind: EdgeKind): Partial<RFEdge> {
  return {
    className: `wf-edge wf-edge-${kind}`,
    animated: kind === "control",
    markerEnd: {
      type: MarkerType.ArrowClosed,
      width: 15,
      height: 15,
      color: EDGE_MARKER_COLOR[kind],
    },
  };
}

export function indexNodeTypes(types: NodeType[]): NodeTypeMap {
  const map: NodeTypeMap = {};
  for (const t of types) map[t.typeId] = t;
  return map;
}

let seq = 0;
export function genId(prefix: string): string {
  seq += 1;
  return `${prefix}_${Date.now().toString(36)}_${seq}`;
}

// Ids minted by genId look like "<prefix>_<base36-time>_<seq>". Any other id is a
// caller-supplied semantic name, e.g. a decompiled step/template name that the
// canvas can show as a node's title instead of falling back to the type label.
const GENERATED_ID = /^[a-z]+_[0-9a-z]{6,}_\d+$/;
export function isGeneratedId(id: string): boolean {
  return GENERATED_ID.test(id);
}

// The one title a step has: the canvas card, the inspector's Name field and every list of steps use it.
// The task name beats the label, which for a subflow is the shared template name. An imported step
// carries its name as its id rather than data.name, and a raw or subflow node can carry its template's name.
export function stepDisplayName(
  id: string | undefined,
  data: { name?: string; label?: string; typeId?: string; raw?: unknown; config?: unknown } | undefined,
  fallback: string,
): string {
  const stepName = id && !isGeneratedId(id) ? id : undefined;
  const rawName = (data?.raw as { name?: unknown } | null | undefined)?.name;
  const templateName =
    data?.typeId === SUBFLOW_TYPE
      ? subflowShellName(data.config)
      : typeof rawName === "string"
        ? rawName
        : undefined;
  return data?.name || stepName || templateName || data?.label || fallback;
}

// React Flow resolves handles by DOM id, so ids must be unique within a node.
// A node can have an input and an output with the same port name (e.g. run-script
// has "repo" both in and out), which would collide. Encode the direction into the
// DOM id (in:<port> / out:<port>) while the IR/compiler keep the bare port name.
export function handleId(dir: "in" | "out", port: string): string {
  return `${dir}:${port}`;
}

// portName strips the direction prefix back off a handle id. Tolerates an already
// bare name (no prefix) so older data still parses.
export function portName(handle: string | null | undefined): string {
  if (!handle) return "";
  const i = handle.indexOf(":");
  return i < 0 ? handle : handle.slice(i + 1);
}

// The edges a step gets when it is picked from another node's "+". Always the
// run-after edge, so the flow reads top-down. Plus an artifact edge when there is
// only one way to draw it: exactly one artifact output on the source, exactly one
// artifact input on the target. Artifacts are the only input ValidateRunnable
// requires, so wiring the obvious edge saves the author from having to drag it
// themselves. With two candidates at either end it wires nothing
// and does not guess. When the source is the entry trigger toIR strips both edges
// again, so there they are only decoration.
export function edgesForNewStep(
  sourceId: string,
  targetId: string,
  sourcePorts: Ports | undefined,
  targetPorts: Ports | undefined,
  skip?: Set<string>,
): RFEdge[] {
  const join = (kind: EdgeKind, from: string, to: string): RFEdge => ({
    id: genId("edge"),
    source: sourceId,
    target: targetId,
    sourceHandle: handleId("out", from),
    targetHandle: handleId("in", to),
    data: { kind },
    ...edgeVisual(kind),
  });
  const edges = [join("control", CONTROL_HANDLE, CONTROL_HANDLE)];
  const produced = (sourcePorts?.outputs ?? []).filter((p) => p.type === "artifact" && !skip?.has(p.name));
  const wanted = (targetPorts?.inputs ?? []).filter((p) => p.type === "artifact");
  if (produced.length === 1 && wanted.length === 1) {
    edges.push(join("data", produced[0].name, wanted[0].name));
  }
  return edges;
}

// The outputs a step only hands on from an input of the same name that nothing feeds (a
// script's repo with no checkout before it), so there are no files to wire to the next step.
// An output the config declares is the author's own and always counts.
export function passThroughPorts(node: RFNode | undefined, typePorts: Ports | undefined, edges: RFEdge[]): Set<string> {
  if (!node) return new Set();
  const fed = incidentPortNames(edges, node.id).inputs;
  const declared = new Set(declaredPortsFromConfig(node.data.config).outputs.map((p) => p.name));
  const inputs = new Set((typePorts?.inputs ?? []).map((p) => p.name));
  return new Set(
    (typePorts?.outputs ?? []).map((p) => p.name).filter((n) => inputs.has(n) && !fed.has(n) && !declared.has(n)),
  );
}

// Look up the data type of a handle on a node. Returns undefined for the
// control handle or unknown handles.
export function portType(
  nodes: RFNode[],
  types: NodeTypeMap,
  nodeId: string,
  handle: string | null | undefined,
  direction: "input" | "output",
): PortType | undefined {
  const name = portName(handle);
  if (!name || name === CONTROL_HANDLE) return undefined;
  const node = nodes.find((n) => n.id === nodeId);
  if (!node) return undefined;
  // A port the config declares is drawn as a handle, so it has to type here too.
  const merged = portsForConfig(types[node.data.typeId]?.ports, node.data.config);
  const ports = direction === "input" ? merged.inputs : merged.outputs;
  return ports.find((p) => p.name === name)?.type;
}

// Determine whether a connection is valid, and if so which kind of edge it
// produces. Returns null when the connection must be blocked.
export function classifyConnection(
  nodes: RFNode[],
  types: NodeTypeMap,
  source: string,
  sourceHandle: string | null | undefined,
  target: string,
  targetHandle: string | null | undefined,
): EdgeKind | null {
  if (!source || !target || !sourceHandle || !targetHandle) return null;
  if (source === target) return null;

  const sourceIsControl = portName(sourceHandle) === CONTROL_HANDLE;
  const targetIsControl = portName(targetHandle) === CONTROL_HANDLE;

  // A run-after handle may only connect to another run-after handle.
  if (sourceIsControl || targetIsControl) {
    return sourceIsControl && targetIsControl ? "control" : null;
  }

  const outType = portType(nodes, types, source, sourceHandle, "output");
  const inType = portType(nodes, types, target, targetHandle, "input");
  if (!outType || !inType) return null;
  return outType === inType ? "data" : null;
}

// Human-readable reason a drop was rejected, or null if the pairing is valid (or
// too incomplete to explain). Mirrors classifyConnection's deny branches so the
// two can never disagree: classifyConnection decides, this only explains.
export function rejectionReason(
  nodes: RFNode[],
  types: NodeTypeMap,
  source: string,
  sourceHandle: string | null | undefined,
  target: string,
  targetHandle: string | null | undefined,
): string | null {
  if (!source || !target || !sourceHandle || !targetHandle) return null;
  if (source === target) return "A step can't connect to itself.";

  const sourceIsControl = portName(sourceHandle) === CONTROL_HANDLE;
  const targetIsControl = portName(targetHandle) === CONTROL_HANDLE;
  if (sourceIsControl !== targetIsControl)
    return "Drag from the bottom tab to another step's top tab to set run order.";
  if (sourceIsControl && targetIsControl) return null;

  const outType = portType(nodes, types, source, sourceHandle, "output");
  const inType = portType(nodes, types, target, targetHandle, "input");
  if (!outType || !inType) return null;
  if (outType !== inType) {
    return outType === "artifact"
      ? "A file output only goes into a file input (purple square). To pass a value, add a value output to this step."
      : "A value output only goes into a value input (round). To pass a file, add a file output to this step.";
  }
  return null;
}

// Drop empty-key entries from a string map; returns undefined when nothing's left.
function cleanMap(
  m: Record<string, string> | undefined,
): Record<string, string> | undefined {
  if (!m) return undefined;
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(m)) if (k.trim()) out[k.trim()] = v;
  return Object.keys(out).length ? out : undefined;
}

// Trim and drop empty entries from a string list; undefined when nothing's left.
function cleanList(l: string[] | undefined): string[] | undefined {
  const out = (l ?? []).map((x) => x.trim()).filter(Boolean);
  return out.length ? out : undefined;
}

// Trim a pod-level resource budget, dropping it entirely when every box is blank.
// Used at both levels: workflow settings and a node's advanced block.
export function cleanPodResources(
  r: PodResources | undefined,
): PodResources | undefined {
  if (!r) return undefined;
  const out: PodResources = {};
  if (r.cpuRequest?.trim()) out.cpuRequest = r.cpuRequest.trim();
  if (r.cpuLimit?.trim()) out.cpuLimit = r.cpuLimit.trim();
  if (r.memoryRequest?.trim()) out.memoryRequest = r.memoryRequest.trim();
  if (r.memoryLimit?.trim()) out.memoryLimit = r.memoryLimit.trim();
  return Object.keys(out).length ? out : undefined;
}

// Trim a list of resource claims. A claim needs a name and something to point
// at, so a row missing either is a half-filled edit and is dropped. Which of the
// two references is set is left as typed: Argo is the one that rules on a claim
// naming both. Used at both levels.
export function cleanResourceClaims(
  claims: ResourceClaim[] | undefined,
): ResourceClaim[] | undefined {
  const out = (claims ?? [])
    .filter(
      (c) =>
        c?.name?.trim() &&
        (c.resourceClaimName?.trim() || c.resourceClaimTemplateName?.trim()),
    )
    .map((c) => ({
      name: c.name.trim(),
      ...(c.resourceClaimName?.trim()
        ? { resourceClaimName: c.resourceClaimName.trim() }
        : {}),
      ...(c.resourceClaimTemplateName?.trim()
        ? { resourceClaimTemplateName: c.resourceClaimTemplateName.trim() }
        : {}),
    }));
  return out.length ? out : undefined;
}

// Strip empty fields from a settings object so an untouched or half-filled form
// serializes to nothing (matching the compiler's omitempty behaviour). Returns
// undefined when nothing meaningful is set. A semaphore needs both configMap and
// key to be valid; a mutex needs a name.
export function cleanSettings(
  s: WorkflowSettings | undefined,
): WorkflowSettings | undefined {
  if (!s) return undefined;
  const out: WorkflowSettings = {};
  if (s.namespace?.trim()) out.namespace = s.namespace.trim();
  if (s.serviceAccountName?.trim())
    out.serviceAccountName = s.serviceAccountName.trim();
  if (typeof s.parallelism === "number") out.parallelism = s.parallelism;
  if (typeof s.dagParallelism === "number")
    out.dagParallelism = s.dagParallelism;
  if (typeof s.dagFailFast === "boolean") out.dagFailFast = s.dagFailFast;
  if (typeof s.dagSchedulingFailFast === "boolean")
    out.dagSchedulingFailFast = s.dagSchedulingFailFast;
  if (s.dagTarget?.trim()) out.dagTarget = s.dagTarget.trim();
  if (typeof s.priority === "number") out.priority = s.priority;
  if (s.metrics?.trim()) out.metrics = s.metrics;
  if (s.dagMetrics?.trim()) out.dagMetrics = s.dagMetrics;
  if (s.semaphore?.configMap?.trim() && s.semaphore?.key?.trim())
    out.semaphore = {
      configMap: s.semaphore.configMap.trim(),
      key: s.semaphore.key.trim(),
    };
  if (s.mutex?.name?.trim()) out.mutex = { name: s.mutex.name.trim() };
  if (s.synchronization?.trim()) out.synchronization = s.synchronization;
  if (s.workflowTemplateRef?.name?.trim())
    out.workflowTemplateRef = {
      name: s.workflowTemplateRef.name.trim(),
      ...(s.workflowTemplateRef.clusterScope ? { clusterScope: true } : {}),
    };
  if (typeof s.ttlSecondsAfterCompletion === "number")
    out.ttlSecondsAfterCompletion = s.ttlSecondsAfterCompletion;
  if (typeof s.ttlSecondsAfterSuccess === "number")
    out.ttlSecondsAfterSuccess = s.ttlSecondsAfterSuccess;
  if (typeof s.ttlSecondsAfterFailure === "number")
    out.ttlSecondsAfterFailure = s.ttlSecondsAfterFailure;
  if (typeof s.activeDeadlineSeconds === "number")
    out.activeDeadlineSeconds = s.activeDeadlineSeconds;
  // Pod GC is meaningful only with a strategy; a bare label selector is dropped.
  if (s.podGC?.strategy?.trim()) {
    const pg: NonNullable<WorkflowSettings["podGC"]> = {
      strategy: s.podGC.strategy.trim(),
    };
    const sel: Record<string, string> = {};
    for (const [k, v] of Object.entries(s.podGC.labelSelector ?? {}))
      if (k.trim()) sel[k.trim()] = v;
    if (Object.keys(sel).length) pg.labelSelector = sel;
    if (s.podGC.deleteDelay?.trim()) pg.deleteDelay = s.podGC.deleteDelay.trim();
    out.podGC = pg;
  }
  if (s.onExit?.trim()) out.onExit = s.onExit.trim();
  const hooks = (s.hooks ?? [])
    .filter((h) => h?.event?.trim())
    .map((h) => ({
      event: h.event.trim(),
      ...(h.template?.trim() ? { template: h.template.trim() } : {}),
      ...(h.expression?.trim() ? { expression: h.expression.trim() } : {}),
    }));
  if (hooks.length) out.hooks = hooks;
  if (s.templateDefaults?.trim()) out.templateDefaults = s.templateDefaults;
  if (s.podSpecPatch?.trim()) out.podSpecPatch = s.podSpecPatch;
  const podRes = cleanPodResources(s.podResources);
  if (podRes) out.podResources = podRes;
  const specClaims = cleanResourceClaims(s.resourceClaims);
  if (specClaims) out.resourceClaims = specClaims;
  if (s.artifactGCStrategy?.trim())
    out.artifactGCStrategy = s.artifactGCStrategy.trim();
  if (typeof s.archiveLogs === "boolean") out.archiveLogs = s.archiveLogs;
  {
    const ns = cleanList(s.dnsConfig?.nameservers);
    const se = cleanList(s.dnsConfig?.searches);
    const op = cleanMap(s.dnsConfig?.options);
    if (ns || se || op)
      out.dnsConfig = {
        ...(ns ? { nameservers: ns } : {}),
        ...(se ? { searches: se } : {}),
        ...(op ? { options: op } : {}),
      };
  }
  {
    const min = s.podDisruptionBudget?.minAvailable?.trim();
    const max = s.podDisruptionBudget?.maxUnavailable?.trim();
    if (min || max)
      out.podDisruptionBudget = {
        ...(min ? { minAvailable: min } : {}),
        ...(max ? { maxUnavailable: max } : {}),
      };
  }
  {
    const l = cleanMap(s.labels);
    const a = cleanMap(s.annotations);
    if (l) out.labels = l;
    if (a) out.annotations = a;
  }
  {
    const l = cleanMap(s.podMetadata?.labels);
    const a = cleanMap(s.podMetadata?.annotations);
    if (l || a)
      out.podMetadata = {
        ...(l ? { labels: l } : {}),
        ...(a ? { annotations: a } : {}),
      };
  }
  {
    const l = cleanMap(s.workflowMetadata?.labels);
    const a = cleanMap(s.workflowMetadata?.annotations);
    const lf = cleanMap(s.workflowMetadata?.labelsFrom);
    if (l || a || lf)
      out.workflowMetadata = {
        ...(l ? { labels: l } : {}),
        ...(a ? { annotations: a } : {}),
        ...(lf ? { labelsFrom: lf } : {}),
      };
  }
  const secrets = (s.imagePullSecrets ?? []).map((x) => x.trim()).filter(Boolean);
  if (secrets.length) out.imagePullSecrets = secrets;
  const cm = s.artifactRepositoryRef?.configMap?.trim();
  const key = s.artifactRepositoryRef?.key?.trim();
  if (cm || key) {
    const r: NonNullable<WorkflowSettings["artifactRepositoryRef"]> = {};
    if (cm) r.configMap = cm;
    if (key) r.key = key;
    out.artifactRepositoryRef = r;
  }
  // A volume needs a name; a nameless row is a half-filled edit. Default a
  // missing source to an empty-dir so the emitted volume is still valid.
  const volumes = (s.volumes ?? [])
    .filter((v) => v?.name?.trim())
    .map((v) => ({
      name: v.name.trim(),
      source: v.source ?? { emptyDir: {} },
    }));
  if (volumes.length) out.volumes = volumes;
  // A PVC template needs a name; nameless rows are half-filled edits.
  const claims = (s.volumeClaimTemplates ?? [])
    .filter((v) => v?.name?.trim())
    .map((v) => ({ name: v.name.trim(), ...(v.spec ? { spec: v.spec } : {}) }));
  if (claims.length) out.volumeClaimTemplates = claims;
  return Object.keys(out).length > 0 ? out : undefined;
}

// Strip empty fields from a cron config, mirroring cleanSettings. Returns
// undefined when nothing meaningful is set. Only attached to the IR when the kind
// is CronWorkflow (see toIR), so a non-cron workflow never carries a cron block.
export function cleanCron(c: CronConfig | undefined): CronConfig | undefined {
  if (!c) return undefined;
  const out: CronConfig = {};
  if (c.schedule?.trim()) out.schedule = c.schedule.trim();
  const schedules = (c.schedules ?? []).map((s) => s.trim()).filter(Boolean);
  if (schedules.length) out.schedules = schedules;
  if (c.timezone?.trim()) out.timezone = c.timezone.trim();
  if (c.concurrencyPolicy?.trim())
    out.concurrencyPolicy = c.concurrencyPolicy.trim();
  if (typeof c.startingDeadlineSeconds === "number")
    out.startingDeadlineSeconds = c.startingDeadlineSeconds;
  if (c.suspend) out.suspend = true;
  if (typeof c.successfulJobsHistoryLimit === "number")
    out.successfulJobsHistoryLimit = c.successfulJobsHistoryLimit;
  if (typeof c.failedJobsHistoryLimit === "number")
    out.failedJobsHistoryLimit = c.failedJobsHistoryLimit;
  if (c.when?.trim()) out.when = c.when.trim();
  return Object.keys(out).length > 0 ? out : undefined;
}

// A required parameter has no default at all, so the key must be absent and not present and undefined, or the IR still declares a default of "".
// A row with no name yet is still being typed, so it stays out of the IR and does not fail the whole workflow.
export function cleanParams(params: WorkflowParam[]): WorkflowParam[] {
  return params.filter((p) => p.name.trim() !== "").map((p) => {
    if (p.value !== undefined) return p;
    const { value: _dropped, ...rest } = p;
    return rest;
  });
}

// Strip empty fields from a node's Advanced settings, mirroring cleanSettings.
// rjsf leaves empty strings, empty arrays and half-filled rows behind; the
// compiler's omitempty only fires on true zero values, so we prune here. Returns
// undefined when nothing meaningful is set.
export function cleanAdvanced(
  a: NodeAdvanced | undefined,
): NodeAdvanced | undefined {
  if (!a) return undefined;
  const out: NodeAdvanced = {};

  const res: NonNullable<NodeAdvanced["resources"]> = {};
  if (a.resources?.cpuRequest?.trim()) res.cpuRequest = a.resources.cpuRequest.trim();
  if (a.resources?.cpuLimit?.trim()) res.cpuLimit = a.resources.cpuLimit.trim();
  if (a.resources?.memoryRequest?.trim())
    res.memoryRequest = a.resources.memoryRequest.trim();
  if (a.resources?.memoryLimit?.trim())
    res.memoryLimit = a.resources.memoryLimit.trim();
  if (Object.keys(res).length) out.resources = res;

  const podRes = cleanPodResources(a.podResources);
  if (podRes) out.podResources = podRes;

  const claims = cleanResourceClaims(a.resourceClaims);
  if (claims) out.resourceClaims = claims;

  const named = (a.containerClaims ?? []).map((n) => n?.trim()).filter(Boolean);
  if (named.length) out.containerClaims = named as string[];

  if (a.nodeSelector) {
    const sel: Record<string, string> = {};
    for (const [k, v] of Object.entries(a.nodeSelector))
      if (k.trim() && v?.trim()) sel[k.trim()] = v.trim();
    if (Object.keys(sel).length) out.nodeSelector = sel;
  }

  const env = (a.env ?? []).filter((e) => e?.name?.trim());
  if (env.length)
    out.env = env.map((e) => ({ name: e.name.trim(), value: e.value ?? "" }));

  const envFrom = (a.envFrom ?? []).filter(
    (e) => e?.configMap?.trim() || e?.secret?.trim(),
  );
  if (envFrom.length)
    out.envFrom = envFrom.map((e) => ({
      ...(e.configMap?.trim() ? { configMap: e.configMap.trim() } : {}),
      ...(e.secret?.trim() ? { secret: e.secret.trim() } : {}),
      ...(e.prefix?.trim() ? { prefix: e.prefix.trim() } : {}),
    }));

  if (typeof a.retryLimit === "number") out.retryLimit = a.retryLimit;
  if (a.retryPolicy?.trim()) out.retryPolicy = a.retryPolicy.trim();
  if (a.retryBackoffDuration?.trim())
    out.retryBackoffDuration = a.retryBackoffDuration.trim();
  if (typeof a.retryBackoffFactor === "number")
    out.retryBackoffFactor = a.retryBackoffFactor;
  if (a.retryBackoffMaxDuration?.trim())
    out.retryBackoffMaxDuration = a.retryBackoffMaxDuration.trim();
  if (a.memoizeKey?.trim()) out.memoizeKey = a.memoizeKey.trim();
  if (a.memoizeMaxAge?.trim()) out.memoizeMaxAge = a.memoizeMaxAge.trim();
  if (a.memoizeCacheConfigMap?.trim())
    out.memoizeCacheConfigMap = a.memoizeCacheConfigMap.trim();
  // Same halves cleanSettings requires of the workflow's lock, one level down.
  {
    const sync: Synchronization = {};
    if (a.synchronization?.semaphore?.configMap?.trim() &&
        a.synchronization?.semaphore?.key?.trim())
      sync.semaphore = {
        configMap: a.synchronization.semaphore.configMap.trim(),
        key: a.synchronization.semaphore.key.trim(),
      };
    if (a.synchronization?.mutex?.name?.trim())
      sync.mutex = { name: a.synchronization.mutex.name.trim() };
    if (Object.keys(sync).length) out.synchronization = sync;
  }
  if (typeof a.activeDeadlineSeconds === "number")
    out.activeDeadlineSeconds = a.activeDeadlineSeconds;
  if (a.timeout?.trim()) out.timeout = a.timeout.trim();
  if (a.pendingTimeout?.trim()) out.pendingTimeout = a.pendingTimeout.trim();
  if (a.imagePullPolicy) out.imagePullPolicy = a.imagePullPolicy;
  if (a.podSpecPatch?.trim()) out.podSpecPatch = a.podSpecPatch;

  // A mount needs both a volume name and a path; half-filled rows are dropped.
  const mounts = (a.volumeMounts ?? []).filter(
    (m) => m?.name?.trim() && m?.mountPath?.trim(),
  );
  if (mounts.length)
    out.volumeMounts = mounts.map((m) => ({
      name: m.name.trim(),
      mountPath: m.mountPath.trim(),
      ...(m.subPath?.trim() ? { subPath: m.subPath.trim() } : {}),
      ...(m.readOnly ? { readOnly: true } : {}),
    }));

  if (typeof a.daemon === "boolean") out.daemon = a.daemon;
  if (a.sidecars?.trim()) out.sidecars = a.sidecars;
  if (a.initContainers?.trim()) out.initContainers = a.initContainers;
  if (a.priorityClassName?.trim())
    out.priorityClassName = a.priorityClassName.trim();
  if (a.schedulerName?.trim()) out.schedulerName = a.schedulerName.trim();
  if (a.tolerations?.trim()) out.tolerations = a.tolerations;
  if (a.affinity?.trim()) out.affinity = a.affinity;
  if (a.serviceAccountName?.trim())
    out.serviceAccountName = a.serviceAccountName.trim();
  if (a.securityContext?.trim()) out.securityContext = a.securityContext;
  if (a.metrics?.trim()) out.metrics = a.metrics;

  {
    const l = cleanMap(a.podMetadata?.labels);
    const an = cleanMap(a.podMetadata?.annotations);
    if (l || an)
      out.podMetadata = {
        ...(l ? { labels: l } : {}),
        ...(an ? { annotations: an } : {}),
      };
  }

  return Object.keys(out).length > 0 ? out : undefined;
}

// Strip empty fields from a withSequence loop, mirroring cleanSettings. Returns
// undefined when nothing meaningful is set, so an untouched sequence serializes
// to nothing.
export function cleanSequence(s: Sequence | undefined): Sequence | undefined {
  if (!s) return undefined;
  const out: Sequence = {};
  if (s.count?.trim()) out.count = s.count.trim();
  if (s.start?.trim()) out.start = s.start.trim();
  if (s.end?.trim()) out.end = s.end.trim();
  if (s.format?.trim()) out.format = s.format.trim();
  return Object.keys(out).length > 0 ? out : undefined;
}

// Trim and drop blank lines from a withItems list. Returns undefined when no
// item survives, so an untouched/empty list serializes to nothing.
export function cleanWithItems(items: string[] | undefined): string[] | undefined {
  if (!items) return undefined;
  const out = items.map((s) => s.trim()).filter(Boolean);
  return out.length > 0 ? out : undefined;
}

// wouldCreateCycle reports whether adding an edge source->target would form a
// cycle, i.e. target can already reach source through existing edges. Both
// control and data edges become DAG dependencies, so every edge counts.
export function wouldCreateCycle(
  edges: RFEdge[],
  source: string,
  target: string,
): boolean {
  if (source === target) return true;
  const adj = new Map<string, string[]>();
  for (const e of edges) {
    const list = adj.get(e.source);
    if (list) list.push(e.target);
    else adj.set(e.source, [e.target]);
  }
  const stack = [target];
  const seen = new Set<string>();
  while (stack.length) {
    const cur = stack.pop() as string;
    if (cur === source) return true;
    if (seen.has(cur)) continue;
    seen.add(cur);
    for (const nxt of adj.get(cur) ?? []) stack.push(nxt);
  }
  return false;
}

// The only IR keys toIR rebuilds from canvas state; extend it when the canvas gains an editor, or that editor loses to the imported value.
const CANVAS_OWNED_KEYS = [
  "workflowId",
  "name",
  "generateName",
  "kind",
  "cron",
  "trigger",
  "params",
  "settings",
  "nodes",
  "edges",
] as const;

const OWNED = new Set<string>(CANVAS_OWNED_KEYS);

// Everything else, verbatim off the imported IR. Naming what the canvas owns instead of what it carries is what makes a key nobody has heard of survive a save.
export type CarriedIR = Omit<IR, (typeof CANVAS_OWNED_KEYS)[number]>;

// The fields liveTemplateNames reads, shared by a canvas node's data and an IR node.
type TemplateBearing = {
  typeId: string;
  config?: unknown;
  raw?: unknown;
  sourceTemplate?: string;
};

// Source names a templateExtras key can still describe; a stale key would land its knobs on whatever claims that name next.
export function liveTemplateNames(
  nodes: TemplateBearing[],
  carried: CarriedIR,
): Set<string> {
  const live = new Set<string>();
  // The synthesized wrapper is named after the entrypoint.
  if (carried.entrypoint) live.add(carried.entrypoint);
  for (const t of carried.rawTemplates ?? []) {
    const name = (t as { name?: unknown } | null)?.name;
    if (typeof name === "string" && name) live.add(name);
  }
  const walk = (list: TemplateBearing[]) => {
    for (const n of list) {
      if (n.sourceTemplate) live.add(n.sourceTemplate);
      const raw = n.raw as { name?: unknown } | null | undefined;
      if (raw && typeof raw.name === "string" && raw.name) live.add(raw.name);
      if (n.typeId !== SUBFLOW_TYPE) continue;
      const shell = subflowShellName(n.config);
      if (shell) live.add(shell);
      // A subflow absorbed its nested templates, which can carry extras too.
      walk((n.config as SubflowConfig | undefined)?.nodes ?? []);
    }
  };
  walk(nodes);
  return live;
}

// carriedFrom lifts the remainder off a loaded/imported IR, for App state to hold.
export function carriedFrom(ir: IR): CarriedIR {
  // A carried key ir/schema.json does not model, at the workflow or the node level, reaches the save and is rejected there by additionalProperties: false; failing loudly is the intent, so do not filter it out here.
  const rest: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(ir)) {
    if (OWNED.has(k) || v === undefined) continue;
    // An empty list is nothing to carry, and re-emitting it would be a gratuitous IR diff.
    if (Array.isArray(v) && v.length === 0) continue;
    rest[k] = v;
  }
  return rest as CarriedIR;
}

const NODE_OWNED = new Set<string>(NODE_CANVAS_OWNED_KEYS);

// carriedNodeFrom lifts the remainder off an imported IR node, for the canvas node's own data to hold.
function carriedNodeFrom(n: IRNode): CarriedNode | undefined {
  const rest: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(n)) {
    if (NODE_OWNED.has(k) || v === undefined) continue;
    rest[k] = v;
  }
  return Object.keys(rest).length ? (rest as CarriedNode) : undefined;
}

// React Flow state -> IR contract.
export function toIR(
  workflowId: string,
  name: string,
  nodes: RFNode[],
  edges: RFEdge[],
  params: WorkflowParam[] = [],
  settings?: WorkflowSettings,
  kind?: WorkflowKind,
  cron?: CronConfig,
  generateName?: string,
  carried?: CarriedIR,
): IR {
  const cleaned = cleanSettings(settings);
  // Only emit a cron block for a CronWorkflow, so switching the kind away drops
  // any leftover schedule from the IR the compiler sees.
  const cleanedCron =
    kind === "CronWorkflow" ? cleanCron(cron) : undefined;
  // Entry trigger nodes are UI-only: they map to workflow-level Kind/cron/webhook
  // config, not DAG tasks. Strip them (and any edge touching them) so the IR the
  // compiler and round-trip see is exactly the step DAG; the first real step has
  // no dependency on the trigger.
  const triggerNode = nodes.find((n) => n.type === TRIGGER_NODE_TYPE);
  const triggerIds = new Set(
    nodes.filter((n) => n.type === TRIGGER_NODE_TYPE).map((n) => n.id),
  );
  const stepNodes = nodes.filter((n) => !triggerIds.has(n.id));
  const stepEdges = edges.filter(
    (e) => !triggerIds.has(e.source) && !triggerIds.has(e.target),
  );
  // Persist the entry trigger's subtype + position as UI-only IR metadata so a
  // reload/load restores it. This is additive and compiler-ignored; the
  // trigger stays stripped from nodes/edges above so the compiled DAG is
  // unchanged. A manual/webhook trigger, unlike schedule, has no other IR trace.
  const trigger = triggerNode?.data.triggerKind
    ? {
        kind: triggerNode.data.triggerKind,
        position: { x: triggerNode.position.x, y: triggerNode.position.y },
      }
    : undefined;
  // Extras nothing on the canvas claims any more are dropped, not revived.
  const templateExtras = (() => {
    const all = carried?.templateExtras;
    if (!all) return undefined;
    const live = liveTemplateNames(
      stepNodes.map((n) => n.data),
      carried,
    );
    const kept = Object.fromEntries(
      Object.entries(all).filter(([tmpl]) => live.has(tmpl)),
    );
    return Object.keys(kept).length ? kept : undefined;
  })();

  // The cron spec's rescued keys sit a level above the workflow spec, so they leave with the kind that has that level.
  const cronExtras = kind === "CronWorkflow" ? carried?.cronExtras : undefined;

  // The carried keys with a live-referent rule, so they skip the remainder spread and are re-added filtered.
  const { templateExtras: _unfiltered, cronExtras: _unguarded, ...rest } = carried ?? {};

  return {
    // The remainder first, so every canvas-owned key below wins over the imported one.
    ...rest,
    ...(templateExtras ? { templateExtras } : {}),
    ...(cronExtras ? { cronExtras } : {}),
    workflowId,
    name,
    // Preserve an imported generateName verbatim (raw passthrough, no UI); absent
    // for a new/blank workflow so it uses name.
    ...(generateName ? { generateName } : {}),
    // WorkflowTemplate is the backend default, so omit it to keep the IR small
    // and stable; any other kind is written explicitly.
    ...(kind && kind !== "WorkflowTemplate" ? { kind } : {}),
    ...(cleanedCron ? { cron: cleanedCron } : {}),
    ...(trigger ? { trigger } : {}),
    // Left out when empty, so a save doesn't add a key the document never had.
    ...(cleanParams(params).length ? { params: cleanParams(params) } : {}),
    ...(cleaned ? { settings: cleaned } : {}),
    nodes: stepNodes.map((n) => ({
      // The node's remainder first, so every canvas-owned key below wins over the imported one.
      ...n.data.carried,
      id: n.id,
      typeId: n.data.typeId,
      // A node carries either a raw passthrough template or typed config; the IR
      // schema enforces exactly one (oneOf). A raw-template node keeps its
      // verbatim template and emits no config block.
      ...(n.data.raw !== undefined
        ? { raw: n.data.raw }
        : { config: n.data.config ?? {} }),
      // Raw and subflow nodes carry per-task arguments verbatim (see
      // IR.nodes[].arguments); pass them straight through so a load->save doesn't
      // lose them. A subflow behaves like a raw node at its own boundary.
      ...((n.data.raw !== undefined || n.data.typeId === SUBFLOW_TYPE) &&
      n.data.arguments !== undefined
        ? { arguments: n.data.arguments }
        : {}),
      position: { x: n.position.x, y: n.position.y },
      ...(n.data.name?.trim() ? { name: n.data.name.trim() } : {}),
      ...(!n.data.name?.trim() && isGeneratedId(n.id) && typeof n.data.label === "string" && n.data.label
        ? { label: n.data.label }
        : {}),
      ...(n.data.forEach?.items ? { forEach: n.data.forEach } : {}),
      ...(n.data.when?.trim() ? { when: n.data.when.trim() } : {}),
      ...(n.data.depends?.trim() ? { depends: n.data.depends.trim() } : {}),
      ...(() => {
        const items = cleanWithItems(n.data.withItems);
        return items ? { withItems: items } : {};
      })(),
      ...(() => {
        const seq = cleanSequence(n.data.withSequence);
        return seq ? { withSequence: seq } : {};
      })(),
      ...(() => {
        const adv = cleanAdvanced(n.data.advanced);
        return adv ? { advanced: adv } : {};
      })(),
      // Refs the compiler rewrites from this name to the emitted content-hash one.
      ...(n.data.sourceTemplate ? { sourceTemplate: n.data.sourceTemplate } : {}),
      ...(n.data.nodeVersion ? { nodeVersion: n.data.nodeVersion } : {}),
    })),
    edges: stepEdges.map((e) => ({
      id: e.id,
      kind: e.data?.kind ?? "data",
      from: { nodeId: e.source, port: portName(e.sourceHandle) },
      to: { nodeId: e.target, port: portName(e.targetHandle) },
    })),
  };
}

// The IR Edge records only kind=data, not whether it carries an artifact or a
// parameter, so a port synthesized from an edge (see synthesizePorts) gets this
// neutral default lane. It only drives the handle's CSS colour: a raw node has
// no registry meta, so classifyConnection can't re-type it anyway.
const SYNTH_PORT_TYPE: PortType = "parameter";

// React Flow silently drops an edge whose source/target handle DOM id doesn't
// exist on the node. A raw-template node has no registry meta, so it renders
// zero data ports, yet a decompiled workflow still carries data edges between
// such nodes (e.g. artifact-passing). synthesizePorts scans the IR edges and
// unions, into each node's declared meta ports, a port for every port name an
// incident edge references, so both ends of every edge have a real handle to
// render on. Control/run-after edges use CONTROL_HANDLE, which every node always
// renders, so they need no synthesis and are skipped.
export function synthesizePorts(
  ir: IR,
): Map<string, { inputs: Set<string>; outputs: Set<string> }> {
  const byNode = new Map<string, { inputs: Set<string>; outputs: Set<string> }>();
  const bucket = (id: string) => {
    let b = byNode.get(id);
    if (!b) {
      b = { inputs: new Set(), outputs: new Set() };
      byNode.set(id, b);
    }
    return b;
  };
  for (const e of ir.edges) {
    if (e.from.port && e.from.port !== CONTROL_HANDLE)
      bucket(e.from.nodeId).outputs.add(e.from.port);
    if (e.to.port && e.to.port !== CONTROL_HANDLE)
      bucket(e.to.nodeId).inputs.add(e.to.port);
  }
  return byNode;
}

// Shape of the I/O a faithful-import leaf node preserves verbatim in its config
// (config.inputs / config.outputs are the source template's Argo Inputs/Outputs).
type ArgoIO = {
  parameters?: { name?: string }[];
  artifacts?: { name?: string }[];
};

// declaredPortsFromConfig derives a node's data ports from the input/output
// parameters and artifacts its config preserves from the source template. This
// makes a real leaf type (container, script, resource, http, data, whose static
// meta ports are empty) visually wireable: an author can draw an
// edge from a declared output, and the compiler binds it (registry.DeclaredPorts
// mirrors this on the backend). A declared output parameter is path-backed, so
// it is never an auto-result port.
export function declaredPortsFromConfig(config: unknown): Ports {
  const cfg = (config ?? {}) as {
    inputs?: ArgoIO;
    outputs?: ArgoIO;
    params?: unknown;
  };
  const lane = (io: ArgoIO | undefined): Port[] => {
    const out: Port[] = [];
    for (const p of io?.parameters ?? [])
      if (p?.name) out.push({ name: p.name, type: "parameter" });
    for (const a of io?.artifacts ?? [])
      if (a?.name) out.push({ name: a.name, type: "artifact" });
    return out;
  };
  // run-script and run-container name the scalars they take from upstream here.
  const declared: Port[] = Array.isArray(cfg.params)
    ? cfg.params
        .filter((n): n is string => typeof n === "string" && n !== "")
        .map((name) => ({ name, type: "parameter" as PortType }))
    : [];
  return {
    inputs: [...declared, ...lane(cfg.inputs)],
    outputs: lane(cfg.outputs),
  };
}

// catalogRefConfig is the config of a catalog-ref step dropped from a catalogue item.
// The item's outputs are copied in, in Argo's shape, so declaredPortsFromConfig shows
// them as ports and the compiler binds an edge from one.
export function catalogRefConfig(item: NodeType, params: Record<string, unknown>) {
  const outs = item.ports?.outputs ?? [];
  const named = (type: PortType) => outs.filter((p) => p.type === type).map((p) => ({ name: p.name }));
  return {
    itemId: item.typeId,
    semver: item.version ?? "",
    params,
    ...(outs.length > 0 && { outputs: { parameters: named("parameter"), artifacts: named("artifact") } }),
  };
}

// mergePorts unions declared meta ports, config-declared ports (typed) and
// synthesized edge ports (name-only) into one port list per direction. A port's
// type is kept from the first typed source that names it (meta, then declared),
// and edge synthesis only adds names not already present.
function mergePorts(
  meta: Ports | undefined,
  declared: Ports | undefined,
  synth: { inputs: Set<string>; outputs: Set<string> } | undefined,
): Ports {
  const merge = (
    typed: Port[],
    extra: Port[],
    names: Set<string> | undefined,
  ): Port[] => {
    const out: Port[] = [];
    const have = new Set<string>();
    for (const p of [...typed, ...extra]) {
      if (!have.has(p.name)) {
        out.push(p);
        have.add(p.name);
      }
    }
    for (const name of names ?? []) {
      if (!have.has(name)) {
        out.push({ name, type: SYNTH_PORT_TYPE });
        have.add(name);
      }
    }
    return out;
  };
  return {
    inputs: merge(meta?.inputs ?? [], declared?.inputs ?? [], synth?.inputs),
    outputs: merge(meta?.outputs ?? [], declared?.outputs ?? [], synth?.outputs),
  };
}

// incidentPortNames collects the data-port names an existing edge references on
// a node, per direction. Used to preserve a wired handle when a node's ports are
// recomputed after a config edit, so an output an author already wired never
// orphans its edge even if the config text momentarily elides it.
export function incidentPortNames(
  edges: RFEdge[],
  nodeId: string,
): { inputs: Set<string>; outputs: Set<string> } {
  const inputs = new Set<string>();
  const outputs = new Set<string>();
  for (const e of edges) {
    if (e.source === nodeId) {
      const p = portName(e.sourceHandle);
      if (p && p !== CONTROL_HANDLE) outputs.add(p);
    }
    if (e.target === nodeId) {
      const p = portName(e.targetHandle);
      if (p && p !== CONTROL_HANDLE) inputs.add(p);
    }
  }
  return { inputs, outputs };
}

// portsForConfig computes a typed node's canvas ports from its type's static
// meta ports unioned with the ports its config declares (and any already-wired
// handles). Called when config changes so an author declaring an output sees the
// port appear immediately, and mirrors what fromIR does on import.
export function portsForConfig(
  metaPorts: Ports | undefined,
  config: unknown,
  wired?: { inputs: Set<string>; outputs: Set<string> },
): Ports {
  return mergePorts(metaPorts, declaredPortsFromConfig(config), wired);
}

// sanitizeStepName mirrors the compiler's sanitizeName (compiler/topo.go): lower
// case, every run of non-alphanumerics collapsed to a single dash, trimmed. It
// derives the DAG task name a node compiles to, so a picker-inserted token
// references the right task. stepTaskNames adds the compiler's numeric suffixes.
export function sanitizeStepName(name: string): string {
  let out = "";
  let prevDash = false;
  for (const ch of name.toLowerCase()) {
    if ((ch >= "a" && ch <= "z") || (ch >= "0" && ch <= "9")) {
      out += ch;
      prevDash = false;
    } else if (!prevDash) {
      out += "-";
      prevDash = true;
    }
  }
  out = out.replace(/^-+|-+$/g, "");
  return out || "workflow";
}

const TASK_NAME_LIMIT = 128;

// fitTaskName mirrors the compiler's fitName: past limit characters a name is cut and ends in
// 12 hex characters of the sha256 of the whole name, as Argo refuses a task name over 128.
function fitTaskName(name: string, limit: number): string {
  if (name.length <= limit) return name;
  const suffix = "-" + sha256Hex(name).slice(0, 12);
  return name.slice(0, limit - suffix.length).replace(/-+$/, "") + suffix;
}

// Mirrors the compiler's taskNameMap, suffixes included, so a token points at the task that is really emitted.
export function stepTaskNames(nodes: RFNode[]): Map<string, string> {
  const names = new Map<string, string>();
  const seen = new Set<string>();
  for (const n of nodes) {
    if (n.type === TRIGGER_NODE_TYPE || n.data.typeId === WORKFLOW_TEMPLATE_REF_TYPE) continue;
    const named = n.data.name?.trim();
    const base = named
      ? sanitizeStepName(named)
      : isGeneratedId(n.id) && typeof n.data.label === "string" && n.data.label
        ? sanitizeStepName(n.data.label)
        : n.id;
    let name = fitTaskName(base, TASK_NAME_LIMIT);
    for (let i = 2; seen.has(name); i++) {
      const suffix = `-${i}`;
      name = fitTaskName(base, TASK_NAME_LIMIT - suffix.length) + suffix;
    }
    seen.add(name);
    names.set(n.id, name);
  }
  return names;
}

// outputToken builds the exact Argo interpolation the compiler emits for a data
// edge to this output port (see compiler bindDataEdge), so hand-inserting it
// matches wiring visually.
function outputToken(step: string, p: Port): string {
  if (p.type === "artifact")
    return `{{tasks.${step}.outputs.artifacts.${p.name}}}`;
  if (p.autoResult) return `{{tasks.${step}.outputs.result}}`;
  return `{{tasks.${step}.outputs.parameters.${p.name}}}`;
}

// availableOutputs lists every other step's output ports as insertable tokens for
// the "use the output of step X" picker. It is a pure function of the current
// canvas: each node's data.ports.outputs already carries the merged meta +
// config-declared + edge-synthesized ports (see fromIR), so a step is offered the
// moment it declares or exposes an output, with no edge required. The selected node
// and UI-only trigger nodes are excluded.
export function availableOutputs(
  selectedNodeId: string | null,
  nodes: RFNode[],
): AvailableOutput[] {
  const out: AvailableOutput[] = [];
  const taskNames = stepTaskNames(nodes);
  for (const n of nodes) {
    if (n.id === selectedNodeId) continue;
    if (n.type === TRIGGER_NODE_TYPE) continue;
    const outputs = n.data.ports?.outputs ?? [];
    if (outputs.length === 0) continue;
    const display = stepDisplayName(n.id, { ...n.data, name: n.data.name?.trim() }, n.data.typeId);
    const step = taskNames.get(n.id) ?? n.id;
    for (const p of outputs) {
      out.push({
        nodeId: n.id,
        stepName: step,
        port: p.name,
        portType: p.type,
        token: outputToken(step, p),
        fieldLabel: `${display} → ${p.name}`,
      });
    }
  }
  return out;
}

// --- The shape a document needs before the canvas can draw it ----------------

// IR is an assertion over whatever JSON.parse returned, so at runtime every field
// below is unknown. The canvas reads three shapes and checks none: a string it
// trims, a list it maps, a record it walks. Nothing enforces them on the way in
// (the store persists a save body unvalidated and a draft is localStorage), so the
// wrong JSON type anywhere in here throws from App's own render, above every
// boundary. Field kinds mirror ir/schema.json, which the Go side drift-tests.
type Shape =
  | "string"
  | "number"
  | "boolean"
  | "any"
  | { list: Shape }
  | { map: Shape }
  | { fields: Record<string, Shape> };

const STRING_MAP: Shape = { map: "string" };
const RESOURCES: Shape = {
  fields: {
    cpuRequest: "string",
    cpuLimit: "string",
    memoryRequest: "string",
    memoryLimit: "string",
  },
};
const RESOURCE_CLAIMS: Shape = {
  list: {
    fields: {
      name: "string",
      resourceClaimName: "string",
      resourceClaimTemplateName: "string",
    },
  },
};
const POD_META: Shape = { fields: { labels: STRING_MAP, annotations: STRING_MAP } };
const POSITION: Shape = { fields: { x: "number", y: "number" } };

const SETTINGS_SHAPE: Shape = {
  fields: {
    namespace: "string",
    serviceAccountName: "string",
    parallelism: "number",
    dagParallelism: "number",
    dagFailFast: "boolean",
    dagSchedulingFailFast: "boolean",
    dagTarget: "string",
    priority: "number",
    metrics: "string",
    dagMetrics: "string",
    semaphore: { fields: { configMap: "string", key: "string" } },
    mutex: { fields: { name: "string" } },
    synchronization: "string",
    workflowTemplateRef: { fields: { name: "string", clusterScope: "boolean" } },
    ttlSecondsAfterCompletion: "number",
    ttlSecondsAfterSuccess: "number",
    ttlSecondsAfterFailure: "number",
    activeDeadlineSeconds: "number",
    podGC: {
      fields: {
        strategy: "string",
        labelSelector: STRING_MAP,
        deleteDelay: "string",
      },
    },
    onExit: "string",
    hooks: {
      list: { fields: { event: "string", template: "string", expression: "string" } },
    },
    templateDefaults: "string",
    podSpecPatch: "string",
    podResources: RESOURCES,
    resourceClaims: RESOURCE_CLAIMS,
    imagePullSecrets: { list: "string" },
    artifactRepositoryRef: { fields: { configMap: "string", key: "string" } },
    artifactGCStrategy: "string",
    archiveLogs: "boolean",
    dnsConfig: {
      fields: {
        nameservers: { list: "string" },
        searches: { list: "string" },
        options: STRING_MAP,
      },
    },
    podDisruptionBudget: {
      fields: { minAvailable: "string", maxUnavailable: "string" },
    },
    labels: STRING_MAP,
    annotations: STRING_MAP,
    podMetadata: POD_META,
    workflowMetadata: {
      fields: {
        labels: STRING_MAP,
        annotations: STRING_MAP,
        labelsFrom: STRING_MAP,
      },
    },
    volumes: { list: { fields: { name: "string", source: "any" } } },
    volumeClaimTemplates: { list: { fields: { name: "string", spec: "any" } } },
  },
};

const ADVANCED_SHAPE: Shape = {
  fields: {
    resources: RESOURCES,
    podResources: RESOURCES,
    resourceClaims: RESOURCE_CLAIMS,
    containerClaims: { list: "string" },
    nodeSelector: STRING_MAP,
    env: { list: { fields: { name: "string", value: "string" } } },
    envFrom: {
      list: { fields: { configMap: "string", secret: "string", prefix: "string" } },
    },
    retryLimit: "number",
    retryPolicy: "string",
    retryBackoffDuration: "string",
    retryBackoffFactor: "number",
    retryBackoffMaxDuration: "string",
    memoizeKey: "string",
    memoizeMaxAge: "string",
    memoizeCacheConfigMap: "string",
    synchronization: {
      fields: {
        semaphore: { fields: { configMap: "string", key: "string" } },
        mutex: { fields: { name: "string" } },
      },
    },
    activeDeadlineSeconds: "number",
    timeout: "string",
    pendingTimeout: "string",
    imagePullPolicy: "string",
    podSpecPatch: "string",
    volumeMounts: {
      list: {
        fields: {
          name: "string",
          mountPath: "string",
          subPath: "string",
          readOnly: "boolean",
        },
      },
    },
    daemon: "boolean",
    initContainers: "string",
    sidecars: "string",
    priorityClassName: "string",
    schedulerName: "string",
    tolerations: "string",
    affinity: "string",
    serviceAccountName: "string",
    securityContext: "string",
    metrics: "string",
    podMetadata: POD_META,
  },
};

// declaredPortsFromConfig iterates both lanes, and for..of over a number throws.
const ARGO_IO: Shape = {
  fields: { parameters: { list: "any" }, artifacts: { list: "any" } },
};

const NODE_SHAPE: Shape = {
  fields: {
    id: "string",
    typeId: "string",
    config: { fields: { inputs: ARGO_IO, outputs: ARGO_IO } },
    raw: "any",
    arguments: "any",
    name: "string",
    label: "string",
    sourceTemplate: "string",
    nodeVersion: "string",
    forEach: { fields: { items: "string" } },
    when: "string",
    depends: "string",
    withItems: { list: "any" },
    withSequence: {
      fields: { count: "string", start: "string", end: "string", format: "string" },
    },
    continueOn: "any",
    hooks: "any",
    onExit: "string",
    inline: "boolean",
    advanced: ADVANCED_SHAPE,
    position: POSITION,
  },
};

const ENDPOINT: Shape = { fields: { nodeId: "string", port: "string" } };
const EDGE_SHAPE: Shape = {
  fields: { id: "string", kind: "string", from: ENDPOINT, to: ENDPOINT },
};

const IR_SHAPE: Shape = {
  fields: {
    workflowId: "string",
    name: "string",
    generateName: "string",
    folder: "string",
    kind: "string",
    entrypoint: "string",
    entrypointShape: "string",
    entrypointInputs: "any",
    entrypointOutputs: "any",
    entrypointMetadata: "any",
    rawTemplates: { list: "any" },
    specExtras: "any",
    cronExtras: "any",
    templateExtras: "any",
    params: {
      list: {
        fields: {
          name: "string",
          value: "string",
          description: "string",
          valueFrom: { fields: { configMap: "string", key: "string" } },
        },
      },
    },
    artifacts: { list: { fields: { name: "string", source: "any" } } },
    settings: SETTINGS_SHAPE,
    cron: {
      fields: {
        schedule: "string",
        schedules: { list: "string" },
        timezone: "string",
        concurrencyPolicy: "string",
        startingDeadlineSeconds: "number",
        suspend: "boolean",
        successfulJobsHistoryLimit: "number",
        failedJobsHistoryLimit: "number",
        when: "string",
      },
    },
    trigger: { fields: { kind: "string", position: POSITION } },
    nodes: { list: NODE_SHAPE },
    edges: { list: EDGE_SHAPE },
  },
};

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

// The value as `shape`, or undefined when it cannot be read as one. Absent is what
// every reader here already copes with; the wrong type is what none of them does.
function shaped(v: unknown, shape: Shape): unknown {
  if (shape === "any") return v;
  if (v === undefined || v === null) return undefined;
  if (shape === "string") return typeof v === "string" ? v : undefined;
  if (shape === "number")
    return typeof v === "number" && Number.isFinite(v) ? v : undefined;
  if (shape === "boolean") return typeof v === "boolean" ? v : undefined;
  if ("list" in shape) {
    if (!Array.isArray(v)) return undefined;
    return v.map((x) => shaped(x, shape.list)).filter((x) => x !== undefined);
  }
  if ("map" in shape) {
    if (!isRecord(v)) return undefined;
    const out: Record<string, unknown> = {};
    for (const [k, x] of Object.entries(v)) {
      const s = shaped(x, shape.map);
      if (s !== undefined) out[k] = s;
    }
    return out;
  }
  if (!isRecord(v)) return undefined;
  // Keys the shape does not name ride through: the IR carries what it does not model.
  const out: Record<string, unknown> = { ...v };
  for (const [k, sub] of Object.entries(shape.fields)) {
    if (!(k in out)) continue;
    const s = shaped(out[k], sub);
    if (s === undefined) delete out[k];
    else out[k] = s;
  }
  return out;
}

// React Flow places by x/y and toIR reads both back with no guard, so unlike every
// other field this one cannot just go absent.
function point(v: unknown): { x: number; y: number } {
  const p = isRecord(v) ? v : {};
  return {
    x: typeof p.x === "number" && Number.isFinite(p.x) ? p.x : 0,
    y: typeof p.y === "number" && Number.isFinite(p.y) ? p.y : 0,
  };
}

function drawableNodes(v: unknown): IR["nodes"] {
  const list = (shaped(v, { list: NODE_SHAPE }) ?? []) as Record<string, unknown>[];
  return list
    // Nothing can address a node with no id, and nothing can draw one with no type.
    .filter((n) => typeof n.id === "string" && n.id !== "" && typeof n.typeId === "string")
    .map((n) => {
      const out: Record<string, unknown> = { ...n, position: point(n.position) };
      // A subflow's config holds a whole nested graph, and drilling in runs it through toIR.
      if (n.typeId === SUBFLOW_TYPE && isRecord(n.config)) {
        out.config = {
          ...n.config,
          ...(n.config.nodes !== undefined
            ? { nodes: drawableNodes(n.config.nodes) }
            : {}),
          ...(n.config.edges !== undefined
            ? { edges: drawableEdges(n.config.edges) }
            : {}),
        };
      }
      return out;
    }) as IR["nodes"];
}

function drawableEdges(v: unknown): IR["edges"] {
  const list = (shaped(v, { list: EDGE_SHAPE }) ?? []) as Record<string, unknown>[];
  return list
    .filter((e) => {
      const from = isRecord(e.from) ? e.from : null;
      const to = isRecord(e.to) ? e.to : null;
      // An edge missing either end is one synthesizePorts reads .port off and throws on.
      return typeof e.id === "string" && !!from?.nodeId && !!to?.nodeId;
    })
    .map((e) => ({
      ...e,
      from: { port: "", ...(e.from as Record<string, unknown>) },
      to: { port: "", ...(e.to as Record<string, unknown>) },
    })) as unknown as IR["edges"];
}

// drawableIR is where a workflow document stops being whatever JSON.parse returned.
// It coerces and does not reject: a field of the wrong type goes absent and the rest
// of the document still draws, which is what the author wants from a hand edit that
// went wrong in one place. Apply it wherever a document arrives, never at the read.
export function drawableIR(doc: unknown): IR {
  const ir = (shaped(doc, IR_SHAPE) ?? {}) as Record<string, unknown>;
  const out: Record<string, unknown> = {
    ...ir,
    name: typeof ir.name === "string" ? ir.name : "",
    nodes: drawableNodes(ir.nodes),
    edges: drawableEdges(ir.edges),
  };
  if (isRecord(ir.trigger) && typeof ir.trigger.kind === "string") {
    out.trigger = { ...ir.trigger, position: point(ir.trigger.position) };
  } else {
    delete out.trigger;
  }
  return out as IR;
}

// IR -> React Flow state. Needs node-type metadata for labels + handle ports.
// `catalog` maps a catalog item id -> its NodeType so a catalog-ref node (absent
// from the registry) still shows the item's label and not the bare typeId;
// omit it and such a node falls back to "catalog-ref".
export function fromIR(
  ir: IR,
  types: NodeTypeMap,
  catalog?: NodeTypeMap,
): { nodes: RFNode[]; edges: RFEdge[] } {
  const synth = synthesizePorts(ir);
  const nodes: RFNode[] = ir.nodes.map((n) => {
    const meta = types[n.typeId];
    // A catalog-ref node has no registry meta; resolve its label from the catalog
    // item named by config.itemId, or, for a user-WFT ref (config.wftName, no
    // itemId), from the version-free base of the minted name. An imported
    // catalog-ref (neither set) has no such source, so it keeps the typeId fallback.
    let catLabel: string | undefined;
    if (n.typeId === CATALOG_REF_TYPE) {
      const cfg = n.config as { itemId?: string; wftName?: string } | undefined;
      if (cfg?.itemId) catLabel = catalog?.[cfg.itemId]?.label;
      else if (cfg?.wftName) catLabel = cfg.wftName.replace(/-v\d+$/, "");
    }
    // A subflow node has no registry meta; label it from the nested template's
    // shell name so the canvas shows something meaningful, not the bare typeId.
    if (n.typeId === SUBFLOW_TYPE) {
      catLabel = subflowShellName(n.config) || "Subflow";
    }
    // A workflow-template-ref node has no registry meta; label it from the
    // referenced template's name so the card shows what the workflow invokes.
    if (n.typeId === WORKFLOW_TEMPLATE_REF_TYPE) {
      const cfg = n.config as { name?: string } | undefined;
      catLabel = cfg?.name || "WorkflowTemplate ref";
    }
    return {
      id: n.id,
      type: "workflow",
      position: n.position,
      data: {
        typeId: n.typeId,
        // A saved label wins: it holds the name typed when the step was added.
        label: n.label || (catLabel ?? meta?.label ?? n.typeId),
        ports: mergePorts(
          meta?.ports,
          // A raw template keeps its inputs and outputs on raw, in the same shape.
          declaredPortsFromConfig(n.raw ?? n.config),
          synth.get(n.id),
        ),
        config: n.config ?? {},
        ...(n.name ? { name: n.name } : {}),
        ...(n.forEach ? { forEach: n.forEach } : {}),
        ...(n.when ? { when: n.when } : {}),
        ...(n.depends ? { depends: n.depends } : {}),
        ...(n.withItems && n.withItems.length
          ? {
              // Items arrive as raw JSON values; render each as an editable line
              // (strings verbatim, everything else as compact JSON).
              withItems: n.withItems.map((v) =>
                typeof v === "string" ? v : JSON.stringify(v),
              ),
            }
          : {}),
        ...(n.withSequence ? { withSequence: n.withSequence } : {}),
        ...(n.advanced ? { advanced: n.advanced } : {}),
        ...(n.raw !== undefined ? { raw: n.raw } : {}),
        ...((n.raw !== undefined || n.typeId === SUBFLOW_TYPE) &&
        n.arguments !== undefined
          ? { arguments: n.arguments }
          : {}),
        ...(n.sourceTemplate ? { sourceTemplate: n.sourceTemplate } : {}),
        ...(n.nodeVersion ? { nodeVersion: n.nodeVersion } : {}),
        ...(() => {
          const c = carriedNodeFrom(n);
          return c ? { carried: c } : {};
        })(),
      },
    };
  });

  const edges: RFEdge[] = ir.edges.map((e) => ({
    id: e.id,
    source: e.from.nodeId,
    target: e.to.nodeId,
    sourceHandle: handleId("out", e.from.port),
    targetHandle: handleId("in", e.to.port),
    data: { kind: e.kind },
    ...edgeVisual(e.kind),
  }));

  // Restore the entry trigger. A saved dagweave workflow persists it verbatim:
  // toIR writes ir.trigger with its subtype + position, so a reload/load
  // brings back the exact manual/webhook/schedule node the user placed. This is
  // the only way a manual or webhook trigger survives, since neither leaves any
  // other IR trace, and it restores nothing when the user built a
  // trigger-less step-first workflow (ir.trigger absent).
  if (ir.trigger) {
    const trigger = makeTriggerNode(ir.trigger.kind, ir.trigger.position);
    nodes.unshift(trigger);
    edges.push(...triggerEdges(trigger.id, nodes, edges));
  } else if (ir.kind === "CronWorkflow") {
    // An imported CronWorkflow carries its schedule at the workflow level, not as an ir.trigger.
    const ys = nodes.map((n) => n.position.y);
    const minY = ys.length ? Math.min(...ys) : 0;
    // TriggerNode's only handle is on its bottom edge and layout() ranks downward.
    const entryRow = nodes.filter((n) => n.position.y <= minY + 1);
    const x = entryRow.length
      ? entryRow.reduce((s, n) => s + n.position.x, 0) / entryRow.length
      : 0;
    const trigger = makeTriggerNode("schedule", { x, y: minY - 180 });
    nodes.unshift(trigger);
    edges.push(...triggerEdges(trigger.id, nodes, edges));
  }

  return { nodes, edges };
}

// A trigger fires the roots of the step DAG; toIR strips these again, so the compiled output is unchanged.
function triggerEdges(triggerId: string, nodes: RFNode[], edges: RFEdge[]): RFEdge[] {
  const hasIncoming = new Set(edges.map((e) => e.target));
  return nodes
    .filter((n) => n.type !== TRIGGER_NODE_TYPE && !hasIncoming.has(n.id))
    .map((n) => ({
      id: `e-${triggerId}-${n.id}`,
      source: triggerId,
      target: n.id,
      sourceHandle: handleId("out", CONTROL_HANDLE),
      targetHandle: handleId("in", CONTROL_HANDLE),
      data: { kind: "control" as EdgeKind },
      ...edgeVisual("control"),
    }));
}

// --- Subflow node helpers (drill-in) -----------------------------------------

// The SubflowConfig shape (mirrors ir.SubflowConfig): the nested template's
// verbatim shell + kind, plus the editable inner graph (its own nodes/edges).
export type SubflowConfig = {
  shell?: unknown;
  kind?: string;
  nodes?: IR["nodes"];
  edges?: IR["edges"];
};

// One suspended parent level of a drill-in: the graph that was visible before we
// descended into `nodeId`'s subflow. The stack of these plus the currently
// visible (deepest) graph reconstructs the root via collapseDrill.
export type DrillFrame = { nodeId: string; nodes: RFNode[]; edges: RFEdge[] };

function subflowConfig(config: unknown): SubflowConfig {
  return (config ?? {}) as SubflowConfig;
}

// The nested template's name, read from its shell (a wfv1.Template), for the
// subflow node's card label.
export function subflowShellName(config: unknown): string {
  const shell = subflowConfig(config).shell;
  if (shell && typeof shell === "object") {
    const name = (shell as Record<string, unknown>).name;
    if (typeof name === "string") return name;
  }
  return "";
}

// The parameters a subflow's template takes, read from its shell.
export function subflowInputs(config: unknown): WorkflowParam[] {
  const shell = subflowConfig(config).shell as
    | { inputs?: { parameters?: { name?: string; value?: string; default?: string; description?: string }[] } }
    | undefined;
  return (shell?.inputs?.parameters ?? [])
    .filter((p) => p?.name)
    .map((p) => ({
      name: p.name as string,
      ...((p.value ?? p.default) !== undefined ? { value: p.value ?? p.default } : {}),
      ...(p.description ? { description: p.description } : {}),
    }));
}

// How many inner nodes the subflow contains: the "N steps inside" hint.
export function subflowStepCount(config: unknown): number {
  return subflowConfig(config).nodes?.length ?? 0;
}

// Build the editable React Flow graph for a subflow node's inner nodes/edges,
// reusing fromIR so inner nodes render and wire exactly like top-level ones.
export function subflowInnerGraph(
  config: unknown,
  types: NodeTypeMap,
  catalog?: NodeTypeMap,
): { nodes: RFNode[]; edges: RFEdge[] } {
  const cfg = subflowConfig(config);
  return fromIR(
    { workflowId: "", name: "", nodes: cfg.nodes ?? [], edges: cfg.edges ?? [] },
    types,
    catalog,
  );
}

// Serialize an edited inner graph back to IR nodes/edges (reusing toIR), for
// writing into a subflow node's SubflowConfig.
function innerToIR(
  nodes: RFNode[],
  edges: RFEdge[],
): { nodes: IR["nodes"]; edges: IR["edges"] } {
  const ir = toIR("", "", nodes, edges);
  return { nodes: ir.nodes, edges: ir.edges };
}

// Return a copy of a subflow node with its inner graph replaced, preserving the
// nested template's shell + kind so the compiler still round-trips it.
export function writeSubflowInner(
  node: RFNode,
  innerNodes: IR["nodes"],
  innerEdges: IR["edges"],
): RFNode {
  const cfg = subflowConfig(node.data.config);
  return {
    ...node,
    data: {
      ...node.data,
      config: { ...cfg, nodes: innerNodes, edges: innerEdges },
    },
  };
}

// Fold the currently-edited (possibly deeply nested) graph back up through the
// drill stack, writing each level's edited inner graph into its parent subflow
// node's SubflowConfig, to produce the root graph that save/compile serialize.
// An empty stack means we're at the root, so the current graph is returned as-is.
export function collapseDrill(
  stack: DrillFrame[],
  nodes: RFNode[],
  edges: RFEdge[],
): { nodes: RFNode[]; edges: RFEdge[] } {
  let curN = nodes;
  let curE = edges;
  for (let i = stack.length - 1; i >= 0; i--) {
    const frame = stack[i];
    const inner = innerToIR(curN, curE);
    curN = frame.nodes.map((n) =>
      n.id === frame.nodeId
        ? writeSubflowInner(n, inner.nodes, inner.edges)
        : n,
    );
    curE = frame.edges;
  }
  return { nodes: curN, edges: curE };
}
