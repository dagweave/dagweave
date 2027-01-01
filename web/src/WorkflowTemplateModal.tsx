"use client";

import {
  Background,
  Controls,
  ReactFlow,
  ReactFlowProvider,
  useNodesState,
  useReactFlow,
  useViewportStore,
  type OnSelectionChangeParams,
} from "@xyflow/react";
import type { RJSFSchema } from "@rjsf/utils";
import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "./api";
import { canvasBackgroundProps } from "./canvasTheme";
import { CanvasActionsContext } from "./canvasActions";
import type { ClusterReport } from "./clusterCapability";
import { CodeEditor } from "./CodeEditor";
import { expressionScope } from "./expressionScope";
import { shortSha } from "./gitLink";
import {
  CATALOG_REF_TYPE,
  SUBFLOW_TYPE,
  TRIGGER_NODE_TYPE,
  availableOutputs,
  fromIR,
  subflowInnerGraph,
  subflowShellName,
  toIR,
  wftRefOf,
  type NodeTypeMap,
  type RFEdge,
  type RFNode,
  type WftRef,
} from "./graph";
import { Inspector } from "./Inspector";
import { lineDiff } from "./lineDiff";
import { RunBlockContext, RunOverlayContext, EMPTY_RUN_BLOCK, createRunOverlayStore } from "./runOverlay";
import { TriggerNode } from "./TriggerNode";
import type { GitFile, GitLink, IR, NodeType } from "./types";
import { useDialog } from "./useDialog";
import { WorkflowNode } from "./WorkflowNode";
import { extractNodeTemplates } from "./yamlActions";

const nodeTypes = { workflow: WorkflowNode, trigger: TriggerNode };
const FIT = { padding: "10%", maxZoom: 1 } as const;

type Source = { ir: IR; workflowId?: string; link: GitLink | null };
// wft names the WorkflowTemplate a level shows; a subflow level has none.
type Level = {
  label: string;
  wft?: string;
  nodes: RFNode[];
  edges: RFEdge[];
  // Set on a WorkflowTemplate's own level; a subflow inside it uses its parent's.
  source?: Source;
};
type View = "steps" | "yaml" | "git";
type Outcome<T> = { value?: T; error?: string };

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// A read-only look inside a WorkflowTemplate, drawn the way the canvas draws steps.
// Subflows open in place and a step calling another WorkflowTemplate opens that one;
// the breadcrumb walks back out. Selecting a step shows its settings, YAML shows what
// Dagweave generates for it, and a Git-linked one can be compared with its file.
export function WorkflowTemplateModal({
  target,
  load,
  typesMap,
  catalogMap,
  typeOfStep,
  advancedSchema,
  cluster,
  dark,
  onImportFromCluster,
  onOpenInEditor,
  onClose,
}: {
  target: WftRef;
  load: (ref: WftRef) => Promise<{ ir: IR; workflowId?: string } | null>;
  typesMap: NodeTypeMap;
  catalogMap: NodeTypeMap;
  typeOfStep: (d: RFNode["data"]) => NodeType | null;
  advancedSchema: RJSFSchema | null;
  cluster: ClusterReport | null;
  dark: boolean;
  // Set when a connector serves a namespace, which is what Import's "From cluster" needs.
  onImportFromCluster?: () => void;
  onOpenInEditor: (workflowId: string) => void;
  onClose: () => void;
}) {
  const dialog = useDialog(onClose);
  const [stack, setStack] = useState<Level[]>([]);
  const [loading, setLoading] = useState(true);
  const [missing, setMissing] = useState<string | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [view, setView] = useState<View>("steps");
  const [generated, setGenerated] = useState(new Map<IR, Outcome<string>>());
  const [gitFiles, setGitFiles] = useState(new Map<string, Outcome<GitFile>>());
  const overlay = useMemo(() => createRunOverlayStore(), []);

  const openRef = useCallback(
    async (ref: WftRef) => {
      setLoading(true);
      setMissing(null);
      const found = await load(ref).catch(() => null);
      const link = found?.workflowId ? await api.workflowGitLink(found.workflowId).catch(() => null) : null;
      setLoading(false);
      if (!found) {
        setMissing(ref.name);
        return;
      }
      const { nodes, edges } = fromIR(found.ir, typesMap, catalogMap);
      setSelected(null);
      setStack((s) => [
        ...s,
        { label: ref.name, wft: ref.name, nodes, edges, source: { ir: found.ir, workflowId: found.workflowId, link } },
      ]);
    },
    [load, typesMap, catalogMap],
  );

  useEffect(() => {
    void openRef(target);
    // Opened once per target; App remounts this for a new one.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const level = stack[stack.length - 1];
  const source = [...stack].reverse().find((l) => l.source)?.source;
  const shown: View = view === "git" && !source?.link ? "yaml" : view;
  const nothingToShow = !level && missing !== null;
  const selectedNode = level?.nodes.find((n) => n.id === selected) ?? null;

  useEffect(() => {
    if (shown === "steps" || !source || generated.has(source.ir)) return;
    const ir = source.ir;
    api.compile(ir).then(
      (r) => setGenerated((m) => new Map(m).set(ir, { value: r.yaml })),
      (e: unknown) => setGenerated((m) => new Map(m).set(ir, { error: message(e) })),
    );
  }, [shown, source, generated]);

  const linkedId = source?.link ? source.workflowId : undefined;
  useEffect(() => {
    if (shown !== "git" || !linkedId || gitFiles.has(linkedId)) return;
    api.workflowGitFile(linkedId).then(
      (f) => setGitFiles((m) => new Map(m).set(linkedId, { value: f })),
      (e: unknown) => setGitFiles((m) => new Map(m).set(linkedId, { error: message(e) })),
    );
  }, [shown, linkedId, gitFiles]);

  const actions = useMemo(
    () => ({
      onAddStep: () => {},
      onEnterSubflow: (id: string) => {
        const n = level?.nodes.find((x) => x.id === id);
        if (!n || n.data.typeId !== SUBFLOW_TYPE) return;
        const inner = subflowInnerGraph(n.data.config, typesMap, catalogMap);
        setMissing(null);
        setSelected(null);
        setStack((s) => [...s, { label: subflowShellName(n.data.config) || id, ...inner }]);
      },
      onOpenWorkflowTemplate: (id: string) => {
        const n = level?.nodes.find((x) => x.id === id);
        const ref = n && wftRefOf(n.data);
        if (ref) void openRef(ref);
      },
      isWorkflowTemplateOpen: (name: string) => stack.some((l) => l.wft === name),
    }),
    [level, stack, typesMap, catalogMap, openRef],
  );

  const savedId = source?.workflowId;
  const yaml = source && generated.get(source.ir);
  const gitFile = linkedId ? gitFiles.get(linkedId) : undefined;

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div
        ref={dialog.panel}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={`WorkflowTemplate ${target.name}`}
        className={`modal subflow-modal${nothingToShow ? " wft-modal-missing" : ""}`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <nav className="subflow-crumb" aria-label="Breadcrumb">
            <span className="wft-view-kind">WorkflowTemplate</span>
            {stack.map((l, i) => (
              <span key={i} className="subflow-crumb-item">
                {i > 0 && <span className="subflow-crumb-sep">/</span>}
                <button
                  className="linklike"
                  onClick={() => {
                    setMissing(null);
                    setSelected(null);
                    setStack((s) => s.slice(0, i + 1));
                  }}
                >
                  {l.label}
                </button>
              </span>
            ))}
          </nav>
          {level && (
            <div className="code-view-toggle" role="group" aria-label="What to show">
              <button className={shown === "steps" ? "active" : ""} onClick={() => setView("steps")}>
                Steps
              </button>
              <button className={shown === "yaml" ? "active" : ""} onClick={() => setView("yaml")}>
                YAML
              </button>
              {source?.link && (
                <button className={shown === "git" ? "active" : ""} onClick={() => setView("git")}>
                  Changes from Git
                </button>
              )}
            </div>
          )}
          <div className="code-actions">
            {savedId && <button onClick={() => onOpenInEditor(savedId)}>Open in editor</button>}
            <button onClick={onClose}>Close</button>
          </div>
        </div>
        {!nothingToShow && (
          <p className="modal-hint">
            {shown === "steps"
              ? "Read only. Select a step to see its settings."
              : shown === "yaml"
                ? "Read only. This is the YAML Dagweave generates for this WorkflowTemplate."
                : `Read only. What a push from Dagweave would change in ${source?.link?.repo} · ${source?.link?.path}.`}
          </p>
        )}
        {missing && (
          <div className="wft-missing" role="alert">
            <p>
              The WorkflowTemplate <strong>{missing}</strong> lives on your cluster, and
              Dagweave doesn&apos;t have a copy of it, so it can&apos;t show its steps.
            </p>
            <p className="modal-hint">
              {onImportFromCluster
                ? "Import it from your cluster to see them here."
                : "To see them here, use Import in the New workflow menu to bring in its YAML."}
            </p>
            {onImportFromCluster && (
              <button className="primary" onClick={onImportFromCluster}>
                Import from cluster
              </button>
            )}
          </div>
        )}
        {shown === "steps" || !level ? (
          <div className="subflow-body wft-body">
            <div className="subflow-canvas wft-view">
              {level ? (
                <CanvasActionsContext.Provider value={actions}>
                  <RunOverlayContext.Provider value={overlay}>
                    <RunBlockContext.Provider value={EMPTY_RUN_BLOCK}>
                      <ReactFlowProvider key={stack.length}>
                        <LevelCanvas level={level} selected={selected} onSelect={setSelected} dark={dark} />
                      </ReactFlowProvider>
                    </RunBlockContext.Provider>
                  </RunOverlayContext.Provider>
                </CanvasActionsContext.Provider>
              ) : (
                loading && <p className="foreach-hint">Loading…</p>
              )}
            </div>
            {selectedNode && source && (
              <StepSettings
                node={selectedNode}
                level={level}
                ir={source.ir}
                typeOfStep={typeOfStep}
                advancedSchema={advancedSchema}
                cluster={cluster}
                dark={dark}
              />
            )}
          </div>
        ) : (
          <div className="wft-code">
            {!yaml ? (
              <p className="foreach-hint">Generating the YAML…</p>
            ) : yaml.error !== undefined ? (
              <p className="modal-error">Couldn&apos;t generate the YAML. {yaml.error}</p>
            ) : shown === "yaml" ? (
              <CodeEditor value={yaml.value ?? ""} readOnly dark={dark} />
            ) : !gitFile ? (
              <p className="foreach-hint">Reading the file from Git…</p>
            ) : !gitFile.value ? (
              <p className="modal-error">Couldn&apos;t read the file from Git. {gitFile.error}</p>
            ) : (
              <GitChanges file={gitFile.value} yaml={yaml.value ?? ""} />
            )}
          </div>
        )}
      </div>
    </div>
  );
}

function GitChanges({ file, yaml }: { file: GitFile; yaml: string }) {
  const rows = useMemo(() => lineDiff(file.content, yaml), [file, yaml]);
  if (file.content === yaml) {
    return <p className="wft-git-match">Matches Git at {shortSha(file.sha)}.</p>;
  }
  return (
    <div className="wft-diff" role="region" aria-label="Changes from Git" tabIndex={0}>
      <p className="wft-diff-key">
        Lines marked - are in Git at {shortSha(file.sha)}. Lines marked + are what Dagweave would write instead.
      </p>
      {rows.map((r, i) =>
        "skipped" in r ? (
          <div key={i} className="wft-diff-skip">
            {r.skipped} unchanged lines
          </div>
        ) : (
          <div key={i} className={`wft-diff-line${r.op === "+" ? " wft-diff-add" : r.op === "-" ? " wft-diff-del" : ""}`}>
            <span className="wft-diff-op" aria-hidden={r.op === " "}>
              {r.op}
            </span>
            {r.text}
          </div>
        ),
      )}
    </div>
  );
}

const noop = () => {};

// The canvas Inspector, with every edit callback doing nothing.
function StepSettings({
  node,
  level,
  ir,
  typeOfStep,
  advancedSchema,
  cluster,
  dark,
}: {
  node: RFNode;
  level: Level;
  ir: IR;
  typeOfStep: (d: RFNode["data"]) => NodeType | null;
  advancedSchema: RJSFSchema | null;
  cluster: ClusterReport | null;
  dark: boolean;
}) {
  const type = typeOfStep(node.data);
  const stepOutputs = useMemo(() => availableOutputs(node.id, level.nodes), [node, level]);
  const exprScope = useMemo(
    () => expressionScope(node.id, level.nodes, level.edges, ir.params ?? []),
    [node, level, ir],
  );
  const callsTemplate = node.data.typeId === CATALOG_REF_TYPE;
  const [compiled, setCompiled] = useState<{ node: RFNode; yaml: string; error: string | null } | null>(null);
  useEffect(() => {
    if (callsTemplate) return;
    let live = true;
    api
      .compile(toIR("", ir.name, [node], [], ir.params, ir.settings, ir.kind, ir.cron, ir.generateName))
      .then((r) => live && setCompiled({ node, yaml: extractNodeTemplates(r.yaml), error: null }))
      .catch((e: unknown) => live && setCompiled({ node, yaml: "", error: message(e) }));
    return () => {
      live = false;
    };
  }, [node, ir, callsTemplate]);
  const mine = compiled?.node === node ? compiled : null;

  return (
    <Inspector
      readOnly
      selectedNode={node}
      selectedType={type}
      selectedSchema={(type?.configSchema as RJSFSchema | undefined) ?? null}
      advancedSchema={advancedSchema}
      onConfigChange={noop}
      stepOutputs={stepOutputs}
      onWhenChange={noop}
      exprScope={exprScope}
      onDependsChange={noop}
      onNodeLoopChange={noop}
      onNodeNameChange={noop}
      onNodeAdvancedChange={noop}
      onNodeRawChange={noop}
      revealSettings={0}
      settings={ir.settings ?? {}}
      onSettingsChange={noop}
      params={ir.params ?? []}
      onParamsChange={noop}
      kind={ir.kind ?? "WorkflowTemplate"}
      onKindChange={noop}
      cron={ir.cron ?? {}}
      onCronChange={noop}
      name={ir.name}
      yaml=""
      yamlError={null}
      nodeYaml={callsTemplate ? (type?.wft ?? "") : (mine?.yaml ?? "")}
      nodeYamlError={
        callsTemplate
          ? type?.wft
            ? null
            : "Couldn't find the WorkflowTemplate for this step."
          : (mine?.error ?? null)
      }
      compiling={false}
      compileBusy={null}
      dark={dark}
      cluster={cluster}
      unusedClaims={[]}
    />
  );
}

function LevelCanvas({
  level,
  selected,
  onSelect,
  dark,
}: {
  level: Level;
  selected: string | null;
  onSelect: (id: string | null) => void;
  dark: boolean;
}) {
  // React Flow reports measured sizes and selection through onNodesChange; nothing else changes here.
  const [nodes, , onNodesChange] = useNodesState(
    level.nodes.map((n) => (n.id === selected ? { ...n, selected: true } : n)),
  );
  const onSelectionChange = useCallback(
    ({ nodes: picked }: OnSelectionChangeParams) =>
      onSelect(picked.find((n) => n.type !== TRIGGER_NODE_TYPE)?.id ?? null),
    [onSelect],
  );
  const { fitView } = useReactFlow();
  const width = useViewportStore((s) => s.width);
  // Opening a step's settings narrows the pane, so the graph refits instead of running off the edge.
  useEffect(() => {
    void fitView(FIT);
  }, [width, fitView]);
  return (
    <ReactFlow
      proOptions={{ hideAttribution: true }}
      forceColorMode={dark ? "dark" : "light"}
      nodes={nodes}
      edges={level.edges}
      nodeTypes={nodeTypes}
      onNodesChange={onNodesChange}
      onSelectionChange={onSelectionChange}
      nodesDraggable={false}
      nodesConnectable={false}
      selectionKeyCode={null}
      multiSelectionKeyCode={null}
      deleteKeyCode={null}
      fitView
      fitViewOptions={FIT}
    >
      <Background {...canvasBackgroundProps} />
      <Controls showInteractive={false} />
    </ReactFlow>
  );
}
