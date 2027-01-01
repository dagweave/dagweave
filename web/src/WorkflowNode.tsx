"use client";

import { memo } from "react";
import {
  Handle,
  Position,
  useReactFlow,
  useEdgesStore,
  type NodeProps,
} from "@xyflow/react";
import type { WorkflowNodeData } from "./types";
import { CONTROL_HANDLE } from "./types";
import {
  CATALOG_REF_TYPE,
  handleId,
  stepDisplayName,
  subflowShellName,
  subflowStepCount,
  SUBFLOW_TYPE,
  WORKFLOW_TEMPLATE_REF_TYPE,
  wftRefOf,
  type RFNode,
} from "./graph";
import { NodeIcon, nodeCategory } from "./nodeIcons";
import { useCanvasActions } from "./canvasActions";
import { REFERENCE_EDGE_TYPE } from "./referenceEdges";
import { useNodeRunOverlay, useRunBlock } from "./runOverlay";

const REPO_IN = "Repository files, optional. Connect a checkout step here.";
const REPO_OUT = "Repository files, optional. Connect a step that needs them.";

// A raw passthrough node carries a verbatim Argo template. Pull a readable
// identity from it (its name, and which template kind it is) so the canvas
// shows something meaningful instead of a generic "raw-template" box.
function rawIdentity(raw: unknown): { title?: string; kind?: string } {
  if (!raw || typeof raw !== "object") return {};
  const t = raw as Record<string, unknown>;
  const title = typeof t.name === "string" ? t.name : undefined;
  const kinds = [
    "steps",
    "dag",
    "container",
    "script",
    "resource",
    "suspend",
    "http",
    "containerSet",
    "data",
  ];
  const kind = kinds.find((k) => k in t);
  return { title, kind };
}

// A node's loop, summarized for the "for each …" badge on the card. Reads the
// three mutually-exclusive Argo loop shapes a node can carry (withParam /
// withItems / withSequence) into one short, plain-language detail so a fan-out
// step reads at a glance without opening it. CSS truncates a long detail; the
// full value rides in the badge tooltip.
function loopBadge(d: WorkflowNodeData): { detail: string; title: string } | null {
  if (d.forEach?.items) {
    return {
      detail: d.forEach.items,
      title: `Runs once per item in ${d.forEach.items}`,
    };
  }
  const items = (d.withItems ?? []).map((s) => s.trim()).filter(Boolean);
  if (items.length > 0) {
    return {
      detail: `${items.length} item${items.length === 1 ? "" : "s"}`,
      title: `Runs once per item: ${items.join(", ")}`,
    };
  }
  if (d.withSequence) {
    const s = d.withSequence;
    const detail = s.count
      ? `${s.count} times`
      : s.start || s.end
        ? `${s.start ?? "1"} to ${s.end ?? "?"}`
        : "a sequence";
    return { detail, title: "Runs once per number in the sequence" };
  }
  return null;
}

function WorkflowNodeCard({ id, data, selected }: NodeProps<RFNode>) {
  const d = data as WorkflowNodeData;
  const { inputs, outputs } = d.ports;
  const { deleteElements } = useReactFlow();
  // The end of a branch keeps its + on show, as the trigger does. A drawn reference line is not a link.
  const isEnd = useEdgesStore((s) => !s.edges.some((e) => e.source === id && e.type !== REFERENCE_EDGE_TYPE));
  const { onAddStep, onEnterSubflow, onOpenWorkflowTemplate, isWorkflowTemplateOpen, readOnly } =
    useCanvasActions();
  const hasPorts = inputs.length > 0 || outputs.length > 0;
  const raw = d.raw !== undefined ? rawIdentity(d.raw) : null;
  // A subflow node stands in for a nested DAG/Steps template. Render it as a
  // group/container card: its name, an "N steps inside" hint, and an Open
  // affordance that drills into its editable inner graph.
  const isSubflow = d.typeId === SUBFLOW_TYPE;
  const shellName = isSubflow ? subflowShellName(d.config) : "";
  const stepCount = isSubflow ? subflowStepCount(d.config) : 0;
  // A workflow-template-ref node stands in for a whole workflow that just invokes an
  // external WorkflowTemplate. Render it read-only: what it references, whether it is
  // cluster-scoped, its entrypoint and how many arguments it passes.
  const isWftRef = d.typeId === WORKFLOW_TEMPLATE_REF_TYPE;
  const wftRef = isWftRef
    ? (d.config as {
        clusterScope?: boolean;
        entrypoint?: string;
        parameters?: { name: string }[];
      })
    : null;
  const calls = onOpenWorkflowTemplate ? wftRefOf(d) : null;
  const ref = d.typeId === CATALOG_REF_TYPE ? wftRefOf(d) : null;
  const calledVersion = ref && !ref.itemId ? /-v(\d+)$/.exec(ref.name)?.[1] : undefined;
  // A decompiled/imported node carries its step/template name as its id (typed
  // nodes get no separate name), so fall back to a semantic id before the generic
  // type label; that turns "Imported container" into "hello-world". A freshly
  // dropped node has a synthetic genId id and keeps its type label.
  const templateName = isSubflow ? shellName : raw?.title;
  const title = stepDisplayName(id, d, "");
  const tmplPrefix = templateName && templateName !== title ? `${templateName} · ` : "";
  const subtitle = isSubflow
    ? `${tmplPrefix}subflow`
    : isWftRef
      ? wftRef?.clusterScope
        ? "ClusterWorkflowTemplate" : "WorkflowTemplate"
      : calledVersion
        ? `WorkflowTemplate v${calledVersion}`
        : raw
          ? raw.kind
            ? `${tmplPrefix || "raw · "}${raw.kind}`
            : "raw-template"
          : d.typeId;
  const cat = isSubflow ? "subflow" : nodeCategory(d.typeId, raw?.kind);
  const loop = loopBadge(d);

  // While a run streams, this node is tinted by its live phase and, if it failed,
  // pulled into focus. A node the run hasn't reached yet reads as "waiting".
  const { active, state: runState, focused, waiting } = useNodeRunOverlay(id);
  // A blocked run attempt named this node (a required field is empty). Shown only
  // pre-run: while a run streams the overlay above owns the card.
  const runBlock = useRunBlock();
  const blocked = active ? undefined : runBlock[id];

  return (
    <div
      className={`wf-node${selected ? " selected" : ""}${focused ? " wf-node-focus" : ""}${
        waiting ? " wf-node-waiting" : ""
      }${blocked ? " wf-node-blocked" : ""}${isSubflow ? " wf-node-subflow" : ""}${isEnd ? " wf-node-end" : ""}`}
      data-cat={cat}
      data-run-phase={runState?.phase}
    >
      {!readOnly && <button
        className="wf-node-delete"
        title="Delete step"
        onClick={(e) => {
          e.stopPropagation();
          void deleteElements({ nodes: [{ id }] });
        }}
      >
        ×
      </button>}

      {/* run-after control: an ordering tab on TOP (in) and BOTTOM (out). The
          compiler drops a workflow-template-ref card, so nothing can run after it. */}
      {!isWftRef && (
        <Handle
          isConnectable={!readOnly}
          type="target"
          position={Position.Top}
          id={handleId("in", CONTROL_HANDLE)}
          className="handle control control-in"
          title="Runs after the step connected here"
        />
      )}

      <div className="wf-node-head">
        <span className="wf-node-icon" aria-hidden="true">
          <NodeIcon typeId={d.typeId} />
        </span>
        <div className="wf-node-headtext">
          <div className="wf-node-title" title={title}>
            <span className="wf-node-name">{title}</span>
          </div>
          <div className="wf-node-type">
            {subtitle}
            {d.nodeVersion && (
              <span
                className="wf-node-version"
                title={`Pinned to step type version ${d.nodeVersion}`}
              >
                v{d.nodeVersion}
              </span>
            )}
          </div>
        </div>
      </div>

      {blocked && (
        <div className="wf-node-error" role="alert">
          <span className="wf-node-error-mark" aria-hidden="true">
            ✗
          </span>
          <span className="wf-node-error-msg">{blocked}</span>
        </div>
      )}

      {isSubflow && (
        <div className="wf-node-sub">
          <span className="wf-node-sub-count">
            {stepCount} step{stepCount === 1 ? "" : "s"} inside
          </span>
          <button
            className="wf-node-sub-open"
            title="Open this subflow to edit its inner steps"
            onClick={(e) => {
              e.stopPropagation();
              onEnterSubflow?.(id);
            }}
          >
            Open
          </button>
        </div>
      )}

      {calls && (
        <div className="wf-node-calls">
          {isWorkflowTemplateOpen?.(calls.name) ? (
            <span>Calls {calls.name}, which is already open</span>
          ) : (
            <>
              <span>Calls a WorkflowTemplate</span>
              <button
                className="wf-node-calls-open"
                title={`See the steps inside ${calls.name}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenWorkflowTemplate?.(id);
                }}
              >
                See its steps
              </button>
            </>
          )}
        </div>
      )}

      {isWftRef && wftRef && (
        <div className="wf-node-wftref">
          <div className="wf-node-wftref-row">
            <span className="wf-node-flag-key">references</span>
            <span className="wf-node-flag-val" title={title}>
              {title}
            </span>
          </div>
          {wftRef.entrypoint && (
            <div className="wf-node-wftref-row">
              <span className="wf-node-flag-key">entrypoint</span>
              <span className="wf-node-flag-val">{wftRef.entrypoint}</span>
            </div>
          )}
          {wftRef.parameters && wftRef.parameters.length > 0 && (
            <div className="wf-node-wftref-row">
              <span className="wf-node-flag-key">arguments</span>
              <span
                className="wf-node-flag-val"
                title={wftRef.parameters.map((p) => p.name).join(", ")}
              >
                {wftRef.parameters.map((p) => p.name).join(", ")}
              </span>
            </div>
          )}
        </div>
      )}

      {(d.when || loop) && (
        <div className="wf-node-flags">
          {d.when && (
            <div className="wf-node-when" title={`Only runs when: ${d.when}`}>
              <span className="wf-node-flag-key">only when</span>
              <span className="wf-node-flag-val">{d.when}</span>
            </div>
          )}
          {loop && (
            <div className="wf-node-loop" title={loop.title}>
              <span className="wf-node-loop-glyph" aria-hidden="true">
                ⟳
              </span>
              <span className="wf-node-flag-key">for each</span>
              <span className="wf-node-flag-val">{loop.detail}</span>
            </div>
          )}
        </div>
      )}

      {runState && (
        <div className={`wf-node-run phase-${runState.phase}`}>
          <span className="wf-node-run-dot" aria-hidden="true" />
          <span className="wf-node-run-phase">{runState.phase}</span>
          {runState.duration && (
            <span className="wf-node-run-dur">{runState.duration}</span>
          )}
          {runState.message && (
            <span className="wf-node-run-msg" title={runState.message}>
              {runState.message}
            </span>
          )}
        </div>
      )}

      {hasPorts && (
        <div className="wf-node-ports">
          <div className="wf-ports-col in">
            {inputs.map((p) => (
              <div
                key={`in-${p.name}`}
                className={`wf-port-row input ${p.type}`}
              >
                <Handle
                  isConnectable={!readOnly}
                  type="target"
                  position={Position.Left}
                  id={handleId("in", p.name)}
                  className={`handle ${p.type}`}
                  title={p.name === "repo" ? REPO_IN : `${p.name}: ${p.type} (input)`}
                  aria-label={p.name === "repo" ? REPO_IN : undefined}
                />
                <span className="wf-port-label">{p.name}</span>
              </div>
            ))}
          </div>

          <div className="wf-ports-col out">
            {outputs.map((p) => (
              <div
                key={`out-${p.name}`}
                className={`wf-port-row output ${p.type}`}
              >
                <span className="wf-port-label">{p.name}</span>
                <Handle
                  isConnectable={!readOnly}
                  type="source"
                  position={Position.Right}
                  id={handleId("out", p.name)}
                  className={`handle ${p.type}`}
                  title={p.name === "repo" ? REPO_OUT : `${p.name}: ${p.type} (output)`}
                  aria-label={p.name === "repo" ? REPO_OUT : undefined}
                />
              </div>
            ))}
          </div>
        </div>
      )}

      {!isWftRef && (
        <>
          {!readOnly && <button
            className="wf-node-add"
            title="Add the next step"
            aria-label={`Add step after ${title}`}
            onClick={(e) => {
              e.stopPropagation();
              onAddStep(id);
            }}
          >
            +
          </button>}

          <Handle
            isConnectable={!readOnly}
            type="source"
            position={Position.Bottom}
            id={handleId("out", CONTROL_HANDLE)}
            className="handle control control-out"
            title="Drag to another step to run it after this one"
          />
        </>
      )}
    </div>
  );
}

// React Flow re-rendering its node layer does not rebuild every card behind it.
export const WorkflowNode = memo(WorkflowNodeCard);
