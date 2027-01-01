"use client";

import type { RJSFSchema, UiSchema } from "@rjsf/utils";
import { type RFNode } from "../graph";
import type {
  AvailableOutput,
  CronConfig,
  ExpressionScope,
  NodeAdvanced,
  NodeLoop,
  NodeType,
  WorkflowKind,
  WorkflowParam,
  WorkflowSettings,
} from "../types";
import { type ClusterReport } from "../clusterCapability";
import { CodeEditorWidget } from "../CodeEditorWidget";
import { rjsfTemplates } from "../rjsfTemplateSet";
import { KeyValueField } from "../KeyValueField";
import { ExpressionTextWidget } from "../ExpressionTextWidget";
import type { PastRun } from "../pastRunValues";
import { makeSectionTemplate, type SectionSpec } from "../sectionTemplate";

export type Tab = "step" | "workflow";
export type LoopType = "none" | "withParam" | "withItems" | "withSequence";

export type Props = {
  // Told when the panel is maximised, because the canvas pane under it is then not on screen.
  onMaximizedChange?: (maximized: boolean) => void;
  // The saved workflow on the canvas, and the way into one of its runs, for "Last run of this step".
  workflowId?: string;
  onOpenRun?: (runId: string, step: string) => void;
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
  // Absent for a step that can't be copied.
  onDuplicate?: () => void;
  // Bumped by the gear menu's "Workflow settings" to pull the panel back to it.
  revealSettings: number;
  // Deselects the step so the panel shows workflow settings.
  onOpenWorkflowSettings?: () => void;
  // Opens the alerts pane. Unset without sign-in, where there is no pane and no alert is sent.
  onOpenNotifications?: () => void;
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

export const widgets = { code: CodeEditorWidget };
export const configWidgets = { ...widgets, TextWidget: ExpressionTextWidget };
export const fields = { keyvalue: KeyValueField };
export const sectionTemplate = makeSectionTemplate();
export const templates = { ...rjsfTemplates, ObjectFieldTemplate: sectionTemplate };

// The NodeAdvanced form schema is served from the IR JSON Schema (see the
// advancedSchema prop) so it cannot drift from server validation. Only the
// UI-layer metadata below (sectioning, widget bindings) lives here.

// Group the Advanced knobs into named sections.
export const ADVANCED_SECTIONS: SectionSpec[] = [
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

export const ADVANCED_UI: UiSchema = {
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

export const KIND_OPTIONS: WorkflowKind[] = [
  "WorkflowTemplate",
  "ClusterWorkflowTemplate",
  "Workflow",
  "CronWorkflow",
];

export const WIDTH_KEY = "dagweave:inspector:width:v1";
export const COLLAPSED_KEY = "dagweave:inspector:collapsed:v1";
export const MIN_WIDTH = 280;
export const MAX_WIDTH = 720;

// Where Argo keeps a workflow's description.
export const DESCRIPTION_ANNOTATION = "workflows.argoproj.io/description";
