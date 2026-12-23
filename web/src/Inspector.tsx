"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import Form from "@rjsf/core";
import type { IChangeEvent } from "@rjsf/core";
import type { RJSFSchema, UiSchema } from "@rjsf/utils";
import { validator } from "./rjsfValidator";
import {
  CATALOG_REF_TYPE,
  stepDisplayName,
  SUBFLOW_TYPE,
  subflowShellName,
  subflowStepCount,
  WORKFLOW_TEMPLATE_REF_TYPE,
  type RFNode,
} from "./graph";
import { patchChild } from "./subflow";
import type {
  AvailableOutput,
  CronConfig,
  ExpressionScope,
  NodeAdvanced,
  NodeLoop,
  NodeType,
  PodResources,
  ResourceClaim,
  WorkflowKind,
  WorkflowParam,
  WorkflowSettings,
  Volume,
  VolumeClaimTemplate,
} from "./types";
import {
  containerClaimsVerdict,
  pendingTimeoutVerdict,
  podResourcesVerdict,
  resourceClaimsVerdict,
  type ClusterReport,
  type Verdict,
} from "./clusterCapability";
import { unusedClaimNote, unusedNodeClaims } from "./resourceClaimUse";
import { CodeEditorWidget } from "./CodeEditorWidget";
import { rjsfTemplates } from "./rjsfTemplateSet";
import { KeyValueField } from "./KeyValueField";
import { CodeEditor } from "./CodeEditor";
import { parse as parseYaml, stringify as stringifyYaml } from "yaml";
import { copyText, downloadYaml, lifecycleTemplateYaml, yamlFilename } from "./yamlActions";
import { ExpressionField } from "./ExpressionField";
import { ExpressionTextWidget } from "./ExpressionTextWidget";
import {
  argoArgs,
  mapFromParams,
  paramsFromMap,
  StepArguments,
  type ArgoArgs,
  type ArgoParam,
} from "./StepArguments";
import type { PastRun } from "./pastRunValues";
import { ReadOnlyContext } from "./readOnly";
import {
  makeSectionTemplate,
  Section,
  type SectionSpec,
} from "./sectionTemplate";

type Tab = "config" | "info" | "yaml";
type LoopType = "none" | "withParam" | "withItems" | "withSequence";

type Props = {
  // Told when the panel is maximised, because the canvas pane under it is then not on screen.
  onMaximizedChange?: (maximized: boolean) => void;
  selectedNode: RFNode | null;
  selectedType: NodeType | null;
  selectedSchema: RJSFSchema | null;
  // The NodeAdvanced form schema, served from the IR JSON Schema (one source of
  // truth with server validation). Null until the schema has loaded.
  advancedSchema: RJSFSchema | null;
  onConfigChange: (nodeId: string, config: Record<string, unknown>) => void;
  // Upstream steps' outputs, offered by the "use the output of step X" picker on
  // the selected node's reference fields (when / loop items).
  stepOutputs: AvailableOutput[];
  onWhenChange: (nodeId: string, when: string) => void;
  // What the selected step's expressions can name.
  exprScope: ExpressionScope;
  loadPastRun?: () => Promise<PastRun | null>;
  onDependsChange: (nodeId: string, depends: string) => void;
  onNodeLoopChange: (nodeId: string, loop: NodeLoop) => void;
  onNodeNameChange: (nodeId: string, name: string) => void;
  onNodeAdvancedChange: (
    nodeId: string,
    advanced: NodeAdvanced | undefined,
  ) => void;
  onNodeRawChange: (nodeId: string, raw: unknown) => void;
  // A raw or subflow step's own arguments; without it they show read-only.
  onNodeArgumentsChange?: (nodeId: string, args: unknown) => void;
  // Makes the named step run before this one, from a problem that asks for it.
  onRunAfter?: (nodeId: string, step: string) => void;
  // Drill into an imported steps/DAG raw node as its own read-only canvas.
  onOpenSubflow?: (node: RFNode) => void;
  // Bumped by the gear menu's "Workflow settings" to pull the panel back to it.
  revealSettings: number;
  // Deselects the step so the panel shows workflow settings.
  onOpenWorkflowSettings?: () => void;
  // Workflow-level state (shown when nothing is selected).
  settings: WorkflowSettings;
  onSettingsChange: (settings: WorkflowSettings) => void;
  params: WorkflowParam[];
  onParamsChange: (params: WorkflowParam[]) => void;
  kind: WorkflowKind;
  onKindChange: (kind: WorkflowKind) => void;
  cron: CronConfig;
  onCronChange: (cron: CronConfig) => void;
  name: string;
  yaml: string;
  yamlError: string | null;
  nodeYaml: string;
  nodeYamlError: string | null;
  compiling: boolean;
  compileBusy: string | null;
  dark: boolean;
  // What the cluster a run would land on reported about itself, so a field it
  // cannot honour says so here. Null when nothing is connected.
  cluster: ClusterReport | null;
  // Workflow-level claim names no step asks for; App owns the graph walk.
  unusedClaims: string[];
  // Shows every setting without letting any of them change.
  readOnly?: boolean;
  // The subflow on the canvas while drilled into one.
  subflow?: { name: string; inputs: WorkflowParam[] };
  // Templates the exit handler and hooks can run, besides the entrypoint.
  templateNames?: string[];
  wftVersion?: { current: number; latest: number | null; onUse?: () => void } | null;
};

const widgets = { code: CodeEditorWidget };
const configWidgets = { ...widgets, TextWidget: ExpressionTextWidget };
const fields = { keyvalue: KeyValueField };
const sectionTemplate = makeSectionTemplate();
const templates = { ...rjsfTemplates, ObjectFieldTemplate: sectionTemplate };

// The NodeAdvanced form schema is served from the IR JSON Schema (see the
// advancedSchema prop) so it cannot drift from server validation. Only the
// UI-layer metadata below (sectioning, widget bindings) lives here.

// Group the Advanced knobs into named sections.
const ADVANCED_SECTIONS: SectionSpec[] = [
  {
    id: "resources",
    title: "Resources",
    fields: [
      "resources",
      "podResources",
      "resourceClaims",
      "containerClaims",
      "nodeSelector",
    ],
  },
  { id: "env", title: "Environment", fields: ["env", "envFrom"] },
  { id: "storage", title: "Storage", fields: ["volumeMounts"] },
  {
    id: "containers",
    title: "Extra containers",
    fields: ["daemon", "initContainers", "sidecars"],
    advanced: true,
  },
  {
    id: "retries",
    title: "Scheduling & retries",
    fields: [
      "retryLimit",
      "retryPolicy",
      "retryBackoffDuration",
      "retryBackoffFactor",
      "retryBackoffMaxDuration",
      "activeDeadlineSeconds",
      "timeout",
      "pendingTimeout",
      "imagePullPolicy",
    ],
  },
  {
    id: "memoize",
    title: "Memoization",
    fields: ["memoizeKey", "memoizeMaxAge", "memoizeCacheConfigMap"],
    advanced: true,
  },
  {
    id: "synchronization",
    title: "Step lock",
    fields: ["synchronization"],
    advanced: true,
  },
  {
    id: "placement",
    title: "Placement",
    fields: ["priorityClassName", "schedulerName", "tolerations", "affinity"],
    advanced: true,
  },
  {
    id: "security",
    title: "Security & metrics",
    fields: ["serviceAccountName", "securityContext", "metrics"],
    advanced: true,
  },
  { id: "escape", title: "Escape hatch", fields: ["podSpecPatch"], advanced: true },
];

const ADVANCED_UI: UiSchema = {
  "ui:submitButtonOptions": { norender: true },
  nodeSelector: { "ui:field": "keyvalue" },
  podSpecPatch: { "ui:widget": "code" },
  sidecars: { "ui:widget": "code" },
  initContainers: { "ui:widget": "code" },
  tolerations: { "ui:widget": "code" },
  affinity: { "ui:widget": "code" },
  securityContext: { "ui:widget": "code" },
  metrics: { "ui:widget": "code" },
};

// One line under a version-gated field saying what the connected cluster does
// with it. Rendered in every state, including the ones we cannot resolve, so the
// answer always lives in the same place.
function ClusterNote({ verdict }: { verdict: Verdict }) {
  return (
    <p className={`cluster-note cluster-note-${verdict.level}`}>
      {verdict.text}
    </p>
  );
}

// A declared device nothing hands to a container. Kept off .cluster-note, which
// answers a question about the cluster and which the capability e2e locates by
// that class alone.
function OrphanClaimNote({
  names,
  subject,
}: {
  names: readonly string[];
  subject: "workflow" | "step";
}) {
  const text = unusedClaimNote(names, subject);
  return text ? <p className="claim-orphan-note">⚠ {text}</p> : null;
}

// Build a uiSchema for one node's config schema: hide the submit button and
// route "format": "textarea" string fields through the CodeEditor widget.
function buildUiSchema(schema: RJSFSchema | null): UiSchema {
  const ui: UiSchema = { "ui:submitButtonOptions": { norender: true } };
  const props = schema?.properties;
  if (!props) return ui;
  for (const [key, prop] of Object.entries(props)) {
    if (
      prop &&
      typeof prop === "object" &&
      (prop as RJSFSchema).type === "string" &&
      (prop as RJSFSchema).format === "textarea"
    ) {
      ui[key] = { "ui:widget": "code" };
    }
  }
  return ui;
}

// A node's config schema has no grouping metadata today, so put every top-level
// property into one "Options" section. The framework's leftover
// bucket keeps this correct if a schema later adds properties.
function nodeConfigSections(schema: RJSFSchema | null): SectionSpec[] {
  const names = schema?.properties ? Object.keys(schema.properties) : [];
  return [{ id: "config", title: "Options", fields: names }];
}

// Top-level template keys that a typed overlay above the raw editor makes
// editable. `name` is covered too: it shows in the node header. Everything else
// is only reachable through the raw YAML blob.
const OVERLAY_KEYS = new Set([
  "name",
  "container",
  "script",
  "resource",
  "suspend",
  "http",
  "containerSet",
  "data",
  "steps",
  "dag",
  "sidecars",
  "initContainers",
  "retryStrategy",
  "activeDeadlineSeconds",
  "parallelism",
  "timeout",
  "metadata",
  "nodeSelector",
  "podResources",
  "resourceClaims",
  "podSpecPatch",
  "metrics",
  "memoize",
  "synchronization",
  "daemon",
  "serviceAccountName",
  "tolerations",
  "affinity",
  "volumes",
]);

// Count the verbatim-template keys that have no typed control yet: the
// "coverage meter" badge on the Advanced (raw) section. It shrinks as overlays
// cover more of the template.
function rawUncoveredCount(raw: unknown): number {
  if (!raw || typeof raw !== "object") return 0;
  // `inputs` counts as covered only when the Inputs overlay actually renders
  // (i.e. it has parameters); inputs with only artifacts stay raw.
  const inputsCovered = rawInputParams(raw) !== null;
  return Object.keys(raw as Record<string, unknown>).filter(
    (k) => !OVERLAY_KEYS.has(k) && !(k === "inputs" && inputsCovered),
  ).length;
}

// Coverage of a raw node's top-level template keys: how many are surfaced by a
// visual control (covered) out of the total, plus the leftover raw count. Feeds
// the Advanced (raw) meter; covered = total - uncovered.
function rawCoverage(raw: unknown): {
  covered: number;
  total: number;
  uncovered: number;
} {
  if (!raw || typeof raw !== "object")
    return { covered: 0, total: 0, uncovered: 0 };
  const total = Object.keys(raw as Record<string, unknown>).length;
  const uncovered = rawUncoveredCount(raw);
  return { covered: total - uncovered, total, uncovered };
}

// Whether a raw node runs a pod (declares a container, script or resource
// template), so pod-scoped scheduling/identity overlays are worth offering.
function rawIsPodBased(raw: unknown): boolean {
  if (!raw || typeof raw !== "object") return false;
  const r = raw as Record<string, unknown>;
  return "container" in r || "script" in r || "resource" in r;
}

// A raw node's verbatim container, if it has one. The quick-edit controls patch
// this in place so the node stays a faithful passthrough while common fields
// (image, command, args) get real controls instead of only the YAML blob.
function rawContainer(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const c = (raw as Record<string, unknown>).container;
  return c && typeof c === "object" && !Array.isArray(c)
    ? (c as Record<string, unknown>)
    : null;
}

// A raw node's verbatim script block (an inline-source template), if it has one.
function rawScript(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const s = (raw as Record<string, unknown>).script;
  return s && typeof s === "object" && !Array.isArray(s)
    ? (s as Record<string, unknown>)
    : null;
}

// A raw node's verbatim resource block (a k8s-manifest template), if it has one.
function rawResource(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = (raw as Record<string, unknown>).resource;
  return r && typeof r === "object" && !Array.isArray(r)
    ? (r as Record<string, unknown>)
    : null;
}

// A raw node's verbatim suspend block, if it has one. Argo uses `suspend: {}`
// for an indefinite pause and `suspend: {duration: ...}` for a timed one, so the
// key's mere presence (even empty/null) makes this a suspend template.
function rawSuspend(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  if (!("suspend" in r)) return null;
  const s = r.suspend;
  if (s === null || s === undefined) return {};
  return typeof s === "object" && !Array.isArray(s)
    ? (s as Record<string, unknown>)
    : null;
}

// A raw node's nodeSelector as a string map, if it declares one.
function rawNodeSelector(raw: unknown): Record<string, string> | null {
  if (!raw || typeof raw !== "object") return null;
  const ns = (raw as Record<string, unknown>).nodeSelector;
  if (!ns || typeof ns !== "object") return null;
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(ns as Record<string, unknown>))
    if (typeof v === "string") out[k] = v;
  return out;
}

// A raw node's pod metadata (labels/annotations), if it declares any. Reads the
// two string maps for the MapRows editors.
function rawPodMeta(
  raw: unknown,
): { labels: Record<string, string>; annotations: Record<string, string> } | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).metadata;
  if (!m || typeof m !== "object") return null;
  const strMap = (v: unknown) => {
    const out: Record<string, string> = {};
    if (v && typeof v === "object")
      for (const [k, val] of Object.entries(v as Record<string, unknown>))
        if (typeof val === "string") out[k] = val;
    return out;
  };
  const mo = m as Record<string, unknown>;
  return { labels: strMap(mo.labels), annotations: strMap(mo.annotations) };
}

// A raw node's template-level execution limits. Returns the raw record when it
// carries any of them, so the Execution overlay renders and can edit all three.
function rawExec(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  return "activeDeadlineSeconds" in r || "parallelism" in r || "timeout" in r
    ? r
    : null;
}

// A raw node's podSpecPatch: a JSON/YAML string merged onto the pod spec.
function rawPodSpecPatch(raw: unknown): string | null {
  if (!raw || typeof raw !== "object") return null;
  const p = (raw as Record<string, unknown>).podSpecPatch;
  return typeof p === "string" ? p : null;
}

// A raw node's synchronization mutex names, if it declares any. Semaphores and
// other fields stay in the raw manifest.
function rawSyncMutexes(raw: unknown): string[] | null {
  if (!raw || typeof raw !== "object") return null;
  const s = (raw as Record<string, unknown>).synchronization;
  const mutexes =
    s && typeof s === "object"
      ? (s as Record<string, unknown>).mutexes
      : undefined;
  if (!Array.isArray(mutexes) || mutexes.length === 0) return null;
  return mutexes.map((m) => {
    const o = (m ?? {}) as Record<string, unknown>;
    return typeof o.name === "string" ? o.name : "";
  });
}

// A raw node's memoize block, if it declares one. key/maxAge and the cache
// ConfigMap name get controls; the rest stays in the raw manifest.
function rawMemoize(
  raw: unknown,
): { key: string; maxAge: string; cacheName: string } | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).memoize;
  if (!m || typeof m !== "object") return null;
  const mo = m as Record<string, unknown>;
  const cache = mo.cache as Record<string, unknown> | undefined;
  const cm = cache?.configMap as Record<string, unknown> | undefined;
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  return { key: str(mo.key), maxAge: str(mo.maxAge), cacheName: str(cm?.name) };
}

// A raw node's prometheus metrics (name + help), if it declares any. The metric
// kind and buckets stay in the raw manifest; name and help get controls.
function rawMetrics(
  raw: unknown,
): Array<{ name: string; help: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).metrics;
  const prom =
    m && typeof m === "object"
      ? (m as Record<string, unknown>).prometheus
      : undefined;
  if (!Array.isArray(prom) || prom.length === 0) return null;
  return prom.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      help: typeof o.help === "string" ? o.help : "",
    };
  });
}

// Whether a raw node declares daemon (a long-running template), or null if it
// has no daemon key at all.
function rawDaemon(raw: unknown): boolean | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  return "daemon" in r ? r.daemon === true : null;
}

// A raw node's template-level retryStrategy, if it declares one. limit,
// retryPolicy, the nested backoff (duration/factor/maxDuration) and expression
// all get controls, so the whole retryStrategy key round-trips through the overlay.
function rawRetry(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = (raw as Record<string, unknown>).retryStrategy;
  return r && typeof r === "object" && !Array.isArray(r)
    ? (r as Record<string, unknown>)
    : null;
}

// A raw node's verbatim http block (an Argo http template), if it has one.
function rawHttp(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const h = (raw as Record<string, unknown>).http;
  return h && typeof h === "object" && !Array.isArray(h)
    ? (h as Record<string, unknown>)
    : null;
}

// A raw node's input parameters (name + default), if it declares any. Editing
// is limited to each parameter's default; artifacts and other fields stay raw.
function rawInputParams(
  raw: unknown,
): Array<{ name: string; default: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const inputs = (raw as Record<string, unknown>).inputs;
  if (!inputs || typeof inputs !== "object") return null;
  const params = (inputs as Record<string, unknown>).parameters;
  if (!Array.isArray(params) || params.length === 0) return null;
  return params.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      default: typeof o.default === "string" ? o.default : "",
    };
  });
}

// A raw node's output parameters (name + valueFrom.path), if it declares any.
// Only the common file-path source is editable; params computed another way
// (jsonPath/expression/...) surface read-only so nothing is silently dropped.
function rawOutputParams(
  raw: unknown,
): Array<{ name: string; path: string | null }> | null {
  if (!raw || typeof raw !== "object") return null;
  const outputs = (raw as Record<string, unknown>).outputs;
  if (!outputs || typeof outputs !== "object") return null;
  const params = (outputs as Record<string, unknown>).parameters;
  if (!Array.isArray(params) || params.length === 0) return null;
  return params.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    const vf = o.valueFrom;
    const path =
      vf && typeof vf === "object" &&
      typeof (vf as Record<string, unknown>).path === "string"
        ? ((vf as Record<string, unknown>).path as string)
        : null;
    return { name: typeof o.name === "string" ? o.name : "", path };
  });
}

// A raw node's data-template transformation expressions, if it wraps one. The
// source (artifact query) stays in the raw YAML; the transformation is a list
// of {expression} steps, which is the part worth editing inline.
function rawDataExpressions(raw: unknown): string[] | null {
  if (!raw || typeof raw !== "object") return null;
  const d = (raw as Record<string, unknown>).data;
  if (!d || typeof d !== "object") return null;
  const t = (d as Record<string, unknown>).transformation;
  if (!Array.isArray(t)) return [];
  return t.map((s) => {
    const o = (s ?? {}) as Record<string, unknown>;
    return typeof o.expression === "string" ? o.expression : "";
  });
}

// A raw node's top-level container list under `key` (sidecars / initContainers),
// if any. Each entry's image is editable; the rest stays in the raw manifest.
function rawContainerList(
  raw: unknown,
  key: string,
): Array<{ name: string; image: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const list = (raw as Record<string, unknown>)[key];
  if (!Array.isArray(list) || list.length === 0) return null;
  return list.map((c) => {
    const o = (c ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      image: typeof o.image === "string" ? o.image : "",
    };
  });
}

// A raw node's verbatim containerSet containers, if it wraps one. Each entry
// carries its index so the image can be patched back in place.
function rawContainerSet(
  raw: unknown,
): Array<{ name: string; image: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const cs = (raw as Record<string, unknown>).containerSet;
  if (!cs || typeof cs !== "object") return null;
  const containers = (cs as Record<string, unknown>).containers;
  if (!Array.isArray(containers)) return null;
  return containers.map((c) => {
    const o = (c ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      image: typeof o.image === "string" ? o.image : "",
    };
  });
}

// A flat view of a raw steps/dag node's children for the structure overlay: each
// entry locates a step/task so its `when` guard can be patched back in place.
type RawChild = {
  name: string;
  template: string;
  when: string;
  depends: string;
  // continueOn.failed: let the workflow proceed even if this child fails.
  continueOnFailed: boolean;
  // Path into data.raw for patching: steps use [groupIdx, stepIdx], dag [taskIdx].
  path: number[];
};

function rawChildren(raw: unknown): { kind: "steps" | "dag"; items: RawChild[] } | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  const read = (o: unknown, k: string) =>
    o && typeof o === "object" ? String((o as Record<string, unknown>)[k] ?? "") : "";
  const contOnFailed = (o: unknown) => {
    const c = o && typeof o === "object" ? (o as Record<string, unknown>).continueOn : undefined;
    return !!(c && typeof c === "object" && (c as Record<string, unknown>).failed === true);
  };
  if (Array.isArray(r.steps)) {
    const items: RawChild[] = [];
    (r.steps as unknown[]).forEach((group, gi) => {
      if (Array.isArray(group))
        group.forEach((step, si) =>
          items.push({
            name: read(step, "name"),
            template: read(step, "template"),
            when: read(step, "when"),
            depends: "",
            continueOnFailed: contOnFailed(step),
            path: [gi, si],
          }),
        );
    });
    return { kind: "steps", items };
  }
  const dag = r.dag;
  if (dag && typeof dag === "object" && Array.isArray((dag as Record<string, unknown>).tasks)) {
    const items = ((dag as Record<string, unknown>).tasks as unknown[]).map((task, ti) => ({
      name: read(task, "name"),
      template: read(task, "template"),
      when: read(task, "when"),
      depends: read(task, "depends"),
      continueOnFailed: contOnFailed(task),
      path: [ti],
    }));
    return { kind: "dag", items };
  }
  return null;
}

// rawEnvLiterals pulls the plain name/value env entries out of a container's env
// array as a map for the quick-edit MapRows. Entries sourced from a Secret or
// ConfigMap (valueFrom) are left out; mergeRawEnv preserves them untouched.
function rawEnvLiterals(env: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (!Array.isArray(env)) return out;
  for (const e of env) {
    if (
      e &&
      typeof e === "object" &&
      typeof (e as Record<string, unknown>).name === "string" &&
      typeof (e as Record<string, unknown>).value === "string" &&
      !("valueFrom" in (e as Record<string, unknown>))
    ) {
      out[(e as Record<string, string>).name] = (e as Record<string, string>).value;
    }
  }
  return out;
}

// mergeRawEnv rebuilds a container's env array from the edited literal map plus
// any non-literal (valueFrom) entries preserved verbatim. Returns undefined when
// the result is empty so the key drops.
function mergeRawEnv(
  env: unknown,
  literals: Record<string, string> | undefined,
): unknown {
  const preserved = Array.isArray(env)
    ? env.filter(
        (e) =>
          !(
            e &&
            typeof e === "object" &&
            typeof (e as Record<string, unknown>).name === "string" &&
            typeof (e as Record<string, unknown>).value === "string" &&
            !("valueFrom" in (e as Record<string, unknown>))
          ),
      )
    : [];
  const edited = Object.entries(literals ?? {}).map(([name, value]) => ({
    name,
    value,
  }));
  const merged = [...preserved, ...edited];
  return merged.length ? merged : undefined;
}

// patchBlockRes sets block.resources[bucket][key] on a raw node's verbatim
// template (block = "container" | "script"), pruning empty buckets so an
// untouched block never gains a stray resources: {}. Returns a new raw object.
function patchBlockRes(
  raw: Record<string, unknown>,
  block: string,
  bucket: "requests" | "limits",
  key: string,
  value: string,
): Record<string, unknown> {
  const next = { ...(raw[block] as Record<string, unknown>) };
  const res = { ...(next.resources as Record<string, unknown>) };
  const b = { ...(res[bucket] as Record<string, unknown>) };
  if (value) b[key] = value;
  else delete b[key];
  if (Object.keys(b).length) res[bucket] = b;
  else delete res[bucket];
  if (Object.keys(res).length) next.resources = res;
  else delete next.resources;
  return { ...raw, [block]: next };
}

// patchPodRes sets podResources[bucket][key] on a raw node's verbatim template:
// the whole-pod budget, one level shallower than a container's own resources.
// Empty buckets are pruned, so clearing the last box drops the key instead of
// leaving a stray podResources: {}. Returns a new raw object.
function patchPodRes(
  raw: Record<string, unknown>,
  bucket: "requests" | "limits",
  key: string,
  value: string,
): Record<string, unknown> {
  const next = { ...raw };
  const res = { ...(next.podResources as Record<string, unknown>) };
  const b = { ...(res[bucket] as Record<string, unknown>) };
  if (value) b[key] = value;
  else delete b[key];
  if (Object.keys(b).length) res[bucket] = b;
  else delete res[bucket];
  if (Object.keys(res).length) next.podResources = res;
  else delete next.podResources;
  return next;
}

// ResourcesGrid renders the 2x2 CPU/memory request+limit inputs shared by the
// raw container and script overlays.
function ResourcesGrid({
  resources,
  onPatch,
}: {
  resources: Record<string, unknown>;
  onPatch: (bucket: "requests" | "limits", key: string, value: string) => void;
}) {
  const val = (bucket: "requests" | "limits", key: string) => {
    const b = resources[bucket] as Record<string, unknown> | undefined;
    const v = b?.[key];
    return typeof v === "string" ? v : "";
  };
  const cells: Array<["requests" | "limits", string, string, string]> = [
    ["requests", "cpu", "CPU request", "e.g. 100m"],
    ["requests", "memory", "Memory request", "e.g. 64Mi"],
    ["limits", "cpu", "CPU limit", "e.g. 500m"],
    ["limits", "memory", "Memory limit", "e.g. 128Mi"],
  ];
  return (
    <div className="raw-res-grid">
      {cells.map(([bucket, key, label, ph]) => (
        <label key={label}>
          <span>{label}</span>
          <input
            value={val(bucket, key)}
            placeholder={ph}
            onChange={(e) => onPatch(bucket, key, e.target.value)}
          />
        </label>
      ))}
    </div>
  );
}

// ResourceClaimRows renders the name / kind / reference rows shared by the
// workflow-level Resource claims section and the raw node's overlay.
function ResourceClaimRows({
  claims,
  onChange,
}: {
  claims: ResourceClaim[];
  onChange: (next: ResourceClaim[]) => void;
}) {
  return (
    <>
      {claims.length === 0 ? (
        <p className="empty">No resource claims yet.</p>
      ) : (
        <div className="params-rows">
          {claims.map((c, i) => {
            // Which key is PRESENT picks the mode; an empty one is a row still being typed.
            const byTemplate = c.resourceClaimName === undefined;
            const patchClaim = (nc: Partial<ResourceClaim>) =>
              onChange(claims.map((x, idx) => (idx === i ? { ...x, ...nc } : x)));
            return (
              <div className="params-row" key={i}>
                <input
                  className="params-name"
                  value={c.name}
                  placeholder="name"
                  onChange={(e) => patchClaim({ name: e.target.value })}
                />
                <select
                  value={byTemplate ? "template" : "existing"}
                  onChange={(e) =>
                    patchClaim(
                      e.target.value === "template"
                        ? {
                            resourceClaimTemplateName: c.resourceClaimName ?? "",
                            resourceClaimName: undefined,
                          }
                        : {
                            resourceClaimName: c.resourceClaimTemplateName ?? "",
                            resourceClaimTemplateName: undefined,
                          },
                    )
                  }
                >
                  <option value="template">Claim template</option>
                  <option value="existing">Existing claim</option>
                </select>
                <input
                  className="params-value"
                  value={
                    (byTemplate
                      ? c.resourceClaimTemplateName
                      : c.resourceClaimName) ?? ""
                  }
                  placeholder={byTemplate ? "template name" : "claim name"}
                  onChange={(e) =>
                    patchClaim(
                      byTemplate
                        ? { resourceClaimTemplateName: e.target.value }
                        : { resourceClaimName: e.target.value },
                    )
                  }
                />
                <button
                  className="params-remove"
                  title="Remove resource claim"
                  onClick={() => onChange(claims.filter((_, idx) => idx !== i))}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
      )}
      <button
        className="insp-add-param"
        onClick={() =>
          onChange([...claims, { name: "", resourceClaimTemplateName: "" }])
        }
      >
        Add resource claim
      </button>
    </>
  );
}

const KIND_OPTIONS: WorkflowKind[] = [
  "WorkflowTemplate",
  "ClusterWorkflowTemplate",
  "Workflow",
  "CronWorkflow",
];

// Volume source kinds the editor models with a friendly kind + reference. Any
// imported source outside this set is preserved verbatim and shown as "custom".
type VolKind =
  | "emptyDir"
  | "configMap"
  | "secret"
  | "persistentVolumeClaim"
  | "custom";

const VOLUME_KINDS: { id: Exclude<VolKind, "custom">; label: string }[] = [
  { id: "emptyDir", label: "emptyDir (scratch)" },
  { id: "configMap", label: "ConfigMap" },
  { id: "secret", label: "Secret" },
  { id: "persistentVolumeClaim", label: "PVC" },
];

// volKind reads which source a volume carries. A single known source key maps to
// that kind; anything else (empty, multi-key, or unmodeled) is "custom".
function volKind(source?: Record<string, unknown>): VolKind {
  if (!source) return "emptyDir";
  const keys = Object.keys(source);
  if (keys.length === 1) {
    const k = keys[0];
    if (
      k === "emptyDir" ||
      k === "configMap" ||
      k === "secret" ||
      k === "persistentVolumeClaim"
    )
      return k;
  }
  return "custom";
}

// volRef reads the reference name out of a modeled source: configMap.name,
// secret.secretName or persistentVolumeClaim.claimName (emptyDir has none).
function volRef(source: Record<string, unknown> | undefined, kind: VolKind): string {
  const inner = source?.[kind] as Record<string, unknown> | undefined;
  if (!inner) return "";
  if (kind === "secret") return String(inner.secretName ?? "");
  if (kind === "persistentVolumeClaim") return String(inner.claimName ?? "");
  if (kind === "configMap") return String(inner.name ?? "");
  return "";
}

// buildVolumeSource assembles the k8s source object for a modeled kind + ref.
function buildVolumeSource(
  kind: Exclude<VolKind, "custom">,
  ref: string,
): Record<string, unknown> {
  switch (kind) {
    case "emptyDir":
      return { emptyDir: {} };
    case "configMap":
      return { configMap: { name: ref } };
    case "secret":
      return { secret: { secretName: ref } };
    case "persistentVolumeClaim":
      return { persistentVolumeClaim: { claimName: ref } };
  }
}

// A compact key/value map editor for the hand-written settings form (podGC
// label selector today; reusable for other label maps). Local row state keeps
// rows stable while typing; empty-key rows are dropped from the emitted map.
function MapRows({
  value,
  onChange,
  keyPlaceholder = "key",
  valPlaceholder = "value",
}: {
  value?: Record<string, string>;
  onChange: (m: Record<string, string> | undefined) => void;
  keyPlaceholder?: string;
  valPlaceholder?: string;
}) {
  const [rows, setRows] = useState<{ k: string; v: string }[]>(() =>
    Object.entries(value ?? {}).map(([k, v]) => ({ k, v: String(v) })),
  );
  // Reseed when the external value diverges from what our rows produce (for example
  // an imported workflow) without fighting in-progress typing: during typing the two
  // agree, since we set `value` from these rows.
  const external = JSON.stringify(value ?? {});
  useEffect(() => {
    const cur: Record<string, string> = {};
    for (const { k, v } of rows) if (k.trim()) cur[k.trim()] = v;
    if (JSON.stringify(cur) !== external)
      setRows(Object.entries(value ?? {}).map(([k, v]) => ({ k, v: String(v) })));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external]);
  const push = (next: { k: string; v: string }[]) => {
    setRows(next);
    const m: Record<string, string> = {};
    for (const { k, v } of next) if (k.trim()) m[k.trim()] = v;
    onChange(Object.keys(m).length ? m : undefined);
  };
  return (
    <div className="params-rows">
      {rows.map((r, i) => (
        <div className="params-row" key={i}>
          <input
            className="params-name"
            placeholder={keyPlaceholder}
            value={r.k}
            onChange={(e) =>
              push(rows.map((x, j) => (j === i ? { ...x, k: e.target.value } : x)))
            }
          />
          <input
            className="params-value"
            placeholder={valPlaceholder}
            value={r.v}
            onChange={(e) =>
              push(rows.map((x, j) => (j === i ? { ...x, v: e.target.value } : x)))
            }
          />
          <button
            className="params-remove"
            title="Remove"
            onClick={() => push(rows.filter((_, j) => j !== i))}
          >
            ×
          </button>
        </div>
      ))}
      <button
        className="insp-add-param"
        onClick={() => push([...rows, { k: "", v: "" }])}
      >
        + Add
      </button>
    </div>
  );
}

// A compact string-list editor for the hand-written settings form (dnsConfig
// nameservers/searches). Arrays are index-keyed so editing in place is stable
// without local state; an empty list emits undefined.
function StringList({
  value,
  onChange,
  placeholder,
}: {
  value?: string[];
  onChange: (v: string[] | undefined) => void;
  placeholder?: string;
}) {
  const items = value ?? [];
  const set = (next: string[]) => onChange(next.length ? next : undefined);
  return (
    <div className="params-rows">
      {items.map((it, i) => (
        <div className="params-row" key={i}>
          <input
            value={it}
            placeholder={placeholder}
            onChange={(e) =>
              set(items.map((x, j) => (j === i ? e.target.value : x)))
            }
          />
          <button
            className="params-remove"
            title="Remove"
            onClick={() => set(items.filter((_, j) => j !== i))}
          >
            ×
          </button>
        </div>
      ))}
      <button
        className="insp-add-param"
        onClick={() => set([...items, ""])}
      >
        + Add
      </button>
    </div>
  );
}

// PVC access modes (Argo volumeClaimTemplates[].spec.accessModes).
const PVC_ACCESS_MODES = [
  "ReadWriteOnce",
  "ReadWriteMany",
  "ReadOnlyMany",
  "ReadWriteOncePod",
];

function pvcRequests(spec?: Record<string, unknown>): Record<string, unknown> {
  const res = spec?.resources as Record<string, unknown> | undefined;
  return (res?.requests as Record<string, unknown>) ?? {};
}
function pvcSize(spec?: Record<string, unknown>): string {
  return String(pvcRequests(spec).storage ?? "");
}
function pvcAccessMode(spec?: Record<string, unknown>): string {
  const modes = spec?.accessModes as string[] | undefined;
  return modes?.[0] ?? "ReadWriteOnce";
}
function pvcClass(spec?: Record<string, unknown>): string {
  return String(spec?.storageClassName ?? "");
}

// buildPvcSpec patches one friendly field onto a PVC spec while preserving every
// other key already present (so an imported spec keeps its extra options).
function buildPvcSpec(
  prev: Record<string, unknown> | undefined,
  patch: { size?: string; mode?: string; cls?: string },
): Record<string, unknown> {
  const size = patch.size ?? pvcSize(prev);
  const mode = patch.mode ?? pvcAccessMode(prev);
  const cls = patch.cls ?? pvcClass(prev);
  const res = (prev?.resources as Record<string, unknown>) ?? {};
  const spec: Record<string, unknown> = {
    ...(prev ?? {}),
    accessModes: [mode],
    resources: { ...res, requests: { ...pvcRequests(prev), storage: size } },
  };
  if (cls) spec.storageClassName = cls;
  else delete spec.storageClassName;
  return spec;
}

function num(v: string): number | undefined {
  if (v.trim() === "") return undefined;
  const n = Number(v);
  return Number.isFinite(n) ? n : undefined;
}

// Minimal markdown-ish changelog renderer (ported from the old ConfigPanel).
function Changelog({ text }: { text: string }) {
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  return (
    <div className="changelog">
      {lines.map((raw, i) => {
        const line = raw.trimEnd();
        if (!line.trim()) return <div key={i} className="changelog-gap" />;
        const heading = line.match(/^#{1,6}\s+(.*)$/);
        if (heading)
          return (
            <div key={i} className="changelog-h">
              {heading[1]}
            </div>
          );
        const bullet = line.match(/^\s*[-*]\s+(.*)$/);
        if (bullet)
          return (
            <div key={i} className="changelog-li">
              {bullet[1]}
            </div>
          );
        return (
          <p key={i} className="changelog-p">
            {line}
          </p>
        );
      })}
    </div>
  );
}

const WIDTH_KEY = "dagweave:inspector:width:v1";
const MIN_WIDTH = 300;
const MAX_WIDTH = 720;

// The faithful-import leaf node types that carry their template's declared I/O in
// config (config.outputs), so an author can declare an output that becomes a
// wireable port. Mirrors the backend registry.DeclaredPorts coverage.
const DECLARABLE_OUTPUT_TYPES = new Set([
  "container",
  "script",
  "resource",
  "http",
  "data",
]);

// insertToken appends an interpolation token to a reference field's current
// value, adding a separating space when the field already has content, so picking
// "<step> -> <field>" for a `when` like `... == heads` lands the token where the
// author continues typing, and fills an empty field outright.
function insertToken(current: string | undefined, token: string): string {
  const c = current ?? "";
  if (!c.trim()) return token;
  return c.endsWith(" ") ? c + token : `${c} ${token}`;
}

// StepOutputPicker is the "use the output of step X" control: a dropdown of
// upstream steps' outputs that, on pick, hands back the exact Argo token, so an
// author references data by choosing "<step> -> <field>" and does not hand-type
// {{tasks.x.outputs.parameters.y}}. Renders nothing when there is no upstream
// output to reference.
function StepOutputPicker({
  outputs,
  onPick,
}: {
  outputs: AvailableOutput[];
  onPick: (token: string) => void;
}) {
  if (outputs.length === 0) return null;
  return (
    <select
      className="step-output-picker"
      value=""
      aria-label="Use the output of a previous step"
      onChange={(e) => {
        const v = e.target.value;
        if (v) onPick(v);
        e.currentTarget.selectedIndex = 0;
      }}
    >
      <option value="">Use a previous step's output…</option>
      {outputs.map((o) => (
        <option key={`${o.nodeId}:${o.port}`} value={o.token}>
          {o.fieldLabel}
        </option>
      ))}
    </select>
  );
}

type DeclaredOutParam = { name: string; valueFrom?: { path?: string } };
type DeclaredOutArtifact = { name: string; path?: string };
type DeclaredOutputs = {
  parameters?: DeclaredOutParam[];
  artifacts?: DeclaredOutArtifact[];
};

// DeclaredOutputsEditor lets an author declare an output a step produces: a
// value (parameter, captured from a file path) or a file (artifact), written into
// config.outputs. App recomputes the node's ports on config change, so the
// declared output appears as a wireable output port on the canvas.
function DeclaredOutputsEditor({
  config,
  onChange,
}: {
  config: Record<string, unknown>;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const outputs = (config.outputs ?? {}) as DeclaredOutputs;
  const params = outputs.parameters ?? [];
  const arts = outputs.artifacts ?? [];
  const [lane, setLane] = useState<"parameter" | "artifact">("parameter");
  const [name, setName] = useState("");
  const [path, setPath] = useState("");

  const commit = (
    nextParams: DeclaredOutParam[],
    nextArts: DeclaredOutArtifact[],
  ) => {
    const next: DeclaredOutputs = {};
    if (nextParams.length) next.parameters = nextParams;
    if (nextArts.length) next.artifacts = nextArts;
    const nextConfig = { ...config };
    if (next.parameters || next.artifacts) nextConfig.outputs = next;
    else delete nextConfig.outputs;
    onChange(nextConfig);
  };

  const add = () => {
    const n = name.trim();
    if (!n) return;
    // Named after the output, so two outputs left blank never read the same file.
    const p = path.trim() || `/tmp/${n}`;
    if (lane === "parameter")
      commit([...params, { name: n, valueFrom: { path: p } }], arts);
    else commit(params, [...arts, { name: n, path: p }]);
    setName("");
    setPath("");
  };

  return (
    <div className="declared-outputs">
      {(params.length > 0 || arts.length > 0) && (
        <div className="params-rows">
          {params.map((p, i) => (
            <div className="raw-child-row" key={`p${i}`}>
              <span className="raw-child-name" title={p.name}>
                {p.name} <em>(value)</em>
              </span>
              <button
                type="button"
                className="declared-output-remove"
                aria-label={`Remove output ${p.name}`}
                onClick={() =>
                  commit(
                    params.filter((_, x) => x !== i),
                    arts,
                  )
                }
              >
                Remove
              </button>
            </div>
          ))}
          {arts.map((a, i) => (
            <div className="raw-child-row" key={`a${i}`}>
              <span className="raw-child-name" title={a.name}>
                {a.name} <em>(file)</em>
              </span>
              <button
                type="button"
                className="declared-output-remove"
                aria-label={`Remove output ${a.name}`}
                onClick={() =>
                  commit(
                    params,
                    arts.filter((_, x) => x !== i),
                  )
                }
              >
                Remove
              </button>
            </div>
          ))}
        </div>
      )}
      <div className="declared-output-add">
        <select
          className="foreach-select"
          value={lane}
          aria-label="Output kind"
          onChange={(e) => setLane(e.target.value as "parameter" | "artifact")}
        >
          <option value="parameter">A value (parameter)</option>
          <option value="artifact">A file (artifact)</option>
        </select>
        <input
          className="foreach-items"
          value={name}
          placeholder="output name, e.g. sha"
          onChange={(e) => setName(e.target.value)}
        />
        <input
          className="foreach-items"
          value={path}
          aria-label="File the step writes this to"
          placeholder={`file the step writes it to (default /tmp/${name.trim() || "<name>"})`}
          onChange={(e) => setPath(e.target.value)}
        />
        <button
          type="button"
          className="declared-output-add-btn"
          disabled={!name.trim()}
          onClick={add}
        >
          Add output
        </button>
      </div>
      <p className="foreach-hint">
        Your step must write the value to this file. Leave it blank to use
        /tmp/ followed by the output name.
      </p>
    </div>
  );
}

// A template for the exit handler or a hook, picked from the workflow's own. A
// name it doesn't have stays listed, so opening the panel never drops it.
// Without names nothing is known, and the current value is the only choice.
function TemplatePick({
  label,
  value,
  names,
  onChange,
}: {
  label: string;
  value: string | undefined;
  names?: string[];
  onChange: (name: string | undefined) => void;
}) {
  const unknown = !!value && !names?.includes(value);
  return (
    <select aria-label={label} value={value ?? ""} onChange={(e) => onChange(e.target.value || undefined)}>
      <option value="">None</option>
      {unknown && (
        <option value={value}>{names ? `${value} (not in this workflow)` : value}</option>
      )}
      {(names ?? []).map((n) => (
        <option key={n} value={n}>
          {n}
        </option>
      ))}
    </select>
  );
}

// The chosen template's body, as the compiled workflow has it.
function TemplateBody({ name, names, body }: { name?: string; names?: string[]; body?: string }) {
  if (!name) return null;
  if (names && !names.includes(name)) {
    return (
      <p className="foreach-hint">
        This workflow has no template called <code>{name}</code>, so Argo will refuse it.
      </p>
    );
  }
  if (!body) return <p className="foreach-hint">Its YAML shows here once the workflow compiles.</p>;
  return (
    <details className="raw-detail" key={name}>
      <summary>Show {name}&apos;s YAML</summary>
      <pre>{body}</pre>
    </details>
  );
}

// What a reference step calls, read off its config.
function refLine(node: RFNode): ReactNode {
  const cfg = (node.data.config ?? {}) as {
    wftName?: string;
    itemId?: string;
    template?: string;
    clusterScope?: boolean;
  };
  return (
    <>
      Runs <code>{cfg.template || "its entrypoint"}</code> in the{" "}
      {cfg.clusterScope ? "ClusterWorkflowTemplate" : "WorkflowTemplate"}{" "}
      <code>{cfg.wftName || cfg.itemId}</code>.
    </>
  );
}

// The Info tab for a step with no step type behind it: what it runs and what it passes.
function UntypedInfo({ node }: { node: RFNode }) {
  const d = node.data;
  const raw = d.raw as { name?: unknown } | undefined;
  const what =
    d.typeId === CATALOG_REF_TYPE ? (
      refLine(node)
    ) : d.typeId === WORKFLOW_TEMPLATE_REF_TYPE ? (
      <>
        This workflow runs the WorkflowTemplate{" "}
        <code>{(d.config as { name?: string } | undefined)?.name}</code>. Its name, entrypoint and arguments are workflow settings.
      </>
    ) : d.typeId === SUBFLOW_TYPE ? (
      <>
        Runs the nested template <code>{subflowShellName(d.config)}</code>, which has{" "}
        {subflowStepCount(d.config)} step{subflowStepCount(d.config) === 1 ? "" : "s"} inside.
      </>
    ) : raw && typeof raw.name === "string" ? (
      <>
        Runs the template <code>{raw.name}</code> as it was imported.
      </>
    ) : (
      <>
        A <code>{d.typeId}</code> step.
      </>
    );
  const args: ArgoArgs =
    d.typeId === CATALOG_REF_TYPE
      ? { parameters: paramsFromMap((d.config as { params?: unknown } | undefined)?.params) }
      : d.typeId === WORKFLOW_TEMPLATE_REF_TYPE
        ? { parameters: (d.config as { parameters?: ArgoParam[] } | undefined)?.parameters }
        : argoArgs(d.arguments);
  const passes = (args.parameters?.length ?? 0) > 0 || (args.artifacts?.length ?? 0) > 0;
  return (
    <div className="node-info">
      <div className="node-info-head">
        <h3>{stepDisplayName(node.id, d, d.typeId)}</h3>
      </div>
      <p className="node-info-desc">{what}</p>
      <h4 className="node-info-sub">Arguments</h4>
      {passes ? (
        <pre className="node-info-args">{stringifyYaml(args)}</pre>
      ) : (
        <p className="node-info-hint">This step passes no arguments.</p>
      )}
    </div>
  );
}

export function Inspector(props: Props) {
  const {
    selectedNode,
    selectedType,
    selectedSchema,
    advancedSchema,
    onConfigChange,
    stepOutputs,
    onWhenChange,
    exprScope,
    loadPastRun,
    onDependsChange,
    onNodeLoopChange,
    onNodeNameChange,
    onNodeAdvancedChange,
    onNodeRawChange,
    onNodeArgumentsChange,
    onRunAfter,
    onOpenSubflow,
    revealSettings,
    onOpenWorkflowSettings,
    settings,
    onSettingsChange,
    params,
    onParamsChange,
    kind,
    onKindChange,
    cron,
    onCronChange,
    name,
    yaml,
    yamlError,
    nodeYaml,
    nodeYamlError,
    compiling,
    compileBusy,
    dark,
    cluster,
    unusedClaims,
    readOnly = false,
    subflow,
    templateNames,
    wftVersion,
  } = props;

  const [tab, setTab] = useState<Tab>("config");
  const [copied, setCopied] = useState(false);
  const [filter, setFilter] = useState("");
  const [maximized, setMaximized] = useState(false);
  const { onMaximizedChange } = props;
  useEffect(() => {
    onMaximizedChange?.(maximized);
  }, [maximized, onMaximizedChange]);
  const [width, setWidth] = useState<number>(() => {
    const raw = Number(localStorage.getItem(WIDTH_KEY));
    return raw >= MIN_WIDTH && raw <= MAX_WIDTH ? raw : 340;
  });
  // The section anchor to scroll to when a two-pane nav item is clicked.
  const bodyRef = useRef<HTMLDivElement>(null);
  const panelRef = useRef<HTMLElement>(null);

  const configUi = useMemo(() => buildUiSchema(selectedSchema), [selectedSchema]);
  const configSections = useMemo(
    () => nodeConfigSections(selectedSchema),
    [selectedSchema],
  );
  const configCtx = useMemo(
    () => ({ sections: configSections, filter: filter.toLowerCase(), dark }),
    [configSections, filter, dark],
  );
  const advancedCtx = useMemo(
    () => ({
      sections: ADVANCED_SECTIONS,
      filter: filter.toLowerCase(),
      dark,
      // The template fields Argo 4.0 strips on the way in.
      notes: {
        podResources: <ClusterNote verdict={podResourcesVerdict(cluster)} />,
        resourceClaims: (
          <>
            <ClusterNote verdict={resourceClaimsVerdict(cluster)} />
            <OrphanClaimNote
              names={selectedNode ? unusedNodeClaims(selectedNode) : []}
              subject="step"
            />
          </>
        ),
        // Not the same verdict: this half is core/v1 and rides the gate alone.
        containerClaims: <ClusterNote verdict={containerClaimsVerdict(cluster)} />,
        pendingTimeout: <ClusterNote verdict={pendingTimeoutVerdict(cluster)} />,
      },
    }),
    [filter, dark, cluster, selectedNode],
  );

  // --- Resize by dragging the left border ---
  const onResizeStart = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      const startX = e.clientX;
      const startW = width;
      const onMove = (me: MouseEvent) => {
        const next = Math.min(
          MAX_WIDTH,
          Math.max(MIN_WIDTH, startW + (startX - me.clientX)),
        );
        setWidth(next);
      };
      const onUp = () => {
        window.removeEventListener("mousemove", onMove);
        window.removeEventListener("mouseup", onUp);
      };
      window.addEventListener("mousemove", onMove);
      window.addEventListener("mouseup", onUp);
    },
    [width],
  );

  useEffect(() => {
    try {
      localStorage.setItem(WIDTH_KEY, String(width));
    } catch {
      /* storage unavailable: not fatal */
    }
  }, [width]);

  // Another tab, a live search filter or a deep scroll would all swallow the jump.
  useEffect(() => {
    if (!revealSettings) return;
    setTab("config");
    setFilter("");
    bodyRef.current?.scrollTo({ top: 0, behavior: "smooth" });
    panelRef.current?.focus();
  }, [revealSettings]);

  // A section to scroll to once the panel has swapped to the workflow view.
  const jumpTo = useRef<string | null>(null);
  useEffect(() => {
    const id = jumpTo.current;
    if (!id || selectedNode) return;
    jumpTo.current = null;
    requestAnimationFrame(() =>
      bodyRef.current?.querySelector(`#${CSS.escape(id)}`)?.scrollIntoView({ behavior: "smooth", block: "start" }),
    );
  }, [selectedNode]);

  async function copyYaml(text: string) {
    await copyText(text);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  const scrollTo = useCallback((id: string) => {
    bodyRef.current?.querySelector(`#${CSS.escape(id)}`)?.scrollIntoView({
      behavior: "smooth",
      block: "start",
    });
  }, []);

  // Node loop / when state (mirrors the old ConfigPanel).
  const forEach = selectedNode?.data.forEach;
  const withItems = selectedNode?.data.withItems;
  const withSequence = selectedNode?.data.withSequence;
  const when = selectedNode?.data.when ?? "";
  const depends = selectedNode?.data.depends ?? "";
  const exprProps = {
    scope: exprScope,
    dark,
    loadPastRun,
    defaults: Object.fromEntries(params.map((p) => [`workflow.parameters.${p.name}`, p.value ?? ""])),
    onRunAfter: selectedNode && onRunAfter ? (step: string) => onRunAfter(selectedNode.id, step) : undefined,
  };
  const configFormCtx = useMemo(
    () => ({ ...configCtx, expr: exprProps }),
    // exprProps is rebuilt each render, so key it on what it is made of.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [configCtx, exprScope, dark, loadPastRun, params, selectedNode?.id, onRunAfter],
  );
  const loopType: LoopType = forEach
    ? "withParam"
    : withItems
      ? "withItems"
      : withSequence
        ? "withSequence"
        : "none";
  const loopActive = loopType !== "none";
  // A pin names the node type version; minted vN name WorkflowTemplates.
  const nodeTypeVersion = selectedType?.version ?? "";
  const templateVersions = selectedType?.templateVersions ?? [];
  const pinnedVersion = selectedNode?.data.nodeVersion ?? "";

  const isRawNode = selectedNode?.data.raw !== undefined;
  const lifecycleYaml = useMemo(() => lifecycleTemplateYaml(yaml), [yaml]);
  const rawText = useMemo(() => {
    if (!selectedNode || selectedNode.data.raw === undefined) return "";
    try {
      return stringifyYaml(selectedNode.data.raw);
    } catch {
      return "";
    }
  }, [selectedNode]);

  // The list of section anchors offered by the two-pane nav (config, workflow,
  // etc.). Populated by the render below via this ref-collected list.
  const navRef = useRef<{ id: string; title: string }[]>([]);
  navRef.current = [];
  const navItem = (id: string, title: string): string => {
    navRef.current.push({ id, title });
    return id;
  };

  // ---- section builders ----
  const q = filter.trim().toLowerCase();
  const show = (...labels: string[]) =>
    !q || labels.some((l) => l.toLowerCase().includes(q));

  const nodeSections: ReactNode[] = [];
  // The step a workflowTemplateRef-only workflow draws stands for the whole
  // workflow; the compiler drops it, so its only control points at the settings.
  const isWftRefNode = selectedNode?.data.typeId === WORKFLOW_TEMPLATE_REF_TYPE;
  if (selectedNode && isWftRefNode) {
    const ref = settings.workflowTemplateRef;
    nodeSections.push(
      <Section key="wftref" title="WorkflowTemplate" anchorId={navItem("sec-wftref", "WorkflowTemplate")}>
        <p className="insp-ref-line">
          This workflow runs the {ref?.clusterScope ? "ClusterWorkflowTemplate" : "WorkflowTemplate"}{" "}
          <code>{ref?.name || "(none set)"}</code>. Its name, entrypoint and arguments are workflow
          settings.
        </p>
        {onOpenWorkflowSettings && (
          <button
            className="insp-add-param"
            onClick={() => {
              jumpTo.current = "sec-wf-raw";
              onOpenWorkflowSettings();
            }}
          >
            Edit in Workflow settings
          </button>
        )}
      </Section>,
    );
  }
  if (selectedNode && !isWftRefNode) {
    // Name (always).
    if (show("name", "step name")) {
      nodeSections.push(
        <Section
          key="name"
          title="Identity"
          anchorId={navItem("sec-identity", "Identity")}
        >
          <label className="node-name-field">
            <span>Name</span>
            <input
              value={selectedNode.data.name ?? ""}
              placeholder={selectedType?.label ?? "Step name"}
              onChange={(e) => onNodeNameChange(selectedNode.id, e.target.value)}
            />
            <p className="node-name-hint">
              Shown on the canvas and used as the step name in the generated
              YAML.
            </p>
          </label>
        </Section>,
      );
    }

    // A reference step Dagweave has no schema for: say what it calls, since there is no form.
    const refNoSchema = selectedNode.data.typeId === CATALOG_REF_TYPE && !selectedSchema;
    if (refNoSchema && show("calls", "reference", "workflowtemplate")) {
      nodeSections.push(
        <Section key="reference" title="Calls" anchorId={navItem("sec-reference", "Calls")}>
          <p className="insp-ref-line">{refLine(selectedNode)}</p>
          <p className="foreach-hint">
            Dagweave doesn&apos;t have this WorkflowTemplate, so it can&apos;t show its settings or the
            inputs it takes. It has to exist on the cluster the workflow runs on.
          </p>
        </Section>,
      );
    }

    // What a raw, subflow or schemaless reference step passes to its template. A
    // typed step's form is its arguments, so it has no such section.
    const isSubflowNode = selectedNode.data.typeId === SUBFLOW_TYPE;
    if ((isRawNode || isSubflowNode || refNoSchema) && show("arguments", "argument", "passes", "value")) {
      const node = selectedNode;
      const cfg = (node.data.config ?? {}) as Record<string, unknown>;
      const args = argoArgs(node.data.arguments);
      const argParams = refNoSchema ? paramsFromMap(cfg.params) : (args.parameters ?? []);
      const onArgs = refNoSchema
        ? (next: ArgoParam[]) => {
            const { params: _old, ...rest } = cfg;
            onConfigChange(node.id, next.length ? { ...rest, params: mapFromParams(next) } : rest);
          }
        : onNodeArgumentsChange &&
          ((next: ArgoParam[]) => {
            const { parameters: _old, ...rest } = args;
            const updated = next.length ? { ...rest, parameters: next } : rest;
            onNodeArgumentsChange(node.id, Object.keys(updated).length ? updated : undefined);
          });
      nodeSections.push(
        <Section
          key="arguments"
          title="Arguments"
          active={argParams.length > 0 || !!args.artifacts?.length}
          anchorId={navItem("sec-arguments", "Arguments")}
        >
          <p className="foreach-hint">
            {refNoSchema
              ? "What this step passes to the WorkflowTemplate it calls."
              : isSubflowNode
                ? "What this step passes to the subflow's inputs. A value here wins over the input's default."
                : "What this step passes to its template's inputs. A value here wins over the input's default."}
          </p>
          <StepArguments
            params={argParams}
            artifacts={refNoSchema ? undefined : args.artifacts}
            onChange={onArgs}
            exprProps={exprProps}
          />
        </Section>,
      );
    }

    // Typed config (rjsf, sectioned by its own ObjectFieldTemplate). A catalog-ref
    // node's schema is the catalog item's (resolved by App from config.itemId), and its
    // editable values live under config.params; config's top level also holds
    // itemId/semver (and the server-filled wftName/template). So bind the form to
    // config.params and splice edits back, leaving the authored identity untouched.
    if (!isRawNode && selectedSchema) {
      const isCatalog = selectedNode.data.typeId === CATALOG_REF_TYPE;
      const cfg = (selectedNode.data.config ?? {}) as Record<string, unknown>;
      const formData = isCatalog
        ? ((cfg.params as Record<string, unknown> | undefined) ?? {})
        : selectedNode.data.config;
      nodeSections.push(
        <div
          key="config"
          id={navItem("sec-config", "Config")}
          className="insp-form-wrap"
        >
          {isCatalog && selectedType && (
            <div className="insp-catalog-meta">
              {selectedType.description && (
                <p className="foreach-hint">{selectedType.description}</p>
              )}
              {selectedType.version && (
                <span className="node-picker-badge">v{selectedType.version}</span>
              )}
            </div>
          )}
          <Form
            key={selectedNode.id}
            schema={selectedSchema}
            validator={validator}
            uiSchema={configUi}
            widgets={configWidgets}
            templates={templates}
            formContext={configFormCtx}
            formData={formData}
            liveValidate
            onChange={(e: IChangeEvent) => {
              const fd = (e.formData ?? {}) as Record<string, unknown>;
              onConfigChange(
                selectedNode.id,
                isCatalog ? { ...cfg, params: fd } : fd,
              );
            }}
          />
        </div>,
      );
    }

    // Declared outputs: leaf types (container/script/resource/http/data) that
    // carry their template I/O in config. Declaring an output here makes it a
    // wireable output port so a later step can consume it without hand-editing YAML.
    // Raw passthrough and other node types are unaffected.
    if (
      !isRawNode &&
      DECLARABLE_OUTPUT_TYPES.has(selectedNode.data.typeId) &&
      show("output", "outputs", "produces")
    ) {
      const cfg = (selectedNode.data.config ?? {}) as Record<string, unknown>;
      const outs = (cfg.outputs ?? {}) as DeclaredOutputs;
      const hasOutputs =
        (outs.parameters?.length ?? 0) > 0 || (outs.artifacts?.length ?? 0) > 0;
      nodeSections.push(
        <Section
          key="outputs"
          title="Outputs this step produces"
          active={hasOutputs}
          anchorId={navItem("sec-outputs", "Outputs")}
        >
          <p className="foreach-hint">
            Add a value or file this step produces so a later step can use it. Drag from its port on the canvas, or pick it in another step's fields.
          </p>
          <DeclaredOutputsEditor
            config={cfg}
            onChange={(c) => onConfigChange(selectedNode.id, c)}
          />
        </Section>,
      );
    }

    // When guard.
    if (show("when", "condition")) {
      nodeSections.push(
        <Section
          key="when"
          title="Only run this when…"
          active={!!when}
          anchorId={navItem("sec-when", "Condition")}
        >
          <label className="foreach-field-label">This step runs only if…</label>
          <ExpressionField
            kind="when"
            label="This step runs only if"
            value={when}
            placeholder="{{tasks.flip.outputs.result}} == heads"
            onChange={(v) => onWhenChange(selectedNode.id, v)}
            {...exprProps}
          >
            <StepOutputPicker
              outputs={stepOutputs}
              onPick={(t) => onWhenChange(selectedNode.id, insertToken(when, t))}
            />
          </ExpressionField>
          <p className="foreach-hint">
            Leave it blank to always run. Compare a workflow parameter or an earlier step's output, for example{" "}
            <code>{"{{tasks.flip.outputs.result}} == heads"}</code>.
          </p>
        </Section>,
      );
    }

    // The lines drawn into a step say what it waits for. This says on what outcome.
    if ((exprScope.wired.length > 0 || depends) && show("wait", "depends", "after", "condition")) {
      nodeSections.push(
        <Section
          key="depends"
          title="Wait for…"
          active={!!depends}
          anchorId={navItem("sec-depends", "Wait for")}
        >
          <label className="foreach-field-label">Run this step after</label>
          <ExpressionField
            kind="depends"
            label="Run this step after"
            value={depends}
            placeholder={exprScope.wired.join(" && ")}
            onChange={(v) => onDependsChange(selectedNode.id, v)}
            {...exprProps}
          />
          <p className="foreach-hint">
            Leave it blank to wait until every connected step has succeeded or been skipped. Name a result to run on something else, for example{" "}
            <code>{`${exprScope.wired[0] ?? "fetch"}.Failed`}</code>.
          </p>
        </Section>,
      );
    }

    // Loop control.
    if (show("repeat", "loop", "foreach", "withItems", "withSequence")) {
      nodeSections.push(
        <Section
          key="loop"
          title="Run this once per item…"
          active={loopActive}
          anchorId={navItem("sec-loop", "Repeat")}
        >
          <label className="foreach-field-label">Repeat this step</label>
          <select
            className="foreach-select"
            value={loopType}
            onChange={(e) => {
              const next = e.target.value as LoopType;
              const loop: NodeLoop =
                next === "withParam"
                  ? { forEach: { items: forEach?.items ?? "" } }
                  : next === "withItems"
                    ? { withItems: withItems ?? [""] }
                    : next === "withSequence"
                      ? { withSequence: withSequence ?? { count: "" } }
                      : {};
              onNodeLoopChange(selectedNode.id, loop);
            }}
          >
            <option value="none">Just once</option>
            <option value="withParam">Once per item in a list</option>
            <option value="withItems">Once per item I type here</option>
            <option value="withSequence">Once per number in a range</option>
          </select>

          {loopType === "withParam" && (
            <>
              <label className="foreach-field-label">List to repeat over</label>
              <ExpressionField
                kind="withParam"
                label="List to repeat over"
                value={forEach?.items ?? ""}
                placeholder='e.g. ["dev", "staging", "prod"]'
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    forEach: { items: v },
                  })
                }
                {...exprProps}
              >
                <StepOutputPicker
                  outputs={stepOutputs}
                  onPick={(t) =>
                    onNodeLoopChange(selectedNode.id, {
                      forEach: { items: insertToken(forEach?.items, t) },
                    })
                  }
                />
              </ExpressionField>
              <p className="foreach-hint">
                A JSON list, a workflow parameter, or a list from an earlier step. Each item gets its own run, and you can use it as{" "}
                <code>{"{{item}}"}</code>.
              </p>
            </>
          )}

          {loopType === "withItems" && (
            <>
              <label className="foreach-field-label">Items (one per line)</label>
              <ExpressionField
                kind="value"
                label="Items"
                multiline
                argoKey="withItems"
                value={(withItems ?? []).join("\n")}
                placeholder={"dev\nstaging\nprod"}
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    withItems: v.split("\n"),
                  })
                }
                {...exprProps}
              />
              <p className="foreach-hint">
                Each line gets its own run, and you can use it as <code>{"{{item}}"}</code>.
              </p>
            </>
          )}

          {loopType === "withSequence" && (
            <>
              <label className="foreach-field-label">Count</label>
              <ExpressionField
                kind="value"
                label="Count"
                argoKey="count"
                value={withSequence?.count ?? ""}
                placeholder="e.g. 5"
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    withSequence: { ...withSequence, count: v },
                  })
                }
                {...exprProps}
              />
              <label className="foreach-field-label">
                Start / End (optional, instead of count)
              </label>
              <div className="foreach-seq-row">
                <ExpressionField
                  kind="value"
                  label="Start"
                  argoKey="start"
                  value={withSequence?.start ?? ""}
                  placeholder="start"
                  onChange={(v) =>
                    onNodeLoopChange(selectedNode.id, {
                      withSequence: { ...withSequence, start: v },
                    })
                  }
                  {...exprProps}
                />
                <ExpressionField
                  kind="value"
                  label="End"
                  argoKey="end"
                  value={withSequence?.end ?? ""}
                  placeholder="end"
                  onChange={(v) =>
                    onNodeLoopChange(selectedNode.id, {
                      withSequence: { ...withSequence, end: v },
                    })
                  }
                  {...exprProps}
                />
              </div>
              <label className="foreach-field-label">Format (optional)</label>
              <input
                className="foreach-items"
                value={withSequence?.format ?? ""}
                placeholder="e.g. testuser%02d"
                onChange={(e) =>
                  onNodeLoopChange(selectedNode.id, {
                    withSequence: { ...withSequence, format: e.target.value },
                  })
                }
              />
              <p className="foreach-hint">
                Runs once per number in the range. Use the number as{" "}
                <code>{"{{item}}"}</code>.
              </p>
            </>
          )}
        </Section>,
      );
    }

    // Advanced (pod/template knobs), typed nodes only. Needs the served schema.
    // podBased is registry-derived, so imported types classify like palette ones.
    if (!isRawNode && advancedSchema && selectedType?.podBased) {
      nodeSections.push(
        <Section
          key="advanced"
          title="Advanced"
          defaultOpen={false}
          active={!!selectedNode.data.advanced}
          anchorId={navItem("sec-advanced", "Advanced")}
        >
          <p className="foreach-hint">
            Resources, environment, retries and placement. Most steps don't need any of this.
          </p>
          <div className="insp-form-wrap insp-advanced">
            <Form
              key={selectedNode.id}
              schema={advancedSchema}
              validator={validator}
              uiSchema={ADVANCED_UI}
              widgets={widgets}
              fields={fields}
              templates={templates}
              formContext={advancedCtx}
              formData={selectedNode.data.advanced}
              onChange={(e: IChangeEvent) =>
                onNodeAdvancedChange(
                  selectedNode.id,
                  (e.formData ?? undefined) as NodeAdvanced | undefined,
                )
              }
            />
          </div>
        </Section>,
      );
    }

    // Advanced (raw) goes last. For a raw node, edit the verbatim template.
    if (show("advanced", "raw")) {
      const inParams = isRawNode ? rawInputParams(selectedNode.data.raw) : null;
      if (inParams) {
        const node = selectedNode;
        const patchDefault = (idx: number, value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const params = (raw.inputs as Record<string, unknown>)
            .parameters as Record<string, unknown>[];
          if (value) params[idx].default = value;
          else delete params[idx].default;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-inputs"
            title="Inputs"
            active
            anchorId={navItem("sec-raw-inputs", "Inputs")}
          >
            <p className="foreach-hint">
              Set each input's default here. A value under Arguments wins over it. The rest of the imported YAML stays as it was.
            </p>
            <div className="params-rows">
              {inParams.map((p, i) => (
                <div className="raw-child-row raw-input-row" key={i}>
                  <span className="raw-child-name" title={p.name}>
                    {p.name || "(param)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={p.default}
                    placeholder="default (none)"
                    onChange={(e) => patchDefault(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const podMeta = isRawNode ? rawPodMeta(selectedNode.data.raw) : null;
      if (podMeta) {
        const node = selectedNode;
        const patchMeta = (
          field: "labels" | "annotations",
          map: Record<string, string> | undefined,
        ) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const meta = { ...(raw.metadata as Record<string, unknown>) };
          if (map && Object.keys(map).length) meta[field] = map;
          else delete meta[field];
          if (Object.keys(meta).length) raw.metadata = meta;
          else delete raw.metadata;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-podmeta"
            title="Pod metadata"
            active
            anchorId={navItem("sec-raw-podmeta", "Pod metadata")}
          >
            <p className="foreach-hint">
              Labels and annotations on this step's pod. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Labels</span>
              <MapRows
                value={podMeta.labels}
                onChange={(m) => patchMeta("labels", m)}
              />
            </div>
            <div className="settings-field">
              <span>Annotations</span>
              <MapRows
                value={podMeta.annotations}
                onChange={(m) => patchMeta("annotations", m)}
              />
            </div>
          </Section>,
        );
      }

      const podPatch = isRawNode
        ? rawPodSpecPatch(selectedNode.data.raw)
        : null;
      if (podPatch !== null) {
        const node = selectedNode;
        nodeSections.push(
          <Section
            key="raw-podspecpatch"
            title="Pod spec patch"
            active
            anchorId={navItem("sec-raw-podspecpatch", "Pod spec patch")}
          >
            <p className="foreach-hint">
              A strategic-merge patch for this step's pod spec. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <CodeEditor
                value={podPatch}
                dark={dark}
                onChange={(v) => {
                  const raw = { ...(node.data.raw as Record<string, unknown>) };
                  if (v) raw.podSpecPatch = v;
                  else delete raw.podSpecPatch;
                  onNodeRawChange(node.id, raw);
                }}
              />
            </div>
          </Section>,
        );
      }

      // A second container is exactly what costs an imported step the typed budget form.
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "podResources" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const budget =
          raw0.podResources && typeof raw0.podResources === "object"
            ? (raw0.podResources as Record<string, unknown>)
            : {};
        nodeSections.push(
          <Section
            key="raw-podresources"
            title="Pod resources"
            defaultOpen={false}
            active={Object.keys(budget).length > 0}
            anchorId={navItem("sec-raw-podresources", "Pod resources")}
          >
            <p className="foreach-hint">
              One budget for the whole pod, shared by every container in it. The rest of the imported YAML stays as it was.
            </p>
            <ClusterNote verdict={podResourcesVerdict(cluster)} />
            <div className="settings-field">
              <span>Whole pod</span>
              <ResourcesGrid
                resources={budget}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchPodRes(
                      node.data.raw as Record<string, unknown>,
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
          </Section>,
        );
      }

      // A sidecar is what holds this step raw, not the device it reserves.
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "resourceClaims" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const claims = Array.isArray(raw0.resourceClaims)
          ? (raw0.resourceClaims as ResourceClaim[])
          : [];
        nodeSections.push(
          <Section
            key="raw-resourceclaims"
            title="Resource claims"
            defaultOpen={false}
            active={claims.length > 0}
            anchorId={navItem("sec-raw-resourceclaims", "Resource claims")}
          >
            <p className="foreach-hint">
              Devices this step's pod reserves through Kubernetes Dynamic Resource Allocation. A container only gets the claims it lists under <code>resources.claims</code> in the YAML.
            </p>
            <ClusterNote verdict={resourceClaimsVerdict(cluster)} />
            <OrphanClaimNote names={unusedNodeClaims(node)} subject="step" />
            <ResourceClaimRows
              claims={claims}
              onChange={(next) => {
                const raw = { ...(node.data.raw as Record<string, unknown>) };
                if (next.length) raw.resourceClaims = next;
                else delete raw.resourceClaims;
                onNodeRawChange(node.id, raw);
              }}
            />
          </Section>,
        );
      }

      if (isRawNode && rawIsPodBased(selectedNode.data.raw)) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const sa =
          typeof raw0.serviceAccountName === "string"
            ? raw0.serviceAccountName
            : "";
        const tolText =
          raw0.tolerations != null ? stringifyYaml(raw0.tolerations) : "";
        const affText =
          raw0.affinity != null ? stringifyYaml(raw0.affinity) : "";
        const patchSched = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (value === undefined || value === "") delete raw[field];
          else raw[field] = value;
          onNodeRawChange(node.id, raw);
        };
        // A YAML overlay writes a parsed structure (a tolerations array or an affinity
        // object) back to the template. While the text doesn't parse we keep the last
        // valid value, as the full raw editor does, so a mid-edit typo never wipes the
        // manifest.
        const patchYaml = (field: string, text: string) => {
          if (!text.trim()) {
            patchSched(field, undefined);
            return;
          }
          try {
            patchSched(field, parseYaml(text));
          } catch {
            /* keep the last valid value until the YAML parses */
          }
        };
        nodeSections.push(
          <Section
            key="raw-scheduling"
            title="Pod scheduling"
            defaultOpen={false}
            active={!!sa || !!tolText || !!affText}
            anchorId={navItem("sec-raw-scheduling", "Pod scheduling")}
          >
            <p className="foreach-hint">
              Service account, tolerations and affinity for this step's pod. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Service account</span>
              <input
                value={sa}
                placeholder="e.g. default"
                onChange={(e) =>
                  patchSched("serviceAccountName", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Tolerations</span>
              <CodeEditor
                value={tolText}
                dark={dark}
                onChange={(v) => patchYaml("tolerations", v)}
              />
            </div>
            <div className="settings-field">
              <span>Affinity</span>
              <CodeEditor
                value={affText}
                dark={dark}
                onChange={(v) => patchYaml("affinity", v)}
              />
            </div>
          </Section>,
        );
      }

      const nodeSel = isRawNode ? rawNodeSelector(selectedNode.data.raw) : null;
      if (nodeSel) {
        const node = selectedNode;
        const patchNodeSel = (m: Record<string, string> | undefined) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (m && Object.keys(m).length) raw.nodeSelector = m;
          else delete raw.nodeSelector;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-nodeselector"
            title="Node placement"
            active
            anchorId={navItem("sec-raw-nodeselector", "Node placement")}
          >
            <p className="foreach-hint">
              This step runs on Kubernetes nodes with these labels. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Node selector</span>
              <MapRows value={nodeSel} onChange={patchNodeSel} />
            </div>
          </Section>,
        );
      }

      // Template-level volumes (Argo Template.volumes): a verbatim list of pod
      // volume definitions this imported step can mount. A YAML overlay writes the
      // parsed list back to the template (like the tolerations/affinity overlay),
      // keeping the last valid value while the text doesn't parse. Rendered for any
      // pod-based node so volumes can be added, and whenever a volumes key exists so
      // it stays editable (and counts as covered in OVERLAY_KEYS).
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "volumes" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const volsText = raw0.volumes != null ? stringifyYaml(raw0.volumes) : "";
        const patchVols = (text: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (!text.trim()) {
            delete raw.volumes;
            onNodeRawChange(node.id, raw);
            return;
          }
          try {
            raw.volumes = parseYaml(text);
            onNodeRawChange(node.id, raw);
          } catch {
            /* keep the last valid value until the YAML parses */
          }
        };
        nodeSections.push(
          <Section
            key="raw-volumes"
            title="Volumes"
            defaultOpen={false}
            active={!!volsText}
            anchorId={navItem("sec-raw-volumes", "Volumes")}
          >
            <p className="foreach-hint">
              Volumes this step's pod can mount. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Volumes</span>
              <CodeEditor
                value={volsText}
                dark={dark}
                onChange={patchVols}
              />
            </div>
          </Section>,
        );
      }

      const outParams = isRawNode
        ? rawOutputParams(selectedNode.data.raw)
        : null;
      if (outParams) {
        const node = selectedNode;
        const patchOutPath = (idx: number, value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const params = (raw.outputs as Record<string, unknown>)
            .parameters as Record<string, unknown>[];
          const vf = { ...(params[idx].valueFrom as Record<string, unknown>) };
          if (value) vf.path = value;
          else delete vf.path;
          if (Object.keys(vf).length) params[idx].valueFrom = vf;
          else delete params[idx].valueFrom;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-outputs"
            title="Outputs"
            active
            anchorId={navItem("sec-raw-outputs", "Outputs")}
          >
            <p className="foreach-hint">
              Set the file each output is read from. Outputs worked out another way are read-only.
            </p>
            <div className="params-rows">
              {outParams.map((p, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={p.name}>
                    {p.name || "(param)"}
                  </span>
                  {p.path === null ? (
                    <span className="raw-child-dep">computed</span>
                  ) : (
                    <input
                      className="raw-child-when"
                      value={p.path}
                      placeholder="e.g. /tmp/out.txt"
                      onChange={(e) => patchOutPath(i, e.target.value)}
                    />
                  )}
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const metrics = isRawNode ? rawMetrics(selectedNode.data.raw) : null;
      if (metrics) {
        const node = selectedNode;
        const patchMetric = (
          idx: number,
          field: "name" | "help",
          value: string,
        ) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const prom = (raw.metrics as Record<string, unknown>)
            .prometheus as Record<string, unknown>[];
          if (value) prom[idx][field] = value;
          else delete prom[idx][field];
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-metrics"
            title="Metrics"
            active
            anchorId={navItem("sec-raw-metrics", "Metrics")}
          >
            <p className="foreach-hint">
              Prometheus metrics this step emits. Edit the name and help text here, and the kind and buckets in the YAML.
            </p>
            {metrics.map((mt, i) => (
              <div className="insp-substore" key={i}>
                <label className="settings-field">
                  <span>Name</span>
                  <input
                    value={mt.name}
                    placeholder="e.g. duration_gauge"
                    onChange={(e) => patchMetric(i, "name", e.target.value)}
                  />
                </label>
                <label className="settings-field">
                  <span>Help</span>
                  <input
                    value={mt.help}
                    placeholder="what this metric measures"
                    onChange={(e) => patchMetric(i, "help", e.target.value)}
                  />
                </label>
              </div>
            ))}
          </Section>,
        );
      }

      const daemon = isRawNode ? rawDaemon(selectedNode.data.raw) : null;
      if (daemon !== null) {
        const node = selectedNode;
        nodeSections.push(
          <Section
            key="raw-daemon"
            title="Daemon"
            active
            anchorId={navItem("sec-raw-daemon", "Daemon")}
          >
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={daemon}
                onChange={(e) => {
                  const raw = { ...(node.data.raw as Record<string, unknown>) };
                  if (e.target.checked) raw.daemon = true;
                  else delete raw.daemon;
                  onNodeRawChange(node.id, raw);
                }}
              />
              <span>Keep running as a daemon for later steps to use</span>
            </label>
          </Section>,
        );
      }

      const syncMutexes = isRawNode
        ? rawSyncMutexes(selectedNode.data.raw)
        : null;
      if (syncMutexes) {
        const node = selectedNode;
        const patchMutex = (idx: number, name: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const mutexes = (raw.synchronization as Record<string, unknown>)
            .mutexes as Record<string, unknown>[];
          mutexes[idx].name = name;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-sync"
            title="Synchronization"
            active
            anchorId={navItem("sec-raw-sync", "Synchronization")}
          >
            <p className="foreach-hint">
              This step holds a mutex while it runs. The rest of the imported YAML stays as it was.
            </p>
            {syncMutexes.map((name, i) => (
              <label className="settings-field" key={i}>
                <span>Mutex</span>
                <input
                  value={name}
                  placeholder="mutex name"
                  onChange={(e) => patchMutex(i, e.target.value)}
                />
              </label>
            ))}
          </Section>,
        );
      }

      const memoize = isRawNode ? rawMemoize(selectedNode.data.raw) : null;
      if (memoize) {
        const node = selectedNode;
        const patchMemo = (field: "key" | "maxAge", value: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const m = { ...(raw.memoize as Record<string, unknown>) };
          if (value) m[field] = value;
          else delete m[field];
          raw.memoize = m;
          onNodeRawChange(node.id, raw);
        };
        const patchCacheName = (value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const m = (raw.memoize as Record<string, unknown>) ?? {};
          const cache = (m.cache as Record<string, unknown>) ?? {};
          const cm = (cache.configMap as Record<string, unknown>) ?? {};
          cm.name = value;
          cache.configMap = cm;
          m.cache = cache;
          raw.memoize = m;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-memoize"
            title="Memoize"
            active
            anchorId={navItem("sec-raw-memoize", "Memoize")}
          >
            <p className="foreach-hint">
              This step caches its result. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Key</span>
              <input
                value={memoize.key}
                placeholder="e.g. cache-key"
                onChange={(e) => patchMemo("key", e.target.value)}
              />
            </label>
            <label className="settings-field">
              <span>Max age</span>
              <input
                value={memoize.maxAge}
                placeholder="e.g. 10s or 1h"
                onChange={(e) => patchMemo("maxAge", e.target.value)}
              />
            </label>
            <label className="settings-field">
              <span>Cache ConfigMap</span>
              <input
                value={memoize.cacheName}
                placeholder="configMap name"
                onChange={(e) => patchCacheName(e.target.value)}
              />
            </label>
          </Section>,
        );
      }

      const retry = isRawNode ? rawRetry(selectedNode.data.raw) : null;
      if (retry) {
        const node = selectedNode;
        const patchRetry = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.retryStrategy as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.retryStrategy = next;
          onNodeRawChange(node.id, raw);
        };
        // patchBackoff sets retryStrategy.backoff.<field> (duration/factor/
        // maxDuration), pruning the backoff block when it empties so an untouched
        // retry never gains a stray backoff: {}.
        const patchBackoff = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.retryStrategy as Record<string, unknown>) };
          const bo = { ...((next.backoff as Record<string, unknown>) ?? {}) };
          if (value === undefined || value === "") delete bo[field];
          else bo[field] = value;
          if (Object.keys(bo).length) next.backoff = bo;
          else delete next.backoff;
          raw.retryStrategy = next;
          onNodeRawChange(node.id, raw);
        };
        const backoff =
          retry.backoff &&
          typeof retry.backoff === "object" &&
          !Array.isArray(retry.backoff)
            ? (retry.backoff as Record<string, unknown>)
            : {};
        const boStr = (k: string) => {
          const v = backoff[k];
          return typeof v === "string" || typeof v === "number" ? String(v) : "";
        };
        const expr = typeof retry.expression === "string" ? retry.expression : "";
        nodeSections.push(
          <Section
            key="raw-retry"
            title="Retry"
            active
            anchorId={navItem("sec-raw-retry", "Retry")}
          >
            <p className="foreach-hint">
              This step retries when it fails. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Limit</span>
              <input
                value={
                  typeof retry.limit === "string" ||
                  typeof retry.limit === "number"
                    ? String(retry.limit)
                    : ""
                }
                placeholder="e.g. 3"
                onChange={(e) => patchRetry("limit", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Policy</span>
              <select
                value={
                  typeof retry.retryPolicy === "string" ? retry.retryPolicy : ""
                }
                onChange={(e) =>
                  patchRetry("retryPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default: OnFailure)</option>
                <option value="Always">Always</option>
                <option value="OnFailure">OnFailure</option>
                <option value="OnError">OnError</option>
                <option value="OnTransientError">OnTransientError</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Backoff duration</span>
              <input
                value={boStr("duration")}
                placeholder="e.g. 10s or 1m"
                onChange={(e) =>
                  patchBackoff("duration", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Backoff factor</span>
              <input
                type="number"
                min="1"
                value={boStr("factor")}
                placeholder="e.g. 2"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchBackoff(
                    "factor",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Backoff max duration</span>
              <input
                value={boStr("maxDuration")}
                placeholder="e.g. 1h"
                onChange={(e) =>
                  patchBackoff("maxDuration", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Expression</span>
              <input
                value={expr}
                placeholder="e.g. lastRetry.status == 'Failed'"
                onChange={(e) =>
                  patchRetry("expression", e.target.value || undefined)
                }
              />
            </label>
          </Section>,
        );
      }

      const exec = isRawNode ? rawExec(selectedNode.data.raw) : null;
      if (exec) {
        const node = selectedNode;
        const patchExec = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (value === undefined) delete raw[field];
          else raw[field] = value;
          onNodeRawChange(node.id, raw);
        };
        const numVal = (v: unknown) =>
          typeof v === "number" || typeof v === "string" ? String(v) : "";
        nodeSections.push(
          <Section
            key="raw-exec"
            title="Execution limits"
            active
            anchorId={navItem("sec-raw-exec", "Execution limits")}
          >
            <p className="foreach-hint">
              Limits on this step. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Active deadline (seconds)</span>
              <input
                type="number"
                min="0"
                value={numVal(exec.activeDeadlineSeconds)}
                placeholder="e.g. 30"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchExec(
                    "activeDeadlineSeconds",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Parallelism</span>
              <input
                type="number"
                min="1"
                value={numVal(exec.parallelism)}
                placeholder="max concurrent children"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchExec(
                    "parallelism",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Timeout</span>
              <input
                value={typeof exec.timeout === "string" ? exec.timeout : ""}
                placeholder="e.g. 30s or 2m"
                onChange={(e) => patchExec("timeout", e.target.value || undefined)}
              />
            </label>
          </Section>,
        );
      }

      const ctr = isRawNode ? rawContainer(selectedNode.data.raw) : null;
      if (ctr) {
        const node = selectedNode;
        const patchCtr = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.container as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.container = next;
          onNodeRawChange(node.id, raw);
        };
        const cmd = Array.isArray(ctr.command)
          ? (ctr.command as string[]).join(" ")
          : "";
        const ctrResources = (ctr.resources as Record<string, unknown>) ?? {};
        nodeSections.push(
          <Section
            key="raw-container"
            title="Container"
            active
            anchorId={navItem("sec-raw-container", "Container")}
          >
            <p className="foreach-hint">
              This step's container. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Image</span>
              <input
                value={typeof ctr.image === "string" ? ctr.image : ""}
                placeholder="e.g. alpine:3.20"
                onChange={(e) => patchCtr("image", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Image pull policy</span>
              <select
                value={
                  typeof ctr.imagePullPolicy === "string"
                    ? ctr.imagePullPolicy
                    : ""
                }
                onChange={(e) =>
                  patchCtr("imagePullPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default)</option>
                <option value="Always">Always</option>
                <option value="IfNotPresent">IfNotPresent</option>
                <option value="Never">Never</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Working dir</span>
              <input
                value={typeof ctr.workingDir === "string" ? ctr.workingDir : ""}
                placeholder="e.g. /work"
                onChange={(e) =>
                  patchCtr("workingDir", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Command</span>
              <input
                value={cmd}
                placeholder="e.g. sh -c"
                onChange={(e) => {
                  const parts = e.target.value.split(" ").filter(Boolean);
                  patchCtr("command", parts.length ? parts : undefined);
                }}
              />
            </label>
            <div className="settings-field">
              <span>Args</span>
              <StringList
                value={Array.isArray(ctr.args) ? (ctr.args as string[]) : []}
                placeholder="one arg per row"
                onChange={(v) => patchCtr("args", v)}
              />
            </div>
            <div className="settings-field">
              <span>Environment</span>
              <MapRows
                value={rawEnvLiterals(ctr.env)}
                onChange={(m) => patchCtr("env", mergeRawEnv(ctr.env, m))}
              />
            </div>
            <div className="settings-field">
              <span>Resources</span>
              <ResourcesGrid
                resources={ctrResources}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchBlockRes(
                      node.data.raw as Record<string, unknown>,
                      "container",
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
            <div className="settings-field">
              <span>Volume mounts</span>
              <CodeEditor
                value={
                  ctr.volumeMounts != null ? stringifyYaml(ctr.volumeMounts) : ""
                }
                dark={dark}
                onChange={(v) => {
                  if (!v.trim()) {
                    patchCtr("volumeMounts", undefined);
                    return;
                  }
                  try {
                    patchCtr("volumeMounts", parseYaml(v));
                  } catch {
                    /* keep the last valid value until the YAML parses */
                  }
                }}
              />
            </div>
          </Section>,
        );
      }

      // Sidecars and initContainers are both top-level container lists; render a
      // per-container image row for each, mirroring the containerSet overlay.
      const pushContainerList = (
        rawKey: string,
        title: string,
        sectionKey: string,
        hint: string,
      ) => {
        const list = isRawNode
          ? rawContainerList(selectedNode.data.raw, rawKey)
          : null;
        if (!list) return;
        const node = selectedNode;
        const patchImage = (idx: number, image: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const arr = raw[rawKey] as Record<string, unknown>[];
          if (image) arr[idx].image = image;
          else delete arr[idx].image;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key={sectionKey}
            title={title}
            active
            anchorId={navItem(`sec-${sectionKey}`, title)}
          >
            <p className="foreach-hint">{hint}</p>
            <div className="params-rows">
              {list.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.name}>
                    {c.name || "(container)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={c.image}
                    placeholder="image"
                    onChange={(e) => patchImage(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      };
      pushContainerList(
        "sidecars",
        "Sidecars",
        "raw-sidecars",
        "Containers that run alongside this step's main container. You can change each image here.",
      );
      pushContainerList(
        "initContainers",
        "Init containers",
        "raw-initcontainers",
        "Containers that run before this step's main container. You can change each image here.",
      );

      const scr = isRawNode ? rawScript(selectedNode.data.raw) : null;
      if (scr) {
        const node = selectedNode;
        const patchScr = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.script as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.script = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-script"
            title="Script"
            active
            anchorId={navItem("sec-raw-script", "Script")}
          >
            <p className="foreach-hint">
              This step's script. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Image</span>
              <input
                value={typeof scr.image === "string" ? scr.image : ""}
                placeholder="e.g. python:alpine3.6"
                onChange={(e) => patchScr("image", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Image pull policy</span>
              <select
                value={
                  typeof scr.imagePullPolicy === "string"
                    ? scr.imagePullPolicy
                    : ""
                }
                onChange={(e) =>
                  patchScr("imagePullPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default)</option>
                <option value="Always">Always</option>
                <option value="IfNotPresent">IfNotPresent</option>
                <option value="Never">Never</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Working dir</span>
              <input
                value={typeof scr.workingDir === "string" ? scr.workingDir : ""}
                placeholder="e.g. /work"
                onChange={(e) =>
                  patchScr("workingDir", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Source</span>
              <CodeEditor
                value={typeof scr.source === "string" ? scr.source : ""}
                dark={dark}
                onChange={(v) => patchScr("source", v || undefined)}
              />
            </div>
            <div className="settings-field">
              <span>Environment</span>
              <MapRows
                value={rawEnvLiterals(scr.env)}
                onChange={(m) => patchScr("env", mergeRawEnv(scr.env, m))}
              />
            </div>
            <div className="settings-field">
              <span>Resources</span>
              <ResourcesGrid
                resources={(scr.resources as Record<string, unknown>) ?? {}}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchBlockRes(
                      node.data.raw as Record<string, unknown>,
                      "script",
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
            <div className="settings-field">
              <span>Volume mounts</span>
              <CodeEditor
                value={
                  scr.volumeMounts != null ? stringifyYaml(scr.volumeMounts) : ""
                }
                dark={dark}
                onChange={(v) => {
                  if (!v.trim()) {
                    patchScr("volumeMounts", undefined);
                    return;
                  }
                  try {
                    patchScr("volumeMounts", parseYaml(v));
                  } catch {
                    /* keep the last valid value until the YAML parses */
                  }
                }}
              />
            </div>
          </Section>,
        );
      }

      const res = isRawNode ? rawResource(selectedNode.data.raw) : null;
      if (res) {
        const node = selectedNode;
        const patchRes = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.resource as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.resource = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-resource"
            title="Resource"
            active
            anchorId={navItem("sec-raw-resource", "Resource")}
          >
            <p className="foreach-hint">
              Edit this imported Kubernetes resource. Changes patch the original manifest and
              leave the rest of it alone.
            </p>
            <label className="settings-field">
              <span>Action</span>
              <select
                value={typeof res.action === "string" ? res.action : ""}
                onChange={(e) => patchRes("action", e.target.value || undefined)}
              >
                <option value="">(unset)</option>
                <option value="create">create</option>
                <option value="apply">apply</option>
                <option value="patch">patch</option>
                <option value="delete">delete</option>
                <option value="get">get</option>
              </select>
            </label>
            <div className="settings-field">
              <span>Flags</span>
              <StringList
                value={Array.isArray(res.flags) ? (res.flags as string[]) : []}
                placeholder="e.g. --validate=false"
                onChange={(v) => patchRes("flags", v && v.length ? v : undefined)}
              />
            </div>
            <div className="settings-field">
              <span>Manifest (YAML)</span>
              <CodeEditor
                value={typeof res.manifest === "string" ? res.manifest : ""}
                dark={dark}
                onChange={(v) => patchRes("manifest", v || undefined)}
              />
            </div>
            <label className="settings-field">
              <span>Success condition</span>
              <input
                value={
                  typeof res.successCondition === "string"
                    ? res.successCondition
                    : ""
                }
                placeholder="e.g. status.succeeded &gt; 0"
                onChange={(e) =>
                  patchRes("successCondition", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Failure condition</span>
              <input
                value={
                  typeof res.failureCondition === "string"
                    ? res.failureCondition
                    : ""
                }
                placeholder="e.g. status.failed &gt; 0"
                onChange={(e) =>
                  patchRes("failureCondition", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={res.setOwnerReference === true}
                onChange={(e) =>
                  patchRes("setOwnerReference", e.target.checked || undefined)
                }
              />
              <span>Set owner reference</span>
            </label>
          </Section>,
        );
      }

      const susp = isRawNode ? rawSuspend(selectedNode.data.raw) : null;
      if (susp) {
        const node = selectedNode;
        const patchDuration = (duration: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.suspend as Record<string, unknown>) };
          if (duration) next.duration = duration;
          else delete next.duration;
          raw.suspend = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-suspend"
            title="Suspend"
            active
            anchorId={navItem("sec-raw-suspend", "Suspend")}
          >
            <p className="foreach-hint">
              This step pauses the workflow. Set a duration to resume on its own, or leave it blank to wait until someone resumes it.
            </p>
            <label className="settings-field">
              <span>Duration</span>
              <input
                value={typeof susp.duration === "string" ? susp.duration : ""}
                placeholder="e.g. 20 or 1m or 2h"
                onChange={(e) => patchDuration(e.target.value)}
              />
            </label>
          </Section>,
        );
      }

      const http = isRawNode ? rawHttp(selectedNode.data.raw) : null;
      if (http) {
        const node = selectedNode;
        const patchHttp = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.http as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.http = next;
          onNodeRawChange(node.id, raw);
        };
        // http.headers is a [{name, value}] list; present it as a simple map.
        const headerRows: Record<string, string> = {};
        if (Array.isArray(http.headers)) {
          for (const h of http.headers) {
            const o = (h ?? {}) as Record<string, unknown>;
            if (typeof o.name === "string" && typeof o.value === "string")
              headerRows[o.name] = o.value;
          }
        }
        const mergeHeaders = (m: Record<string, string> | undefined) => {
          const entries = Object.entries(m ?? {}).map(([name, value]) => ({
            name,
            value,
          }));
          return entries.length ? entries : undefined;
        };
        nodeSections.push(
          <Section
            key="raw-http"
            title="HTTP"
            active
            anchorId={navItem("sec-raw-http", "HTTP")}
          >
            <p className="foreach-hint">
              This step makes an HTTP request. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Method</span>
              <select
                value={typeof http.method === "string" ? http.method : ""}
                onChange={(e) => patchHttp("method", e.target.value || undefined)}
              >
                <option value="">(default: GET)</option>
                <option value="GET">GET</option>
                <option value="POST">POST</option>
                <option value="PUT">PUT</option>
                <option value="PATCH">PATCH</option>
                <option value="DELETE">DELETE</option>
              </select>
            </label>
            <label className="settings-field">
              <span>URL</span>
              <input
                value={typeof http.url === "string" ? http.url : ""}
                onChange={(e) => patchHttp("url", e.target.value || undefined)}
              />
            </label>
            <div className="settings-field">
              <span>Headers</span>
              <MapRows
                value={headerRows}
                onChange={(m) => patchHttp("headers", mergeHeaders(m))}
              />
            </div>
            <label className="settings-field">
              <span>Timeout (seconds)</span>
              <input
                type="number"
                min="0"
                value={
                  typeof http.timeoutSeconds === "number"
                    ? http.timeoutSeconds
                    : ""
                }
                placeholder="e.g. 30"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchHttp(
                    "timeoutSeconds",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Success condition</span>
              <input
                value={
                  typeof http.successCondition === "string"
                    ? http.successCondition
                    : ""
                }
                placeholder="e.g. response.statusCode == 200"
                onChange={(e) =>
                  patchHttp("successCondition", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Body</span>
              <CodeEditor
                value={typeof http.body === "string" ? http.body : ""}
                dark={dark}
                onChange={(v) => patchHttp("body", v || undefined)}
              />
            </div>
          </Section>,
        );
      }

      const cset = isRawNode ? rawContainerSet(selectedNode.data.raw) : null;
      if (cset && cset.length > 0) {
        const node = selectedNode;
        const patchImage = (idx: number, image: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const containers = (raw.containerSet as Record<string, unknown>)
            .containers as Record<string, unknown>[];
          if (image) containers[idx].image = image;
          else delete containers[idx].image;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-containerset"
            title="Container set"
            active
            anchorId={navItem("sec-raw-containerset", "Container set")}
          >
            <p className="foreach-hint">
              This step runs several containers in one pod. You can change each image here.
            </p>
            <div className="params-rows">
              {cset.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.name}>
                    {c.name || "(container)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={c.image}
                    placeholder="image"
                    onChange={(e) => patchImage(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const dataExprs = isRawNode
        ? rawDataExpressions(selectedNode.data.raw)
        : null;
      if (dataExprs) {
        const node = selectedNode;
        const patchExprs = (exprs: string[] | undefined) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const data = { ...(raw.data as Record<string, unknown>) };
          if (exprs && exprs.length)
            data.transformation = exprs.map((expression) => ({ expression }));
          else delete data.transformation;
          raw.data = data;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-data"
            title="Data"
            active
            anchorId={navItem("sec-raw-data", "Data")}
          >
            <p className="foreach-hint">
              This step reads data and transforms it. Edit the transformations here, and the source query in the YAML.
            </p>
            <div className="settings-field">
              <span>Transformation</span>
              <StringList
                value={dataExprs}
                placeholder="one expression per row"
                onChange={patchExprs}
              />
            </div>
          </Section>,
        );
      }

      const children = isRawNode ? rawChildren(selectedNode.data.raw) : null;
      if (children && children.items.length > 0) {
        const node = selectedNode;
        // Shared with the drill-in canvas (subflow.ts) so both edit the manifest
        // the same way.
        const patchWhen = (path: number[], when: string) => {
          onNodeRawChange(
            node.id,
            patchChild(node.data.raw, children.kind, path, (child) => {
              if (when) child.when = when;
              else delete child.when;
            }),
          );
        };
        const patchContinueOn = (path: number[], failed: boolean) => {
          onNodeRawChange(
            node.id,
            patchChild(node.data.raw, children.kind, path, (child) => {
              const c = { ...(child.continueOn as Record<string, unknown>) };
              if (failed) c.failed = true;
              else delete c.failed;
              if (Object.keys(c).length) child.continueOn = c;
              else delete child.continueOn;
            }),
          );
        };
        nodeSections.push(
          <Section
            key="raw-children"
            title={children.kind === "steps" ? "Steps" : "Tasks"}
            active
            anchorId={navItem("sec-raw-children", "Steps")}
          >
            <p className="foreach-hint">
              This step runs a sub-workflow, one template per row. Set each row's <code>when</code> condition and whether the workflow carries on if it fails.
            </p>
            {onOpenSubflow && (
              <button
                type="button"
                className="subflow-open"
                onClick={() => onOpenSubflow(selectedNode)}
              >
                Open as canvas →
              </button>
            )}
            <div className="params-rows">
              {children.items.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.template}>
                    {c.name || "(step)"}
                    <span className="raw-child-tmpl"> → {c.template}</span>
                    {c.depends && (
                      <span className="raw-child-dep"> after {c.depends}</span>
                    )}
                  </span>
                  {/* The sibling steps aren't on the canvas, so a reference can't be judged here. */}
                  <ExpressionField
                    kind="when"
                    label={`When ${c.name || "this step"} runs`}
                    check={false}
                    inputClass="raw-child-when"
                    value={c.when}
                    placeholder="when: (always)"
                    onChange={(v) => patchWhen(c.path, v)}
                    {...exprProps}
                  />
                  <label
                    className="raw-child-continue"
                    title="Continue the workflow even if this step fails"
                  >
                    <input
                      type="checkbox"
                      checked={c.continueOnFailed}
                      onChange={(e) =>
                        patchContinueOn(c.path, e.target.checked)
                      }
                    />
                    <span>continue on fail</span>
                  </label>
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const rawKeys = rawUncoveredCount(selectedNode.data.raw);
      const cov = rawCoverage(selectedNode.data.raw);
      // A typed step's hint points at Advanced, so it only shows where Advanced does.
      if (isRawNode || (advancedSchema && selectedType?.podBased)) nodeSections.push(
        <Section
          key="raw"
          title="Advanced (raw)"
          defaultOpen={false}
          anchorId={navItem("sec-raw", "Advanced (raw)")}
          badge={
            isRawNode && cov.total > 0 ? (
              cov.uncovered === 0 ? (
                <span className="insp-raw-badge">· all typed</span>
              ) : (
                <span
                  className="insp-raw-meter"
                  title={`${cov.covered} of ${cov.total} fields have a control here. The other ${cov.uncovered} are YAML only.`}
                >
                  <span className="insp-raw-meter-track">
                    <span
                      className="insp-raw-meter-fill"
                      style={{ width: `${(cov.covered / cov.total) * 100}%` }}
                    />
                  </span>
                  {`${cov.covered}/${cov.total} visual · ${cov.uncovered} raw`}
                </span>
              )
            ) : (
              <span className="insp-raw-badge">{`· ${rawKeys} raw`}</span>
            )
          }
        >
          {isRawNode ? (
            <>
              <p className="foreach-hint">
                This step is an Argo template imported as it was. Edit its YAML below.
              </p>
              <div className="insp-raw-editor">
                <CodeEditor
                  value={rawText}
                  dark={dark}
                  onChange={(text) => {
                    try {
                      onNodeRawChange(selectedNode.id, parseYaml(text));
                    } catch {
                      /* keep the last valid value until the YAML parses */
                    }
                  }}
                />
              </div>
            </>
          ) : (
            <p className="foreach-hint">
              Every field on this step has a control. For anything else, use <code>Pod spec patch</code> under Advanced.
            </p>
          )}
        </Section>,
      );
    }
  }

  // ---- Workflow view (no node selected) ----
  const s = settings;
  const patch = (p: Partial<WorkflowSettings>) =>
    onSettingsChange({ ...s, ...p });
  const patchCron = (p: Partial<CronConfig>) => onCronChange({ ...cron, ...p });

  const wfSettingsActive = Object.values(s).some(
    (v) => v !== undefined && v !== "" && v !== null,
  );

  const workflowSections: ReactNode[] = [];
  if (!selectedNode && subflow && show("inputs", "subflow")) {
    workflowSections.push(
      <Section
        key="subflow-inputs"
        title={`Inputs of ${subflow.name}`}
        active={subflow.inputs.length > 0}
        anchorId={navItem("sec-subflow-inputs", "Subflow inputs")}
      >
        <p className="foreach-hint">
          The step that runs this subflow passes these in. A step in here reads one as{" "}
          <code>{"{{inputs.parameters.<name>}}"}</code>.
        </p>
        {subflow.inputs.length === 0 ? (
          <p className="empty">This subflow takes no inputs.</p>
        ) : (
          <div className="params-rows">
            {subflow.inputs.map((p) => (
              <div className="raw-child-row raw-input-row" key={p.name}>
                <span className="raw-child-name" title={p.description || p.name}>
                  {p.name}
                </span>
                <input
                  className="raw-child-when"
                  aria-label={`Default of ${p.name}`}
                  value={p.value ?? ""}
                  placeholder="no default"
                  readOnly
                />
              </div>
            ))}
          </div>
        )}
      </Section>,
    );
  }
  if (!selectedNode) {
    if (show("output", "kind", "schedule", "cron", "timezone")) {
      workflowSections.push(
        <Section
          key="output"
          title="Output"
          active={kind !== "WorkflowTemplate" || !!cron.schedule}
          anchorId={navItem("sec-output", "Output")}
        >
          <label className="settings-field">
            <span>Output kind</span>
            <select
              value={kind}
              onChange={(e) => onKindChange(e.target.value as WorkflowKind)}
            >
              {KIND_OPTIONS.map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
          </label>
          {kind === "CronWorkflow" && (
            <>
              <label className="settings-field">
                <span>Schedule</span>
                <input
                  value={cron.schedule ?? ""}
                  placeholder="cron expression, e.g. * * * * *"
                  onChange={(e) => patchCron({ schedule: e.target.value })}
                />
              </label>
              <p className="foreach-hint">
                Argo runs this schedule after you click Deploy schedule. Schedules you add in Triggers are separate, and Dagweave runs those itself.
              </p>
              <label className="settings-field">
                <span>Timezone</span>
                <input
                  value={cron.timezone ?? ""}
                  placeholder="e.g. America/Los_Angeles"
                  onChange={(e) => patchCron({ timezone: e.target.value })}
                />
              </label>
              <label className="settings-field">
                <span>Concurrency policy</span>
                <select
                  value={cron.concurrencyPolicy ?? ""}
                  onChange={(e) =>
                    patchCron({ concurrencyPolicy: e.target.value || undefined })
                  }
                >
                  <option value="">Default (Allow: runs may overlap)</option>
                  <option value="Allow">Allow: start even if the last run is going</option>
                  <option value="Forbid">Forbid: skip if the last run is still going</option>
                  <option value="Replace">Replace: cancel the running one, start fresh</option>
                </select>
              </label>
              <label className="settings-field">
                <span>Starting deadline (seconds)</span>
                <input
                  type="number"
                  min={0}
                  value={cron.startingDeadlineSeconds ?? ""}
                  placeholder="skip a run missed by more than this"
                  onChange={(e) =>
                    patchCron({ startingDeadlineSeconds: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Keep successful runs</span>
                <input
                  type="number"
                  min={0}
                  value={cron.successfulJobsHistoryLimit ?? ""}
                  placeholder="history limit"
                  onChange={(e) =>
                    patchCron({ successfulJobsHistoryLimit: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Keep failed runs</span>
                <input
                  type="number"
                  min={0}
                  value={cron.failedJobsHistoryLimit ?? ""}
                  placeholder="history limit"
                  onChange={(e) =>
                    patchCron({ failedJobsHistoryLimit: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Schedule state</span>
                {/* Argo's CronWorkflowSpec.Suspend is a bool with omitempty, so
                    "active" has no manifest spelling of its own: false and absent
                    are the same value. Two options, not three. */}
                <select
                  value={cron.suspend ? "true" : ""}
                  onChange={(e) =>
                    patchCron({
                      suspend: e.target.value === "true" ? true : undefined,
                    })
                  }
                >
                  <option value="">Active: fires on schedule</option>
                  <option value="true">Suspended: paused, no runs</option>
                </select>
              </label>
            </>
          )}
        </Section>,
      );
    }

    if (show("parameters", "param")) {
      workflowSections.push(
        <Section
          key="params"
          title="Parameters"
          active={params.length > 0}
          anchorId={navItem("sec-params", "Parameters")}
        >
          <p className="foreach-hint">
            Reference a parameter anywhere with{" "}
            <code>{"{{workflow.parameters.<name>}}"}</code>.
          </p>
          {params.length === 0 ? (
            <p className="empty">No parameters yet.</p>
          ) : (
            <div className="params-rows">
              {params.map((p, i) => (
                <div className="params-row params-row--param" key={i}>
                  <input
                    className="params-name params-name-wide"
                    value={p.name}
                    placeholder="name"
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, name: e.target.value } : x,
                        ),
                      )
                    }
                  />
                  <input
                    className="params-value"
                    value={p.value ?? ""}
                    disabled={p.value === undefined}
                    placeholder={p.value === undefined ? "required at run time" : "default value"}
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, value: e.target.value } : x,
                        ),
                      )
                    }
                  />
                  <button
                    className="params-remove"
                    title="Remove parameter"
                    aria-label="Remove parameter"
                    onClick={(e) => {
                      // The button unmounts with its row, so focus goes to the row
                      // that takes its place, or to Add parameter after the last.
                      const section = e.currentTarget.closest(".params-rows")?.parentElement;
                      onParamsChange(params.filter((_, idx) => idx !== i));
                      requestAnimationFrame(() => {
                        const next = section?.querySelectorAll<HTMLElement>(".params-row--param .params-name")[i];
                        (next ?? section?.querySelector<HTMLElement>(".insp-add-param"))?.focus();
                      });
                    }}
                  >
                    ×
                  </button>
                  <label className="params-required" title="No default, so every run has to supply this">
                    <input
                      type="checkbox"
                      checked={p.value === undefined}
                      onChange={(e) =>
                        onParamsChange(
                          params.map((x, idx) =>
                            idx === i
                              ? { ...x, value: e.target.checked ? undefined : "" }
                              : x,
                          ),
                        )
                      }
                    />
                    Required
                  </label>
                  <input
                    className="params-desc"
                    value={p.description ?? ""}
                    placeholder="description (optional)"
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, description: e.target.value } : x,
                        ),
                      )
                    }
                  />
</div>
              ))}
            </div>
          )}
          <button
            className="insp-add-param"
            onClick={() =>
              onParamsChange([
                ...params,
                { name: "", value: "", description: "" },
              ])
            }
          >
            Add parameter
          </button>
        </Section>,
      );
    }

    if (show("placement", "namespace", "service account", "image pull")) {
      const secrets = s.imagePullSecrets ?? [];
      const placementSet =
        !!s.namespace || !!s.serviceAccountName || secrets.length > 0;
      workflowSections.push(
        <Section
          key="placement"
          title="Placement"
          active={placementSet}
          defaultOpen={placementSet}
          forceOpen={!!q}
          anchorId={navItem("sec-placement", "Placement")}
        >
          <label className="settings-field">
            <span>Namespace</span>
            <input
              value={s.namespace ?? ""}
              placeholder="e.g. ci"
              onChange={(e) => patch({ namespace: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Service account</span>
            <input
              value={s.serviceAccountName ?? ""}
              placeholder="e.g. argo-runner"
              onChange={(e) => patch({ serviceAccountName: e.target.value })}
            />
          </label>
          <div className="settings-field">
            <span>Image pull secrets</span>
            <div className="params-rows">
              {secrets.map((name, i) => (
                <div className="params-row" key={i}>
                  <input
                    value={name}
                    placeholder="secret name"
                    onChange={(e) =>
                      patch({
                        imagePullSecrets: secrets.map((x, idx) =>
                          idx === i ? e.target.value : x,
                        ),
                      })
                    }
                  />
                  <button
                    className="params-remove"
                    title="Remove secret"
                    onClick={() =>
                      patch({
                        imagePullSecrets: secrets.filter((_, idx) => idx !== i),
                      })
                    }
                  >
                    ×
                  </button>
                </div>
              ))}
              <button
                className="insp-add-param"
                onClick={() => patch({ imagePullSecrets: [...secrets, ""] })}
              >
                + Add secret
              </button>
            </div>
          </div>
        </Section>,
      );
    }

    if (show("pod resources", "resources", "cpu", "memory", "requests", "limits")) {
      const pr = s.podResources;
      const setPodRes = (p: Partial<PodResources>) => {
        const next = { ...(pr ?? {}), ...p };
        patch({
          podResources: Object.values(next).some((v) => v) ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="pod-resources"
          title="Pod resources"
          defaultOpen={false}
          active={!!pr}
          anchorId={navItem("sec-pod-resources", "Pod resources")}
        >
          <p className="foreach-hint">
            One budget for each pod as a whole, shared by the main container and
            anything Argo runs alongside it. A step can override this in its own
            Advanced settings.
          </p>
          <ClusterNote verdict={podResourcesVerdict(cluster)} />
          <label className="settings-field">
            <span>Pod CPU request</span>
            <input
              value={pr?.cpuRequest ?? ""}
              placeholder="e.g. 100m"
              onChange={(e) => setPodRes({ cpuRequest: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod CPU limit</span>
            <input
              value={pr?.cpuLimit ?? ""}
              placeholder="e.g. 1"
              onChange={(e) => setPodRes({ cpuLimit: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod memory request</span>
            <input
              value={pr?.memoryRequest ?? ""}
              placeholder="e.g. 64Mi"
              onChange={(e) => setPodRes({ memoryRequest: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod memory limit</span>
            <input
              value={pr?.memoryLimit ?? ""}
              placeholder="e.g. 512Mi"
              onChange={(e) => setPodRes({ memoryLimit: e.target.value })}
            />
          </label>
        </Section>,
      );
    }

    if (show("resource claims", "claims", "device", "gpu", "accelerator", "dra")) {
      const claims = s.resourceClaims ?? [];
      const setClaims = (next: ResourceClaim[]) =>
        patch({ resourceClaims: next.length ? next : undefined });
      workflowSections.push(
        <Section
          key="resource-claims"
          title="Resource claims"
          defaultOpen={false}
          active={claims.length > 0}
          anchorId={navItem("sec-resource-claims", "Resource claims")}
        >
          <p className="foreach-hint">
            Devices every pod reserves through Kubernetes Dynamic Resource Allocation. Each step picks the ones its container gets under{" "}
            <strong>Advanced → Resources</strong>, and can replace this list
            with its own.
          </p>
          <ClusterNote verdict={resourceClaimsVerdict(cluster)} />
          <OrphanClaimNote names={unusedClaims} subject="workflow" />
          <ResourceClaimRows claims={claims} onChange={setClaims} />
        </Section>,
      );
    }

    if (show("artifacts", "artifact repository", "repository", "gc", "garbage")) {
      const r = s.artifactRepositoryRef;
      const patchRef = (
        p: Partial<NonNullable<WorkflowSettings["artifactRepositoryRef"]>>,
      ) => {
        const next = { ...(r ?? {}), ...p };
        patch({
          artifactRepositoryRef:
            next.configMap || next.key ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="artifacts"
          title="Artifacts"
          active={!!r || !!s.artifactGCStrategy}
          defaultOpen={!!r || !!s.artifactGCStrategy}
          forceOpen={!!q}
          anchorId={navItem("sec-artifacts", "Artifacts")}
        >
          <p className="foreach-hint">
            Point the workflow at a ConfigMap-backed artifact repository config.
          </p>
          <label className="settings-field">
            <span>Repository ConfigMap</span>
            <input
              value={r?.configMap ?? ""}
              placeholder="artifact-repositories"
              onChange={(e) => patchRef({ configMap: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Repository key</span>
            <input
              value={r?.key ?? ""}
              placeholder="e.g. my-key"
              onChange={(e) => patchRef({ key: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Artifact garbage collection</span>
            <select
              value={s.artifactGCStrategy ?? ""}
              onChange={(e) =>
                patch({ artifactGCStrategy: e.target.value || undefined })
              }
            >
              <option value="">Off (keep artifacts, the Argo default)</option>
              <option value="OnWorkflowCompletion">On workflow completion</option>
              <option value="OnWorkflowDeletion">On workflow deletion</option>
              <option value="Never">Never (same as Off, but written into the YAML)</option>
            </select>
          </label>
        </Section>,
      );
    }

    if (show("metrics", "prometheus")) {
      workflowSections.push(
        <Section
          key="metrics"
          title="Metrics"
          defaultOpen={false}
          active={!!s.metrics || !!s.dagMetrics}
          anchorId={navItem("sec-metrics", "Metrics")}
        >
          <p className="foreach-hint">
            Prometheus metrics for the whole workflow, edited as YAML.
          </p>
          <div className="settings-field">
            <span>Workflow metrics</span>
            <CodeEditor
              value={s.metrics ?? ""}
              dark={dark}
              onChange={(v) => patch({ metrics: v || undefined })}
            />
          </div>
          <div className="settings-field">
            <span>DAG metrics</span>
            <CodeEditor
              value={s.dagMetrics ?? ""}
              dark={dark}
              onChange={(v) => patch({ dagMetrics: v || undefined })}
            />
          </div>
        </Section>,
      );
    }

    if (show("metadata", "labels", "annotations")) {
      const pm = s.podMetadata;
      const wm = s.workflowMetadata;
      const setPodMeta = (
        p: Partial<NonNullable<WorkflowSettings["podMetadata"]>>,
      ) => {
        const next = { ...(pm ?? {}), ...p };
        const has = (o?: Record<string, string>) => !!o && Object.keys(o).length > 0;
        patch({
          podMetadata:
            has(next.labels) || has(next.annotations) ? next : undefined,
        });
      };
      const setWfMeta = (
        p: Partial<NonNullable<WorkflowSettings["workflowMetadata"]>>,
      ) => {
        const next = { ...(wm ?? {}), ...p };
        const has = (o?: Record<string, string>) => !!o && Object.keys(o).length > 0;
        patch({
          workflowMetadata:
            has(next.labels) || has(next.annotations) || has(next.labelsFrom)
              ? next
              : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="metadata"
          title="Metadata"
          active={!!pm || !!wm || !!s.labels || !!s.annotations}
          defaultOpen={!!pm || !!wm || !!s.labels || !!s.annotations}
          forceOpen={!!q}
          anchorId={navItem("sec-metadata", "Metadata")}
        >
          <div className="settings-field">
            <span>Manifest labels</span>
            <MapRows
              value={s.labels}
              onChange={(m) =>
                patch({ labels: Object.keys(m).length ? m : undefined })
              }
            />
          </div>
          <div className="settings-field">
            <span>Manifest annotations</span>
            <MapRows
              value={s.annotations}
              onChange={(m) =>
                patch({ annotations: Object.keys(m).length ? m : undefined })
              }
            />
          </div>
          <div className="settings-field">
            <span>Pod labels</span>
            <MapRows value={pm?.labels} onChange={(m) => setPodMeta({ labels: m })} />
          </div>
          <div className="settings-field">
            <span>Pod annotations</span>
            <MapRows
              value={pm?.annotations}
              onChange={(m) => setPodMeta({ annotations: m })}
            />
          </div>
          <div className="settings-field">
            <span>Workflow labels</span>
            <MapRows value={wm?.labels} onChange={(m) => setWfMeta({ labels: m })} />
          </div>
          <div className="settings-field">
            <span>Workflow annotations</span>
            <MapRows
              value={wm?.annotations}
              onChange={(m) => setWfMeta({ annotations: m })}
            />
          </div>
          <div className="settings-field">
            <span>Workflow labels from expression</span>
            <MapRows
              value={wm?.labelsFrom}
              keyPlaceholder="label"
              valPlaceholder="expression"
              onChange={(m) => setWfMeta({ labelsFrom: m })}
            />
          </div>
        </Section>,
      );
    }

    if (show("storage", "volume", "volumes", "pvc", "claim")) {
      const vols = s.volumes ?? [];
      const setVols = (next: Volume[]) =>
        patch({ volumes: next.length ? next : undefined });
      const vcts = s.volumeClaimTemplates ?? [];
      const setVcts = (next: VolumeClaimTemplate[]) =>
        patch({ volumeClaimTemplates: next.length ? next : undefined });
      workflowSections.push(
        <Section
          key="storage"
          title="Storage"
          active={vols.length > 0 || vcts.length > 0}
          defaultOpen={vols.length > 0 || vcts.length > 0}
          forceOpen={!!q}
          anchorId={navItem("sec-storage", "Storage")}
        >
          <p className="foreach-hint">
            Add a volume here, then mount it by name from a step's <strong>Advanced → Storage</strong>.
          </p>
          {vols.length === 0 ? (
            <p className="empty">No volumes yet.</p>
          ) : (
            <div className="params-rows">
              {vols.map((v, i) => {
                const kind = volKind(v.source);
                const patchVol = (nv: Partial<Volume>) =>
                  setVols(vols.map((x, idx) => (idx === i ? { ...x, ...nv } : x)));
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={v.name}
                      placeholder="name"
                      onChange={(e) => patchVol({ name: e.target.value })}
                    />
                    <select
                      value={kind}
                      onChange={(e) =>
                        patchVol({
                          source: buildVolumeSource(
                            e.target.value as Exclude<VolKind, "custom">,
                            "",
                          ),
                        })
                      }
                    >
                      {VOLUME_KINDS.map((k) => (
                        <option key={k.id} value={k.id}>
                          {k.label}
                        </option>
                      ))}
                      {kind === "custom" && (
                        <option value="custom">Custom (imported)</option>
                      )}
                    </select>
                    {kind !== "emptyDir" && kind !== "custom" && (
                      <input
                        className="params-value"
                        value={volRef(v.source, kind)}
                        placeholder={
                          kind === "persistentVolumeClaim" ? "claim name" : "name"
                        }
                        onChange={(e) =>
                          patchVol({ source: buildVolumeSource(kind, e.target.value) })
                        }
                      />
                    )}
                    {kind === "custom" && (
                      <span className="foreach-hint">custom source (preserved)</span>
                    )}
                    <button
                      className="params-remove"
                      title="Remove volume"
                      onClick={() => setVols(vols.filter((_, idx) => idx !== i))}
                    >
                      ×
                    </button>
                  </div>
                );
              })}
            </div>
          )}
          <button
            className="insp-add-param"
            onClick={() =>
              setVols([...vols, { name: "", source: { emptyDir: {} } }])
            }
          >
            Add volume
          </button>

          <p className="foreach-hint insp-substore">
            Each run gets a fresh PVC from these templates, deleted when the workflow ends.
          </p>
          {vcts.length > 0 && (
            <div className="params-rows">
              {vcts.map((v, i) => {
                const patchVct = (spec: Record<string, unknown>) =>
                  setVcts(vcts.map((x, idx) => (idx === i ? { ...x, spec } : x)));
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={v.name}
                      placeholder="name"
                      onChange={(e) =>
                        setVcts(
                          vcts.map((x, idx) =>
                            idx === i ? { ...x, name: e.target.value } : x,
                          ),
                        )
                      }
                    />
                    <input
                      className="params-value"
                      value={pvcSize(v.spec)}
                      placeholder="size, e.g. 1Gi"
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { size: e.target.value }))
                      }
                    />
                    <select
                      value={pvcAccessMode(v.spec)}
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { mode: e.target.value }))
                      }
                    >
                      {PVC_ACCESS_MODES.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                    <input
                      className="params-value"
                      value={pvcClass(v.spec)}
                      placeholder="storage class (optional)"
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { cls: e.target.value }))
                      }
                    />
                    <button
                      className="params-remove"
                      title="Remove PVC template"
                      onClick={() => setVcts(vcts.filter((_, idx) => idx !== i))}
                    >
                      ×
                    </button>
                  </div>
                );
              })}
            </div>
          )}
          <button
            className="insp-add-param"
            onClick={() =>
              setVcts([
                ...vcts,
                { name: "", spec: buildPvcSpec(undefined, { size: "1Gi" }) },
              ])
            }
          >
            Add PVC template
          </button>
        </Section>,
      );
    }

    if (
      show(
        "concurrency",
        "parallelism",
        "semaphore",
        "mutex",
        "fail fast",
        "target",
        "synchronization",
        "priority",
      )
    ) {
      const concurrencySet =
        s.parallelism !== undefined ||
        s.dagParallelism !== undefined ||
        s.dagFailFast !== undefined ||
        s.dagSchedulingFailFast !== undefined ||
        !!s.dagTarget ||
        s.priority !== undefined ||
        !!s.semaphore ||
        !!s.mutex ||
        !!s.synchronization;
      workflowSections.push(
        <Section
          key="concurrency"
          title="Concurrency"
          active={concurrencySet}
          defaultOpen={concurrencySet}
          forceOpen={!!q}
          anchorId={navItem("sec-concurrency", "Concurrency")}
        >
          <label className="settings-field">
            <span>Parallelism (pods)</span>
            <input
              type="number"
              min={1}
              value={s.parallelism ?? ""}
              placeholder="max parallel pods"
              onChange={(e) => patch({ parallelism: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Max concurrent steps</span>
            <input
              type="number"
              min={1}
              value={s.dagParallelism ?? ""}
              placeholder="this workflow's DAG"
              onChange={(e) => patch({ dagParallelism: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Fail fast (DAG scheduling)</span>
            <select
              value={
                s.dagSchedulingFailFast === undefined
                  ? ""
                  : s.dagSchedulingFailFast
                    ? "true"
                    : "false"
              }
              onChange={(e) =>
                patch({
                  dagSchedulingFailFast:
                    e.target.value === ""
                      ? undefined
                      : e.target.value === "true",
                })
              }
            >
              <option value="">Default (stop scheduling on first failure)</option>
              <option value="true">On: stop scheduling on first failure</option>
              <option value="false">Off: run every branch to the end</option>
            </select>
          </label>
          <label className="settings-field">
            <span>Fail fast (expanded children)</span>
            <select
              value={
                s.dagFailFast === undefined ? "" : s.dagFailFast ? "true" : "false"
              }
              onChange={(e) =>
                patch({
                  dagFailFast:
                    e.target.value === ""
                      ? undefined
                      : e.target.value === "true",
                })
              }
            >
              <option value="">Default (off)</option>
              <option value="true">On: fail once a child has failed</option>
              <option value="false">Off</option>
            </select>
          </label>
          <label className="settings-field">
            <span>Target steps</span>
            <input
              value={s.dagTarget ?? ""}
              placeholder="only run up to these steps"
              onChange={(e) => patch({ dagTarget: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Workflow priority</span>
            <input
              type="number"
              value={s.priority ?? ""}
              placeholder="higher runs first"
              onChange={(e) => patch({ priority: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Semaphore</span>
            <span className="settings-pair">
              <input
                value={s.semaphore?.configMap ?? ""}
                placeholder="configMap name"
                onChange={(e) =>
                  patch({
                    semaphore: {
                      configMap: e.target.value,
                      key: s.semaphore?.key ?? "",
                    },
                  })
                }
              />
              <input
                value={s.semaphore?.key ?? ""}
                placeholder="key"
                onChange={(e) =>
                  patch({
                    semaphore: {
                      configMap: s.semaphore?.configMap ?? "",
                      key: e.target.value,
                    },
                  })
                }
              />
            </span>
          </label>
          <label className="settings-field">
            <span>Mutex</span>
            <input
              value={s.mutex?.name ?? ""}
              placeholder="lock name"
              onChange={(e) => patch({ mutex: { name: e.target.value } })}
            />
          </label>
          <div className="settings-field">
            <span>Synchronization (advanced, YAML)</span>
            <p className="foreach-hint">
              For any other kind of lock, such as a database-backed one.
            </p>
            <CodeEditor
              value={s.synchronization ?? ""}
              dark={dark}
              onChange={(v) => patch({ synchronization: v || undefined })}
            />
          </div>
        </Section>,
      );
    }

    if (
      show("lifecycle", "ttl", "timeout", "gc", "pod gc", "garbage", "exit")
    ) {
      const pg = s.podGC;
      const patchPodGC = (
        p: Partial<NonNullable<WorkflowSettings["podGC"]>>,
      ) => {
        const next = { ...(pg ?? {}), ...p };
        const empty =
          !next.strategy &&
          !next.deleteDelay &&
          !(next.labelSelector && Object.keys(next.labelSelector).length);
        patch({ podGC: empty ? undefined : next });
      };
      const lifecycleSet =
        s.ttlSecondsAfterCompletion !== undefined ||
        s.ttlSecondsAfterSuccess !== undefined ||
        s.ttlSecondsAfterFailure !== undefined ||
        s.activeDeadlineSeconds !== undefined ||
        !!pg ||
        !!s.onExit ||
        (s.hooks?.length ?? 0) > 0;
      workflowSections.push(
        <Section
          key="lifecycle"
          title="Lifecycle"
          active={lifecycleSet}
          defaultOpen={lifecycleSet}
          forceOpen={!!q}
          anchorId={navItem("sec-lifecycle", "Lifecycle")}
        >
          <label className="settings-field">
            <span>Exit handler template</span>
            <TemplatePick
              label="Exit handler template"
              value={s.onExit}
              names={templateNames}
              onChange={(v) => patch({ onExit: v })}
            />
          </label>
          <TemplateBody name={s.onExit} names={templateNames} body={lifecycleYaml.onExit} />
          {templateNames?.length === 0 && (
            <p className="foreach-hint">
              This workflow has no other templates to pick from.
            </p>
          )}
          <div className="settings-field">
            <span>Lifecycle hooks</span>
            <div className="params-rows">
              {(s.hooks ?? []).map((h, i) => {
                const hooks = s.hooks ?? [];
                const patchHook = (nh: Partial<(typeof hooks)[number]>) =>
                  patch({
                    hooks: hooks.map((x, idx) =>
                      idx === i ? { ...x, ...nh } : x,
                    ),
                  });
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={h.event}
                      placeholder="event (e.g. exit)"
                      onChange={(e) => patchHook({ event: e.target.value })}
                    />
                    <TemplatePick
                      label={`Template for the ${h.event || "new"} hook`}
                      value={h.template}
                      names={templateNames}
                      onChange={(v) => patchHook({ template: v })}
                    />
                    <input
                      value={h.expression ?? ""}
                      placeholder="expression (optional)"
                      onChange={(e) =>
                        patchHook({ expression: e.target.value || undefined })
                      }
                    />
                    <button
                      className="params-remove"
                      title="Remove hook"
                      onClick={() =>
                        patch({ hooks: hooks.filter((_, idx) => idx !== i) })
                      }
                    >
                      ×
                    </button>
                    <TemplateBody
                      name={h.template}
                      names={templateNames}
                      body={lifecycleYaml[`hook:${h.event}`]}
                    />
                  </div>
                );
              })}
              <button
                className="insp-add-param"
                onClick={() =>
                  patch({ hooks: [...(s.hooks ?? []), { event: "" }] })
                }
              >
                + Add hook
              </button>
            </div>
          </div>
          <label className="settings-field">
            <span>TTL after completion</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterCompletion ?? ""}
              placeholder="seconds"
              onChange={(e) =>
                patch({ ttlSecondsAfterCompletion: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>TTL after success</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterSuccess ?? ""}
              placeholder="seconds (overrides the above)"
              onChange={(e) =>
                patch({ ttlSecondsAfterSuccess: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>TTL after failure</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterFailure ?? ""}
              placeholder="seconds (overrides the above)"
              onChange={(e) =>
                patch({ ttlSecondsAfterFailure: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>Workflow timeout</span>
            <input
              type="number"
              min={0}
              value={s.activeDeadlineSeconds ?? ""}
              placeholder="seconds"
              onChange={(e) =>
                patch({ activeDeadlineSeconds: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>Pod garbage collection</span>
            <select
              value={pg?.strategy ?? ""}
              onChange={(e) =>
                patchPodGC({ strategy: e.target.value || undefined })
              }
            >
              <option value="">Off (keep pods)</option>
              <option value="OnPodCompletion">On pod completion</option>
              <option value="OnPodSuccess">On pod success</option>
              <option value="OnWorkflowCompletion">On workflow completion</option>
              <option value="OnWorkflowSuccess">On workflow success</option>
            </select>
          </label>
          {pg?.strategy && (
            <>
              <div className="settings-field">
                <span>GC label selector</span>
                <MapRows
                  value={pg.labelSelector}
                  onChange={(m) => patchPodGC({ labelSelector: m })}
                />
              </div>
              <label className="settings-field">
                <span>GC delete delay</span>
                <input
                  value={pg.deleteDelay ?? ""}
                  placeholder="e.g. 30s"
                  onChange={(e) =>
                    patchPodGC({ deleteDelay: e.target.value || undefined })
                  }
                />
              </label>
            </>
          )}
        </Section>,
      );
    }

    // Advanced: less-common pod-level workflow knobs: DNS, disruption budget,
    // and the pod spec patch escape hatch for fields without their own control.
    if (
      show("advanced", "raw", "pod spec patch", "dns", "disruption", "pdb")
    ) {
      const dns = s.dnsConfig;
      const pdb = s.podDisruptionBudget;
      const setDns = (p: Partial<NonNullable<WorkflowSettings["dnsConfig"]>>) => {
        const next = { ...(dns ?? {}), ...p };
        const empty =
          !next.nameservers?.length &&
          !next.searches?.length &&
          !(next.options && Object.keys(next.options).length);
        patch({ dnsConfig: empty ? undefined : next });
      };
      const setPdb = (
        p: Partial<NonNullable<WorkflowSettings["podDisruptionBudget"]>>,
      ) => {
        const next = { ...(pdb ?? {}), ...p };
        patch({
          podDisruptionBudget:
            next.minAvailable || next.maxUnavailable ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="wf-raw"
          title="Advanced"
          defaultOpen={!!s.workflowTemplateRef}
          active={
            !!s.podSpecPatch ||
            !!dns ||
            !!pdb ||
            !!s.templateDefaults ||
            !!s.workflowTemplateRef
          }
          anchorId={navItem("sec-wf-raw", "Advanced")}
        >
          <label className="settings-field">
            <span>Run WorkflowTemplate (ref)</span>
            <input
              value={s.workflowTemplateRef?.name ?? ""}
              placeholder="WorkflowTemplate name"
              onChange={(e) =>
                patch({
                  workflowTemplateRef: e.target.value
                    ? {
                        name: e.target.value,
                        clusterScope: s.workflowTemplateRef?.clusterScope,
                      }
                    : undefined,
                })
              }
            />
          </label>
          {s.workflowTemplateRef?.name && (
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={s.workflowTemplateRef?.clusterScope ?? false}
                onChange={(e) =>
                  patch({
                    workflowTemplateRef: {
                      name: s.workflowTemplateRef?.name ?? "",
                      clusterScope: e.target.checked,
                    },
                  })
                }
              />
              <span>Cluster-scoped (ClusterWorkflowTemplate)</span>
            </label>
          )}
          <div className="settings-field">
            <span>DNS nameservers</span>
            <StringList
              value={dns?.nameservers}
              placeholder="e.g. 1.2.3.4"
              onChange={(v) => setDns({ nameservers: v })}
            />
          </div>
          <div className="settings-field">
            <span>DNS search domains</span>
            <StringList
              value={dns?.searches}
              placeholder="e.g. svc.cluster.local"
              onChange={(v) => setDns({ searches: v })}
            />
          </div>
          <div className="settings-field">
            <span>DNS resolver options</span>
            <MapRows
              value={dns?.options}
              keyPlaceholder="option"
              valPlaceholder="value"
              onChange={(m) => setDns({ options: m })}
            />
          </div>
          <label className="settings-field">
            <span>Disruption budget: min available</span>
            <input
              value={pdb?.minAvailable ?? ""}
              placeholder="count or %"
              onChange={(e) =>
                setPdb({ minAvailable: e.target.value || undefined })
              }
            />
          </label>
          <label className="settings-field">
            <span>Disruption budget: max unavailable</span>
            <input
              value={pdb?.maxUnavailable ?? ""}
              placeholder="count or %"
              onChange={(e) =>
                setPdb({ maxUnavailable: e.target.value || undefined })
              }
            />
          </label>
          <div className="settings-field">
            <span>Template defaults (YAML)</span>
            <p className="foreach-hint">
              Default values merged into every template (e.g. a shared timeout or
              retry strategy).
            </p>
            <CodeEditor
              value={s.templateDefaults ?? ""}
              dark={dark}
              onChange={(v) => patch({ templateDefaults: v || undefined })}
            />
          </div>
          <div className="settings-field">
            <span>Pod spec patch (YAML)</span>
            <p className="foreach-hint">
              A strategic-merge patch applied to every pod. Use it for pod fields with no control here.
            </p>
            <CodeEditor
              value={s.podSpecPatch ?? ""}
              dark={dark}
              onChange={(v) => patch({ podSpecPatch: v || undefined })}
            />
          </div>
        </Section>,
      );
    }
    void wfSettingsActive;
  }

  const configBody = selectedNode ? nodeSections : workflowSections;
  const nav = navRef.current;

  const style = maximized ? undefined : { width };

  return (
    <ReadOnlyContext.Provider value={readOnly}>
    <aside
      className={`inspector${maximized ? " maximized" : ""}`}
      style={style}
      ref={panelRef}
      tabIndex={-1}
    >
      {!maximized && (
        <div
          className="insp-resize"
          onMouseDown={onResizeStart}
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize inspector"
        />
      )}

      <div className="insp-head">
        <div className="tabs">
          <button
            className={tab === "config" ? "active" : ""}
            onClick={() => setTab("config")}
          >
            {selectedNode ? "Config" : "Workflow"}
          </button>
          <button
            className={tab === "info" ? "active" : ""}
            onClick={() => setTab("info")}
          >
            Info
          </button>
          <button
            className={tab === "yaml" ? "active" : ""}
            onClick={() => setTab("yaml")}
          >
            YAML
          </button>
        </div>
        <button
          className="insp-maximize"
          onClick={() => setMaximized((m) => !m)}
          title={maximized ? "Restore" : "Maximize"}
          aria-label={maximized ? "Restore inspector" : "Maximize inspector"}
        >
          {maximized ? "⤡" : "⤢"}
        </button>
      </div>

      {tab === "config" && (
        <div className="insp-search">
          <input
            value={filter}
            placeholder="Search fields…"
            onChange={(e) => setFilter(e.target.value)}
          />
        </div>
      )}

      <div className={`insp-content${maximized ? " twopane" : ""}`}>
        {tab === "config" && maximized && nav.length > 0 && (
          <nav className="insp-nav">
            {nav.map((n) => (
              <button key={n.id} type="button" onClick={() => scrollTo(n.id)}>
                {n.title}
              </button>
            ))}
          </nav>
        )}

        <div
          className={`tab-body${tab === "yaml" ? " tab-body-yaml" : ""}`}
          ref={bodyRef}
        >
          {tab === "config" && (
            <div className="config-form insp-config">
              {selectedNode ? (
                <h3>{selectedNode.data.label}</h3>
              ) : (
                <>
                  <h3>Workflow</h3>
                  <p className="foreach-hint">
                    Settings for the whole workflow. Anything you leave blank stays out of the YAML.
                  </p>
                </>
              )}
              {readOnly ? (
                // One disabled fieldset switches off every control inside it.
                <fieldset disabled className="insp-readonly">
                  {configBody}
                </fieldset>
              ) : (
                configBody
              )}
            </div>
          )}

          {tab === "info" &&
            (selectedNode && selectedType ? (
              <div className="node-info">
                <div className="node-info-head">
                  <h3>{selectedType.label}</h3>
                </div>
                {selectedType.description && (
                  <p className="node-info-desc">{selectedType.description}</p>
                )}
                {wftVersion && (
                  <div className="node-info-version" data-testid="wft-version">
                    <span className="node-info-label">WorkflowTemplate version</span>
                    <span className="node-info-value">
                      v{wftVersion.current}
                      {wftVersion.latest ? ` · v${wftVersion.latest} is the latest` : " · the latest"}
                    </span>
                    {wftVersion.latest && wftVersion.onUse && (
                      <button className="node-info-use" onClick={wftVersion.onUse}>
                        Use v{wftVersion.latest}
                      </button>
                    )}
                    {wftVersion.latest && (
                      <p className="node-info-hint">
                        This step keeps calling v{wftVersion.current} until you move it.
                      </p>
                    )}
                  </div>
                )}
                {nodeTypeVersion && (
                  <div className="node-info-version">
                    <span className="node-info-label">Step type version</span>
                    <span className="node-info-value">v{nodeTypeVersion}</span>
                    <p className="node-info-hint">
                      {pinnedVersion
                        ? `This step is pinned to v${pinnedVersion} of this step type.`
                        : "This is the only version of this step type."}
                    </p>
                  </div>
                )}
                {templateVersions.length > 0 && (
                  <div className="node-info-published">
                    <span className="node-info-label">
                      Published WorkflowTemplate versions
                    </span>
                    <span className="node-info-value">
                      {templateVersions.map((v) => `v${v}`).join(", ")}
                    </span>
                    <p className="node-info-hint">
                      WorkflowTemplates your registry has published from this step type, newest last. A step can't be pinned to one of these.
                    </p>
                  </div>
                )}
                {selectedType.changelog && (
                  <>
                    <h4 className="node-info-sub">Changelog</h4>
                    <Changelog text={selectedType.changelog} />
                  </>
                )}
              </div>
            ) : selectedNode ? (
              <UntypedInfo node={selectedNode} />
            ) : (
              <p className="empty">Select a step to see its details.</p>
            ))}

          {tab === "yaml" &&
            (() => {
              // The ref step stands for the whole workflow, so it shows the whole YAML.
              const scoped = !!selectedNode && !isWftRefNode;
              const shownYaml = scoped ? nodeYaml : yaml;
              const shownError = scoped ? nodeYamlError : yamlError;
              const busy = compiling && !scoped;
              // A recompile dims the manifest already on screen and does not tear the editor down; only a first compile, with nothing to keep, gets the placeholder.
              const placeholder = busy && !shownYaml && !shownError;
              return (
                <div
                  className={`yaml-preview${busy ? " is-compiling" : ""}`}
                  aria-busy={busy}
                >
                  {scoped && (
                    <p className="yaml-scope-note">
                      Showing YAML for the selected step. Deselect to see the
                      whole workflow.
                    </p>
                  )}
                  {shownYaml && !shownError && (
                    <div className="yaml-actions">
                      <button onClick={() => copyYaml(shownYaml)}>
                        {copied ? "Copied" : "Copy"}
                      </button>
                      <button
                        onClick={() =>
                          downloadYaml(
                            shownYaml,
                            yamlFilename(
                              selectedNode
                                ? `${name} ${stepDisplayName(selectedNode.id, selectedNode.data, "step")}`
                                : name,
                            ),
                          )
                        }
                      >
                        {scoped ? "Download step YAML" : "Download"}
                      </button>
                    </div>
                  )}
                  {compileBusy && <p className="yaml-notice">{compileBusy}</p>}
                  {placeholder && <p className="empty">Compiling…</p>}
                  {shownError && <pre className="yaml-error">{shownError}</pre>}
                  {!shownError && !placeholder && (
                    <CodeEditor
                      value={shownYaml || "# empty workflow"}
                      readOnly
                      dark={dark}
                    />
                  )}
                </div>
              );
            })()}
        </div>
      </div>
    </aside>
    </ReadOnlyContext.Provider>
  );
}
