"use client";

import {
  Background,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useNodesState,
} from "@xyflow/react";
import { useEffect, useMemo, useState } from "react";
import { canvasBackgroundProps, canvasMiniMapProps } from "./canvasTheme";
import { useDialog } from "./useDialog";
import { stepDisplayName, type RFNode } from "./graph";
import { SubflowNode } from "./SubflowNode";
import {
  patchChild,
  resolveSubflowNode,
  subflowGraph,
  type SubNodeData,
} from "./subflow";

const subflowNodeTypes = { subflow: SubflowNode };

// A nested canvas: drill into an imported steps/DAG raw node and see its children
// as a real graph. Selecting a child shows its details and lets you edit its when
// guard / continue-on-failure (patched back into the verbatim template). When a
// child runs another steps/DAG template you can drill further in; the breadcrumb
// tracks the path and each crumb pops back to that level.
export function SubflowModal({
  rootId,
  nodes,
  dark,
  onNodeRawChange,
  onOpenWorkflowTemplate,
  onClose,
}: {
  rootId: string;
  nodes: RFNode[];
  dark: boolean;
  onNodeRawChange: (nodeId: string, raw: unknown) => void;
  onOpenWorkflowTemplate: (name: string) => void;
  onClose: () => void;
}) {
  const dialog = useDialog(onClose);
  // Stack of node ids from the root to the current level.
  const [stack, setStack] = useState<string[]>([rootId]);
  const [selId, setSelId] = useState<string | null>(null);

  const path = stack.length ? stack : [rootId];
  const currentId = path[path.length - 1];
  const node = nodes.find((n) => n.id === currentId) ?? null;
  const graph = useMemo(
    () => (node ? subflowGraph(node.data.raw) : null),
    [node],
  );
  // Mark children that run another steps/dag template so the node shows a badge.
  const displayNodes = useMemo(
    () =>
      (graph?.nodes ?? []).map((n) => ({
        ...n,
        data: {
          ...n.data,
          drillable: resolveSubflowNode(nodes, n.data.template) !== null,
        },
      })),
    [graph, nodes],
  );
  // React Flow only reports measured node sizes through onNodesChange, and the minimap skips any node whose size it doesn't know.
  const [flowNodes, setFlowNodes, onFlowNodesChange] =
    useNodesState(displayNodes);
  // Re-seed when a drill-in or an edit rebuilds the graph.
  useEffect(() => setFlowNodes(displayNodes), [displayNodes, setFlowNodes]);
  const kind = graph?.kind;
  const selected = graph?.nodes.find((n) => n.id === selId)?.data as
    | SubNodeData
    | undefined;
  // Does the selected child run another sub-workflow we can drill into?
  const drillTargetId = selected
    ? resolveSubflowNode(nodes, selected.template)
    : null;

  const crumbLabel = (id: string) => {
    const n = nodes.find((x) => x.id === id);
    return stepDisplayName(n?.id, n?.data, "sub-workflow");
  };
  const setWhen = (p: number[], when: string) => {
    if (!kind || !node) return;
    onNodeRawChange(
      node.id,
      patchChild(node.data.raw, kind, p, (child) => {
        if (when) child.when = when;
        else delete child.when;
      }),
    );
  };
  const setContinue = (p: number[], failed: boolean) => {
    if (!kind || !node) return;
    onNodeRawChange(
      node.id,
      patchChild(node.data.raw, kind, p, (child) => {
        const c = { ...(child.continueOn as Record<string, unknown>) };
        if (failed) c.failed = true;
        else delete c.failed;
        if (Object.keys(c).length) child.continueOn = c;
        else delete child.continueOn;
      }),
    );
  };
  const setWithParam = (p: number[], value: string) => {
    if (!kind || !node) return;
    onNodeRawChange(
      node.id,
      patchChild(node.data.raw, kind, p, (child) => {
        if (value) child.withParam = value;
        else delete child.withParam;
      }),
    );
  };
  const setArg = (p: number[], argIdx: number, value: string) => {
    if (!kind || !node) return;
    onNodeRawChange(
      node.id,
      patchChild(node.data.raw, kind, p, (child) => {
        const params = (child.arguments as Record<string, unknown>)
          .parameters as Record<string, unknown>[];
        params[argIdx].value = value;
      }),
    );
  };

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal subflow-modal" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label={`Steps inside ${crumbLabel(currentId)}`} onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <nav className="subflow-crumb" aria-label="Breadcrumb">
            {path.map((id, i) => (
              <span key={id + i} className="subflow-crumb-item">
                {i > 0 && <span className="subflow-crumb-sep">/</span>}
                <button
                  className="linklike"
                  onClick={() => {
                    setStack(path.slice(0, i + 1));
                    setSelId(null);
                  }}
                >
                  {crumbLabel(id)}
                </button>
              </span>
            ))}
          </nav>
          <button onClick={onClose}>Close</button>
        </div>
        <div className="subflow-body">
          <div className="subflow-canvas">
            {graph && graph.nodes.length > 0 ? (
              <ReactFlowProvider>
                <ReactFlow
                  proOptions={{ hideAttribution: true }}
                  forceColorMode={dark ? "dark" : "light"}
                  nodes={flowNodes}
                  edges={graph.edges}
                  nodeTypes={subflowNodeTypes}
                  onNodesChange={onFlowNodesChange}
                  nodesConnectable={false}
                  // Read-only view: the measured sizes are the only change worth taking back.
                  nodesDraggable={false}
                  elementsSelectable={false}
                  onNodeClick={(_, n) => setSelId(n.id)}
                  onPaneClick={() => setSelId(null)}
                  fitView
                >
                  <Background {...canvasBackgroundProps} />
                  <Controls showInteractive={false} />
                  <MiniMap {...canvasMiniMapProps} />
                </ReactFlow>
              </ReactFlowProvider>
            ) : (
              <p className="foreach-hint">No steps to show.</p>
            )}
          </div>
          <aside className="subflow-detail">
            {selected ? (
              <>
                <h3>{selected.label || "(step)"}</h3>
                <dl>
                  {selected.templateRef ? (
                    <>
                      <dt>WorkflowTemplate</dt>
                      <dd>
                        {selected.templateRef.name}
                        {selected.templateRef.template && ` · ${selected.templateRef.template}`}
                      </dd>
                    </>
                  ) : (
                    <>
                      <dt>Template</dt>
                      <dd>{selected.template || "(none)"}</dd>
                    </>
                  )}
                  {selected.depends && (
                    <>
                      <dt>Depends on</dt>
                      <dd>{selected.depends}</dd>
                    </>
                  )}
                  <dt>When</dt>
                  <dd>
                    <input
                      className="subflow-when"
                      value={selected.when}
                      placeholder="Always runs"
                      title="Argo field: when"
                      onChange={(e) => setWhen(selected.path, e.target.value)}
                    />
                  </dd>
                  <dt>On failure</dt>
                  <dd>
                    <label className="subflow-continue">
                      <input
                        type="checkbox"
                        title="Argo field: continueOn.failed"
                        checked={selected.continueOnFailed}
                        onChange={(e) =>
                          setContinue(selected.path, e.target.checked)
                        }
                      />
                      Keep the workflow going if this step fails
                    </label>
                  </dd>
                  <dt>Loop over</dt>
                  <dd>
                    {selected.loopSummary ? (
                      <span className="raw-child-dep">
                        {selected.loopSummary}
                      </span>
                    ) : (
                      <input
                        className="subflow-when"
                        value={selected.withParam}
                        placeholder="Not repeated"
                        title="Argo field: withParam"
                        onChange={(e) =>
                          setWithParam(selected.path, e.target.value)
                        }
                      />
                    )}
                  </dd>
                </dl>
                {selected.args.length > 0 && (
                  <div className="subflow-args">
                    <div className="subflow-args-title">Arguments</div>
                    {selected.args.map((a, ai) => (
                      <label className="subflow-arg" key={a.name || ai}>
                        <span>{a.name}</span>
                        <input
                          value={a.value}
                          onChange={(e) =>
                            setArg(selected.path, ai, e.target.value)
                          }
                        />
                      </label>
                    ))}
                  </div>
                )}
                {selected.templateRef && (
                  <button
                    type="button"
                    className="subflow-open"
                    onClick={() => onOpenWorkflowTemplate(selected.templateRef!.name)}
                  >
                    Open WorkflowTemplate {selected.templateRef.name} →
                  </button>
                )}
                {drillTargetId && (
                  <button
                    type="button"
                    className="subflow-open"
                    onClick={() => {
                      setStack([...path, drillTargetId]);
                      setSelId(null);
                    }}
                  >
                    Open {selected.template} →
                  </button>
                )}
              </>
            ) : (
              <p className="foreach-hint">Select a step to see its details.</p>
            )}
          </aside>
        </div>
      </div>
    </div>
  );
}
