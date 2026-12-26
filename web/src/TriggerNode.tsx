"use client";

import { Handle, Position, type NodeProps } from "@xyflow/react";
import type { ReactNode } from "react";
import type { TriggerKind, WorkflowNodeData } from "./types";
import { CONTROL_HANDLE } from "./types";
import { handleId, type RFNode } from "./graph";
import { triggerMeta } from "./triggerMeta";
import { useCanvasActions } from "./canvasActions";

const svgProps = {
  viewBox: "0 0 16 16",
  fill: "none",
  stroke: "currentColor",
  strokeWidth: 1.5,
  strokeLinecap: "round" as const,
  strokeLinejoin: "round" as const,
  width: 16,
  height: 16,
};

function TriggerIcon({ kind }: { kind: TriggerKind }): ReactNode {
  switch (kind) {
    case "schedule": // clock
      return (
        <svg {...svgProps} aria-hidden="true">
          <circle cx="8" cy="8" r="5.5" />
          <path d="M8 5 V8 L10 9.4" />
        </svg>
      );
    case "webhook": // lightning bolt
      return (
        <svg {...svgProps} aria-hidden="true">
          <path d="M9 2 L4 9 H8 L7 14 L12 7 H8 Z" />
        </svg>
      );
    default: // manual: pointer/tap
      return (
        <svg {...svgProps} aria-hidden="true">
          <path d="M6 2.5 V8.5 L4.4 7 A1.4 1.4 0 0 0 2.6 9 L5.5 13 A2 2 0 0 0 7.2 13.9 H10.5 A2 2 0 0 0 12.5 12 V8 A1.3 1.3 0 0 0 9.9 8 A1.3 1.3 0 0 0 8.4 6.8 A1.3 1.3 0 0 0 6.9 6 V2.5 A1.3 1.3 0 0 0 6 2.5 Z" />
        </svg>
      );
  }
}

// The flow's entry node. It is not a DAG task: it maps to workflow-level config
// (schedule -> CronWorkflow, webhook -> a webhook trigger record, manual -> a
// plain workflow) and is stripped from the compiled IR. Selecting it opens the
// trigger config panel; the "+" adds the first real step after it.
export function TriggerNode({ id, data, selected }: NodeProps<RFNode>) {
  const d = data as WorkflowNodeData;
  const kind = d.triggerKind ?? "manual";
  const meta = triggerMeta(kind);
  const { onAddStep, readOnly } = useCanvasActions();

  return (
    <div
      className={`wf-trigger-node${selected ? " selected" : ""}`}
      data-kind={kind}
    >
      <div className="wf-trigger-badge">Trigger</div>
      <div className="wf-trigger-head">
        <span className="wf-trigger-icon" aria-hidden="true">
          <TriggerIcon kind={kind} />
        </span>
        <div className="wf-trigger-headtext">
          <div className="wf-trigger-title">{meta.label}</div>
          <div className="wf-trigger-sub">{meta.sub}</div>
        </div>
      </div>

      {!readOnly && <button
        className="wf-node-add"
        title="Add the next step"
        aria-label="Add step"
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
        title="Runs the first step"
      />
    </div>
  );
}
