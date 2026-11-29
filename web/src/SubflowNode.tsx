"use client";

import { Handle, Position, type NodeProps } from "@xyflow/react";
import type { SubNode } from "./subflow";

// A read-only node on the drill-in canvas: shows the child's name, the template
// it runs, and a marker when it opens another sub-workflow. Handle sides follow
// the layout (dag flows left→right, steps flow top→down).
export function SubflowNode({ data }: NodeProps<SubNode>) {
  const inPos = data.horizontal ? Position.Left : Position.Top;
  const outPos = data.horizontal ? Position.Right : Position.Bottom;
  return (
    <div className={`subflow-node${data.drillable ? " is-drillable" : ""}`}>
      <Handle type="target" position={inPos} />
      <div className="subflow-node-name">{data.label || "(step)"}</div>
      {data.template && (
        <div className="subflow-node-tmpl">→ {data.template}</div>
      )}
      {data.templateRef && (
        <div className="subflow-node-tmpl">→ WorkflowTemplate {data.templateRef.name}</div>
      )}
      {(data.drillable || data.templateRef) && (
        <div className="subflow-node-badge">{data.templateRef ? "WorkflowTemplate" : "sub-workflow"} ↗</div>
      )}
      <Handle type="source" position={outPos} />
    </div>
  );
}
