"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { WORKFLOW_TEMPLATE_REF_TYPE } from "../graph";
import {
  containerClaimsVerdict,
  pendingTimeoutVerdict,
  podResourcesVerdict,
  resourceClaimsVerdict,
} from "../clusterCapability";
import { unusedNodeClaims } from "../resourceClaimUse";
import { stringify as stringifyYaml } from "yaml";
import { copyText, lifecycleTemplateYaml } from "../yamlActions";
import { useCan } from "../useCan";
import {
  type LoopType,
  type Props,
  ADVANCED_SECTIONS,
  WIDTH_KEY,
  COLLAPSED_KEY,
  MIN_WIDTH,
  MAX_WIDTH,
  type Tab,
} from "./shared";
import { ClusterNote, OrphanClaimNote, buildUiSchema, nodeConfigSections } from "./configSchema";

export function useInspectorEnv(props: Props) {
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
    onOpenNotifications,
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

  // Step when something is selected, Workflow otherwise; a pick holds only for the step it was made on.
  const [picked, setPicked] = useState<{ id: string | null; tab: Tab }>({ id: null, tab: "workflow" });
  const tab: Tab = selectedNode ? (picked.id === selectedNode.id ? picked.tab : "step") : "workflow";
  const setTab = (t: Tab) => setPicked({ id: selectedNode?.id ?? null, tab: t });
  const [copied, setCopied] = useState(false);
  const [filter, setFilter] = useState("");
  const [maximized, setMaximized] = useState(false);
  const { onMaximizedChange } = props;
  useEffect(() => {
    onMaximizedChange?.(maximized);
  }, [maximized, onMaximizedChange]);
  const [width, setWidth] = useState<number>(() => {
    const raw = Number(localStorage.getItem(WIDTH_KEY));
    return raw >= MIN_WIDTH && raw <= MAX_WIDTH ? raw : 290;
  });
  // Folded to a narrow rail so the canvas gets the room; kept across visits like the width.
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(COLLAPSED_KEY) === "1";
    } catch {
      return false;
    }
  });
  useEffect(() => {
    try {
      localStorage.setItem(COLLAPSED_KEY, collapsed ? "1" : "0");
    } catch {
      /* storage unavailable: not fatal */
    }
  }, [collapsed]);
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
    setTab("workflow");
    setCollapsed(false);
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
    // Two frames: the Advanced fold the section sits in opens in the same render.
    requestAnimationFrame(() =>
      requestAnimationFrame(() =>
        bodyRef.current?.querySelector(`#${CSS.escape(id)}`)?.scrollIntoView({ behavior: "smooth", block: "start" }),
      ),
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
    onRunAfter: selectedNode && onRunAfter && !readOnly ? (step: string) => onRunAfter(selectedNode.id, step) : undefined,
  };
  const configFormCtx = useMemo(
    () => ({ ...configCtx, expr: exprProps }),
    // exprProps is rebuilt each render, so key it on what it is made of.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [configCtx, exprScope, dark, loadPastRun, params, selectedNode?.id, onRunAfter, readOnly],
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

  // The step a workflowTemplateRef-only workflow draws stands for the whole
  // workflow; the compiler drops it, so its only control points at the settings.
  const isWftRefNode = selectedNode?.data.typeId === WORKFLOW_TEMPLATE_REF_TYPE;

  // Who may turn alerts on. Said only once the server has answered.
  const { ready, can } = useCan();
  const mayManage = !ready || can.manage;

  return {
    props,
    mayManage,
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
    onOpenNotifications,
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
    readOnly,
    subflow,
    templateNames,
    wftVersion,
    tab,
    setTab,
    copied,
    setCopied,
    filter,
    setFilter,
    maximized,
    setMaximized,
    width,
    setWidth,
    collapsed,
    setCollapsed,
    bodyRef,
    panelRef,
    configUi,
    configSections,
    configCtx,
    advancedCtx,
    onResizeStart,
    jumpTo,
    copyYaml,
    scrollTo,
    forEach,
    withItems,
    withSequence,
    when,
    depends,
    exprProps,
    configFormCtx,
    loopType,
    loopActive,
    nodeTypeVersion,
    templateVersions,
    pinnedVersion,
    isRawNode,
    lifecycleYaml,
    rawText,
    navRef,
    navItem,
    q,
    show,
    isWftRefNode,
  };
}

export type InspectorEnv = ReturnType<typeof useInspectorEnv>;
