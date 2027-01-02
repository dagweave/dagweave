"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  addEdge,
  Background,
  Controls,
  ReactFlow,
  useEdgesState,
  useNodesState,
  useReactFlow,
  useNodesInitialized,
  getNodesBounds,
  getViewportForBounds,
  ControlButton,
  type Connection,
  type OnConnect,
  type OnConnectStart,
  type OnConnectEnd,
  type IsValidConnection,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import "./App.css";

import type { RJSFSchema } from "@rjsf/utils";
import { api, ApiError, GateError, EMAIL_UNVERIFIED_CODE, COMPUTE_BUSY_CODE, GIT_LINKED_CODE } from "./api";
import {
  ConfirmDialog,
  PromptDialog,
  type Confirmation,
  type PromptRequest,
} from "./ConfirmDialog";
import { NameDialog } from "./NameDialog";
import { AttachInputsDialog } from "./AttachInputsDialog";
import { runNote } from "./clusterState";
import { launchFields } from "./launchParams";
import { ReferenceEdge } from "./ReferenceEdge";
import { referenceEdges, REFERENCE_EDGE_TYPE } from "./referenceEdges";
import { ClusterRunWarning } from "./ClusterRunWarning";
import { imagesIn, localOnlyWarnings, type LocalOnlyWarning } from "./localOnlyImages";
import { FALLBACK_NODE_TYPES } from "./nodeTypes";
import { SubflowModal } from "./SubflowModal";
import { WorkflowTemplateModal } from "./WorkflowTemplateModal";
import { subflowGraph } from "./subflow";
import {
  availableOutputs,
  carriedFrom,
  classifyConnection,
  drawableIR,
  edgesForNewStep,
  edgeVisual,
  fromIR,
  genId,
  handleId,
  incidentPortNames,
  indexNodeTypes,
  makeTriggerNode,
  portName,
  portsForConfig,
  passThroughPorts,
  portType,
  catalogRefConfig,
  rejectionReason,
  stepDisplayName,
  stepTaskNames,
  toIR,
  wouldCreateCycle,
  collapseDrill,
  liveTemplateNames,
  subflowInnerGraph,
  subflowInputs,
  subflowShellName,
  TRIGGER_NODE_TYPE,
  CATALOG_REF_TYPE,
  SUBFLOW_TYPE,
  WORKFLOW_TEMPLATE_REF_TYPE,
  type CarriedIR,
  type DrillFrame,
  type NodeTypeMap,
  type RFEdge,
  type RFNode,
  wftRefOf,
  type WftRef,
} from "./graph";
import { nodesMissingRequired, requiredFieldMessage } from "./requiredFields";
import { unusedWorkflowClaims } from "./resourceClaimUse";
import type {
  ClusterImportRequest,
  Connector,
  Machine,
  CronConfig,
  GitImportRequest,
  GitLink,
  NodeLoop,
  IR,
  NodeAdvanced,
  NodeType,
  PublishRequest,
  RunClusterOption,
  RunClusterTarget,
  ScheduleDeployment,
  RunInputArtifact,
  RunWorkflowRequest,
  TemplateBody,
  TemplateEntry,
  TriggerKind,
  WorkflowKind,
  WorkflowParam,
  WorkflowSettings,
  WorkflowsHealth,
  WorkflowSummary,
} from "./types";
import { CONTROL_HANDLE } from "./types";
import { downloadYaml, extractNodeTemplates } from "./yamlActions";
import { runDisabledReason } from "./runGate";
import { expressionScope } from "./expressionScope";
import { loadPastRun, type PastRun } from "./pastRunValues";
import { SettingsPage, PANE_TITLES } from "./SettingsPage";
import { CLUSTERS_PANE, parseRoute, routePath, type Route } from "./route";
import { WorkflowNode } from "./WorkflowNode";
import { TriggerNode } from "./TriggerNode";
import { NodePicker, type PickerItem, type PickerSource } from "./NodePicker";
import { TriggerPanel } from "./TriggerPanel";
import { CanvasActionsContext } from "./canvasActions";
import { canvasBackgroundProps } from "./canvasTheme";
import { CanvasMiniMap } from "./CanvasMiniMap";
import { useCanvasInsets } from "./useCanvasInsets";
import { useCan, viewOnlyNote } from "./useCan";
import { WORKFLOW_GONE } from "./statusSentence";
import { RemovedNotice } from "./RemovedNotice";
import { NodeIcon } from "./nodeIcons";
import { TRIGGER_TYPES, rankSteps } from "./triggerMeta";
import { Inspector } from "./Inspector";
import { clusterReport, uploadsRefused as clusterUploadsRefused } from "./clusterCapability";
import type { Viewer } from "./runWords";
import { EditorBar, TopBar, type SaveState } from "./TopBar";
import { YamlDrawer } from "./YamlDrawer";
import { VerifyBanner } from "./VerifyBanner";
import { ImpersonationBanner } from "./ImpersonationBanner";
import { PublishModal } from "./PublishModal";
import { GitChip } from "./GitChip";
import { gitChipModel, shortSha } from "./gitLink";
import { GitIntegrationModal } from "./GitIntegrationModal";
import { ConnectorsModal } from "./ConnectorsModal";
import { ClusterRankModal, ClusterRankSection, placeRun, rankedTargets } from "./ClusterRankModal";
import { AuditModal } from "./AuditModal";
import { AdminModal } from "./AdminModal";
import { SetupModal } from "./SetupModal";
import { TeamSettingsModal } from "./TeamSettingsModal";
import { SecuritySettingsModal } from "./SecuritySettingsModal";
import { ApiTokensModal } from "./ApiTokensModal";
import { ErrorBoundary, PanelFallback } from "./ErrorBoundary";
import { RunViewer } from "./RunViewer";
import { CanvasRun } from "./CanvasRun";
import { ShareModal } from "./ShareModal";
import { TestRunPanel } from "./TestRunPanel";
import { StartsLine } from "./StartsLine";
import {
  RunOverlayContext,
  EMPTY_OVERLAY,
  EMPTY_RUN_BLOCK,
  RunBlockContext,
  createRunOverlayStore,
  type RunOverlay,
} from "./runOverlay";
import { ExecutionsModal, RUNS_WINDOW_DAYS, windowLabel } from "./ExecutionsModal";
import { ErrorState } from "./ErrorState";
import { approvalCount, failureCount } from "./workflowHealth";
import { TriggersPage, backGuard } from "./TriggersPage";
import { AnalysisPage } from "./AnalysisPage";
import { ResourcesModal } from "./ResourcesModal";
import { StartRun } from "./StartRun";
import { useNarrow } from "./useNarrow";
import { CodeModal } from "./CodeModal";
import { ImportModal } from "./ImportModal";
import { LibraryModal } from "./LibraryModal";
import { WorkflowsPage } from "./WorkflowsPage";
import { WorkspaceModal } from "./WorkspaceModal";
import { NodeConfigDialog } from "./NodeConfigDialog";
import { PhoneWorkflowView, phoneSteps } from "./PhoneWorkflowView";
import { DESCRIPTION_ANNOTATION } from "./inspector/shared";
import { rewireDepends } from "./dependsChoice";
import { type Auth } from "./useAuth";
import { useTeams } from "./TeamMenu";
import { useTheme } from "./useTheme";
import { lostInputs, restoreDeleted, useGraphHistory } from "./undoHistory";

// A file in a cluster's store can't wait for another cluster, so nothing is uploaded.
const noPlaceForFiles = (why: string) =>
  `Nothing was uploaded: the files have to go to one cluster, and none of the clusters it may go to can take this run now. ${why}.`;

const rfNodeTypes = { workflow: WorkflowNode, trigger: TriggerNode };
const rfEdgeTypes = { [REFERENCE_EDGE_TYPE]: ReferenceEdge };

// Stable identity: a fresh array would rebind React Flow's key listener every render.
const CANVAS_DELETE_KEYS = ["Backspace", "Delete"];

// Past this many nodes the canvas draws only the cards on screen.
const CULL_ABOVE_NODES = 150;
// The map earns its place on a graph past a dozen cards in a pane with room, or past the cull
// threshold, where it is the only map there is.
const miniMapShown = (count: number, paneWidth: number, maximized: boolean) =>
  (count >= 12 && paneWidth >= 1000 && !maximized) || count > CULL_ABOVE_NODES;
// Its 110px, the 16px it sits above the pane edge and 8px of air: Fit View keeps cards out of it.
const MINIMAP_ROW = 134;

// Breathing room left between a revealed card and the edge it was pulled past.
const REVEAL_MARGIN = 24;
// Below a card sits its + button, which is how the next step gets added.
const REVEAL_BELOW = REVEAL_MARGIN + 32;
// The card is one frame behind the state that added it, so its box is read on a retry.
const REVEAL_FRAMES = 10;

// Pans the least distance that brings a just-added card fully into the pane, and
// leaves the viewport alone when the card is already on screen. fitView frames the
// first trigger at maxZoom, which puts step two below the pane; a user who panned
// somewhere keeps that view unless what they just added is invisible. Only the
// viewport moves, so no card re-renders.
function revealNewNode(
  nodeId: string,
  getViewport: () => { x: number; y: number; zoom: number },
  setViewport: (v: { x: number; y: number; zoom: number }) => void,
  frame = 0,
) {
  const pane = document.querySelector(".canvas-wrap")?.getBoundingClientRect();
  const card = document
    .querySelector(`.react-flow__node[data-id="${nodeId}"]`)
    ?.getBoundingClientRect();
  if (!pane || !card || card.width === 0) {
    if (frame < REVEAL_FRAMES) {
      requestAnimationFrame(() =>
        revealNewNode(nodeId, getViewport, setViewport, frame + 1),
      );
    }
    return;
  }
  let dx = 0;
  let dy = 0;
  if (card.right > pane.right - REVEAL_MARGIN) dx = pane.right - REVEAL_MARGIN - card.right;
  // Left and top win the tie, so a card bigger than the pane shows its start.
  if (card.left + dx < pane.left + REVEAL_MARGIN) dx = pane.left + REVEAL_MARGIN - card.left;
  if (card.bottom > pane.bottom - REVEAL_BELOW) dy = pane.bottom - REVEAL_BELOW - card.bottom;
  if (card.top + dy < pane.top + REVEAL_MARGIN) dy = pane.top + REVEAL_MARGIN - card.top;
  if (dx === 0 && dy === 0) return;
  const vp = getViewport();
  setViewport({ x: vp.x + dx, y: vp.y + dy, zoom: vp.zoom });
}

// Where a card fits beside what is already there: at the spot asked for, or the first free one to its right.
const COLUMN = 300;
const ROW = 160;
// height is the new card's, when it's known.
function freeSpot(at: { x: number; y: number }, nodes: RFNode[], height = ROW): { x: number; y: number } {
  const taken = (x: number) =>
    nodes.some(
      (n) =>
        Math.abs(n.position.x - x) < COLUMN &&
        n.position.y < at.y + height &&
        n.position.y + (n.measured?.height ?? ROW) > at.y,
    );
  let x = at.x;
  while (taken(x)) x += COLUMN;
  return { x, y: at.y };
}

// Strip the "-vN" version suffix from a minted WFT name to recover its base: the
// label for a user-WFT reference node when the picker's entry isn't at hand.
function baseOfWftName(name: string): string {
  return name.replace(/-v\d+$/, "");
}

// "prod (argo)", or "prod (argo) and staging (argo)", for the places a schedule is deployed.
// A flash that names its workflow. A long name is cut in the text and whole in the title.
const FLASH_NAME_MAX = 32;
// The type's own label, as a card has always shown it; "Container 2", "Container 3" when a step
// on the canvas already has it, so two steps never start out with one name.
function uniqueStepName(label: string, taken: string[]): string {
  if (!taken.includes(label)) return label;
  let n = 2;
  while (taken.includes(label + " " + n)) n++;
  return label + " " + n;
}

function subjectFlash(verb: string, name: string | undefined): [string, boolean, string | undefined] {
  const n = (name ?? "").trim() || "workflow";
  const cut = n.length > FLASH_NAME_MAX ? `${n.slice(0, FLASH_NAME_MAX - 1)}…` : n;
  return [`${verb} ${cut}`, false, cut === n ? undefined : `${verb} ${n}`];
}

function closedFlash(name: string): [string, string | undefined] {
  const [msg, , full] = subjectFlash("Closed", name);
  return [msg, full];
}

function deploymentsLabel(ds: ScheduleDeployment[]): string {
  const each = ds.map((d) => `${d.connectorName || "a removed cluster"} (${d.namespace})`);
  return each.length > 1 ? `${each.slice(0, -1).join(", ")} and ${each[each.length - 1]}` : (each[0] ?? "");
}

// What a removal did, in the order that matters: a delete that has not happened yet is the one to read.
function scheduleRemovedMessage(gone: ScheduleDeployment[]): string {
  const unreachable = gone.filter((d) => d.outcome === "unreachable");
  if (unreachable.length > 0) {
    return `Schedule removed from Dagweave. Nothing connects Dagweave to ${deploymentsLabel(unreachable)} any more, so delete the CronWorkflow ${unreachable[0].name} there yourself.`;
  }
  if (gone.some((d) => d.outcome === "queued")) {
    return "Schedule removed. Its cluster is offline, so the CronWorkflow is deleted when the cluster reconnects.";
  }
  return `Schedule removed from ${deploymentsLabel(gone)}.`;
}

// Where the working canvas is autosaved so a page refresh doesn't lose it.
const DRAFT_KEY = "dagweave:draft:v1";
// Where a draft that would not load is moved, out of reach of the autosave that
// overwrites DRAFT_KEY half a second later.
const DRAFT_HELD_KEY = "dagweave:draft:unrestorable:v1";
// The server copy the draft was last read from or saved as, so a reload still knows it.
const DRAFT_SERVER_KEY = "dagweave:draft:server:v1";
// Set while the draft holds something the server has not taken.
const DRAFT_UNSAVED_KEY = "dagweave:draft:unsaved:v1";

// The version a save quotes, and the workflowId field the stored document carries,
// which a save keeps. gitHash is the file a linked workflow was opened at.
type ServerCopy = { id: string; version?: string; workflowId?: string; gitHash?: string };

export function FlowEditor({
  auth,
  emailVerificationEnabled = false,
  mfaEnabled = false,
}: {
  auth: Auth;
  // When the server has email verification on, an unverified user sees a banner
  // prompting them to confirm their email. Off (the default) renders no banner.
  emailVerificationEnabled?: boolean;
  // When the server has MFA on, the Security panel offers two-factor as well as
  // the password. Off (the default) leaves it the password alone.
  mfaEnabled?: boolean;
}) {
  const { screenToFlowPosition, getViewport, setViewport, fitView, getNodes } = useReactFlow();
  const { mode: themeMode, resolved: theme, setMode: setThemeMode } = useTheme();

  const [nodeTypeList, setNodeTypeList] = useState<NodeType[]>([]);
  const [typesMap, setTypesMap] = useState<NodeTypeMap>({});
  // The vendored catalog items (GET /api/catalog), offered as a "Catalog" group in
  // the picker. Picking one drops a catalog-ref node; the item's configSchema
  // renders that node's params. Held apart from nodeTypeList because a catalog item
  // is not a registry node type: its id maps to a catalog-ref node and not to a
  // blueprint.
  const [catalogItems, setCatalogItems] = useState<NodeType[]>([]);
  // The user's own referenceable WorkflowTemplates: the published entries whose
  // latest version is vetted, offered as a "My Templates" picker group beside
  // Catalog. Picking one drops a catalog-ref node whose config names the minted
  // base-vN directly (wftName, no itemId), an already-resolved reference the
  // compile/deploy paths handle like a catalog ref.
  const [templateEntries, setTemplateEntries] = useState<TemplateEntry[]>([]);
  const userTemplates = useMemo(
    () =>
      templateEntries.filter((t) => {
        const latest = t.versions[t.versions.length - 1];
        return latest?.published || latest?.vetted;
      }),
    [templateEntries],
  );
  // Fetched WFT bodies keyed by minted name, the source for a user-WFT ref node's
  // entrypoint, params form, and YAML tab. Populated lazily by ensureUserTemplate.
  const [userTemplateBodies, setUserTemplateBodies] = useState<
    Record<string, TemplateBody>
  >({});
  const userTemplateBodiesRef = useRef(userTemplateBodies);
  userTemplateBodiesRef.current = userTemplateBodies;
  const userTemplateInflightRef = useRef<Record<string, Promise<TemplateBody | null>>>(
    {},
  );
  // The NodeAdvanced form schema, derived from the served IR JSON Schema.
  const [advancedSchema, setAdvancedSchema] = useState<RJSFSchema | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);

  const [nodes, setNodes, onNodesChange] = useNodesState<RFNode>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<RFEdge>([]);
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  // The imported steps/DAG raw node currently opened as a nested canvas. Stored
  // by id so the modal always reflects the live node after in-canvas edits.
  const [subflowNodeId, setSubflowNodeId] = useState<string | null>(null);
  // The WorkflowTemplate being looked inside, read only.
  const [wftView, setWftView] = useState<WftRef | null>(null);
  // Drill-in stack for editable subflow nodes. Empty means the canvas shows the
  // root workflow; each frame is a suspended parent level (its full graph and the
  // subflow node we descended into). While non-empty, the live `nodes`/`edges` are
  // that subflow's inner graph, edited with the same canvas and Inspector;
  // collapseDrill folds them back up for save/compile.
  const [drillStack, setDrillStack] = useState<DrillFrame[]>([]);
  // While a wire is being dragged, the armed port's kind drives canvas
  // highlighting (compatible targets glow, the rest dim). null when idle.
  const [connectFrom, setConnectFrom] = useState<string | null>(null);
  // A transient one-line reason shown when an invalid drop is attempted.
  const [reject, setReject] = useState<{ msg: string; x: number; y: number } | null>(
    null,
  );

  const [workflows, setWorkflows] = useState<WorkflowSummary[]>([]);
  const [name, setName] = useState("Untitled workflow");
  const [workflowId, setWorkflowId] = useState("");
  // The workflow being fetched, and the last one fetched or created on this canvas.
  const [opening, setOpening] = useState<string | null>(null);
  const openedRef = useRef("");
  // Bumped only where the canvas is swapped wholesale, which workflowId cannot stand in for: an unsaved workflow gains its id from the first autosave.
  const [canvasGen, setCanvasGen] = useState(0);
  const [params, setParams] = useState<WorkflowParam[]>([]);
  const [settings, setSettings] = useState<WorkflowSettings>({});
  // The Argo manifest kind this workflow compiles to. New/blank workflows default
  // to WorkflowTemplate; an import preserves the source kind. `cron` carries the
  // CronWorkflow wrapper fields and is only sent when kind is CronWorkflow.
  const [kind, setKind] = useState<WorkflowKind>("WorkflowTemplate");
  const [cron, setCron] = useState<CronConfig>({});
  // Argo metadata.generateName carried verbatim from an import (no UI edits it);
  // preserved so a Workflow that used generateName round-trips to generateName.
  const [generateName, setGenerateName] = useState("");
  // The imported IR fields the canvas has no editor for, held so a save re-emits them.
  const [carried, setCarried] = useState<CarriedIR>({});

  const [yaml, setYaml] = useState("");
  const [yamlError, setYamlError] = useState<string | null>(null);
  const [yamlErrorDetail, setYamlErrorDetail] = useState<string | null>(null);
  // A shed compile never read the document, so it must not become a yamlError and mark a valid workflow invalid.
  const [compileBusy, setCompileBusy] = useState<string | null>(null);
  const [compiling, setCompiling] = useState(false);
  // The compiled YAML for just the selected node (its template + step), shown in
  // the panel's YAML tab so a selection scopes the view to that one node.
  const [nodeYaml, setNodeYaml] = useState("");
  const [nodeYamlError, setNodeYamlError] = useState<string | null>(null);

  // The autosave indicator shown beside the workflow name in the top bar.
  const [saveState, setSaveState] = useState<SaveState>("idle");
  const [status, setStatus] = useState<string | null>(null);
  const [showPublish, setShowPublish] = useState(false);
  const [showCode, setShowCode] = useState(false);
  // The read-only YAML slide-out (the "Get YAML" preview).
  const [showYaml, setShowYaml] = useState(false);
  // "cluster" opens Import on its From cluster tab.
  const [showImport, setShowImport] = useState<boolean | "cluster" | { repo: string }>(false);
  const [showLibrary, setShowLibrary] = useState(false);
  const [showTemplates, setShowTemplates] = useState(false);
  const [inspectorMaximized, setInspectorMaximized] = useState(false);
  // Connector / run integration.
  const [connectors, setConnectors] = useState<Connector[]>([]);
  // The caller's own machines, for On my laptop. A server without the route has none.
  const [machines, setMachines] = useState<Machine[]>([]);
  // Set when the last read of the connector list did not answer.
  const [connectorsUnread, setConnectorsUnread] = useState(false);
  const [workflowsUnread, setWorkflowsUnread] = useState(false);
  // True once a list request has answered. Stays true after, so a failed refetch never empties the page.
  const [workflowsLoaded, setWorkflowsLoaded] = useState(false);
  const [runsHealth, setRunsHealth] = useState<WorkflowsHealth | null>(null);
  const [addSourceIntent, setAddSourceIntent] = useState(false);
  // The cluster ranking a run goes out with, first choice first; null until asked for.
  const [showClusterRank, setShowClusterRank] = useState(false);
  const [clusterRanking, setClusterRanking] = useState<RunClusterTarget[] | null>(
    null,
  );
  // The URL decides which page is up. A run opens over whatever page was up before
  // it (under), so closing one goes back to that page.
  const [nav, setNav] = useState<{ route: Route; under: Route }>(() => {
    const route = parseRoute(window.location.pathname, window.location.search);
    return { route, under: route.page === "run" ? { page: "editor" } : route };
  });
  const showRoute = useCallback((route: Route) => {
    setNav((n) => ({ route, under: route.page === "run" ? n.under : route }));
  }, []);
  // A pushed entry carries dagweave: true, which is how leave knows Back stays in the app.
  const navigate = useCallback(
    (to: Route, replace = false) => {
      const url = routePath(to);
      // Moving within one page, like a settings pane, replaces the entry and does not stack Back presses.
      const here = parseRoute(window.location.pathname).page;
      // An opened workflow's address is the editor's, so going to the editor from it stacks nothing.
      if (replace || here === to.page || (here === "workflow" && to.page === "editor"))
        window.history.replaceState({ ...window.history.state, dagweave: window.history.state?.dagweave }, "", url);
      else window.history.pushState({ dagweave: true }, "", url);
      showRoute(to);
    },
    [showRoute],
  );
  // Closing steps back when the app pushed this page, so Back doesn't reopen it.
  const leave = useCallback(
    (to: Route) => {
      if (window.history.state?.dagweave) window.history.back();
      else navigate(to, true);
    },
    [navigate],
  );
  useEffect(() => {
    const onPop = () => {
      const route = parseRoute(window.location.pathname, window.location.search);
      if (backGuard.ask && route.page !== "triggers") {
        backGuard.ask(() => window.history.back());
        return;
      }
      showRoute(route);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [showRoute]);
  const { route, under } = nav;
  // Signed in at "/" with no draft in progress, the home is the workflows list, not a blank canvas.
  // A path of its own (a run link, a workflow) is kept: signing in comes back to it.
  useEffect(() => {
    if (auth.mode !== "authed" || window.location.pathname !== "/" || window.location.search) return;
    try {
      if ((JSON.parse(localStorage.getItem(DRAFT_KEY) ?? "null") as IR | null)?.nodes?.length) return;
    } catch {
      /* corrupt draft: treat as none */
    }
    navigate({ page: "workflows" }, true);
    // Once, on the first load: New workflow and Close workflow come back to "/" on purpose.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  // The editor stays mounted under every page, so the canvas and its draft survive.
  const view = under.page === "runs" ? "runs" : "editor";
  // Clusters has a settings path so an email or a hint can link to it, and is still its own panel.
  const showClustersPage = under.page === "settings" && under.pane === CLUSTERS_PANE;
  const showSettings = under.page === "settings";
  const showWorkflows = under.page === "workflows";
  const showTriggers = under.page === "triggers";
  const showAnalysis = under.page === "analysis";
  const viewingRunId = route.page === "run" ? route.runId : null;
  // The team an operator's /admin?team= link opens the admin screen on.
  const [adminTeamId, setAdminTeamId] = useState<string | undefined>();
  // Set when Connectors is opened as the just-in-time step off Run (no connector
  // can serve the run yet), so the modal frames enrollment as "connect to run".
  const [connectIntent, setConnectIntent] = useState(false);
  // The run currently painting live status onto the canvas (the primary run
  // surface), or null when no run is streaming.
  const [canvasRun, setCanvasRun] = useState<{ runId: string; source: string; machine?: string } | null>(
    null,
  );
  // The live per-node phases + focus the CanvasRun overlay feeds to the node cards
  // through RunOverlayContext. Kept out of node.data so a frame never re-fires the
  // compile / autosave / draft effects that key on `nodes`.
  const overlayStore = useMemo(() => createRunOverlayStore(), []);
  // A boolean, so the editor wakes twice a run and not on every frame.
  const runActive = useSyncExternalStore(
    overlayStore.subscribe,
    () => overlayStore.get().active,
    () => false,
  );
  const openRun = useCallback((id: string) => navigate({ page: "run", runId: id }), [navigate]);
  // Every link to Clusters goes through its path, so each one is also a URL.
  const openClusters = useCallback(() => navigate({ page: "settings", pane: CLUSTERS_PANE }), [navigate]);
  // Connecting a cluster is a step of Run, and the Clusters page says so while it holds the intent.
  const openConnectIntent = useCallback(() => {
    setConnectIntent(true);
    navigate({ page: "settings", pane: CLUSTERS_PANE });
  }, [navigate]);
  const openAddSource = useCallback(() => {
    setAddSourceIntent(true);
    navigate({ page: "settings", pane: CLUSTERS_PANE });
  }, [navigate]);
  // A phone gets runs and no canvas, so the editor is a notice there.
  const narrow = useNarrow();
  // The workflow whose Run from a phone was queued, until dismissed or the page changes.
  const [queuedFrom, setQueuedFrom] = useState<string | null>(null);
  useEffect(() => setQueuedFrom(null), [route.page]);
  const [showStartRun, setShowStartRun] = useState(false);
  // The question the canvas is waiting on: clearing it, or naming a template.
  const [confirming, setConfirming] = useState<(Confirmation & { closed?: () => void }) | null>(null);
  const [naming, setNaming] = useState<{ proceed: () => void } | null>(null);
  const [prompting, setPrompting] = useState<PromptRequest | null>(null);
  // A persistent, dismissible run-attempt error shown on the canvas: why the
  // workflow can't run (a compile or validation error, or a dispatch failure), so
  // the author sees the specific problem and not a vanishing toast of raw Argo
  // output. Cleared on the next Run attempt or on dismiss.
  const [runError, setRunError] = useState<string | null>(null);
  // Why the autosaved draft did not come back. Never auto-cleared, unlike runError.
  const [draftError, setDraftError] = useState<string | null>(null);
  // Whether the run-error banner is showing the validity message (as opposed to a
  // real dispatch failure). Only the validity banner is auto-retracted when the
  // workflow becomes valid again; a dispatch error stays pinned until the author
  // dismisses it.
  const [runErrorFromValidity, setRunErrorFromValidity] = useState(false);
  // Opened from the error marker and not by pressing Run.
  const [runErrorAsked, setRunErrorAsked] = useState(false);
  // The "test with sample data" drawer: whether it is open, and
  // the last pasted sample so "edit sample & re-test" reopens on the same sample.
  const [showTestPanel, setShowTestPanel] = useState(false);
  const [showShare, setShowShare] = useState(false);
  // What the last import onto the canvas left out; keys is null when the server couldn't tell.
  const [importDropped, setImportDropped] = useState<{ name: string; keys: string[] | null } | null>(null);
  const [testSample, setTestSample] = useState("");
  // Whether this instance has any published marketplace listings. Fetched once at
  // mount; when false the library hides its Marketplace tab and does not dead-end
  // on an empty gallery. Any error counts as none.
  const [marketplaceHasListings, setMarketplaceHasListings] = useState(false);
  // The workflow whose Runs view is open, or null when closed.
  const [executionsFor, setExecutionsFor] = useState<{
    id: string;
    name: string;
  } | null>(null);
  // Opens a workflow in the editor from wherever it was named.
  const openWorkflow = useCallback(
    (id: string) => {
      setExecutionsFor(null);
      navigate({ page: "workflow", workflowId: id });
    },
    [navigate],
  );
  // A step chosen (via the picker or a drop) that needs required config before
  // it's committed. afterNodeId, when set, wires a run-after edge from that node
  // to the new step once configured.
  const [pendingDrop, setPendingDrop] = useState<{
    typeId: string;
    position: { x: number; y: number };
    afterNodeId?: string;
    catalog?: NodeType;
  } | null>(null);
  const pendingType = pendingDrop ? (pendingDrop.catalog ?? typesMap[pendingDrop.typeId]) : undefined;
  // The open command palette. The empty canvas opens "trigger" (triggers only) or
  // "first" (steps only, placed as the first node); a node's "+" opens "step",
  // ranked after that node.
  const [picker, setPicker] = useState<
    | { mode: "trigger" }
    | { mode: "first" }
    | { mode: "step"; afterNodeId: string }
    | null
  >(null);

  // Keep the latest nodes + edges available to imperative callbacks.
  const nodesRef = useRef<RFNode[]>(nodes);
  nodesRef.current = nodes;
  const edgesRef = useRef<RFEdge[]>(edges);
  edgesRef.current = edges;
  const drillStackRef = useRef<DrillFrame[]>(drillStack);
  drillStackRef.current = drillStack;
  // The root graph the whole workflow serializes to: at the root it is the live
  // canvas; while drilled into a subflow it is the live inner graph folded back up
  // through the stack. Save/compile/autosave use this, so an edited subflow persists
  // even mid-drill. Memoized so the compile/autosave effects don't re-fire every
  // render.
  const root = useMemo(
    () => collapseDrill(drillStack, nodes, edges),
    [drillStack, nodes, edges],
  );
  // What the canvas draws: the edges, plus a line for each step an expression
  // reads. Those lines are worked out here and never join the edges state.
  const shownEdges = useMemo(() => {
    const refs = referenceEdges(nodes, edges);
    return refs.length ? [...edges, ...refs] : edges;
  }, [nodes, edges]);
  // Set late in the render, once it is known whether a modal owns the keyboard.
  const undoKeysRef = useRef(false);
  const { reset: resetHistory } = useGraphHistory(
    nodes,
    edges,
    setNodes,
    setEdges,
    `${canvasGen}:${drillStack.length}`,
    undoKeysRef,
  );
  // The steps the last delete removed, offered back by the toast until the canvas is swapped.
  const [lastDeleted, setLastDeleted] = useState<{
    nodes: RFNode[];
    edges: RFEdge[];
    at: string;
  } | null>(null);
  const onNodesDelete = useCallback(
    (gone: RFNode[]) => {
      const ids = new Set(gone.map((n) => n.id));
      setLastDeleted({
        nodes: gone,
        edges: edgesRef.current.filter((e) => ids.has(e.source) || ids.has(e.target)),
        at: `${canvasGen}:${drillStack.length}`,
      });
    },
    [canvasGen, drillStack.length],
  );
  useEffect(() => {
    if (!lastDeleted) return;
    const t = window.setTimeout(() => setLastDeleted(null), 8000);
    return () => window.clearTimeout(t);
  }, [lastDeleted]);
  const undoDelete = useCallback(() => {
    if (!lastDeleted) return;
    const g = restoreDeleted(nodesRef.current, edgesRef.current, lastDeleted.nodes, lastDeleted.edges);
    setNodes(g.nodes);
    setEdges(g.edges);
    setLastDeleted(null);
  }, [lastDeleted, setNodes, setEdges]);
  // Keyed by catalog id, which a catalog-ref node names in config.itemId.
  const catalogMap = useMemo(() => indexNodeTypes(catalogItems), [catalogItems]);
  // Author-facing required-field validity. The live compiler only rejects
  // structural graphs and some empty fields (a container with no image), and its
  // error arrives late and maps to no node; other schema-required fields left
  // empty may raise nothing. Derive the missing-required signal from each node
  // type's config schema, naming the offending step and field, for the validity
  // pill and pre-run block. A catalog step declares its required params in the
  // item, not the registry.
  const missingRequired = useMemo(
    () => nodesMissingRequired(root.nodes, typesMap, catalogMap, root.edges),
    [root, typesMap, catalogMap],
  );
  const requiredError = useMemo(
    () => requiredFieldMessage(missingRequired),
    [missingRequired],
  );
  // The Inspector sees one node at a time, so this graph walk happens here.
  const unusedClaims = useMemo(
    () =>
      unusedWorkflowClaims(
        settings.resourceClaims,
        root.nodes,
        settings.podSpecPatch,
      ),
    [settings.resourceClaims, settings.podSpecPatch, root.nodes],
  );
  // The single validity signal the inline pill + pre-run block key on. A hard
  // compile error takes priority (a graph that won't compile can never run,
  // whatever its fields); otherwise the softer missing-required-field message.
  const validityError = yamlError ?? requiredError;
  // The offending nodes to light up on the canvas while a run attempt is blocked by
  // a required-field validity error. Empty unless a run was attempted and blocked
  // (runErrorFromValidity), since flagging every empty field mid-build would be
  // noise. The steps in missingRequired stay marked when a compile error
  // (yamlError) arrives as well; a compile error alone marks no step, as it
  // carries no per-node mapping. Cleared with the run-error banner when the
  // workflow becomes valid again.
  const blockedNodes = useMemo<Record<string, string>>(() => {
    if (!runError || !runErrorFromValidity) return EMPTY_RUN_BLOCK;
    const m: Record<string, string> = {};
    for (const mr of missingRequired) {
      if (!(mr.nodeId in m)) m[mr.nodeId] = mr.unfed ? `Connect ${mr.fieldTitle}` : `Add ${mr.fieldTitle.toLowerCase()}`;
    }
    return m;
  }, [runError, runErrorFromValidity, missingRequired]);
  // Guards autosave from clobbering the stored draft with the initial empty
  // canvas before the draft has been restored.
  const hydratedRef = useRef(false);
  // Latest workflowId available to the debounced autosave without re-arming it.
  const workflowIdRef = useRef(workflowId);
  workflowIdRef.current = workflowId;
  const canvasGenRef = useRef(canvasGen);
  canvasGenRef.current = canvasGen;
  // Lets onLoad read the summary's readOnly flag without taking the list as a dep.
  const workflowsRef = useRef(workflows);
  workflowsRef.current = workflows;
  // Serialises autosaves so a create in flight can't spawn a second create; a
  // change during a save sets the dirty flag so the tail state still persists.
  const savingRef = useRef(false);
  const dirtyRef = useRef(false);
  // Set when a load/import/new swaps the canvas wholesale, so the autosave that
  // the swap triggers is skipped (loading isn't an edit worth re-persisting).
  const skipAutosaveRef = useRef(false);
  // The document as last loaded or saved, so a save with nothing changed is not sent.
  const lastSavedRef = useRef<string | null>(null);
  const serverCopyRef = useRef<ServerCopy | null>(null);
  const noteServerCopy = useCallback((c: ServerCopy | null) => {
    serverCopyRef.current = c;
    try {
      if (c) localStorage.setItem(DRAFT_SERVER_KEY, JSON.stringify(c));
      else localStorage.removeItem(DRAFT_SERVER_KEY);
    } catch {
      /* storage unavailable: not fatal */
    }
  }, []);
  // Set when a save was refused because the workflow changed elsewhere.
  const [saveConflict, setSaveConflict] = useState(false);
  // A linked workflow is never autosaved; edits leave through Push to Git.
  const [gitLink, setGitLink] = useState<GitLink | null>(null);
  const [gitOpenedHash, setGitOpenedHash] = useState("");
  const [gitEdited, setGitEdited] = useState(false);
  // The document the last pull request carried, so the banner knows the canvas is already in it.
  const gitPushedRef = useRef<string | null>(null);
  const [gitPushed, setGitPushed] = useState(false);
  // Why the last push failed, until one works or the file is reloaded.
  const [gitPushError, setGitPushError] = useState<string | null>(null);
  // The workflow whose Git link has been looked up, so "Not linked" never flashes before a link arrives.
  const [gitLookedUp, setGitLookedUp] = useState("");
  // The id in the URL (or a stale link) names a workflow the API has no row for.
  const [workflowMissing, setWorkflowMissing] = useState(false);
  // The open call failed for a reason other than "no such workflow".
  const [openFailure, setOpenFailure] = useState<{ id: string; error: unknown } | null>(null);
  // A run id in the URL that the API has no row for.
  const [missingRun, setMissingRun] = useState<string | null>(null);
  const missingRunHeadingRef = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (missingRun) missingRunHeadingRef.current?.focus();
  }, [missingRun]);
  const missingHeadingRef = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (workflowMissing) missingHeadingRef.current?.focus();
  }, [workflowMissing]);
  const linked = gitLink && workflowId && gitLink.workflowId === workflowId ? gitLink : null;
  const gitLinkedRef = useRef(false);
  useEffect(() => {
    gitLinkedRef.current = !!linked;
  }, [linked]);
  // Shows a link found after the canvas opened, against the file the draft was opened at when it's known.
  const adoptGitLink = useCallback((link: GitLink) => {
    gitLinkedRef.current = true;
    setGitLink(link);
    const copy = serverCopyRef.current;
    setGitOpenedHash((copy?.id === link.workflowId ? copy.gitHash : undefined) ?? link.contentHash);
  }, []);

  // --- Load node types + saved workflows on mount ------------------------
  // The link in an ask's email: /admin?team=<id> opens the admin screen on that team.
  const teams = useTeams(auth.mode === "authed");
  const superadmin = auth.mode === "authed" && !!auth.user?.isSuperadmin;
  const me: Viewer =
    auth.mode === "authed" && auth.user?.email ? { status: "authed", email: auth.user.email } : { status: "disabled" };
  useEffect(() => {
    const team = new URLSearchParams(window.location.search).get("team");
    if (!superadmin || !team || !/^\/admin\/?$/.test(window.location.pathname)) return;
    window.history.replaceState(null, "", "/");
    setAdminTeamId(team);
    navigate({ page: "settings", pane: "admin" });
  }, [superadmin, navigate]);

  // Probe the marketplace once at mount so the library can hide its Marketplace tab
  // when the gallery is empty. One cheap call (limit 1), cached in state, no polling;
  // any error just leaves it hidden.
  useEffect(() => {
    let alive = true;
    void api
      .marketplaceListings({ limit: 1 })
      .then((l) => {
        if (alive) setMarketplaceHasListings(l.length > 0);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  useEffect(() => {
    let alive = true;
    // Restore the autosaved draft once node types are known (fromIR needs them).
    const hydrate = (map: NodeTypeMap, catMap: NodeTypeMap) => {
      try {
        const raw = localStorage.getItem(DRAFT_KEY);
        if (!raw) return;
        const ir = drawableIR(JSON.parse(raw));
        if (!ir.nodes.length) return;
        const { nodes: n, edges: ed } = fromIR(ir, map, catMap);
        setNodes(n);
        setEdges(ed);
        setDrillStack([]);
        setName(ir.name || "Untitled workflow");
        setParams(ir.params ?? []);
        setSettings(ir.settings ?? {});
        setKind(ir.kind ?? "WorkflowTemplate");
        setCron(ir.cron ?? {});
        setGenerateName(ir.generateName ?? "");
        setCarried(carriedFrom(ir));
        setWorkflowId(ir.workflowId || "");
        try {
          serverCopyRef.current = JSON.parse(localStorage.getItem(DRAFT_SERVER_KEY) ?? "null") as ServerCopy | null;
        } catch {
          /* no record of the server copy; saves go unguarded */
        }
        // Restoring a saved draft isn't an edit, so it triggers no server save. One the server
        // never took is kept on the canvas over the server's copy, and saved.
        const unsaved = localStorage.getItem(DRAFT_UNSAVED_KEY) !== null;
        if (unsaved) openedRef.current = ir.workflowId || "";
        else skipAutosaveRef.current = true;
        setCanvasGen((g) => g + 1);
        if (ir.workflowId && !unsaved) setSaveState("saved");
        // The draft doesn't carry the Git link, and without it every edit goes to
        // a save the server refuses, so it's asked for the way onLoad does.
        const id = ir.workflowId;
        if (id) {
          void (async () => {
            let link = await api.workflowGitLink(id).catch(() => null);
            if (link) link = await api.syncWorkflowGitLink(id).catch(() => link);
            if (alive && link) adoptGitLink(link);
            if (alive) setGitLookedUp(id);
          })();
        }
      } catch (e) {
        // Moved, not dropped: the autosave effect overwrites DRAFT_KEY 500ms from here.
        try {
          const held = localStorage.getItem(DRAFT_KEY);
          if (held) localStorage.setItem(DRAFT_HELD_KEY, held);
        } catch {
          /* storage unavailable, so there is nowhere to hold it */
        }
        setDraftError(e instanceof Error ? e.message : String(e));
      }
    };
    // The catalog is optional: a failure just leaves the "Catalog" picker group
    // empty. Fetched alongside node types so the draft hydrate can resolve a
    // catalog-ref node's label from it.
    const catalogP = api.catalog().catch(() => [] as NodeType[]);
    api
      .getNodeTypes()
      .then(async (types) => {
        const cat = await catalogP;
        if (!alive) return;
        const map = indexNodeTypes(types);
        const catMap = indexNodeTypes(cat);
        setNodeTypeList(types);
        setTypesMap(map);
        setCatalogItems(cat);
        hydrate(map, catMap);
        hydratedRef.current = true;
      })
      .catch(async (e: unknown) => {
        const cat = await catalogP;
        if (!alive) return;
        const map = indexNodeTypes(FALLBACK_NODE_TYPES);
        const catMap = indexNodeTypes(cat);
        setNodeTypeList(FALLBACK_NODE_TYPES);
        setTypesMap(map);
        setCatalogItems(cat);
        hydrate(map, catMap);
        hydratedRef.current = true;
        setLoadError(e);
      });
    // The IR schema drives the NodeAdvanced form. On failure the advanced
    // section just stays hidden (the rest of the Inspector is unaffected).
    api
      .getIrSchema()
      .then((schema) => {
        if (!alive) return;
        const defs = (schema.$defs ?? {}) as Record<string, RJSFSchema>;
        const nodeAdvanced = defs.nodeAdvanced;
        if (nodeAdvanced) {
          setAdvancedSchema({ ...nodeAdvanced, $defs: defs });
        }
      })
      .catch(() => {
        /* advanced form stays hidden */
      });
    api
      .listWorkflows()
      .then((w) => {
        if (!alive) return;
        setWorkflows(w);
        setWorkflowsLoaded(true);
        setWorkflowsUnread(false);
      })
      .catch(() => alive && setWorkflowsUnread(true));
    api
      .listConnectors()
      .then((c) => alive && setConnectors(c))
      .catch(() => alive && setConnectorsUnread(true));
    api
      .listMachines()
      .then((m) => alive && setMachines(m.mine))
      .catch(() => {});
    // The user's referenceable templates populate the "My Templates" picker group.
    // Referenceable = latest version published (author intent) OR vetted (dagweave
    // curation, e.g. catalog building blocks).
    api
      .templates()
      .then((all) => alive && setTemplateEntries(all))
      .catch(() => {
        /* templates backend may be offline */
      });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const createNode = useCallback(
    (
      typeId: string,
      position: { x: number; y: number },
      config: Record<string, unknown>,
      afterNodeId?: string,
      // A catalog-ref node has no registry meta; its caller supplies the label +
      // (empty) ports directly. Registry nodes look their meta up in typesMap.
      metaOverride?: { label: string; ports: NodeType["ports"] },
    ) => {
      const meta = metaOverride ?? typesMap[typeId];
      if (!meta) return;
      // A new script or container step passes no files until an edge says so (see registry.DropUnusedFiles).
      if (typeId === "run-script" || typeId === "run-container") config = { ...config, noFiles: true };
      // Ports the config declares are drawn too, as they are after a reload.
      const ports = portsForConfig(meta.ports, config);
      const newNode: RFNode = {
        id: genId("node"),
        type: "workflow",
        position,
        data: { typeId, label: meta.label, ports, config },
      };
      setNodes((nds) => nds.concat(newNode));
      // Wire the new step to the node it follows (see edgesForNewStep).
      if (afterNodeId) {
        const src = nodesRef.current.find((n) => n.id === afterNodeId);
        const wired = edgesForNewStep(
          afterNodeId,
          newNode.id,
          src?.data.ports,
          ports,
          passThroughPorts(src, typesMap[src?.data.typeId ?? ""]?.ports, edgesRef.current),
        );
        setEdges((eds) => eds.concat(wired));
      }
      revealNewNode(newNode.id, getViewport, setViewport);
      return newNode.id;
    },
    [typesMap, setNodes, setEdges, getViewport, setViewport],
  );

  // Opens the Inspector on a step just placed, marked in React Flow's state as placeTrigger does.
  const selectPlaced = useCallback(
    (id: string | undefined) => {
      if (!id) return;
      setNodes((nds) =>
        nds.map((n) =>
          n.id === id ? { ...n, selected: true } : n.selected ? { ...n, selected: false } : n,
        ),
      );
      setSelectedNodeId(id);
    },
    [setNodes],
  );

  // Sync a trigger node's subtype to the workflow-level config it maps to:
  // schedule -> CronWorkflow (+ cron), webhook/manual -> a plain workflow. The
  // trigger node itself never enters the IR (toIR strips it).
  const changeTriggerKind = useCallback(
    (nodeId: string, triggerKind: TriggerKind) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId
            ? { ...n, data: { ...n.data, triggerKind } }
            : n,
        ),
      );
      setKind(triggerKind === "schedule" ? "CronWorkflow" : "WorkflowTemplate");
    },
    [setNodes],
  );

  // Place the entry trigger node at the canvas centre and select it so its config
  // panel opens.
  const placeTrigger = useCallback(
    (triggerKind: TriggerKind) => {
      const el = document.querySelector(".canvas-wrap");
      const rect = el?.getBoundingClientRect();
      const center = rect
        ? screenToFlowPosition({
            x: rect.x + rect.width / 2,
            y: rect.y + Math.min(rect.height / 2, 180),
          })
        : { x: 0, y: 0 };
      const node = makeTriggerNode(triggerKind, center);
      // Mark it selected in React Flow's own state (and not just our selectedNodeId)
      // so onSelectionChange doesn't immediately clear it; that is what opens the
      // trigger config panel.
      setNodes((nds) =>
        nds.map((n) => (n.selected ? { ...n, selected: false } : n)).concat({
          ...node,
          selected: true,
        }),
      );
      setKind(triggerKind === "schedule" ? "CronWorkflow" : "WorkflowTemplate");
      setSelectedNodeId(node.id);
    },
    [screenToFlowPosition, setNodes],
  );

  // Where a picked node lands: below afterNodeId (with room for siblings) when set,
  // else the canvas centre. Shared by every way of picking a step.
  const nodeDropPosition = useCallback(
    (afterNodeId?: string): { x: number; y: number } => {
      if (afterNodeId) {
        const src = nodesRef.current.find((n) => n.id === afterNodeId);
        const base = src?.position ?? { x: 0, y: 0 };
        // A card grows with its conditions, loops and ports, so leave the gap under its real height.
        const y = base.y + Math.max(ROW, (src?.measured?.height ?? 0) + 64);
        return freeSpot({ x: base.x, y }, nodesRef.current);
      }
      const el = document.querySelector(".canvas-wrap");
      const rect = el?.getBoundingClientRect();
      return rect
        ? screenToFlowPosition({
            x: rect.x + rect.width / 2,
            y: rect.y + Math.min(rect.height / 2, 180),
          })
        : { x: 0, y: 0 };
    },
    [screenToFlowPosition],
  );

  // Add a step after `afterNodeId`. Routes through the config dialog when the
  // step type declares required config, else commits immediately; either way it
  // wires the run-after edge.
  const addStepAfter = useCallback(
    (afterNodeId: string, typeId: string) => {
      const meta = typesMap[typeId];
      if (!meta) return;
      const position = nodeDropPosition(afterNodeId);
      const schema = meta.configSchema as RJSFSchema;
      const required = Array.isArray(schema?.required) && schema.required.length > 0;
      if (required) {
        setPendingDrop({ typeId, position, afterNodeId });
        return;
      }
      createNode(typeId, position, {}, afterNodeId);
    },
    [typesMap, createNode, nodeDropPosition],
  );

  // Place a step directly (no trigger) at the canvas centre: the "start with a
  // step" path from the empty canvas. A workflow with steps and no trigger node
  // compiles to a plain WorkflowTemplate (toIR strips triggers; there are none).
  const placeStep = useCallback(
    (typeId: string) => {
      const meta = typesMap[typeId];
      if (!meta) return;
      const el = document.querySelector(".canvas-wrap");
      const rect = el?.getBoundingClientRect();
      const position = rect
        ? screenToFlowPosition({
            x: rect.x + rect.width / 2,
            y: rect.y + Math.min(rect.height / 2, 180),
          })
        : { x: 0, y: 0 };
      const schema = meta.configSchema as RJSFSchema;
      const required = Array.isArray(schema?.required) && schema.required.length > 0;
      if (required) {
        setPendingDrop({ typeId, position });
        return;
      }
      createNode(typeId, position, {});
    },
    [typesMap, createNode, screenToFlowPosition],
  );

  // Flash a transient one-line status message in the top bar.
  // A sticky message (a failure) stays until dismissed or replaced; the timer of an earlier flash must not clear it.
  const statusTimerRef = useRef<number | undefined>(undefined);
  const [statusTitle, setStatusTitle] = useState<string | null>(null);
  const flashStatus = useCallback((msg: string, sticky = false, full?: string) => {
    window.clearTimeout(statusTimerRef.current);
    setStatus(msg);
    setStatusTitle(full ?? null);
    if (!sticky) statusTimerRef.current = window.setTimeout(() => setStatus(null), 4000);
  }, []);

  // Re-pull the referenceable templates after a publish so the new WFT appears in
  // "My Templates" without a reload.
  const refreshUserTemplates = useCallback(async () => {
    try {
      setTemplateEntries(await api.templates());
    } catch {
      /* keep the current list on a transient failure */
    }
  }, []);

  // Fetch (and cache) a referenced user WFT's body by its minted name: the
  // entrypoint, params form and YAML the reference node shows. Deduped: an in-flight
  // or already-cached fetch is reused, so selecting or placing a ref node never
  // double fetches. Returns null on failure (the ref node then shows no body/params).
  const ensureUserTemplate = useCallback(
    (name: string): Promise<TemplateBody | null> => {
      const cached = userTemplateBodiesRef.current[name];
      if (cached) return Promise.resolve(cached);
      const inflight = userTemplateInflightRef.current[name];
      if (inflight) return inflight;
      const p = api
        .templateBody(name)
        .then((tb) => {
          setUserTemplateBodies((m) => ({ ...m, [name]: tb }));
          return tb;
        })
        .catch(() => null)
        .finally(() => {
          delete userTemplateInflightRef.current[name];
        });
      userTemplateInflightRef.current[name] = p;
      return p;
    },
    [],
  );

  // Drop a catalog item as a catalog-ref node. Unlike a registry step it carries
  // only the authored identity (itemId + semver + empty params) and no wftName or
  // template; the server resolves those at save time (resolveCatalogRefs). Params
  // start empty and are filled in the Inspector (the item's configSchema), so the
  // required-config dialog is skipped. When afterNodeId is set the node lands
  // below that step with a run-after edge, else at the canvas centre.
  const placeCatalogNode = useCallback(
    (item: NodeType, afterNodeId?: string) => {
      const position = nodeDropPosition(afterNodeId);
      const schema = item.configSchema as RJSFSchema;
      if (Array.isArray(schema?.required) && schema.required.length > 0) {
        setPendingDrop({ typeId: CATALOG_REF_TYPE, position, afterNodeId, catalog: item });
        return;
      }
      createNode(
        CATALOG_REF_TYPE,
        position,
        catalogRefConfig(item, {}),
        afterNodeId,
        { label: item.label, ports: { inputs: [], outputs: item.ports?.outputs ?? [] } },
      );
    },
    [createNode, nodeDropPosition],
  );

  // Drop a user's published WorkflowTemplate as a catalog-ref node that references
  // it directly (config.wftName = the minted base-vN, no itemId), an already-resolved
  // reference the resolve seam leaves untouched. The entrypoint (config.template)
  // comes from the fetched WFT body; params start empty and are filled in the
  // Inspector from the WFT's declared inputs.
  const placeUserTemplateNode = useCallback(
    async (entry: TemplateEntry, afterNodeId?: string) => {
      const latest = entry.versions[entry.versions.length - 1];
      if (!latest) return;
      const tb = await ensureUserTemplate(latest.name);
      if (!tb) {
        flashStatus("Couldn't load that WorkflowTemplate.");
        return;
      }
      // Scope rides on the body's kind: a reference node has no scope control of its own.
      const id = createNode(
        CATALOG_REF_TYPE,
        nodeDropPosition(afterNodeId),
        {
          wftName: latest.name,
          template: tb.entrypoint,
          params: {},
          ...(tb.kind === "ClusterWorkflowTemplate" ? { clusterScope: true } : {}),
        },
        afterNodeId,
        { label: entry.base, ports: { inputs: [], outputs: [] } },
      );
      selectPlaced(id);
    },
    [createNode, nodeDropPosition, ensureUserTemplate, flashStatus, selectPlaced],
  );

  // A second step with the same settings, run after whatever the first one runs after.
  const duplicateStep = useCallback(
    (nodeId: string) => {
      const src = nodesRef.current.find((n) => n.id === nodeId);
      if (!src) return;
      const nameOf = (n: RFNode) => stepDisplayName(n.id, n.data, n.data.label);
      const copyId = genId("node");
      const copyName = uniqueStepName(`${nameOf(src)} copy`, nodesRef.current.map(nameOf));
      setNodes((nds) =>
        nds.concat({
          id: copyId,
          type: src.type,
          position: freeSpot(src.position, nds, Math.max(ROW, src.measured?.height ?? 0)),
          data: { ...structuredClone(src.data), label: copyName, name: copyName },
        }),
      );
      setEdges((eds) =>
        eds.concat(
          eds
            .filter((e) => e.target === nodeId)
            .map((e) => ({ ...e, id: genId("edge"), target: copyId, selected: false })),
        ),
      );
      revealNewNode(copyId, getViewport, setViewport);
      selectPlaced(copyId);
      flashStatus(...subjectFlash("Duplicated", nameOf(src)));
    },
    [setNodes, setEdges, getViewport, setViewport, selectPlaced, flashStatus],
  );

  // Re-pull node types so versions minted by a registry compile (publishing a
  // WorkflowTemplate) show up in the palette and the version picker without a
  // reload. Keeps the current types on a transient failure.
  const refreshNodeTypes = useCallback(async () => {
    try {
      const types = await api.getNodeTypes();
      setNodeTypeList(types);
      setTypesMap(indexNodeTypes(types));
    } catch {
      // ignore; the existing types stay in place
    }
  }, []);

  // Publish the current canvas as a named, reusable WorkflowTemplate. Compiled as a
  // WorkflowTemplate regardless of any trigger on the canvas, since the referenceable
  // artifact is always a WFT. The server mints a referenceable base-vN; on success it
  // appears in "My Templates".
  const onPublishTemplate = useCallback(() => {
    // Fold any open subflow drill-in back up so the published template is the
    // whole root workflow, not just the inner graph currently on screen.
    const rootGraph = collapseDrill(
      drillStackRef.current,
      nodesRef.current,
      edgesRef.current,
    );
    const stepCount = rootGraph.nodes.filter(
      (n) => n.type !== TRIGGER_NODE_TYPE,
    ).length;
    if (stepCount === 0) {
      flashStatus("Add a step before publishing a WorkflowTemplate.");
      return;
    }
    void api
      .listTeams()
      .catch(() => null)
      .then((t) => {
        const team = t?.teams.find((x) => x.id === t.activeTeamId);
        const who = team?.name || "this team";
        setPrompting({
          title: "Publish as WorkflowTemplate",
          body: `Saves the ${stepCount} ${stepCount === 1 ? "step" : "steps"} on this canvas as a reusable WorkflowTemplate.`,
          label: "WorkflowTemplate name",
          initial: name,
          action: "Publish",
          choices: {
            legend: "Who can use it",
            options: [
              { value: "private", label: `Only ${who}`, hint: `Anyone working in ${who} can add it as a step.` },
              // Team visibility only reaches further when its members belong to other teams too.
              ...(team && (t?.teams.length ?? 0) > 1
                ? [
                    {
                      value: "team",
                      label: `${who}'s members, in their other teams too`,
                      hint: `Members of ${who} can add it as a step from any team they're in. It stays ${who}'s.`,
                    },
                  ]
                : []),
              {
                value: "marketplace",
                label: "List it in the marketplace",
                hint: `It shows in the Library's Marketplace tab, but only to members of ${who}, who can install a copy into their other teams.`,
              },
              ...(team?.organisation
                ? [
                    {
                      value: "organisation",
                      label: `Everyone in ${team.organisation.name}`,
                      hint: `It shows in the Library's Marketplace tab for every team in ${team.organisation.name}, which can install a copy.`,
                    },
                  ]
                : []),
            ],
          },
          run: async (chosen, _option, visibility) => {
            const toMarketplace = visibility === "marketplace";
            const toOrganisation = visibility === "organisation" && team?.organisation ? team.organisation.name : null;
            // A cluster template publishes as one; anything else flattens to the namespaced kind.
            const ir = toIR(
              workflowId,
              chosen,
              rootGraph.nodes,
              rootGraph.edges,
              params,
              settings,
              kind === "ClusterWorkflowTemplate" ? kind : "WorkflowTemplate",
              {},
              generateName,
              carried,
            );
            try {
              const res = await api.publishTemplate(
                chosen,
                ir,
                visibility === "team" || visibility === "marketplace" || visibility === "organisation"
                  ? visibility
                  : undefined,
              );
              await refreshUserTemplates();
              flashStatus(
                toOrganisation
                  ? `Published ${res.name} to the marketplace for everyone in ${toOrganisation}.`
                  : toMarketplace
                  ? `Published ${res.name} to the marketplace. Only members of ${who} see the listing.`
                  : visibility === "team"
                    ? `Published ${res.name}. Members of ${who} can use it from their other teams too.`
                    : `Published ${res.name}. Add it as a step from My WorkflowTemplates in the step picker.`,
              );
            } catch (e) {
              flashStatus(`Couldn't publish. ${e instanceof Error ? e.message : String(e)}`);
            }
          },
        });
      });
  }, [name, workflowId, params, settings, kind, generateName, carried, refreshUserTemplates, flashStatus]);

  // --- Connection validation --------------------------------------------
  const isValidConnection: IsValidConnection<RFEdge> = useCallback(
    (c: Connection | RFEdge) => {
      if (
        classifyConnection(
          nodesRef.current,
          typesMap,
          c.source,
          c.sourceHandle,
          c.target,
          c.targetHandle,
        ) === null
      ) {
        return false;
      }
      return !wouldCreateCycle(edgesRef.current, c.source, c.target);
    },
    [typesMap],
  );

  const onConnect: OnConnect = useCallback(
    (c: Connection) => {
      const kind = classifyConnection(
        nodesRef.current,
        typesMap,
        c.source,
        c.sourceHandle,
        c.target,
        c.targetHandle,
      );
      if (!kind) return;
      if (wouldCreateCycle(edgesRef.current, c.source, c.target)) return;
      const edge: RFEdge = {
        id: genId("edge"),
        source: c.source,
        target: c.target,
        sourceHandle: c.sourceHandle,
        targetHandle: c.targetHandle,
        data: { kind },
        ...edgeVisual(kind),
      };
      setEdges((eds) => addEdge(edge, eds));
    },
    [typesMap, setEdges],
  );

  // The one-click fix for an expression that reads a step running too late: the
  // same run-after edge a drag from the bottom handle draws.
  const onRunAfter = useCallback(
    (nodeId: string, step: string) => {
      const src = [...stepTaskNames(nodesRef.current)].find(([, n]) => n === step)?.[0];
      if (!src) return;
      if (wouldCreateCycle(edgesRef.current, src, nodeId)) {
        flashStatus(`${step} already runs after this step, so it can't run before it too.`, true);
        return;
      }
      const edge: RFEdge = {
        id: genId("edge"),
        source: src,
        target: nodeId,
        sourceHandle: handleId("out", CONTROL_HANDLE),
        targetHandle: handleId("in", CONTROL_HANDLE),
        data: { kind: "control" },
        ...edgeVisual("control"),
      };
      setEdges((eds) => addEdge(edge, eds));
    },
    [setEdges, flashStatus],
  );

  // Arm the canvas when a drag starts: classify the source port so CSS can glow
  // compatible targets and dim the rest.
  const onConnectStart: OnConnectStart = useCallback(
    (_e, { nodeId, handleId: hid, handleType }) => {
      if (!nodeId || !hid) return;
      const kind =
        portName(hid) === CONTROL_HANDLE
          ? "control"
          : portType(
              nodesRef.current,
              typesMap,
              nodeId,
              hid,
              handleType === "source" ? "output" : "input",
            );
      setConnectFrom(kind ?? null);
    },
    [typesMap],
  );

  // On drop: disarm, and if the user hit a real-but-incompatible handle, explain
  // why instead of silently snapping back. Drops on empty canvas stay silent.
  const onConnectEnd: OnConnectEnd = useCallback(
    (event, state) => {
      setConnectFrom(null);
      if (!state || state.isValid) return;
      const from = state.fromHandle;
      const to = state.toHandle;
      if (!from || !to) return;
      const src = from.type === "source" ? from : to;
      const tgt = from.type === "source" ? to : from;
      let reason = rejectionReason(
        nodesRef.current,
        typesMap,
        src.nodeId,
        src.id,
        tgt.nodeId,
        tgt.id,
      );
      if (!reason && wouldCreateCycle(edgesRef.current, src.nodeId, tgt.nodeId)) {
        reason = "Connecting these would create a loop.";
      }
      if (!reason) return;
      const p = "changedTouches" in event ? event.changedTouches[0] : event;
      setReject({ msg: reason, x: p.clientX, y: p.clientY });
      window.setTimeout(() => setReject(null), 5000);
    },
    [typesMap],
  );

  // A user-WFT ref node (config.wftName, no itemId) has no catalog item; synthesize
  // its NodeType from the fetched body: label from the base name, and a minimal
  // object schema over the WFT's entrypoint parameters so the Inspector renders the
  // same params form path as a catalog ref (config.params). Keyed by minted name.
  const userTemplateTypes = useMemo(() => {
    const m: Record<string, NodeType> = {};
    for (const [name, tb] of Object.entries(userTemplateBodies)) {
      const properties: Record<string, unknown> = {};
      for (const p of tb.parameters) {
        properties[p.name] = {
          type: "string",
          title: p.name,
          ...(p.default !== undefined ? { default: p.default } : {}),
        };
      }
      m[name] = {
        typeId: CATALOG_REF_TYPE,
        label: baseOfWftName(name),
        ports: { inputs: [], outputs: [] },
        configSchema: { type: "object", properties },
        wft: tb.body,
      };
    }
    return m;
  }, [userTemplateBodies]);

  // --- Selected node + config editing ------------------------------------
  const selectedNode = useMemo(
    () => nodes.find((n) => n.id === selectedNodeId) ?? null,
    [nodes, selectedNodeId],
  );
  // Split trigger selection from step selection: a selected trigger opens the
  // TriggerPanel; a selected step drives the Inspector. Everything the Inspector
  // and per-node compile touch uses selectedStepNode so a trigger never leaks in.
  const selectedTrigger =
    selectedNode?.type === TRIGGER_NODE_TYPE ? selectedNode : null;
  const selectedStepNode = selectedTrigger ? null : selectedNode;
  const subflowNode = useMemo(
    () => nodes.find((n) => n.id === subflowNodeId) ?? null,
    [nodes, subflowNodeId],
  );
  // A catalog-ref node resolves its type + config schema from the catalog item named
  // by config.itemId (a dagweave catalog ref) or, for a user-WFT ref (config.wftName,
  // no itemId), from the synthesized userTemplateTypes entry; every other node looks
  // its meta up in typesMap.
  const typeOfStep = useCallback(
    (d: RFNode["data"]): NodeType | null => {
      if (d.typeId !== CATALOG_REF_TYPE) return typesMap[d.typeId] ?? null;
      const cfg = d.config as { itemId?: string; wftName?: string } | undefined;
      if (cfg?.itemId) return catalogMap[cfg.itemId] ?? null;
      if (cfg?.wftName) return userTemplateTypes[cfg.wftName] ?? null;
      return null;
    },
    [typesMap, catalogMap, userTemplateTypes],
  );
  const selectedType: NodeType | null = selectedStepNode ? typeOfStep(selectedStepNode.data) : null;
  const selectedSchema: RJSFSchema | null =
    (selectedType?.configSchema as RJSFSchema | undefined) ?? null;

  // Which version of a team WorkflowTemplate the selected step calls, and any newer published one.
  const selectedWftVersion = useMemo(() => {
    const d = selectedStepNode?.data;
    if (!d || d.typeId !== CATALOG_REF_TYPE) return null;
    const cfg = (d.config ?? {}) as { itemId?: string; wftName?: string };
    const m = cfg.wftName && !cfg.itemId ? /-v(\d+)$/.exec(cfg.wftName) : null;
    if (!m) return null;
    const current = Number(m[1]);
    const entry = templateEntries.find((t) => t.versions.some((v) => v.name === cfg.wftName));
    const newest = entry ? [...entry.versions].reverse().find((v) => v.published) : undefined;
    return { current, latest: newest && newest.version > current ? newest : null, nodeId: selectedStepNode!.id };
  }, [selectedStepNode, templateEntries]);

  // Versions can have different entrypoints, so read it again.
  const moveStepToVersion = useCallback(
    async (nodeId: string, wftName: string) => {
      const tb = await ensureUserTemplate(wftName);
      if (!tb) {
        flashStatus("Couldn't load that WorkflowTemplate.");
        return;
      }
      setNodes((nds) =>
        nds.map((n) =>
          n.id !== nodeId
            ? n
            : { ...n, data: { ...n.data, config: { ...(n.data.config ?? {}), wftName, template: tb.entrypoint } } },
        ),
      );
    },
    [ensureUserTemplate, flashStatus, setNodes],
  );

  // Upstream step outputs the "use the output of step X" picker offers for the
  // selected node's reference fields (when / loop items). Pure fn of the canvas.
  const stepOutputs = useMemo(
    () => availableOutputs(selectedStepNode?.id ?? null, nodes),
    [selectedStepNode, nodes],
  );

  const onConfigChange = useCallback(
    (nodeId: string, config: Record<string, unknown>) => {
      setNodes((nds) =>
        nds.map((n) => {
          if (n.id !== nodeId) return n;
          // Recompute ports so an output/input the author declares in config
          // surfaces as a wireable canvas port right away, preserving any handle
          // that already carries an edge.
          const ports = portsForConfig(
            typesMap[n.data.typeId]?.ports,
            config,
            incidentPortNames(edges, nodeId),
          );
          return { ...n, data: { ...n.data, config, ports } };
        }),
      );
    },
    [setNodes, typesMap, edges],
  );

  // What the exit handler and hooks can run: every template the workflow keeps but its entrypoint wrapper.
  const lifecycleTemplates = useMemo(() => {
    const names = liveTemplateNames(
      root.nodes.filter((n) => n.type !== TRIGGER_NODE_TYPE).map((n) => n.data),
      carried,
    );
    if (carried.entrypoint) names.delete(carried.entrypoint);
    return [...names].sort();
  }, [root, carried]);
  // While drilled in: the subflow on screen, and the inputs its steps can read.
  const drilledSubflow = useMemo(() => {
    const frame = drillStack[drillStack.length - 1];
    const n = frame?.nodes.find((x) => x.id === frame.nodeId);
    return n ? { name: subflowShellName(n.data.config) || n.id, inputs: subflowInputs(n.data.config) } : undefined;
  }, [drillStack]);
  // What the selected step's expressions can name: parameters, the steps before it, its loop item.
  const exprScope = useMemo(
    () =>
      expressionScope(
        selectedStepNode?.id ?? null,
        nodes,
        edges,
        params,
        drilledSubflow?.inputs.map((p) => p.name),
      ),
    [selectedStepNode, nodes, edges, params, drilledSubflow],
  );
  // Only asked for when somebody opens Try it, and once per saved workflow.
  const loadPastRunForBuilder = useMemo(() => {
    let once: Promise<PastRun | null> | null = null;
    return () => (once ??= loadPastRun(workflowId).catch(() => null));
  }, [workflowId]);

  // A wait picked from the list names the steps connected now, so it follows lines and renames.
  const wiredRef = useRef(new Map<string, string>());
  useEffect(() => {
    const next = rewireDepends(nodes, edges, wiredRef.current, `${canvasGen}:${drillStack.length}`);
    if (next === nodes) return;
    const changed = new Map(next.filter((n, i) => n !== nodes[i]).map((n) => [n.id, n.data.depends]));
    setNodes((nds) => nds.map((n) => (changed.has(n.id) ? { ...n, data: { ...n.data, depends: changed.get(n.id) } } : n)));
  }, [nodes, edges, setNodes, canvasGen, drillStack.length]);

  const onDependsChange = useCallback(
    (nodeId: string, depends: string) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId
            ? { ...n, data: { ...n.data, depends: depends || undefined } }
            : n,
        ),
      );
    },
    [setNodes],
  );

  const onWhenChange = useCallback(
    (nodeId: string, when: string) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId
            ? { ...n, data: { ...n.data, when: when || undefined } }
            : n,
        ),
      );
    },
    [setNodes],
  );

  // Replace the whole loop block at once so the three Argo loop types stay
  // mutually exclusive: whichever field the panel omits is cleared.
  const onNodeLoopChange = useCallback(
    (nodeId: string, loop: NodeLoop) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId
            ? {
                ...n,
                data: {
                  ...n.data,
                  forEach: loop.forEach,
                  withItems: loop.withItems,
                  withSequence: loop.withSequence,
                },
              }
            : n,
        ),
      );
    },
    [setNodes],
  );

  const onNodeNameChange = useCallback(
    (nodeId: string, name: string) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId
            ? { ...n, data: { ...n.data, name: name || undefined } }
            : n,
        ),
      );
    },
    [setNodes],
  );

  const onNodeAdvancedChange = useCallback(
    (nodeId: string, advanced: NodeAdvanced | undefined) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId ? { ...n, data: { ...n.data, advanced } } : n,
        ),
      );
    },
    [setNodes],
  );

  // Edit a raw-template node's verbatim manifest (the Advanced (raw) editor).
  const onNodeRawChange = useCallback(
    (nodeId: string, raw: unknown) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId ? { ...n, data: { ...n.data, raw } } : n,
        ),
      );
    },
    [setNodes],
  );

  const onNodeArgumentsChange = useCallback(
    (nodeId: string, args: unknown) => {
      setNodes((nds) =>
        nds.map((n) =>
          n.id === nodeId ? { ...n, data: { ...n.data, arguments: args } } : n,
        ),
      );
    },
    [setNodes],
  );

  // Clear the canvas selection so the Inspector shows the workflow view. Both our
  // own selectedNodeId and React Flow's per-node `selected` flag are reset.
  const deselectNode = useCallback(() => {
    setSelectedNodeId(null);
    setNodes((nds) =>
      nds.some((n) => n.selected)
        ? nds.map((n) => (n.selected ? { ...n, selected: false } : n))
        : nds,
    );
  }, [setNodes]);

  // Each bump remounts the Inspector, which is what unlatches a boundary that caught.
  const [inspectorAttempt, setInspectorAttempt] = useState(0);

  // Each bump tells the Inspector to jump to the workflow config and take focus.
  const [revealSettings, setRevealSettings] = useState(0);
  const openWorkflowSettings = useCallback(() => {
    if (under.page === "runs") navigate({ page: "editor" });
    deselectNode();
    setRevealSettings((n) => n + 1);
  }, [deselectNode, under.page, navigate]);

  // The ref card draws from its node's config, a copy of these workflow settings,
  // so a change here redraws it. Nothing is rewritten while they already agree.
  useEffect(() => {
    const ref = settings.workflowTemplateRef;
    setNodes((nds) => {
      let changed = false;
      const next = nds.map((n) => {
        if (n.data.typeId !== WORKFLOW_TEMPLATE_REF_TYPE) return n;
        const cfg = (n.data.config ?? {}) as Record<string, unknown>;
        const want = {
          ...cfg,
          name: ref?.name ?? "",
          clusterScope: ref?.clusterScope || undefined,
          entrypoint: carried.entrypoint || undefined,
          parameters: params.length ? params : undefined,
        };
        if (n.data.name === want.name && JSON.stringify(want) === JSON.stringify(cfg)) return n;
        changed = true;
        return { ...n, data: { ...n.data, name: want.name, config: want } };
      });
      return changed ? next : nds;
    });
  }, [settings.workflowTemplateRef, params, carried.entrypoint, setNodes]);

  // --- Subflow drill-in --------------------------------------------------
  // Descend into a subflow node's inner graph: suspend the current level onto the
  // stack and swap the canvas to the subflow's inner nodes/edges (built with the
  // same fromIR the top level uses). Nesting is arbitrary: a subflow inside a
  // subflow pushes another frame.
  const enterSubflow = useCallback(
    (nodeId: string) => {
      const node = nodesRef.current.find((n) => n.id === nodeId);
      if (!node || node.data.typeId !== SUBFLOW_TYPE) return;
      const inner = subflowInnerGraph(node.data.config, typesMap, catalogMap);
      setDrillStack((s) => [
        ...s,
        { nodeId, nodes: nodesRef.current, edges: edgesRef.current },
      ]);
      setNodes(inner.nodes);
      setEdges(inner.edges);
      setSelectedNodeId(null);
    },
    [typesMap, catalogMap, setNodes, setEdges],
  );

  // Pop the drill stack back to `target` frames deep (0 = root), folding the
  // current inner graph up into each parent subflow node's SubflowConfig as it
  // goes, so an edit at any depth persists on the way out. Used by every
  // breadcrumb crumb.
  const drillTo = useCallback(
    (target: number) => {
      let curN = nodesRef.current;
      let curE = edgesRef.current;
      let stack = drillStackRef.current;
      while (stack.length > target) {
        const collapsed = collapseDrill([stack[stack.length - 1]], curN, curE);
        curN = collapsed.nodes;
        curE = collapsed.edges;
        stack = stack.slice(0, -1);
      }
      setDrillStack(stack);
      setNodes(curN);
      setEdges(curE);
      setSelectedNodeId(null);
    },
    [setNodes, setEdges],
  );

  // Selects a top-level step and pans it to the middle of the pane at the same
  // zoom, coming up out of a subflow first when one is open.
  const showStep = useCallback(
    (id: string) => {
      if (!nodesRef.current.some((n) => n.id === id)) drillTo(0);
      selectPlaced(id);
      const zoom = getViewport().zoom;
      requestAnimationFrame(() => void fitView({ nodes: [{ id }], duration: 300, minZoom: zoom, maxZoom: zoom }));
    },
    [drillTo, selectPlaced, getViewport, fitView],
  );

  // --- Debounced live compile -------------------------------------------
  useEffect(() => {
    // Trigger nodes aren't tasks (toIR strips them), so compile only once there is
    // a real step; a lone trigger has nothing to emit. Compile the root workflow
    // (subflow drill-in folded up) so the YAML preview always shows the whole doc.
    const stepCount = root.nodes.filter((n) => n.type !== TRIGGER_NODE_TYPE).length;
    if (stepCount === 0) {
      setYaml("");
      setYamlError(null);
      setCompiling(false);
      return;
    }
    setCompiling(true);
    // Id off the ref, not the deps: the compiler ignores it, so the one the first autosave mints was re-running this whole compile for an identical answer.
    const ir = toIR(workflowIdRef.current, name, root.nodes, root.edges, params, settings, kind, cron, generateName, carried);
    let alive = true;
    const handle = setTimeout(() => {
      api
        .compile(ir)
        .then((res) => {
          if (!alive) return;
          setYaml(res.yaml);
          setYamlError(null);
          setCompileBusy(null);
        })
        .catch((e: unknown) => {
          if (!alive) return;
          if (e instanceof GateError && e.code === COMPUTE_BUSY_CODE) {
            setCompileBusy(e.message);
            return;
          }
          setCompileBusy(null);
          setYamlError(e instanceof Error ? e.message : String(e));
          setYamlErrorDetail(e instanceof ApiError ? (e.detail ?? null) : null);
        })
        .finally(() => {
          if (alive) setCompiling(false);
        });
    }, 400);
    return () => {
      alive = false;
      clearTimeout(handle);
    };
  }, [root, name, params, settings, kind, cron, generateName, carried]);

  const compileToRun = async () =>
    (await api.compile(toIR(workflowId, name, root.nodes, root.edges, params, settings, "Workflow", cron, generateName, carried))).yaml;

  // --- Debounced per-node compile ---------------------------------------
  // When a node is selected, compile just that node (no edges) so the panel's
  // YAML tab can show the node's own template + step instead of the whole doc.
  useEffect(() => {
    if (!selectedStepNode) {
      setNodeYaml("");
      setNodeYamlError(null);
      return;
    }
    // The compiler drops this step, so the Inspector shows the whole workflow for it.
    if (selectedStepNode.data.typeId === WORKFLOW_TEMPLATE_REF_TYPE) {
      setNodeYaml("");
      setNodeYamlError(null);
      return;
    }
    // A reference step compiles to a bare templateRef task, so the WorkflowTemplate
    // it calls follows that task when Dagweave has it: a catalog item's from the
    // vendored catalog, a user WFT's fetched on demand.
    let wft = "";
    if (selectedStepNode.data.typeId === CATALOG_REF_TYPE) {
      const cfg = selectedStepNode.data.config as
        | { itemId?: string; wftName?: string }
        | undefined;
      if (cfg?.itemId) {
        const item = catalogItems.find((c) => c.typeId === cfg.itemId);
        wft = item?.wft ?? "";
      } else if (cfg?.wftName) {
        wft = userTemplateBodies[cfg.wftName]?.body ?? "";
        if (!wft) void ensureUserTemplate(cfg.wftName);
      }
    }
    const ir = toIR(workflowId, name, [selectedStepNode], [], params, settings, kind, cron, generateName);
    let alive = true;
    const handle = setTimeout(() => {
      api
        .compile(ir)
        .then((res) => {
          if (!alive) return;
          // The compile returns a full one-node workflow doc; scope the panel
          // view to the node's own task and template(s).
          const step = extractNodeTemplates(res.yaml);
          setNodeYaml(wft ? `${step}---\n${wft}` : step);
          setNodeYamlError(null);
          setCompileBusy(null);
        })
        .catch((e: unknown) => {
          if (!alive) return;
          if (e instanceof GateError && e.code === COMPUTE_BUSY_CODE) {
            setCompileBusy(e.message);
            return;
          }
          setCompileBusy(null);
          if (wft) {
            setNodeYaml(wft);
            setNodeYamlError(null);
            return;
          }
          setNodeYamlError(e instanceof Error ? e.message : String(e));
        });
    }, 300);
    return () => {
      alive = false;
      clearTimeout(handle);
    };
  }, [selectedStepNode, catalogItems, userTemplateBodies, ensureUserTemplate, name, workflowId, params, settings, kind, cron, generateName]);

  // --- Autosave the working canvas to localStorage -----------------------
  // So a refresh (or the in-memory backend restarting) never loses work.
  const draftWriteRef = useRef<(() => void) | null>(null);
  useEffect(() => {
    if (!hydratedRef.current) return;
    const write = () => {
      draftWriteRef.current = null;
      try {
        // Persist the root workflow so a refresh mid-drill keeps subflow edits.
        const ir = toIR(workflowId, name, root.nodes, root.edges, params, settings, kind, cron, generateName, carried);
        const doc = JSON.stringify(ir);
        localStorage.setItem(DRAFT_KEY, doc);
        // With no record of a save, a restored unsaved draft keeps its mark. One with no id was never saved at all.
        if (lastSavedRef.current !== null || !workflowId) {
          if (doc !== lastSavedRef.current) localStorage.setItem(DRAFT_UNSAVED_KEY, "1");
          else localStorage.removeItem(DRAFT_UNSAVED_KEY);
        }
      } catch {
        /* storage unavailable or full: not fatal */
      }
    };
    draftWriteRef.current = write;
    const handle = window.setTimeout(write, 500);
    return () => window.clearTimeout(handle);
  }, [root, name, workflowId, params, settings, kind, cron, generateName, carried, saveState]);

  // A reload or a closed tab doesn't wait for that timer, so an edit still held by it is written on the way out.
  useEffect(() => {
    const flush = () => draftWriteRef.current?.();
    window.addEventListener("pagehide", flush);
    return () => window.removeEventListener("pagehide", flush);
  }, []);

  // The draft banner's two ways back to a draft that would not load.
  const downloadHeldDraft = useCallback(() => {
    try {
      const held = localStorage.getItem(DRAFT_HELD_KEY);
      if (held) downloadYaml(held, "dagweave-draft.json");
    } catch {
      /* storage unavailable, so there is nothing to hand over */
    }
  }, []);
  const retryHeldDraft = useCallback(() => {
    try {
      const raw = localStorage.getItem(DRAFT_HELD_KEY);
      if (!raw) throw new Error("The draft isn't in this browser anymore.");
      const ir = drawableIR(JSON.parse(raw));
      const { nodes: n, edges: ed } = fromIR(ir, typesMap, catalogMap);
      setNodes(n);
      setEdges(ed);
      setDrillStack([]);
      setName(ir.name || "Untitled workflow");
      setParams(ir.params ?? []);
      setSettings(ir.settings ?? {});
      setKind(ir.kind ?? "WorkflowTemplate");
      setCron(ir.cron ?? {});
      setGenerateName(ir.generateName ?? "");
      setCarried(carriedFrom(ir));
      setWorkflowId(ir.workflowId || "");
      setSelectedNodeId(null);
      setCanvasGen((g) => g + 1);
      localStorage.removeItem(DRAFT_HELD_KEY);
      setDraftError(null);
      setImportDropped(null);
    } catch (e) {
      setDraftError(e instanceof Error ? e.message : String(e));
    }
  }, [typesMap, catalogMap, setNodes, setEdges]);

  // --- Save / Load -------------------------------------------------------
  // Start a blank, untitled workflow. Autosave means the canvas otherwise always
  // restores the last draft on load, so this is the only way to get a clean slate.
  const clearCanvas = useCallback((said = "New workflow.", full?: string) => {
    setNodes([]);
    setEdges([]);
    setDrillStack([]);
    setName("Untitled workflow");
    setWorkflowId("");
    setParams([]);
    setSettings({});
    setKind("WorkflowTemplate");
    setCron({});
    setGenerateName("");
    setCarried({});
    setSelectedNodeId(null);
    setSaveState("idle");
    setSaveConflict(false);
    setImportDropped(null);
    setWorkflowMissing(false);
    setOpenFailure(null);
    noteServerCopy(null);
    skipAutosaveRef.current = true;
    setCanvasGen((g) => g + 1);
    try {
      localStorage.removeItem(DRAFT_KEY);
    } catch {
      /* storage unavailable: not fatal */
    }
    flashStatus(said, false, full);
  }, [setNodes, setEdges, flashStatus, noteServerCopy]);

  const hasUnsaved = useCallback(() => {
    if (root.nodes.length === 0 && !workflowIdRef.current) return false;
    const doc = toIR(workflowIdRef.current, name, root.nodes, root.edges, params, settings, kind, cron, generateName, carried);
    return JSON.stringify(doc) !== lastSavedRef.current;
  }, [name, root, params, settings, kind, cron, generateName, carried]);

  // The one guard for leaving the canvas behind (New and the breadcrumb's Close).
  // Unsaved changes get the confirm first, which also covers a git-linked canvas that
  // never autosaves. A saved workflow still called "Untitled workflow" is offered a
  // name. Anything else is recoverable from Workflows, so it goes straight through.
  const leaveWorkflow = useCallback(
    (proceed: () => void, unsavedConfirm: Omit<Confirmation, "run">) => {
      if (hasUnsaved()) {
        setConfirming({ ...unsavedConfirm, run: async () => proceed() });
      } else if (root.nodes.length > 0 && workflowIdRef.current && !gitLinkedRef.current && name === "Untitled workflow") {
        setNaming({ proceed });
      } else {
        proceed();
      }
    },
    [hasUnsaved, name, root],
  );

  const onNew = useCallback(() => {
    leaveWorkflow(clearCanvas, {
      title: "Start a new workflow?",
      body: "This clears the canvas and drops your unsaved changes.",
      action: "Start new",
    });
  }, [leaveWorkflow, clearCanvas]);

  // New from any page: the canvas is where the blank workflow shows, so go there first.
  // A saved draft that is not on screen is left as it is, with no prompt about it.
  const startBlank = useCallback(() => {
    const onScreen = route.page === "editor" || route.page === "workflow";
    navigate({ page: "editor" });
    if (!onScreen && !hasUnsaved()) clearCanvas();
    else onNew();
  }, [route.page, navigate, hasUnsaved, clearCanvas, onNew]);

  // The breadcrumb's way out: back to Workflows with an empty canvas. Nothing is saved or created on the way out.
  const onCloseWorkflow = useCallback(() => {
    leaveWorkflow(
      () => {
        navigate({ page: "workflows" });
        if (workflowIdRef.current || root.nodes.length > 0) clearCanvas(...closedFlash(name));
      },
      {
        title: "Close without saving?",
        body: "Your latest changes aren't saved yet. Closing drops them.",
        action: "Close",
      },
    );
  }, [leaveWorkflow, navigate, name, root, clearCanvas]);

  // A viewer sees the canvas and can select, read and copy; nothing on it edits or saves. Until the capability read answers nothing is gated.
  const caps = useCan();
  const readOnlyEditor = caps.ready && !(workflows.find((w) => w.id === workflowId)?.can?.write ?? caps.can.write);
  const viewOnly = caps.ready && !(workflows.find((w) => w.id === workflowId)?.can?.run ?? caps.can.run);

  // Persist the working canvas to the workspace. Runs through the same gated
  // create/update path as the old Save button, so the verification gate still
  // applies. Serialised via savingRef so a create in flight can't
  // mint a duplicate; a change mid-save trips dirtyRef and re-runs on completion.
  const autosave = useCallback(async () => {
    if (readOnlyEditor) return;
    if (savingRef.current) {
      dirtyRef.current = true;
      return;
    }
    const id = workflowIdRef.current;
    // Fold any open subflow drill-in up so the saved workflow is the root.
    const rootGraph = collapseDrill(
      drillStackRef.current,
      nodesRef.current,
      edgesRef.current,
    );
    const ir = toIR(id, name, rootGraph.nodes, rootGraph.edges, params, settings, kind, cron, generateName, carried);
    const doc = JSON.stringify(ir);
    if (gitLinkedRef.current) {
      setGitEdited(doc !== lastSavedRef.current);
      setGitPushed(doc === gitPushedRef.current);
      return;
    }
    if (id && doc === lastSavedRef.current) return;
    savingRef.current = true;
    setSaveState("saving");
    const gen = canvasGenRef.current;
    try {
      const created = async () => {
        const c = await api.createWorkflow(ir);
        // The canvas was swapped while the create was in flight. Its new id belongs to what left, and an
        // emptied canvas holding it would be saved over that workflow.
        if (canvasGenRef.current !== gen) return;
        workflowIdRef.current = c.id;
        setWorkflowId(c.id);
        setGitLookedUp(c.id);
        noteServerCopy({ id: c.id, version: c.version, workflowId: "" });
        openedRef.current = c.id;
      };
      if (id) {
        const copy = serverCopyRef.current?.id === id ? serverCopyRef.current : null;
        const { workflowId: _ours, ...rest } = ir;
        const body = copy
          ? ({ ...rest, ...(copy.workflowId !== undefined ? { workflowId: copy.workflowId } : {}) } as IR)
          : ir;
        try {
          const version = await api.updateWorkflow(id, body, copy?.version);
          if (canvasGenRef.current === gen) noteServerCopy({ id, version, workflowId: copy ? copy.workflowId : id });
        } catch (e) {
          // A link this canvas didn't know about refuses the save too, so look before calling it a conflict.
          const linkedRefusal = e instanceof GateError && e.code === GIT_LINKED_CODE;
          if (linkedRefusal || (e instanceof ApiError && e.status === 409)) {
            const link = await api.workflowGitLink(id).catch(() => null);
            // A refusal for a workflow since left is only reported, not shown on the next canvas.
            if (canvasGenRef.current !== gen) throw e;
            if (link) {
              adoptGitLink(link);
              setGitEdited(true);
              setSaveState("saved");
              return;
            }
          }
          if (e instanceof ApiError && e.status === 409) {
            setSaveConflict(true);
            setSaveState("error");
            return;
          }
          // The draft can carry an id another tab already deleted, so the update 404s: drop the dead id and create, the way opening a read-only global does.
          if (!(e instanceof ApiError && e.status === 404)) throw e;
          await created();
        }
      } else {
        await created();
      }
      // What was saved has left the canvas, so none of what follows is about what is on it now.
      if (canvasGenRef.current !== gen) return;
      // A create hands the row its id after doc was drawn, so record the doc as it reads with that id: the leave guard compares against it.
      const savedId = workflowIdRef.current;
      lastSavedRef.current =
        savedId === id
          ? doc
          : JSON.stringify(toIR(savedId, name, rootGraph.nodes, rootGraph.edges, params, settings, kind, cron, generateName, carried));
      setSaveState("saved");
      setStatus((s) => (s?.startsWith("Save failed") ? null : s));
      void api
        .listWorkflows()
        .then((w) => {
          setWorkflows(w);
          setWorkflowsLoaded(true);
          setWorkflowsUnread(false);
        })
        .catch(() => setWorkflowsUnread(true));
    } catch (e) {
      if (e instanceof GateError && e.code === EMAIL_UNVERIFIED_CODE) {
        // The email-verification gate, not a real failure: an unverified user's
        // autosave is expected to be capped. The always-on VerifyBanner already
        // explains the limit, so don't greet a brand-new user with a scary red
        // "Save failed" toast; the indicator says Not saved instead.
        if (canvasGenRef.current === gen) setSaveState("blocked");
      } else {
        if (canvasGenRef.current === gen) setSaveState("error");
        flashStatus(`Couldn't save. ${e instanceof Error ? e.message : String(e)}`, true);
      }
    } finally {
      savingRef.current = false;
      if (dirtyRef.current) {
        dirtyRef.current = false;
        void autosave();
      }
    }
  }, [name, params, settings, kind, cron, generateName, carried, flashStatus, noteServerCopy, adoptGitLink, readOnlyEditor]);

  // Debounced autosave: ~1s after the canvas settles. A blank canvas isn't
  // persisted (no point minting an empty workflow), and a
  // wholesale swap (load/import/new) skips the save it would otherwise trigger.
  useEffect(() => {
    if (!hydratedRef.current) return;
    if (skipAutosaveRef.current) {
      skipAutosaveRef.current = false;
      lastSavedRef.current = JSON.stringify(
        toIR(workflowIdRef.current, name, root.nodes, root.edges, params, settings, kind, cron, generateName, carried),
      );
      return;
    }
    // Gate on the root graph so an edit made while drilled into a subflow (where
    // the visible `nodes` may be a smaller inner graph, or momentarily empty)
    // still autosaves the whole workflow.
    // Once saved, an emptied canvas is an edit like any other.
    if (root.nodes.length === 0 && !workflowIdRef.current) return;
    // An unknown-workflow card means nothing on the canvas is the user's to save.
    if (workflowMissing) return;
    if (readOnlyEditor) return;
    const handle = window.setTimeout(() => void autosave(), 1000);
    return () => window.clearTimeout(handle);
  }, [root, name, params, settings, kind, cron, generateName, carried, autosave, workflowMissing, readOnlyEditor]);

  const onLoad = useCallback(
    async (id: string) => {
      setWorkflowMissing(false);
      setOpening(id);
      try {
        // A linked workflow is re-read from Git first, so it opens what the branch holds.
        let link = await api.workflowGitLink(id).catch(() => null);
        if (link) link = await api.syncWorkflowGitLink(id).catch(() => link);
        const { ir, version } = await api.getWorkflowWithVersion(id);
        const { nodes: n, edges: ed } = fromIR(ir, typesMap, catalogMap);
        gitLinkedRef.current = !!link;
        setGitLink(link);
        setGitLookedUp(id);
        setGitPushError(null);
        setGitOpenedHash(link?.contentHash ?? "");
        setGitEdited(false);
        gitPushedRef.current = null;
        setGitPushed(false);
        setSaveConflict(false);
        setImportDropped(null);
        setNodes(n);
        setEdges(ed);
        setDrillStack([]);
        // A saved workflow is never "Untitled workflow": an empty stored name falls back to its id.
        setName(ir.name?.trim() ? ir.name : ir.generateName?.replace(/-$/, "") || `Workflow ${id.slice(0, 8)}`);
        setParams(ir.params ?? []);
        setSettings(ir.settings ?? {});
        setKind(ir.kind ?? "WorkflowTemplate");
        setCron(ir.cron ?? {});
        setGenerateName(ir.generateName ?? "");
        setCarried(carriedFrom(ir));
        setSelectedNodeId(null);
        // Keeping a read-only global's id would aim every autosave at an Update that matches no row, so open it as an unsaved copy the way import and blueprint do.
        if (workflowsRef.current.find((w) => w.id === id)?.readOnly) {
          noteServerCopy(null);
          setWorkflowId("");
          setSaveState("idle");
          flashStatus(...subjectFlash("Opened a copy of", ir.name));
          return;
        }
        // The id it was fetched under is the one that exists; the body's workflowId is whatever the IR was carrying when it arrived.
        setWorkflowId(id);
        noteServerCopy({ id, version, workflowId: ir.workflowId, ...(link ? { gitHash: link.contentHash } : {}) });
        // It's already persisted; don't let the load trigger a redundant save.
        skipAutosaveRef.current = true;
        setCanvasGen((g) => g + 1);
        setSaveState("saved");
        setOpenFailure(null);
        openedRef.current = id;
        return true;
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) {
          setOpenFailure(null);
          setWorkflowMissing(true);
          return false;
        }
        setOpenFailure({ id, error: e });
        return false;
      } finally {
        setOpening((o) => (o === id ? null : o));
      }
    },
    [typesMap, catalogMap, setNodes, setEdges, flashStatus, noteServerCopy],
  );

  // --- Manage saved workflows (rename / duplicate / delete) --------------
  const refreshWorkflows = useCallback(async () => {
    const list = await api.listWorkflows().catch(() => null);
    if (list) {
      setWorkflows(list);
      setWorkflowsLoaded(true);
      setWorkflowsUnread(false);
    } else {
      setWorkflowsUnread(true);
    }
  }, []);

  // Workflows made through the API or MCP show up without a reload. The old list
  // stays on screen until the new one lands.
  useEffect(() => {
    if (!showWorkflows) return;
    void refreshWorkflows();
    const onVisible = () => {
      if (document.visibilityState === "visible") void refreshWorkflows();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [showWorkflows, refreshWorkflows]);

  const onRenameWorkflow = useCallback(
    async (id: string, newName: string) => {
      const ir = await api.getWorkflow(id);
      // An imported generateName would keep the runs under the old name. A CronWorkflow keeps
      // it: that names the object a trigger has deployed.
      const renamed = { ...ir, name: newName };
      if (ir.kind !== "CronWorkflow" && ir.name !== newName) delete renamed.generateName;
      const version = await api.updateWorkflow(id, renamed);
      if (id === workflowId) {
        setName(newName);
        setGenerateName(renamed.generateName ?? "");
      }
      // Our own write, so the open canvas saves on top of it and does not call it a conflict.
      if (serverCopyRef.current?.id === id) noteServerCopy({ ...serverCopyRef.current, version });
      await refreshWorkflows();
    },
    [workflowId, refreshWorkflows, noteServerCopy],
  );

  const onDuplicateWorkflow = useCallback(
    async (id: string) => {
      await api.duplicateWorkflow(id);
      await refreshWorkflows();
    },
    [refreshWorkflows],
  );

  const onDeleteWorkflow = useCallback(
    async (id: string) => {
      await api.deleteWorkflow(id);
      // If the open workflow was deleted, detach it so Save creates a new one.
      if (id === workflowId) setWorkflowId("");
      await refreshWorkflows();
    },
    [workflowId, refreshWorkflows],
  );

  const onMoveWorkflow = useCallback(
    async (id: string, folder: string) => {
      const ir = await api.getWorkflow(id);
      await api.updateWorkflow(id, { ...ir, folder: folder || undefined });
      await refreshWorkflows();
    },
    [refreshWorkflows],
  );

  const onSetWorkflowLabels = useCallback(
    async (id: string, labels: string[]) => {
      await api.setWorkflowLabels(id, labels);
      await refreshWorkflows();
    },
    [refreshWorkflows],
  );

  const importNotice = importDropped && (
    <div className="draft-error-banner" role="status" data-testid="import-dropped">
      <span className="draft-error-mark" aria-hidden="true">
        !
      </span>
      <div className="draft-error-body">
        <strong>Imported {importDropped.name}</strong>
        <div className="draft-error-msg">
          {importDropped.keys
            ? `These keys weren't kept: ${importDropped.keys.join(", ")}`
            : "It doesn't compile yet, so Dagweave couldn't check that every key was kept."}
        </div>
      </div>
      <button
        className="draft-error-dismiss"
        onClick={() => setImportDropped(null)}
        aria-label="Dismiss"
        title="Dismiss"
      >
        ×
      </button>
    </div>
  );

  // --- Import (YAML -> graph) --------------------------------------------
  const onImport = useCallback(
    async (yamlText: string) => {
      const { ir, dropped } = await api.decompile(yamlText);
      const { nodes: n, edges: ed } = fromIR(ir, typesMap, catalogMap);
      navigate({ page: "editor" });
      // A card saying a workflow couldn't be opened covers the canvas, and the not-found one stops saves.
      setWorkflowMissing(false);
      setOpenFailure(null);
      setNodes(n);
      setEdges(ed);
      setDrillStack([]);
      // Manifests that only set generateName decompile with an empty ir.name.
      const importedName = ir.name || ir.workflowId || "Imported workflow";
      setName(importedName);
      resetHistory();
      setParams(ir.params ?? []);
      setSettings(ir.settings ?? {});
      setKind(ir.kind ?? "WorkflowTemplate");
      setCron(ir.cron ?? {});
      setGenerateName(ir.generateName ?? "");
      setCarried(carriedFrom(ir));
      setWorkflowId("");
      setSelectedNodeId(null);
      // A fresh import is unsaved; let autosave persist it as a new workflow.
      setSaveState("idle");
      flashStatus(...subjectFlash("Imported", importedName));
      setImportDropped(dropped === null || dropped.length > 0 ? { name: importedName, keys: dropped } : null);
    },
    [typesMap, catalogMap, setNodes, setEdges, flashStatus, resetHistory, navigate],
  );

  // --- Use a blueprint workflow (native IR -> graph) ---------------------
  // Like onImport but the source is already IR (a curated blueprint), so it
  // skips decompile and lands straight on the canvas. Clearing workflowId
  // and going idle lets autosave persist it as the user's own new workflow.
  const onUseBlueprint = useCallback(
    async (ir: IR) => {
      const { nodes: n, edges: ed } = fromIR(ir, typesMap, catalogMap);
      setNodes(n);
      setEdges(ed);
      setDrillStack([]);
      resetHistory();
      setName(ir.name || "Untitled workflow");
      setParams(ir.params ?? []);
      setSettings(ir.settings ?? {});
      setKind(ir.kind ?? "WorkflowTemplate");
      setCron(ir.cron ?? {});
      setGenerateName(ir.generateName ?? "");
      setCarried(carriedFrom(ir));
      setWorkflowId("");
      setSelectedNodeId(null);
      setSaveState("idle");
      setImportDropped(null);
      setWorkflowMissing(false);
      setOpenFailure(null);
      flashStatus("Workflow loaded.");
    },
    [typesMap, catalogMap, setNodes, setEdges, flashStatus, resetHistory],
  );

  // --- Bulk import (multi-doc / multi-file -> saved workflows) ------------
  // Unlike onImport, which loads a single manifest onto the canvas, this creates
  // one saved workflow per manifest server-side, then refreshes the workspace
  // list so the imports show up in Workflows. Returns the per-item summary for
  // the modal to render.
  const onBulkImport = useCallback(
    async (yamlText: string) => {
      const res = await api.importBulk(yamlText);
      await refreshWorkflows();
      if (res.imported > 0) {
        flashStatus(`Imported ${res.imported} workflow${res.imported === 1 ? "" : "s"}.`);
      }
      return res;
    },
    [refreshWorkflows, flashStatus],
  );

  // --- Import from a GitHub repo (App-reachable repos -> saved workflows) -----
  // Like onBulkImport but the manifests come from a repo the dagweave GitHub App
  // can reach, not a paste; it lands the same saved workflows and refreshes the
  // workspace list.
  const onGithubImport = useCallback(
    async (importReq: GitImportRequest) => {
      const res = await api.gitImport(importReq);
      await refreshWorkflows();
      if (res.imported > 0) {
        flashStatus(`Imported ${res.imported} workflow${res.imported === 1 ? "" : "s"}.`);
      }
      return res;
    },
    [refreshWorkflows, flashStatus],
  );

  const onGithubLink = useCallback(
    async (linkReq: { repo: string; ref: string; path: string }) => {
      const res = await api.gitLink(linkReq);
      await refreshWorkflows();
      if (res.imported > 0) {
        flashStatus(`Linked ${res.imported} from Git.`);
      }
      return res;
    },
    [refreshWorkflows, flashStatus],
  );

  // --- Import from a cluster (connector-served Argo definitions -> workflows) --
  // Like onGithubImport but the definitions come from a namespace a connector
  // serves; it lands the same saved workflows and refreshes the workspace list.
  const onClusterImport = useCallback(
    async (importReq: ClusterImportRequest) => {
      const res = await api.clusterImport(importReq);
      await refreshWorkflows();
      if (res.imported > 0) {
        flashStatus(`Imported ${res.imported} workflow${res.imported === 1 ? "" : "s"}.`);
      }
      return res;
    },
    [refreshWorkflows, flashStatus],
  );

  // --- Apply edited YAML back onto the canvas (two-way YAML view) ---------
  const applyYaml = useCallback(
    async (yamlText: string) => {
      const { ir, dropped } = await api.decompile(yamlText);
      const { nodes: n, edges: ed } = fromIR(ir, typesMap, catalogMap);
      // Argo YAML carries no canvas positions, and the decompiler drops nodeVersion
      // pins, so keep both from the matching existing node. A YAML edit then doesn't
      // reshuffle the canvas or silently unpin versions.
      const prevGraph = collapseDrill(
        drillStackRef.current,
        nodesRef.current,
        edgesRef.current,
      );
      const prev = new Map(prevGraph.nodes.map((nd) => [nd.id, nd]));
      const merged = n.map((nd) => {
        const p = prev.get(nd.id);
        if (!p) return nd;
        return {
          ...nd,
          position: p.position,
          data: { ...nd.data, nodeVersion: nd.data.nodeVersion ?? p.data.nodeVersion },
        };
      });
      setNodes(merged);
      setEdges(ed);
      setDrillStack([]);
      setName(ir.name || "Untitled workflow");
      setParams(ir.params ?? []);
      setSettings(ir.settings ?? {});
      setKind(ir.kind ?? "WorkflowTemplate");
      setCron(ir.cron ?? {});
      setGenerateName(ir.generateName ?? "");
      setCarried(carriedFrom(ir));
      return dropped;
    },
    [typesMap, catalogMap, setNodes, setEdges],
  );

  // Whether the canvas holds real work worth protecting before an example/blueprint
  // load replaces it. A lone entry trigger is an unmodified starting state and not
  // content, so loading onto an empty (or trigger-only) canvas skips the discard
  // confirm, and only a canvas with actual steps prompts.
  const hasCanvasContent = nodes.some((n) => n.type !== TRIGGER_NODE_TYPE);

  // --- Publish -----------------------------------------------------------
  const onPublish = useCallback(
    async (req: PublishRequest): Promise<string> => {
      if (linked) {
        const rootGraph = collapseDrill(drillStackRef.current, nodesRef.current, edgesRef.current);
        const ir = toIR(workflowId, name, rootGraph.nodes, rootGraph.edges, params, settings, kind, cron, generateName, carried);
        const refreshLink = () =>
          void api
            .workflowGitLink(workflowId)
            .then((l) => l && setGitLink(l))
            .catch(() => {});
        try {
          const { url } = await api.publish(workflowId, { ...req, ir, contentHash: gitOpenedHash });
          // A commit lands on the branch straight away, so the canvas follows it.
          if (req.mode === "commit") {
            void onLoad(workflowId);
          } else {
            gitPushedRef.current = JSON.stringify(ir);
            setGitPushed(true);
            refreshLink();
          }
          setGitPushError(null);
          return url;
        } catch (e) {
          // The server re-read the file before refusing, so show the newer one now and not at the next poll.
          if (e instanceof GateError && e.code === "git_changed") refreshLink();
          else setGitPushError(e instanceof Error ? e.message : String(e));
          throw e;
        }
      }
      const { url } = await api.publish(workflowId, req);
      return url;
    },
    [workflowId, linked, name, params, settings, kind, cron, generateName, carried, gitOpenedHash, onLoad],
  );

  // The file in Git against what Push would write. If the file can't be fetched, the copy opened here stands in.
  const loadGitChanges = useCallback(async () => {
    const rootGraph = collapseDrill(drillStackRef.current, nodesRef.current, edgesRef.current);
    const now = toIR(workflowId, name, rootGraph.nodes, rootGraph.edges, params, settings, kind, cron, generateName, carried);
    const after = (await api.compile(now)).yaml;
    const file = await api.workflowGitFile(workflowId).catch(() => null);
    if (file) {
      return {
        before: file.content,
        after,
        legend: `Lines marked - are in Git at ${shortSha(file.sha)}. Lines marked + are what Push to Git would write instead.`,
      };
    }
    const opened = lastSavedRef.current ? (JSON.parse(lastSavedRef.current) as IR) : now;
    return {
      before: (await api.compile(opened)).yaml,
      after,
      legend:
        "Lines marked - are the file as you opened it, and lines marked + are what Push to Git would write. Both sides are in Dagweave's own YAML layout.",
    };
  }, [workflowId, name, params, settings, kind, cron, generateName, carried]);

  // The chip asks first, so this only does it. A refusal throws back to the chip's confirm.
  const onUnlinkGit = useCallback(async () => {
    if (!linked) return;
    await api.unlinkWorkflowGit(linked.workflowId);
    gitLinkedRef.current = false;
    setGitLink(null);
    setGitPushError(null);
    flashStatus("Unlinked.");
  }, [linked, flashStatus]);
  const gitModel = gitChipModel({ link: linked, openedHash: gitOpenedHash, edited: gitEdited, pushed: gitPushed, pushError: gitPushError });
  const showGitChip = !!workflowId && !workflowMissing && (!!linked || gitLookedUp === workflowId);

  // Git moves on without us; check for a newer file now and then while it is open.
  const linkedId = linked?.workflowId;
  useEffect(() => {
    if (!linkedId) return;
    const id = linkedId;
    const handle = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void api
        .workflowGitLink(id)
        .then((l) => l && setGitLink(l))
        .catch(() => {});
    }, 30_000);
    return () => window.clearInterval(handle);
  }, [linkedId]);

  // --- Connectors & runs -------------------------------------------------
  // A machine is its owner's alone, so nothing that picks a target by itself looks at one.
  const clusters = useMemo(() => connectors.filter((c) => c.kind !== "local"), [connectors]);
  // Versions from the cluster a Run would land on, for the inspector's warnings.
  const cluster = useMemo(() => clusterReport(clusters), [clusters]);

  const refreshConnectors = useCallback(async () => {
    const list = await api.listConnectors().catch(() => null);
    setConnectorsUnread(list === null);
    if (list) setConnectors(list);
    const mine = await api.listMachines().catch(() => null);
    if (mine) setMachines(mine.mine);
  }, []);

  // A cluster can stop answering while any page is open, so ask again about once a heartbeat. A refusal keeps what was there.
  useEffect(() => {
    const h = window.setInterval(() => {
      if (document.visibilityState === "visible") void api.listConnectors().then(setConnectors).catch(() => {});
    }, 30_000);
    return () => window.clearInterval(h);
  }, []);

  const onCreateConnector = useCallback(
    async (connectorName: string, replaces?: string) => {
      const result = await api.createConnector(connectorName, replaces);
      await refreshConnectors();
      return result;
    },
    [refreshConnectors],
  );

  const onDeleteConnector = useCallback(
    async (id: string) => {
      await api.deleteConnector(id);
      await refreshConnectors();
    },
    [refreshConnectors],
  );

  const onRunWorkflow = useCallback(
    async (req: RunWorkflowRequest): Promise<string> => {
      const { runId } = await api.runWorkflow(workflowId, req);
      // Refresh the run aggregate so the Runs button badge reflects the new run.
      void api.workflowsHealth(RUNS_WINDOW_DAYS).then(setRunsHealth).catch(() => {});
      return runId;
    },
    [workflowId],
  );

  // The Runs tab: a page of its own, a peer of the editor and not an overlay with a way back.
  // Each page names itself in the tab. A run sets its own title (RunViewer).
  useEffect(() => {
    if (route.page === "run") return;
    const names: Partial<Record<Route["page"], string>> = {
      workflows: "Workflows",
      runs: "Runs",
      triggers: "Triggers",
      analysis: "Analysis",
      settings: "Settings",
    };
    let title = names[route.page];
    if (route.page === "workflows" && route.history !== undefined) {
      const wf = workflows.find((w) => w.id === route.history);
      title = "History of " + (wf?.name || route.history);
    }
    document.title = title ? title + " · Dagweave" : "Dagweave";
  }, [route, workflows]);

  const openRuns = useCallback(() => navigate({ page: "runs" }), [navigate]);

  // Keep a light poll of the same aggregate the Runs screen draws, so the button
  // can badge failures (including unattended webhook/cron fires) while you edit.
  // Loads on mount and every 60s; the open screen polls it faster on its own.
  useEffect(() => {
    let alive = true;
    const load = () =>
      void api
        .workflowsHealth(RUNS_WINDOW_DAYS)
        .then((h) => {
          if (alive) setRunsHealth(h);
        })
        .catch(() => {});
    load();
    const h = window.setInterval(load, 60000);
    return () => {
      alive = false;
      window.clearInterval(h);
    };
  }, []);

  // While the Connectors modal is open and a connector is still pending (enrolled
  // but the agent hasn't phoned home), poll so the "Waiting for the agent..." row
  // flips to online as soon as the agent enrolls, without the user closing and
  // reopening. Stops once nothing is pending, or the modal closes.
  const hasPending = connectors.some((c) => c.status === "pending");
  // Pressing Run held the connect intent: the user is waiting for a cluster to come online, so ask until one does.
  const anyOnline = clusters.some((c) => c.status === "online");
  const awaitingCluster = connectIntent && !anyOnline;
  useEffect(() => {
    if (!showClustersPage || !(hasPending || awaitingCluster)) return;
    const h = window.setInterval(() => void refreshConnectors(), 5000);
    return () => window.clearInterval(h);
  }, [showClustersPage, hasPending, awaitingCluster, refreshConnectors]);

  // The connect intent is still held and a cluster is up: say so, and offer the way back to what Run left.
  // The editor stays mounted under Settings, so the draft is still there when it returns.
  const [focusRun, setFocusRun] = useState(false);
  const connectedBack =
    connectIntent && showClustersPage && anyOnline
      ? {
          label: workflowId ? `Back to ${name}` : nodes.length > 0 ? "Back to your workflow" : "Back to Workflows",
          onBack: () => {
            setFocusRun(true);
            leave({ page: "editor" });
          },
        }
      : undefined;
  useEffect(() => {
    if (!focusRun || showSettings) return;
    setFocusRun(false);
    document.querySelector<HTMLElement>(".tb-cta-main")?.focus();
  }, [focusRun, showSettings]);

  // The intents belong to the Clusters page, so they end when it does.
  useEffect(() => {
    if (showClustersPage) return;
    setConnectIntent(false);
    setAddSourceIntent(false);
  }, [showClustersPage]);

  // The editor's address is the saved workflow on the canvas, or "/" for none. It is left alone while
  // the workflow an address names is still to be opened. This must stay above the effect that opens it.
  const attemptedRef = useRef<string | null>(null);
  useEffect(() => {
    if (opening !== null || (under.page !== "editor" && under.page !== "workflow") || route.page === "run") return;
    if (route.page === "workflow" && attemptedRef.current !== route.workflowId) return;
    const { pathname, search, hash } = window.location;
    if (pathname !== "/" && !pathname.startsWith("/workflows/")) return;
    const path = routePath(workflowId ? { page: "workflow", workflowId } : { page: "editor" });
    if (pathname !== path) window.history.replaceState(window.history.state, "", path + search + hash);
  }, [opening, route, under, workflowId]);
  // An address change (Back, a link) asks before it replaces unsaved work, and staying puts the address back.
  const openFromAddressRef = useRef<(id: string) => void>(() => {});
  openFromAddressRef.current = (id) => {
    const onCanvas = workflowIdRef.current;
    if (id === onCanvas || readOnlyEditor || workflowMissing || !hasUnsaved()) {
      void onLoad(id);
      return;
    }
    let left = false;
    setConfirming({
      title: "Leave without saving?",
      body: "Your latest changes aren't saved yet. Leaving drops them.",
      action: "Leave",
      run: async () => {
        left = true;
        void onLoad(id);
      },
      closed: () => {
        if (!left) navigate(onCanvas ? { page: "workflow", workflowId: onCanvas } : { page: "editor" }, true);
      },
    });
  };
  // /workflows/<id> opens that workflow once node types are known.
  const typesReady = Object.keys(typesMap).length > 0;
  const openWorkflowId = route.page === "workflow" ? route.workflowId : null;
  useEffect(() => {
    attemptedRef.current = typesReady ? openWorkflowId : null;
    if (!openWorkflowId || !typesReady) return;
    // Back to the workflow already on the canvas keeps the canvas as it is.
    if (openedRef.current === openWorkflowId && workflowIdRef.current === openWorkflowId) return;
    openFromAddressRef.current(openWorkflowId);
  }, [openWorkflowId, typesReady, onLoad]);

  // The Runs screen's own Failed figure, summed the same way from the same
  // response, so the badge cannot name a number the screen behind it does not.
  const runsFailedCount = useMemo(
    () => (runsHealth?.workflows ?? []).reduce((n, h) => n + failureCount(h), 0),
    [runsHealth],
  );

  const runsApprovalCount = useMemo(
    () => (runsHealth?.workflows ?? []).reduce((n, h) => n + approvalCount(h), 0),
    [runsHealth],
  );

  // What the server last said each workflow could run on, kept apart from the order so it never reorders it.
  const [listings, setListings] = useState<Record<string, RunClusterOption[]>>({});
  // Reads the listing afresh; the order is the picker's if it has one, else the ranking this team ran with last.
  const readRanking = useCallback(async () => {
    const res = await api.listRunClusters(workflowId).catch((e) => {
      if (e instanceof Error && e.message === WORKFLOW_GONE) throw e;
      return null;
    });
    const options = res?.clusters ?? [];
    setListings((prev) => ({ ...prev, [workflowId]: options }));
    const order = clusterRanking ?? rankedTargets(options);
    setClusterRanking((prev) => prev ?? order);
    const { first, nowhere } = placeRun(order, options);
    // With nowhere to go the whole order still goes out, and the server holds the run.
    const head = first ?? order?.[0];
    const target = order && head ? { ...head, clusters: order } : null;
    return { target, nowhere };
  }, [clusterRanking, workflowId]);

  // The artifact arguments this workflow declares; a run can attach a file to these and nothing else.
  const runArtifactNames = useMemo(
    () => (carried.artifacts ?? []).map((a) => a.name).filter(Boolean),
    [carried.artifacts],
  );
  // Every workflow parameter, prefilled with its default, for the dialog Run opens.
  const runFields = useMemo(() => launchFields(params, settings.annotations), [params, settings.annotations]);
  const [attachingInputs, setAttachingInputs] = useState(false);
  // The machine the files being attached are for, or null for a cluster.
  const [attachMachine, setAttachMachine] = useState<string | null>(null);
  const uploadsRefused = useMemo(() => clusterUploadsRefused(clusters), [clusters]);
  // Whether this install signs upload handles, which is what decides the cap the dialog holds people to.
  const [runUploadRoute, setRunUploadRoute] = useState(false);
  useEffect(() => {
    api
      .config()
      .then((cfg) => setRunUploadRoute(cfg.runUploadRoute ?? false))
      .catch(() => setRunUploadRoute(false));
  }, []);

  const [clusterWarning, setClusterWarning] = useState<{
    cluster: string;
    warnings: LocalOnlyWarning[];
    answer: (run: boolean) => void;
  } | null>(null);
  // Warnings somebody already ran past, so the same names don't ask twice in a session.
  const warnedRef = useRef(new Set<string>());
  // Resolves true when the run should go to the cluster.
  const confirmClusterRun = useCallback(
    (clusterName: string): Promise<boolean> => {
      // Nothing only worked on a laptop for somebody who has none.
      if (machines.length === 0) return Promise.resolve(true);
      const warnings = localOnlyWarnings(imagesIn(yaml));
      const key = `${workflowId}|${warnings.map((w) => w.image).join(" ")}`;
      if (warnings.length === 0 || warnedRef.current.has(key)) return Promise.resolve(true);
      return new Promise((resolve) =>
        setClusterWarning({
          cluster: clusterName,
          warnings,
          answer: (run) => {
            setClusterWarning(null);
            if (run) warnedRef.current.add(key);
            resolve(run);
          },
        }),
      );
    },
    [machines.length, yaml, workflowId],
  );

  // The bytes land in one cluster's bucket and nothing can move them, so the run
  // stays on that cluster.
  const uploadRunFiles = useCallback(
    async (target: RunWorkflowRequest, storeFiles: Record<string, File>) => {
      const handles: Record<string, string> = {};
      for (const [name, file] of Object.entries(storeFiles)) {
        handles[name] = (await api.uploadRunInput(workflowId, target, name, file)).handle;
      }
      target.inputHandles = handles;
      delete target.clusters;
    },
    [workflowId],
  );

  // No catch here: a dialog sits over the canvas banner, so whoever called this shows the error.
  const dispatchCanvasRun = useCallback(
    async (
      inputArtifacts?: Record<string, RunInputArtifact>,
      storeFiles?: Record<string, File>,
      machineId?: string,
      runParams?: Record<string, string>,
    ) => {
      if (machineId) {
        if (storeFiles && Object.keys(storeFiles).length > 0) {
          throw new Error(
            "A file this big can't be sent to your laptop. Attach a smaller text file, or run the workflow there with dagweave run.",
          );
        }
        const target: RunWorkflowRequest = { connectorId: machineId, namespace: "argo", argoInstanceId: "local" };
        if (inputArtifacts && Object.keys(inputArtifacts).length > 0) {
          target.inputArtifacts = inputArtifacts;
        }
        if (runParams) target.params = runParams;
        const runId = await onRunWorkflow(target);
        overlayStore.publish(EMPTY_OVERLAY);
        setCanvasRun({ runId, source: "manual", machine: machines.find((m) => m.id === machineId)?.name });
        return;
      }
      const { target: ranked, nowhere } = await readRanking();
      const online = clusters.filter((c) => c.status === "online");
      if (!ranked && online.length === 0) {
        openConnectIntent();
        return;
      }
      if (nowhere && storeFiles && Object.keys(storeFiles).length > 0) throw new Error(noPlaceForFiles(nowhere));
      // With an order, the first of it that can take the run; without one, the old single target.
      const target: RunWorkflowRequest = ranked ?? { connectorId: online[0].id, namespace: "argo" };
      const clusterName = clusters.find((c) => c.id === target.connectorId)?.name ?? "your cluster";
      if (!(await confirmClusterRun(clusterName))) return;
      if (inputArtifacts && Object.keys(inputArtifacts).length > 0) {
        target.inputArtifacts = inputArtifacts;
      }
      if (storeFiles && Object.keys(storeFiles).length > 0) {
        await uploadRunFiles(target, storeFiles);
      }
      if (runParams) target.params = runParams;
      const runId = await onRunWorkflow(target);
      overlayStore.publish(EMPTY_OVERLAY);
      setCanvasRun({ runId, source: "manual" });
      // A phone has no canvas to paint the run on, so it goes to the run; a queued one has nothing to show yet.
      if (narrow) {
        const phase = await api.getRun(runId).then((r) => r.phase, () => undefined);
        if (phase === "QUEUED") setQueuedFrom(workflowId);
        else openRun(runId);
      }
    },
    [clusters, confirmClusterRun, onRunWorkflow, readRanking, overlayStore, uploadRunFiles, machines, narrow, openRun, workflowId],
  );

  // Set while Run or Deploy schedule is on its way: a first listing can take 20 seconds.
  const [placing, setPlacing] = useState<"Starting…" | "Deploying…" | null>(null);
  const placingRef = useRef(false);
  const whilePlacing = useCallback(async (doing: "Starting…" | "Deploying…", send: () => Promise<void>) => {
    if (placingRef.current) return;
    placingRef.current = true;
    setPlacing(doing);
    try {
      await send();
    } finally {
      placingRef.current = false;
      setPlacing(null);
    }
  }, []);

  // The Run CTA. With an online connector it dispatches straight away and paints
  // the result live onto the canvas (no picker, no polling modal). With nothing
  // able to serve the run it opens the just-in-time connect flow. Building and
  // configuring never reach here; only Run needs a cluster.
  const startCanvasRun = useCallback(async (machineId?: string) => {
    setRunError(null);
    setRunErrorFromValidity(false);
    setRunErrorAsked(false);
    // Pre-run validation comes first: a workflow that isn't valid can never run,
    // whatever the connector state, so surface the validity error persistently on the
    // canvas (a structural compile error, or a step missing a schema-required field),
    // each naming the offending node, before any connector prompt. An author learns
    // their workflow is broken before being sent to fetch a cluster.
    if (validityError) {
      setRunError(validityError);
      setRunErrorFromValidity(true);
      return;
    }
    // A workflow that wants a file or has parameters asks before any cluster is looked up, in one dialog.
    if (runArtifactNames.length > 0 || runFields.length > 0) {
      setAttachMachine(machineId ?? null);
      setAttachingInputs(true);
      return;
    }
    try {
      await whilePlacing("Starting…", () => dispatchCanvasRun(undefined, undefined, machineId));
    } catch (e) {
      // A dispatch-time rejection (e.g. an unwired required input the server
      // validates) is a run-blocker too: pin it and don't flash it away. This is a real
      // error and not the validity message, so it must not auto-retract.
      setRunError(e instanceof Error ? e.message : String(e));
      setRunErrorFromValidity(false);
    }
  }, [dispatchCanvasRun, runArtifactNames, runFields, validityError, whilePlacing]);

  // The run-error banner that shows a validity message must not outlive the fix.
  // runError is set imperatively on Run-click (or on the validity pill), so
  // refilling the offending field clears validityError but leaves the banner stuck.
  // When the workflow becomes valid again, retract only the banner that was showing
  // that validity message; a real dispatch error (runErrorFromValidity === false)
  // stays pinned.
  useEffect(() => {
    if (!validityError && runErrorFromValidity) {
      setRunError(null);
      setRunErrorFromValidity(false);
    }
  }, [validityError, runErrorFromValidity]);

  // Launch a test run from the sample-data panel: a normal run carrying the panel's
  // resolved params, recorded with source "test" and painted onto the same live
  // canvas overlay a manual run uses. Connector selection mirrors the Run CTA: an
  // online connector, else the just-in-time connect flow. On success the panel
  // closes and the sample is remembered for "edit sample & re-test". A rejected
  // dispatch propagates: the panel awaits this and renders the server's reason
  // inline, since a flash toast behind the open panel goes unseen.
  const dispatchTestRun = useCallback(
    async (
      paramMap: Record<string, string>,
      inputArtifacts?: Record<string, RunInputArtifact>,
      storeFiles?: Record<string, File>,
    ) => {
      const { target: ranked, nowhere } = await readRanking();
      const online = clusters.filter((c) => c.status === "online");
      if (!ranked && online.length === 0) {
        setShowTestPanel(false);
        openConnectIntent();
        return;
      }
      if (nowhere && storeFiles && Object.keys(storeFiles).length > 0) throw new Error(noPlaceForFiles(nowhere));
      // The same target Run would use, so a test never lands somewhere a real run wouldn't.
      const target: RunWorkflowRequest = ranked ?? { connectorId: online[0].id, namespace: "argo" };
      if (inputArtifacts && Object.keys(inputArtifacts).length > 0) {
        target.inputArtifacts = inputArtifacts;
      }
      if (storeFiles && Object.keys(storeFiles).length > 0) {
        await uploadRunFiles(target, storeFiles);
      }
      const runId = await onRunWorkflow({ ...target, params: paramMap, test: true });
      overlayStore.publish(EMPTY_OVERLAY);
      setCanvasRun({ runId, source: "test" });
      setShowTestPanel(false);
    },
    [clusters, onRunWorkflow, overlayStore, readRanking, uploadRunFiles],
  );
  // The params of a test run waiting on the files the workflow asks for.
  const [pendingTest, setPendingTest] = useState<Record<string, string> | null>(null);
  const runTestSample = useCallback(
    async (paramMap: Record<string, string>, sampleText: string) => {
      setTestSample(sampleText);
      // A workflow that wants a file asks for it here too, the way Run does.
      if (runArtifactNames.length > 0) {
        setPendingTest(paramMap);
        setAttachMachine(null);
        setAttachingInputs(true);
        return;
      }
      await dispatchTestRun(paramMap);
    },
    [runArtifactNames, dispatchTestRun],
  );

  // Where Run, and so a test run, goes first: for the top bar, the launch form and the test panel.
  const runPlace = useMemo(() => {
    const { first, nowhere } = placeRun(clusterRanking, listings[workflowId] ?? []);
    if (nowhere) return null;
    const online = clusters.find((c) => c.status === "online");
    return first ?? (online ? { connectorId: online.id, namespace: "argo" } : undefined);
  }, [clusterRanking, listings, workflowId, clusters]);
  const runWhere = useMemo(() => {
    // No cluster at all is a different state from none chosen: the dialogs offer to connect one.
    if (runPlace === undefined) return clusters.length === 0 ? null : "Choose a cluster";
    if (runPlace === null) return "no cluster yet";
    const cluster = clusters.find((c) => c.id === runPlace.connectorId)?.name ?? "your cluster";
    return runPlace.namespace && runPlace.namespace !== "argo" ? `${cluster} · ${runPlace.namespace}` : cluster;
  }, [runPlace, clusters]);
  const activeClusterId = runPlace?.connectorId ?? null;
  // The header chip's switch: that cluster goes first, the rest of the ranking follows it.
  const pickCluster = useCallback(
    (id: string) => {
      const c = clusters.find((x) => x.id === id);
      if (!c) return;
      const rest = clusterRanking ?? [];
      const options = listings[workflowId] ?? [];
      let own = rest.filter((t) => t.connectorId === id);
      if (own.length === 0) {
        const served = c.servedInstances?.length ? c.servedInstances : [undefined];
        const all = served.map((s) => ({
          connectorId: id,
          argoInstanceId: s?.argoInstanceId,
          namespace: s?.namespace || "argo",
        }));
        // The server ranks ten at most. The saved order gives up a place only when it is full,
        // and one that can take the run is always among those that fit.
        const room = Math.max(1, 10 - rest.length);
        own = all.slice(0, room);
        const { first } = placeRun(all, options);
        if (first && !own.includes(first)) own[room - 1] = first;
      } else if (!placeRun(own, options).first) {
        // None of its ranked namespaces can take the run, so one that can goes in after them.
        const can = options.find((o) => o.connectorId === id && o.available);
        if (can) {
          own = [...own.slice(0, 9), { connectorId: id, argoInstanceId: can.argoInstanceId, namespace: can.namespace }];
        }
      }
      setClusterRanking([...own, ...rest.filter((t) => t.connectorId !== id)].slice(0, 10));
    },
    [clusters, clusterRanking, listings, workflowId],
  );
  // The listing needs the run permission, so it waits to know the viewer holds it; asking without it is audited.
  const mayList = caps.status !== "loading" && (workflowsLoaded || workflowsUnread) && !viewOnly;
  useEffect(() => {
    // A workflow that is gone says so when Run is pressed.
    if (workflowId && mayList) void readRanking().catch(() => {});
    // Only a different workflow needs its listing fetched; readRanking changes with the ranking itself.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workflowId, mayList]);
  const testTarget = useMemo(() => {
    if (runPlace === undefined) return null;
    if (runPlace === null) return "the first cluster that can take it";
    const cluster = clusters.find((c) => c.id === runPlace.connectorId)?.name ?? "your cluster";
    return `${cluster} (namespace ${runPlace.namespace || "argo"})`;
  }, [runPlace, clusters]);
  useEffect(() => {
    if (showTestPanel) void readRanking().catch(() => {});
    // Once per opening: every read changes readRanking until an order is held.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [showTestPanel]);

  // Where this CronWorkflow is deployed, so the CTA can say so and take it back. Null when that could not be read.
  const [deployments, setDeployments] = useState<ScheduleDeployment[] | null>([]);
  const refreshDeployments = useCallback(() => {
    if (!workflowId || kind !== "CronWorkflow") {
      setDeployments([]);
      return;
    }
    api
      .listScheduleDeployments(workflowId)
      .then(setDeployments)
      .catch(() => setDeployments(null));
  }, [workflowId, kind]);
  // Live objects in settings can change a deployed schedule, so read again on the way back.
  useEffect(refreshDeployments, [refreshDeployments, showSettings]);

  // The Deploy-schedule CTA (CronWorkflow docs only): apply the saved CronWorkflow
  // to a connector-served cluster so Argo's cron controller schedules it. Mirrors
  // the Run CTA's connector selection: an online connector, else the just-in-time
  // connect flow. Unlike Run there is no live canvas overlay (a schedule is standing
  // and not a single run); a status flash confirms the deploy.
  const startDeploySchedule = useCallback(
    () =>
      whilePlacing("Deploying…", async () => {
        setRunError(null);
        setRunErrorFromValidity(false);
        setRunErrorAsked(false);
        const read = await readRanking().catch((e: Error) => {
          setRunError(e.message);
          return null;
        });
        if (!read) return;
        const { target: ranked, nowhere } = read;
        const online = clusters.filter((c) => c.status === "online");
        if (!ranked && online.length === 0) {
          openConnectIntent();
          return;
        }
        if (nowhere) {
          setRunError(`Schedule not deployed. None of the clusters it may go to can take it. ${nowhere}.`);
          return;
        }
        const target = ranked
          ? {
              connectorId: ranked.connectorId,
              argoInstanceId: ranked.argoInstanceId,
              namespace: ranked.namespace,
            }
          : { connectorId: online[0].id, namespace: "argo" };
        try {
          await api.deploySchedule(workflowId, target);
          const cluster = clusters.find((c) => c.id === target.connectorId)?.name ?? "your cluster";
          flashStatus(`Schedule deployed to ${cluster}, namespace ${target.namespace}.`);
          refreshDeployments();
        } catch (e) {
          flashStatus(`Couldn't deploy the schedule: ${e instanceof Error ? e.message : String(e)}`);
        }
      }),
    [clusters, workflowId, flashStatus, readRanking, refreshDeployments, whilePlacing],
  );

  const removeSchedule = useCallback(() => {
    setConfirming({
      title: "Remove this schedule?",
      body: `Dagweave deletes the CronWorkflow from ${deploymentsLabel(deployments ?? [])}. It stops starting runs. Runs already going carry on.`,
      action: "Remove schedule",
      run: async () => {
        try {
          const gone = await api.removeSchedule(workflowId);
          flashStatus(scheduleRemovedMessage(gone));
        } catch (e) {
          flashStatus(`Couldn't remove the schedule: ${e instanceof Error ? e.message : String(e)}`);
        }
        refreshDeployments();
      },
    });
  }, [deployments, workflowId, flashStatus, refreshDeployments]);

  // Stable so CanvasRun's frame effect doesn't re-run on every render.
  const onRunOverlay = useCallback(
    (o: RunOverlay) => overlayStore.publish(o),
    [overlayStore],
  );

  // Dismiss the live overlay and clear the per-node tint, returning to editing.
  const closeCanvasRun = useCallback(() => {
    setCanvasRun(null);
    overlayStore.publish(EMPTY_OVERLAY);
  }, [overlayStore]);

  // --- Command palette (trigger / step picker) ---------------------------
  const openStepPicker = useCallback(
    (nodeId: string) => {
      if (!readOnlyEditor) setPicker({ mode: "step", afterNodeId: nodeId });
    },
    [readOnlyEditor],
  );
  const openWorkflowTemplate = useCallback((nodeId: string) => {
    const n = nodesRef.current.find((x) => x.id === nodeId);
    const ref = n && wftRefOf(n.data);
    if (ref) setWftView(ref);
  }, []);
  const canvasActions = useMemo(
    () => ({
      onAddStep: openStepPicker,
      onEnterSubflow: enterSubflow,
      onOpenWorkflowTemplate: openWorkflowTemplate,
      readOnly: readOnlyEditor,
    }),
    [openStepPicker, enterSubflow, openWorkflowTemplate, readOnlyEditor],
  );

  // Where a WorkflowTemplate's body can come from: the catalog, the registry, or a
  // WorkflowTemplate saved under that name, such as one imported from a cluster.
  const loadWorkflowTemplate = useCallback(
    async (ref: WftRef): Promise<{ ir: IR; workflowId?: string } | null> => {
      const fromCatalog = ref.itemId
        ? catalogItems.find((c) => c.typeId === ref.itemId)?.wft
        : undefined;
      const yaml =
        fromCatalog ??
        (await ensureUserTemplate(ref.name))?.body ??
        (await api.marketplaceListing(ref.name).catch(() => null))?.body;
      if (yaml) return { ir: (await api.decompile(yaml)).ir };
      // A Workflow is often named after the template it calls, so only a saved template counts, never the open one.
      for (const w of workflowsRef.current) {
        if (w.name !== ref.name || w.id === workflowIdRef.current) continue;
        const ir = await api.getWorkflow(w.id);
        if (!ir.kind || ir.kind === "WorkflowTemplate" || ir.kind === "ClusterWorkflowTemplate") {
          return { ir, workflowId: w.id };
        }
      }
      return null;
    },
    [catalogItems, ensureUserTemplate],
  );

  // Step picker items, ranked by what likely follows `sourceTypeId`. Every
  // registry step node is a Core node (a thin wrapper over one of Argo's seven
  // leaf types), including the git ones. Rank order is preserved.
  const stepItems = useCallback(
    (sourceTypeId: string): PickerItem[] => {
      // paletteHidden types (imported-only resource:/http: leaves) can only arrive
      // by import, not from the palette. They stay in typesMap so the Inspector
      // can still render an imported node's editable form.
      const ranked = rankSteps(sourceTypeId, nodeTypeList).filter(
        (t) => !t.paletteHidden,
      );
      const steps: PickerItem[] = ranked.map((t) => ({
        source: "core",
        id: t.typeId,
        group: "Core",
        label: t.label,
        hint: t.description,
        icon: <NodeIcon typeId={t.typeId} />,
      }));
      // The vendored catalog items form a "Catalog" group after Core. Picking one
      // is routed by source in onPickerSelect to a catalog-ref node (its id is the
      // catalog item id, matched against catalogItems there).
      const catalog: PickerItem[] = catalogItems
        .filter((t) => !t.paletteHidden)
        .map((t) => ({
          source: "catalog",
          id: t.typeId,
          group: "Catalog",
          label: t.label,
          hint: t.description,
          icon: <NodeIcon typeId={CATALOG_REF_TYPE} />,
          badge: t.version ? `v${t.version}` : undefined,
        }));
      // Referenceable WFTs. The caller's own form a "My Templates" group (source
      // "user"); those shared team-visible from another team the caller belongs to
      // form a "Team Templates" group (source "team"). Their id is the latest version's
      // minted name, matched by source in onPickerSelect to drop a catalog-ref node that
      // references it directly.
      const wftItem = (
        t: TemplateEntry,
        source: PickerSource,
        group: string,
        hint: string,
      ): PickerItem => {
        const latest = t.versions[t.versions.length - 1];
        return {
          source,
          id: latest?.name ?? t.base,
          group,
          label: t.base,
          hint,
          icon: <NodeIcon typeId={CATALOG_REF_TYPE} />,
          badge: latest ? `v${latest.version}` : undefined,
        };
      };
      const mine: PickerItem[] = userTemplates
        .filter((t) => !t.shared)
        .map((t) => wftItem(t, "user", "My WorkflowTemplates", "Your WorkflowTemplate"));
      const team: PickerItem[] = userTemplates
        .filter((t) => t.shared)
        .map((t) => wftItem(t, "team", "Team WorkflowTemplates", "Shared by your team"));
      return [...steps, ...catalog, ...mine, ...team];
    },
    [nodeTypeList, catalogItems, userTemplates],
  );

  const triggerItems: PickerItem[] = useMemo(
    () =>
      TRIGGER_TYPES.map((t) => ({
        source: "trigger" as const,
        id: t.kind,
        group: "Triggers",
        label: t.label,
        sub: t.sub,
        hint: t.hint,
      })),
    [],
  );

  const pickerItems: PickerItem[] = useMemo(() => {
    if (!picker) return [];
    if (picker.mode === "trigger") return triggerItems;
    if (picker.mode === "first") return stepItems("trigger");
    const src = nodesRef.current.find((n) => n.id === picker.afterNodeId);
    const srcTypeId =
      src?.type === TRIGGER_NODE_TYPE ? "trigger" : (src?.data.typeId ?? "trigger");
    return stepItems(srcTypeId);
  }, [picker, triggerItems, stepItems]);

  const onPickerSelect = useCallback(
    (item: PickerItem) => {
      if (!picker) return;
      // Route by the item's source, never by re-matching its id against lists: ids
      // can collide across sources (a Core typeId, a catalog id, and a user's
      // template name can all coincide), so the id alone is ambiguous.
      const afterId = picker.mode === "step" ? picker.afterNodeId : undefined;
      switch (item.source) {
        case "trigger":
          placeTrigger(item.id as TriggerKind);
          break;
        case "catalog": {
          const catItem = catalogItems.find((c) => c.typeId === item.id);
          if (catItem) placeCatalogNode(catItem, afterId);
          break;
        }
        case "user":
        case "team": {
          const entry = userTemplates.find(
            (t) => t.versions[t.versions.length - 1]?.name === item.id,
          );
          if (entry) void placeUserTemplateNode(entry, afterId);
          break;
        }
        case "core":
          if (picker.mode === "step") addStepAfter(picker.afterNodeId, item.id);
          else placeStep(item.id);
          break;
      }
      setPicker(null);
    },
    [
      picker,
      catalogItems,
      userTemplates,
      placeTrigger,
      placeUserTemplateNode,
      placeCatalogNode,
      placeStep,
      addStepAfter,
    ],
  );

  // Why Run/Test are unavailable (or null when runnable). Drives both the
  // disabled state and the reason surfaced on the buttons, so a first-time user
  // is never left staring at a dead Run with no explanation.
  const runBlockedReason = runDisabledReason({
    viewOnly,
    emailVerificationEnabled,
    emailVerified: auth.mode === "authed" ? auth.user?.emailVerified : true,
    workflowId,
    saving: saveState === "saving",
    // The root graph, not the visible one: drilled into a subflow the visible
    // nodes can be momentarily empty while the workflow is not.
    canvasEmpty: root.nodes.every((n) => n.type === TRIGGER_NODE_TYPE),
  });
  // What starts the saved workflow, said on the laptop's bar and on the phone view.
  const startsLine = workflowId && !workflowMissing ? (
    <StartsLine workflowId={workflowId} isCron={kind === "CronWorkflow"} cron={cron} deployed={deployments} />
  ) : null;
  // A machine's runs are unmetered, so no limit stops one; the rest still does.
  const machineRunBlockedReason = runDisabledReason({
    viewOnly,
    emailVerificationEnabled,
    emailVerified: auth.mode === "authed" ? auth.user?.emailVerified : true,
    workflowId,
    saving: saveState === "saving",
    canvasEmpty: root.nodes.length === 0,
  });

  // Every overlay except the tour itself. The tour renders above all of them, so
  // opening one while it is up leaves the lower modal's controls dead:
  // document.elementFromPoint returns the tour's own card. It yields to whatever else is open and comes back when that closes.
  const otherOverlayOpen =
    showYaml ||
    showCode ||
    showImport ||
    showLibrary ||
    showWorkflows ||
    showTemplates ||
    showSettings ||
    showTriggers ||
    showAnalysis ||
    showPublish ||
    showShare ||
    picker !== null ||
    executionsFor !== null ||
    viewingRunId !== null ||
    subflowNode !== null ||
    wftView !== null ||
    confirming !== null ||
    prompting !== null ||
    pendingType !== undefined;

  // The overlays that sit over the canvas; while one is up the delete key isn't the canvas's.
  undoKeysRef.current = view === "editor" && !otherOverlayOpen && !readOnlyEditor;

  // --- Retrying the node-type load from the empty card ------------------------
  // The first load is the mount effect, which also hydrates the draft, so Retry is its own
  // small call: it only refills the step lists and clears the error. ErrorState owns the button.
  const retryingRef = useRef(false);
  const addStepRef = useRef<HTMLButtonElement>(null);
  const focusAddStepRef = useRef(false);
  const retryLoad = useCallback(async (): Promise<boolean> => {
    if (retryingRef.current) return false;
    retryingRef.current = true;
    try {
      const [types, cat] = await Promise.all([
        api.getNodeTypes(),
        api.catalog().catch(() => [] as NodeType[]),
      ]);
      setNodeTypeList(types);
      setTypesMap(indexNodeTypes(types));
      setCatalogItems(cat);
      focusAddStepRef.current = true;
      setLoadError(null);
      return true;
    } catch (e) {
      setLoadError(e);
      return false;
    } finally {
      retryingRef.current = false;
    }
  }, []);
  useEffect(() => {
    if (loadError === null && focusAddStepRef.current) {
      focusAddStepRef.current = false;
      addStepRef.current?.focus();
    }
  }, [loadError]);

  // --- Fit View and the pane's insets --------------------------------------
  // The banner column sits over the pane, so Fit View pads around it (useCanvasInsets) and
  // refits when it moves, until the user takes the viewport themselves by panning, zooming or
  // pressing a zoom button. Fit View, a new workflow or a drill in or out hands it back.
  const [paneEl, setPaneEl] = useState<HTMLDivElement | null>(null);
  const insets = useCanvasInsets(paneEl);
  const autoFitRef = useRef(true);
  const needFitRef = useRef(true);
  const fitFrameRef = useRef(0);
  const nodesInitialized = useNodesInitialized();
  const fitDuration = () =>
    window.matchMedia("(prefers-reduced-motion: reduce)").matches ? 0 : 200;
  // React Flow's fitView centres the graph in the whole pane and only nudges it back when the
  // padding is crossed, so a small graph would sit under the overlays. This frames the graph in
  // the box the overlays leave, at most natural size and at least 0.1. Past the cull threshold
  // most cards have no measured size yet, so React Flow's own fit does it.
  const fitPadded = useCallback(
    (duration: number) => {
      const ns = getNodes();
      if (ns.length === 0 || insets.width === 0) return;
      const map = miniMapShown(ns.length, insets.width, inspectorMaximized) ? MINIMAP_ROW : 0;
      const padding = { top: insets.top + 24, right: 24, bottom: 24 + map, left: 56 };
      if (ns.length > CULL_ABOVE_NODES || ns.some((n) => !n.measured)) {
        void fitView({ padding, minZoom: 0.1, maxZoom: 1, duration });
        return;
      }
      const w = Math.max(1, insets.width - padding.left - padding.right);
      const h = Math.max(1, insets.height - padding.top - padding.bottom);
      const vp = getViewportForBounds(getNodesBounds(ns), w, h, 0.1, 1, 0);
      void setViewport(
        { x: vp.x + padding.left, y: vp.y + padding.top, zoom: vp.zoom },
        duration > 0 ? { duration } : undefined,
      );
    },
    [getNodes, fitView, setViewport, insets.top, insets.width, insets.height, inspectorMaximized],
  );
  // A new workflow starts fitted, and the fit waits for its cards to be measured.
  useEffect(() => {
    autoFitRef.current = true;
    needFitRef.current = true;
    setRunError(null);
    setRunErrorFromValidity(false);
  }, [canvasGen]);
  useEffect(() => {
    if (!needFitRef.current || !nodesInitialized || insets.width === 0) return;
    needFitRef.current = false;
    fitPadded(0);
  }, [nodesInitialized, insets.width, fitPadded]);
  // The overlays or the pane moved: keep the graph framed, unless the user has taken over.
  useEffect(() => {
    if (!autoFitRef.current || needFitRef.current) return;
    cancelAnimationFrame(fitFrameRef.current);
    fitFrameRef.current = requestAnimationFrame(() => fitPadded(0));
    return () => cancelAnimationFrame(fitFrameRef.current);
  }, [fitPadded]);
  const showMiniMap = miniMapShown(nodes.length, insets.width, inspectorMaximized);

  return (
    <div className="app">
      {/* First in the page, ahead of the top bar, so Tab reaches it before anything else. */}
      <a
        className="rp-skip"
        href={viewingRunId !== null ? "#rp-content" : "#main-content"}
        onClick={(e) => {
          e.preventDefault();
          document.getElementById(viewingRunId !== null ? "rp-content" : "main-content")?.focus();
        }}
      >
        Skip to content
      </a>
      <TopBar
        page={
          route.page === "run"
            ? "runs"
            : under.page === "runs" || under.page === "triggers" || under.page === "workflows"
              ? under.page
              : under.page === "analysis"
                ? "runs"
                : null
        }
        onNew={startBlank}
        onWorkflowsClick={() => navigate({ page: "workflows" })}
        onImportClick={() => setShowImport(true)}
        onTemplatesClick={() => setShowTemplates(true)}
        onLibraryClick={() => setShowLibrary(true)}
        onRunsClick={openRuns}
        onTriggersClick={() => navigate({ page: "triggers" })}
        onFailedRunsClick={() => navigate({ page: "runs", phase: "failed" })}
        runsFailedCount={runsFailedCount}
        runsApprovalCount={runsApprovalCount}
        onApprovalRunsClick={() => navigate({ page: "runs", phase: "approval" })}
        runsFailedWindow={windowLabel(RUNS_WINDOW_DAYS)}
        onRankClusters={() => setShowClusterRank(true)}
        runWhere={runWhere}
        clusters={clusters.map((c) => ({ id: c.id, name: c.name, status: c.status, unresponsive: c.unresponsive }))}
        activeClusterId={activeClusterId}
        onPickCluster={pickCluster}
        onConnectorsClick={openClusters}
        onSettingsClick={() => navigate({ page: "settings", pane: auth.mode === "authed" ? "people" : CLUSTERS_PANE })}
        onConnectCluster={openConnectIntent}
        themeMode={themeMode}
        onThemeChange={setThemeMode}
        user={auth.mode === "authed" ? auth.user : null}
        onLogout={auth.logout}
        teams={teams}
      />
      {/* The workflow's own controls sit under the global header, and only on the editor. */}
      {view === "editor" && under.page !== "triggers" && under.page !== "settings" && !showWorkflows && !showAnalysis && (
      <EditorBar
        inert={viewingRunId !== null}
        name={name}
        onNameChange={(next) => {
          setName(next);
          if (kind !== "CronWorkflow") setGenerateName("");
        }}
        viewOnly={readOnlyEditor}
        mayRun={!viewOnly}
        saveState={saveState}
        onRetrySave={() => void autosave()}
        onCloseWorkflow={onCloseWorkflow}
        startsLine={narrow ? null : startsLine}
        onOpenRun={openRun}
        workflowId={workflowId || null}
        onPublishTemplate={onPublishTemplate}
        onGetYaml={() => setShowYaml(true)}
        onSyncToGit={() => setShowPublish(true)}
        onRun={() => void startCanvasRun()}
        hideRun={workflowMissing || (viewingRunId !== null && missingRun === viewingRunId)}
        machines={machines.map((m) => ({ id: m.id, name: m.name, online: m.status === "online" }))}
        onRunOnMachine={(id) => void startCanvasRun(id)}
        machineRunBlockedReason={machineRunBlockedReason}
        onTest={() => setShowTestPanel(true)}
        onDeploySchedule={() => void startDeploySchedule()}
        placing={placing}
        deployedTo={deployments?.length ? deploymentsLabel(deployments) : null}
        onRemoveSchedule={removeSchedule}
        isCron={kind === "CronWorkflow"}
        canPublish={!!workflowId}
        canRun={runBlockedReason === null}
        runBlockedReason={runBlockedReason}
        runInvalidReason={validityError}
        onWorkflowSettingsClick={openWorkflowSettings}
        onWorkflowRunsClick={() => navigate({ page: "runs", workflow: workflowId })}
        onWorkflowTriggersClick={() => navigate({ page: "triggers", workflow: workflowId })}
        onWorkflowHistoryClick={
          caps.status !== "ready" || caps.can.manage
            ? () => navigate({ page: "workflows", history: workflowId })
            : undefined
        }
        onShareClick={readOnlyEditor ? undefined : () => setShowShare(true)}
        hasSavedWorkflow={!!workflowId}
        status={status}
        statusTitle={statusTitle}
        gitStatusText={linked ? gitModel.text : null}
        gitChip={
          showGitChip ? (
            <GitChip
              link={linked}
              model={gitModel}
              openedHash={gitOpenedHash}
              edited={gitEdited}
              pushed={gitPushed}
              pushError={gitPushError}
              onPush={() => setShowPublish(true)}
              onPull={() => (linked ? onLoad(linked.workflowId) : undefined)}
              onUnlink={onUnlinkGit}
              loadChanges={loadGitChanges}
            />
          ) : undefined
        }
        onDismissStatus={() => setStatus(null)}
      />
      )}
      {/* Where the skip link lands: focus here, and the next Tab is the page itself. */}
      <div id="main-content" tabIndex={-1} className="main-anchor" />

      {emailVerificationEnabled &&
        auth.mode === "authed" &&
        auth.user &&
        auth.user.emailVerified === false && <VerifyBanner unsaved={saveState === "blocked"} />}

      {auth.mode === "authed" && auth.user && !auth.user.impersonating && (
        <RemovedNotice userId={auth.user.id} teams={teams.state} />
      )}

      {auth.mode === "authed" && auth.user?.impersonating && (
        <ImpersonationBanner
          targetEmail={auth.user.impersonatedEmail}
          adminEmail={auth.user.realAdminEmail}
          expiresAt={auth.user.impersonationExpiresAt}
        />
      )}

      {/* The editor stays mounted under Settings so the draft survives, but must not take focus. */}
      <div className="body" inert={showSettings || viewingRunId !== null}>
        {showWorkflows ? (
          <ErrorBoundary
            fallback={
              <PanelFallback
                title="Workflows"
                what="The workflows page"
                onClose={() => navigate({ page: "editor" })}
              />
            }
          >
            <WorkflowsPage
              me={me}
              teams={teams.state}
              workflows={workflows}
              loaded={workflowsLoaded}
              unread={workflowsUnread}
              onLibrary={() => setShowLibrary(true)}
              onImport={() => setShowImport(true)}
              currentId={workflowId}
              history={under.page === "workflows" ? under.history : undefined}
              onHistory={(history) => navigate({ page: "workflows", history })}
              onFailedRuns={() => navigate({ page: "runs", phase: "failed", range: "24h" })}
              onRun={openRun}
              // Opening a workflow means the canvas, whichever page it was picked from.
              onNew={startBlank}
              onLoad={(id) => {
                navigate({ page: "editor" });
                return onLoad(id);
              }}
              onRename={onRenameWorkflow}
              onDuplicate={onDuplicateWorkflow}
              onDelete={onDeleteWorkflow}
              onMove={onMoveWorkflow}
              onSetLabels={onSetWorkflowLabels}
              onExecutions={(id, name) => setExecutionsFor({ id, name })}
            />
          </ErrorBoundary>
        ) : showTriggers ? (
          <ErrorBoundary
            fallback={
              <PanelFallback
                title="Triggers"
                what="The triggers page"
                onClose={() => navigate({ page: "editor" })}
              />
            }
          >
            <TriggersPage
              workflows={workflows.filter((w) => !w.readOnly)}
              workflowFilter={under.page === "triggers" ? under.workflow : undefined}
              onFilter={(workflow) => navigate({ page: "triggers", workflow })}
              selectedId={under.page === "triggers" ? under.trigger : undefined}
              onSelect={(trigger) => {
                const to: Route = {
                  page: "triggers",
                  workflow: under.page === "triggers" ? under.workflow : undefined,
                  trigger,
                };
                const opened = under.page === "triggers" && under.trigger;
                if (trigger && !opened) {
                  // Opening the panel is a step, so Back closes it.
                  window.history.pushState({ dagweave: true, panel: true }, "", routePath(to));
                  showRoute(to);
                } else if (!trigger && window.history.state?.panel) window.history.back();
                else navigate(to);
              }}
              canvasWorkflowId={workflowId || undefined}
              canvasUnsaved={!narrow && !workflowId && nodes.length > 0}
              connectors={clusters}
              onOpenRun={openRun}
              onOpenClusters={openClusters}
              onConnectCluster={() => {
                openConnectIntent();
              }}
            />
          </ErrorBoundary>
        ) : showAnalysis ? (
          <ErrorBoundary
            fallback={
              <PanelFallback
                title="Analysis"
                what="The analysis page"
                onClose={() => leave({ page: "editor" })}
              />
            }
          >
            <AnalysisPage onOpenRun={openRun} />
          </ErrorBoundary>
        ) : view === "runs" ? (
          <ErrorBoundary
            fallback={
              <PanelFallback
                title="Runs"
                what="The runs view"
                onClose={() => leave({ page: "editor" })}
              />
            }
          >
          <ExecutionsModal
            me={me}
            clusters={clusters}
            onClose={() => leave({ page: "editor" })}
            onOpenRun={openRun}
            onAnalysis={() => navigate({ page: "analysis" })}
            hasConnector={connectors.some((c) => c.status === "online")}
            onStartRun={() => setShowStartRun(true)}
            startAccess={
              caps.ready && !caps.can.run ? (workflows.some((w) => w.can?.run) ? "some" : "none") : undefined
            }
            phase={under.page === "runs" ? under.phase : undefined}
            connector={under.page === "runs" ? under.connector : undefined}
            workflow={under.page === "runs" ? under.workflow : undefined}
            group={under.page === "runs" ? under.group : undefined}
            range={under.page === "runs" ? under.range : undefined}
            ns={under.page === "runs" ? under.namespace : undefined}
            argoName={under.page === "runs" ? under.name : undefined}
            test={under.page === "runs" ? under.test : undefined}
            q={under.page === "runs" ? under.q : undefined}
            day={under.page === "runs" ? under.day : undefined}
            connectorName={
              under.page === "runs" && under.connector
                ? [...connectors, ...machines].find((c) => c.id === under.connector)?.name
                : undefined
            }
            onFilter={(f) => navigate({ page: "runs", ...f })}
            onOpenWorkflow={openWorkflow}
            onConnectCluster={() => {
              // Back to the editor first: that is where Run lives afterwards.
              navigate({ page: "editor" });
              openConnectIntent();
            }}
          />
          </ErrorBoundary>
        ) : narrow ? (
          <PhoneWorkflowView
            startsLine={startsLine}
            notice={importNotice}
            description={settings.annotations?.[DESCRIPTION_ANNOTATION]}
            name={name}
            steps={phoneSteps(root.nodes, root.edges, (id) => typesMap[id]?.label)}
            hasWorkflow={!!workflowId}
            canRun={runBlockedReason === null}
            runHidden={
              workflowMissing ||
              (viewingRunId !== null && missingRun === viewingRunId) ||
              !!workflows.find((w) => w.id === workflowId)?.readOnly
            }
            runBlockedReason={runBlockedReason}
            onRun={() => void startCanvasRun()}
            runError={runError}
            queued={queuedFrom !== null && queuedFrom === workflowId}
            onDismissQueued={() => setQueuedFrom(null)}
            onQueuedRuns={() => navigate({ page: "runs", phase: "queued" })}
            onRuns={() => (workflowId ? setExecutionsFor({ id: workflowId, name }) : navigate({ page: "runs" }))}
          />
        ) : (
        <>
        <CanvasActionsContext.Provider value={canvasActions}>
         <RunOverlayContext.Provider value={overlayStore}>
          <RunBlockContext.Provider value={blockedNodes}>
          <div
            ref={setPaneEl}
            className={`canvas-wrap${runActive ? " canvas-running" : ""}`}
          >
            {/* Nothing closes the canvas, so its fallback hands the workflow back and has no Close. */}
            {/* Keyed on the swap rather than the id: an unsaved workflow gains its id mid-edit and would remount the canvas under the user. */}
            <ErrorBoundary
              key={canvasGen}
              fallback={
                <div className="canvas-empty">
                  <div className="canvas-empty-card">
                    <h2>This workflow can't be drawn</h2>
                    <p className="modal-error">
                      Something went wrong drawing it. Your workflow is safe, and
                      the toolbar still works.
                    </p>
                    <div className="canvas-empty-actions">
                      <button
                        className="primary canvas-empty-btn"
                        onClick={() => setShowYaml(true)}
                      >
                        Get YAML
                      </button>
                    </div>
                  </div>
                </div>
              }
            >
            <ReactFlow
              proOptions={{ hideAttribution: true }}
              className={connectFrom ? `rf-connecting rf-from-${connectFrom}` : undefined}
              forceColorMode={theme}
              nodes={nodes}
              edges={shownEdges}
              nodeTypes={rfNodeTypes}
              edgeTypes={rfEdgeTypes}
              onNodesChange={onNodesChange}
              onEdgesChange={onEdgesChange}
              onNodesDelete={onNodesDelete}
              onConnect={onConnect}
              onConnectStart={onConnectStart}
              onConnectEnd={onConnectEnd}
              nodesDraggable={!readOnlyEditor}
              nodesConnectable={!readOnlyEditor}
              edgesReconnectable={!readOnlyEditor}
              isValidConnection={isValidConnection}
              onNodeDoubleClick={(_, n) => {
                // Double-clicking an editable subflow node drills into its inner
                // graph; an imported steps/DAG raw node opens the read-only viewer.
                if (n.data.typeId === SUBFLOW_TYPE) {
                  enterSubflow(n.id);
                  return;
                }
                if (subflowGraph(n.data.raw)) setSubflowNodeId(n.id);
                else openWorkflowTemplate(n.id);
              }}
              onSelectionChange={({ nodes: sel }) => {
                const id = sel[0]?.id ?? null;
                // While a run is painted on, a card with run state opens its logs, not its settings.
                if (id && overlayStore.get().phaseByNodeId[id]) return;
                setSelectedNodeId(id);
              }}
              onNodeClick={(_, n) => {
                const step = overlayStore.get().phaseByNodeId[n.id]?.runNodeId;
                if (!canvasRun || !step) return;
                setSelectedNodeId(null);
                navigate({ page: "run", runId: canvasRun.runId, step });
              }}
              // React Flow listens on `document`, so a modal cannot shield the canvas.
              deleteKeyCode={otherOverlayOpen || readOnlyEditor ? null : CANVAS_DELETE_KEYS}
              onlyRenderVisibleElements={nodes.length > CULL_ABOVE_NODES}
              minZoom={0.1}
              // A user's own pan or zoom ends auto-fit; the Fit button gives it back. A fit the app
              // runs itself has no event.
              onMoveStart={(e) => {
                if (e) autoFitRef.current = false;
              }}
            >
              <Background {...canvasBackgroundProps} />
              <Controls
                showInteractive={false}
                showFitView={false}
                onZoomIn={() => {
                  autoFitRef.current = false;
                }}
                onZoomOut={() => {
                  autoFitRef.current = false;
                }}
              >
                <ControlButton
                  title="Fit View"
                  aria-label="Fit View"
                  onClick={() => {
                    autoFitRef.current = true;
                    fitPadded(fitDuration());
                  }}
                >
                  <svg viewBox="0 0 32 30" aria-hidden="true">
                    <path d="M3.692 4.63c0-.53.4-.938.939-.938h5.215V0H4.708C2.13 0 0 2.054 0 4.63v5.216h3.692V4.631zM27.354 0h-5.2v3.692h5.17c.53 0 .984.4.984.939v5.215H32V4.631A4.624 4.624 0 0027.354 0zm.954 24.83c0 .532-.4.94-.939.94h-5.215v3.768h5.215c2.577 0 4.631-2.13 4.631-4.707v-5.139h-3.692v5.139zm-23.677.94c-.531 0-.939-.4-.939-.94v-5.138H0v5.139c0 2.577 2.13 4.707 4.708 4.707h5.138V25.77H4.631z" />
                  </svg>
                </ControlButton>
              </Controls>
              {/* Never culled: past the threshold it is the only map of the graph.
                  Hidden while the canvas is empty, because a map of nothing is a
                  blank panel on a new user's first screen, next to an empty state
                  inviting them to add their first step. */}
              {showMiniMap && <CanvasMiniMap />}
            </ReactFlow>
            </ErrorBoundary>

            {/* Empty state: no palette wall. Offer both paths: a trigger is
                optional, so a flow can start straight from a step. Inside a
                subflow drill-in there is no trigger, only steps. */}
            {nodes.length === 0 && !(viewingRunId && missingRun === viewingRunId) && (
              <div className="canvas-empty">
                <div className="canvas-empty-card">
                  {drillStack.length > 0 ? (
                    <>
                      <h2>This subflow is empty</h2>
                      <p>Add the first step of the nested workflow.</p>
                      <div className="canvas-empty-actions">
                        <button
                          ref={addStepRef}
                          className="primary canvas-empty-btn"
                          onClick={() => setPicker({ mode: "first" })}
                        >
                          Add a step
                        </button>
                      </div>
                    </>
                  ) : (
                    <>
                      <h2>Start your workflow</h2>
                      <p>Start with a trigger, or go straight to a step.</p>
                      <div className="canvas-empty-actions">
                        <button
                          className="primary canvas-empty-btn"
                          onClick={() => setPicker({ mode: "trigger" })}
                        >
                          Add a trigger
                        </button>
                        <button
                          ref={addStepRef}
                          className="canvas-empty-btn"
                          onClick={() => setPicker({ mode: "first" })}
                        >
                          Add a step
                        </button>
                      </div>
                      <div className="canvas-empty-tertiary">
                        <button className="link-button" onClick={() => setShowImport(true)}>
                          Import YAML
                        </button>
                        <button className="link-button" onClick={() => setShowLibrary(true)}>
                          Start from an example
                        </button>
                      </div>
                    </>
                  )}
                  {loadError != null && (
                    <ErrorState
                      compact
                      title="Steps didn't load"
                      error={loadError}
                      note="Only built-in steps are available until it loads."
                      onRetry={retryLoad}
                    />
                  )}
                </div>
              </div>
            )}


            {reject && (
              <div
                className="connect-reject"
                style={{ left: reject.x, top: reject.y }}
              >
                {reject.msg}
              </div>
            )}

            {/* Everything that floats over the top middle of the canvas lives in one flow
                column, so a Git banner, a run rail and an error stack instead of painting over
                each other. Each keeps its own look; the column only places them. Top to bottom:
                where you are (crumbs), what blocks your work (conflict, draft, validity, run
                error), the live run, then where the file comes from (Git). */}
            {workflowMissing && (
              <div className="state-overlay">
                <div className="state-card">
                  <h1 ref={missingHeadingRef} tabIndex={-1}>
                    We couldn&apos;t find that workflow
                  </h1>
                  <p>It may have been deleted, or you may not have access to it.</p>
                  <div className="state-actions">
                    <button className="primary" onClick={() => setWorkflowMissing(false)}>
                      Back to editor
                    </button>
                    <button
                      onClick={() => {
                        setWorkflowMissing(false);
                        navigate({ page: "workflows" });
                      }}
                    >
                      Open workflows
                    </button>
                  </div>
                </div>
              </div>
            )}

            {openFailure && (
              <div className="state-overlay">
                <div className="state-card">
                  <ErrorState
                    title="Couldn't open that workflow"
                    error={openFailure.error}
                    onRetry={() => onLoad(openFailure.id)}
                    recoverFocus=".name-input"
                  />
                  <div className="state-actions">
                    <button onClick={() => setOpenFailure(null)}>Back to editor</button>
                  </div>
                </div>
              </div>
            )}

            <div className="canvas-banners">
            {drillStack.length > 0 && (
              <nav className="drill-crumbs" aria-label="Subflow breadcrumb">
                <button className="drill-crumb" onClick={() => drillTo(0)}>
                  {name || "Workflow"}
                </button>
                {drillStack.map((f, i) => {
                  const sub = f.nodes.find((n) => n.id === f.nodeId);
                  const label = stepDisplayName(sub?.id, sub?.data, "subflow");
                  const depth = i + 1;
                  const isLast = depth === drillStack.length;
                  return (
                    <span key={f.nodeId + i} className="drill-crumb-item">
                      <span className="drill-crumb-sep">›</span>
                      {isLast ? (
                        <span className="drill-crumb current">{label} ↗</span>
                      ) : (
                        <button
                          className="drill-crumb"
                          onClick={() => drillTo(depth)}
                        >
                          {label} ↗
                        </button>
                      )}
                    </span>
                  );
                })}
              </nav>
            )}

            {saveConflict && (
              <div className="draft-error-banner" role="alert" data-testid="save-conflict">
                <span className="draft-error-mark" aria-hidden="true">
                  !
                </span>
                <div className="draft-error-body">
                  <strong>This workflow changed somewhere else</strong>
                  <div className="draft-error-msg">
                    Your edits aren&apos;t saved yet. Reload to see the other change, or save
                    yours over it.
                  </div>
                  <div className="draft-error-actions">
                    <button onClick={() => void onLoad(workflowId)}>Reload</button>
                    <button
                      onClick={() => {
                        const copy = serverCopyRef.current;
                        if (copy) serverCopyRef.current = { ...copy, version: undefined };
                        setSaveConflict(false);
                        void autosave();
                      }}
                    >
                      Save mine over it
                    </button>
                  </div>
                </div>
              </div>
            )}

            {draftError && (
              <div className="draft-error-banner" role="alert">
                <span className="draft-error-mark" aria-hidden="true">
                  !
                </span>
                <div className="draft-error-body">
                  <strong>Couldn&apos;t reopen your last draft</strong>
                  <div className="draft-error-msg">
                    It&apos;s still saved in this browser, so you can download it or
                    try again.
                  </div>
                  <div className="draft-error-msg">{draftError}</div>
                  <div className="draft-error-actions">
                    <button onClick={downloadHeldDraft}>Download draft</button>
                    <button onClick={retryHeldDraft}>Try opening it again</button>
                  </div>
                </div>
                <button
                  className="draft-error-dismiss"
                  onClick={() => setDraftError(null)}
                  aria-label="Dismiss"
                  title="Dismiss"
                >
                  ×
                </button>
              </div>
            )}

            {importNotice}

            {/* Inline validity affordance: a persistent,
                low-key marker whenever the live canvas is invalid (a structural
                compile error, or a step missing a schema-required field),
                and not only on Run-click. Clicking it reveals the specific problem
                (which step, which field) in the run-error banner below; while that
                banner is up the marker steps aside so the two never stack. */}
            {validityError && !runError && (
              <button
                type="button"
                className="canvas-validity"
                onClick={() => {
                  setRunError(validityError);
                  setRunErrorFromValidity(true);
                  setRunErrorAsked(true);
                }}
                title="Show what needs fixing"
              >
                <span className="canvas-validity-mark" aria-hidden="true">
                  !
                </span>
                This workflow has an error
              </button>
            )}

            {runError && (
              <div className="run-error-banner" role="alert">
                <span className="run-error-mark" aria-hidden="true">
                  ✗
                </span>
                <div className="run-error-body">
                  <strong>{runErrorAsked ? "What needs fixing" : "Can't run this workflow yet"}</strong>
                  <div className="run-error-msg">{runError}</div>
                  {runErrorFromValidity && missingRequired[0] && (
                    <div className="draft-error-actions">
                      <button onClick={() => showStep(missingRequired[0].nodeId)}>Show step</button>
                    </div>
                  )}
                  {runErrorFromValidity && runError === yamlError && yamlErrorDetail && (
                    <details className="raw-detail">
                      <summary>Details</summary>
                      <pre>{yamlErrorDetail}</pre>
                    </details>
                  )}
                </div>
                <button
                  className="run-error-dismiss"
                  onClick={() => {
                    setRunError(null);
                    setRunErrorFromValidity(false);
                  }}
                  aria-label="Dismiss"
                  title="Dismiss"
                >
                  ×
                </button>
              </div>
            )}

            {canvasRun && (
              // Keyed on the run, same reason the run view is: a fresh run gets a fresh try.
              <ErrorBoundary
                key={canvasRun.runId}
                fallback={
                  <PanelFallback
                    title="Run"
                    what="The run panel"
                    onClose={closeCanvasRun}
                  />
                }
              >
              <CanvasRun
                runId={canvasRun.runId}
                viewOnly={viewOnly}
                source={canvasRun.source}
                machine={canvasRun.machine}
                me={me}
                nodes={nodes}
                steps={root.nodes}
                onOverlay={onRunOverlay}
                onClose={closeCanvasRun}
                onCancelled={() => {
                  closeCanvasRun();
                  flashStatus("Run cancelled before it reached a cluster.");
                }}
                onOpenDetail={openRun}
                onEditSample={
                  canvasRun.source === "test"
                    ? () => setShowTestPanel(true)
                    : undefined
                }
              />
              </ErrorBoundary>
            )}


            </div>

            {lastDeleted && lastDeleted.at === `${canvasGen}:${drillStack.length}` && (
              <div className="undo-toast" role="status" style={{ width: "max-content", maxWidth: "calc(100% - 16px)" }}>
                <span>
                  {lastDeleted.nodes.length === 1
                    ? `Deleted ${stepDisplayName(lastDeleted.nodes[0].id, lastDeleted.nodes[0].data, "step")}.`
                    : `Deleted ${lastDeleted.nodes.length} steps.`}
                  {lostInputs(lastDeleted, nodes)}
                </span>
                <button onClick={undoDelete} title="Undo (Ctrl+Z)">
                  Undo
                </button>
                <button
                  className="undo-toast-dismiss"
                  onClick={() => setLastDeleted(null)}
                  aria-label="Dismiss"
                  title="Dismiss"
                >
                  ×
                </button>
              </div>
            )}

            {showTestPanel && (
              <ErrorBoundary
                fallback={
                  <PanelFallback
                    title="Test"
                    what="The test panel"
                    onClose={() => setShowTestPanel(false)}
                  />
                }
              >
              <TestRunPanel
                params={params}
                files={runArtifactNames}
                initialSample={testSample}
                onRun={runTestSample}
                target={testTarget}
                onChangeTarget={() => setShowClusterRank(true)}
                onConnect={
                  clusters.length === 0
                    ? () => {
                        setShowTestPanel(false);
                        openConnectIntent();
                      }
                    : undefined
                }
                onClose={() => setShowTestPanel(false)}
                onOpenParameters={() => {
                  setShowTestPanel(false);
                  deselectNode();
                }}
                onAddSource={() => {
                  openAddSource();
                }}
              />
              </ErrorBoundary>
            )}
          </div>
          </RunBlockContext.Provider>
         </RunOverlayContext.Provider>
        </CanvasActionsContext.Provider>

        {/* The one pane nothing closes, so Close means drop the selection that fed it
            and mount a fresh one. A fallback here is a dead pane rather than a dead
            app, and the canvas beside it goes on working. */}
        {!workflowMissing && (
        <ErrorBoundary
          key={inspectorAttempt}
          fallback={
            <aside className="inspector">
              <p className="modal-error">
                {selectedTrigger ? "The trigger panel" : "The inspector"} couldn&apos;t be shown. The
                rest of the editor still works.
              </p>
              <button
                onClick={() => {
                  deselectNode();
                  setInspectorAttempt((n) => n + 1);
                }}
              >
                Close
              </button>
            </aside>
          }
        >
        {selectedTrigger ? (
          <TriggerPanel
            node={selectedTrigger}
            hasSteps={root.nodes.some((n) => n.type !== TRIGGER_NODE_TYPE)}
            cron={cron}
            onChangeTriggerKind={changeTriggerKind}
            onCronChange={setCron}
            readOnly={readOnlyEditor}
            workflowId={workflowId}
            connectors={clusters}
            onOpenTriggers={() => navigate({ page: "triggers", workflow: workflowId || undefined })}
          />
        ) : (
        <Inspector
          onMaximizedChange={setInspectorMaximized}
          readOnly={readOnlyEditor}
          selectedNode={selectedStepNode}
          selectedType={selectedType}
          selectedSchema={selectedSchema}
          advancedSchema={advancedSchema}
          onConfigChange={onConfigChange}
          stepOutputs={stepOutputs}
          onWhenChange={onWhenChange}
          exprScope={exprScope}
          loadPastRun={workflowId ? loadPastRunForBuilder : undefined}
          workflowId={workflowId || undefined}
          onOpenRun={(runId, step) => navigate({ page: "run", runId, step })}
          onDependsChange={onDependsChange}
          onNodeLoopChange={onNodeLoopChange}
          onNodeNameChange={onNodeNameChange}
          onNodeAdvancedChange={onNodeAdvancedChange}
          onNodeRawChange={onNodeRawChange}
          onNodeArgumentsChange={onNodeArgumentsChange}
          onRunAfter={onRunAfter}
          onOpenSubflow={(n) => setSubflowNodeId(n.id)}
          onDuplicate={
            // These carry a named template of their own, and two with one name don't compile.
            selectedStepNode &&
            selectedStepNode.data.raw === undefined &&
            selectedStepNode.data.typeId !== SUBFLOW_TYPE &&
            selectedStepNode.data.typeId !== WORKFLOW_TEMPLATE_REF_TYPE
              ? () => duplicateStep(selectedStepNode.id)
              : undefined
          }
          revealSettings={revealSettings}
          onOpenWorkflowSettings={openWorkflowSettings}
          onOpenNotifications={auth.mode === "authed" ? () => navigate({ page: "settings", pane: "notifications" }) : undefined}
          settings={settings}
          onSettingsChange={setSettings}
          params={params}
          onParamsChange={setParams}
          kind={kind}
          onKindChange={setKind}
          cron={cron}
          onCronChange={setCron}
          name={name}
          yaml={yaml}
          yamlError={yamlError}
          nodeYaml={nodeYaml}
          nodeYamlError={nodeYamlError}
          compiling={compiling}
          compileBusy={compileBusy}
          dark={theme === "dark"}
          cluster={cluster}
          unusedClaims={unusedClaims}
          subflow={drilledSubflow}
          templateNames={lifecycleTemplates}
          wftVersion={
            selectedWftVersion && {
              current: selectedWftVersion.current,
              latest: selectedWftVersion.latest?.version ?? null,
              onUse: selectedWftVersion.latest
                ? () => void moveStepToVersion(selectedWftVersion.nodeId, selectedWftVersion.latest!.name)
                : undefined,
            }
          }
        />
        )}
        </ErrorBoundary>
        )}
        </>
        )}
      </div>

      {showYaml && (
        <ErrorBoundary
          fallback={
            <PanelFallback title="YAML" what="The YAML drawer" onClose={() => setShowYaml(false)} />
          }
        >
        <YamlDrawer
          name={name}
          yaml={yaml}
          yamlError={yamlError}
          yamlErrorDetail={yamlErrorDetail}
          compiling={compiling}
          compileBusy={compileBusy}
          dark={theme === "dark"}
          kind={kind}
          onCompileToRun={compileToRun}
          onOpenEditor={() => {
            setShowYaml(false);
            setShowCode(true);
          }}
          onClose={() => setShowYaml(false)}
        />
        </ErrorBoundary>
      )}

      {showCode && (
        <ErrorBoundary
          fallback={
            <PanelFallback title="Code" what="The code editor" onClose={() => setShowCode(false)} />
          }
        >
        <CodeModal
          name={name}
          yaml={yaml}
          yamlError={yamlError}
          compiling={compiling}
          compileBusy={compileBusy}
          dark={theme === "dark"}
          readOnly={readOnlyEditor}
          kind={kind}
          onCompileToRun={compileToRun}
          onApply={applyYaml}
          onDecompose={async () => {
            const ir = toIR(workflowId, name, root.nodes, root.edges, params, settings, kind, cron, generateName, carried);
            const res = await api.compile(ir, "registry");
            // The compile may have minted new WFT versions; refresh so the
            // palette and version picker reflect them.
            void refreshNodeTypes();
            return res.yaml;
          }}
          onClose={() => setShowCode(false)}
        />
        </ErrorBoundary>
      )}

      {showImport && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Import"
              what="The import panel"
              onClose={() => setShowImport(false)}
            />
          }
        >
        <ImportModal
          onClose={() => setShowImport(false)}
          onImport={onImport}
          onBulkImport={onBulkImport}
          onGithubImport={onGithubImport}
          onGithubLink={onGithubLink}
          onClusterImport={onClusterImport}
          canvasUnsaved={nodes.length > 0 && (!workflowId || saveState !== "saved")}
          initialMode={showImport === "cluster" ? "cluster" : typeof showImport === "object" ? "github" : undefined}
          initialRepo={typeof showImport === "object" ? showImport.repo : undefined}
          onOpen={(id) => {
            setShowImport(false);
            navigate({ page: "editor" });
            void onLoad(id);
          }}
        />
        </ErrorBoundary>
      )}

      {showLibrary && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Library"
              what="The library"
              onClose={() => setShowLibrary(false)}
            />
          }
        >
        <LibraryModal
          onClose={() => setShowLibrary(false)}
          onUseBlueprint={(b) => {
            navigate({ page: "editor" });
            return onUseBlueprint(b);
          }}
          onInstalled={refreshUserTemplates}
          onStartFromScratch={() => {
            setShowLibrary(false);
            startBlank();
          }}
          onView={(name) => {
            setShowLibrary(false);
            setWftView({ name });
          }}
          hasNodes={hasCanvasContent}
          hasMarketplace={marketplaceHasListings}
        />
        </ErrorBoundary>
      )}

      {executionsFor && (
        // Keyed on the workflow so one that threw does not condemn the next opened.
        <ErrorBoundary
          key={executionsFor.id}
          fallback={
            <PanelFallback
              title="Runs"
              what="The runs panel"
              onClose={() => setExecutionsFor(null)}
            />
          }
        >
        <ExecutionsModal
          me={me}
          clusters={clusters}
          workflowId={executionsFor.id}
          workflowName={executionsFor.name}
          onClose={() => setExecutionsFor(null)}
          onOpenRun={openRun}
          onOpenWorkflow={executionsFor.id !== workflowId ? openWorkflow : undefined}
        />
        </ErrorBoundary>
      )}

      {showTemplates && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="WorkflowTemplates" what="The WorkflowTemplates panel"
              onClose={() => setShowTemplates(false)}
            />
          }
        >
        <WorkspaceModal
          onClose={() => setShowTemplates(false)}
          onOpen={(name) => {
            setShowTemplates(false);
            setWftView({ name });
          }}
          workflows={workflows}
          onOpenWorkflow={(id) => {
            setShowTemplates(false);
            navigate({ page: "editor" });
            void onLoad(id);
          }}
        />
        </ErrorBoundary>
      )}

      {picker && !readOnlyEditor && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Add a step"
              what="The step picker"
              onClose={() => setPicker(null)}
            />
          }
        >
        <NodePicker
          title={picker.mode === "trigger" ? "Add a trigger" : "Add a step"}
          placeholder={
            picker.mode === "trigger" ? "Search triggers…" : "Search steps…"
          }
          items={pickerItems}
          onPick={onPickerSelect}
          onClose={() => setPicker(null)}
        />
        </ErrorBoundary>
      )}

      {pendingDrop && pendingType && (
        <ErrorBoundary
          key={pendingType.typeId}
          fallback={
            <PanelFallback
              title="Configure step"
              what="The step config dialog"
              onClose={() => setPendingDrop(null)}
            />
          }
        >
        <NodeConfigDialog
          type={pendingType}
          defaultName={uniqueStepName(
            pendingType.label,
            nodes.map((n) => stepDisplayName(n.id, n.data, n.data.label)),
          )}
          onCancel={() => setPendingDrop(null)}
          onConfirm={(config, stepName) => {
            const item = pendingDrop.catalog;
            if (item) {
              createNode(
                CATALOG_REF_TYPE,
                pendingDrop.position,
                catalogRefConfig(item, config),
                pendingDrop.afterNodeId,
                { label: stepName, ports: { inputs: [], outputs: item.ports?.outputs ?? [] } },
              );
            } else {
              createNode(
                pendingDrop.typeId,
                pendingDrop.position,
                config,
                pendingDrop.afterNodeId,
                { label: stepName, ports: pendingType.ports },
              );
            }
            setPendingDrop(null);
          }}
        />
        </ErrorBoundary>
      )}

      {showShare && workflowId && (
        <ShareModal objType="workflow" id={workflowId} name={name} onClose={() => setShowShare(false)} />
      )}

      {showPublish && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Push to Git"
              what="The Push to Git panel"
              onClose={() => setShowPublish(false)}
            />
          }
        >
        <PublishModal
          workflowName={name}
          link={linked ?? undefined}
          yaml={yaml}
          onClose={() => setShowPublish(false)}
          onPublish={onPublish}
          onReload={() => {
            setShowPublish(false);
            if (linked) void onLoad(linked.workflowId);
          }}
          onLink={
            workflowId
              ? async (target) => {
                  await api.linkWorkflowGit(workflowId, target);
                  setShowPublish(false);
                  flashStatus(`Linked to ${target.path}. Edits now go back to it.`);
                  await onLoad(workflowId);
                }
              : undefined
          }
        />
        </ErrorBoundary>
      )}

      {showSettings && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Settings"
              what="The settings page"
              onClose={() => leave({ page: "editor" })}
            />
          }
        >
          <SettingsPage
            pane={under.page === "settings" ? under.pane : undefined}
            user={auth.mode === "authed" ? (auth.user ?? null) : null}
            onPane={(pane, replace) => navigate({ page: "settings", pane }, replace)}
            hasOpenWorkflow={!!workflowId || root.nodes.length > 0}
            onBack={() => navigate({ page: workflowId || root.nodes.length > 0 ? "editor" : "workflows" })}
            renderTeam={(pane, onSections) => (
              <TeamSettingsModal
                pane={pane}
                instanceAdmin={auth.mode === "authed" && !!auth.user?.isInstanceAdmin}
                onSections={onSections}
                onSwitched={() => window.location.reload()}
              />
            )}
            renderPane={(id, go) => {
              const pane = (() => {
                switch (id) {
                case "clusters":
                  return (
                    <ConnectorsModal
                      connectors={connectors}
                      unread={connectorsUnread}
                      runIntent={connectIntent}
                      connectedBack={connectedBack}
                      onAlerts={auth.mode === "authed" ? () => go("notifications") : undefined}
                      addSource={addSourceIntent}
                      onMachineRuns={(machineId) => {
                        // Pushed on top of Clusters, so Back returns to it.
                        setConnectIntent(false);
                        setAddSourceIntent(false);
                        navigate({ page: "runs", connector: machineId });
                      }}
                      onCreate={onCreateConnector}
                      onDelete={onDeleteConnector}
                      onLogs={(connectorId) => api.connectorLogs(connectorId)}
                      rankSection={
                        workflowId && viewOnly ? (
                          <p className="modal-hint">{viewOnlyNote("run this workflow")}</p>
                        ) : workflowId && !mayList ? null : workflowId ? (
                          <ClusterRankSection
                            workflowId={workflowId}
                            onSave={setClusterRanking}
                            machines={machines.map((m) => ({ id: m.id, name: m.name, online: m.status === "online" }))}
                            onRunOnMachine={(id) => void startCanvasRun(id)}
                            machineRunBlockedReason={machineRunBlockedReason}
                          />
                        ) : (
                          <p className="modal-hint" data-testid="cluster-rank-none">
                            Open a saved workflow to choose which of these clusters its runs go to.
                          </p>
                        )
                      }
                    />
                  );
                case "clusters/live":
                  return <ResourcesModal connectors={clusters} />;
                case "git":
                  return (
                    <GitIntegrationModal
                      instanceAdmin={auth.mode === "authed" && !!auth.user?.isInstanceAdmin}
                      onImportFrom={(repo) => setShowImport({ repo })}
                      onDisconnected={() => {
                        void refreshWorkflows();
                        if (linked) void onLoad(linked.workflowId);
                      }}
                    />
                  );
                case "security":
                  return (
                    <SecuritySettingsModal
                      mfa={mfaEnabled}
                      instanceAdmin={auth.mode === "authed" && !!auth.user?.isInstanceAdmin}
                      onOpenSetup={() => go("setup")}
                      onChanged={() => window.location.reload()}
                    />
                  );
                case "tokens":
                  return <ApiTokensModal />;
                case "audit":
                  return (
                    <AuditModal
                      onOpenObject={(type, objectId) => {
                        if (type === "run") navigate({ page: "run", runId: objectId });
                        else if (type === "trigger") navigate({ page: "triggers" });
                        else {
                          navigate({ page: "editor" });
                          void onLoad(objectId);
                        }
                      }}
                    />
                  );
                case "admin":
                  return <AdminModal openTeamId={adminTeamId} />;
                case "setup":
                  return <SetupModal />;
                  default:
                    return null;
                }
              })();
              // One pane failing leaves the list, and the other panes, standing.
              return (
                <ErrorBoundary
                  key={id}
                  fallback={
                    <PanelFallback
                      title={PANE_TITLES[id] ?? "Settings"}
                      what={`The ${(PANE_TITLES[id] ?? "settings").toLowerCase()} panel`}
                      onClose={() => leave({ page: "editor" })}
                    />
                  }
                >
                  {pane}
                </ErrorBoundary>
              );
            }}
          />
        </ErrorBoundary>
      )}

      {showClusterRank && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Cluster ranking"
              what="The cluster ranking panel"
              onClose={() => setShowClusterRank(false)}
            />
          }
        >
        <div className={attachingInputs ? "above-dialog" : undefined}>
        <ClusterRankModal
          workflowId={workflowId}
          onSave={setClusterRanking}
          onClose={() => setShowClusterRank(false)}
          machines={machines.map((m) => ({ id: m.id, name: m.name, online: m.status === "online" }))}
          onRunOnMachine={(id) => void startCanvasRun(id)}
          machineRunBlockedReason={machineRunBlockedReason}
          onOpenConnectors={() => {
            setShowClusterRank(false);
            openClusters();
          }}
        />
        </div>
        </ErrorBoundary>
      )}

      {showStartRun && (
        <ErrorBoundary
          fallback={<PanelFallback title="Start a run" what="The start panel" onClose={() => setShowStartRun(false)} />}
        >
          <StartRun
            clusters={clusters}
            blockedReason={
              emailVerificationEnabled && auth.mode === "authed" && auth.user?.emailVerified === false
                ? "Verify your email to run"
                : null
            }
            onStarted={(runId) => {
              setShowStartRun(false);
              openRun(runId);
              void api.workflowsHealth(RUNS_WINDOW_DAYS).then(setRunsHealth).catch(() => {});
            }}
            onClose={() => setShowStartRun(false)}
          />
        </ErrorBoundary>
      )}

      {viewingRunId && (
        // Keyed on the run so a run that threw does not condemn the next one.
        <ErrorBoundary
          key={viewingRunId}
          fallback={
            <PanelFallback
              title="Run"
              what="The run view"
              onClose={() => leave(under)}
            />
          }
        >
          {missingRun === viewingRunId ? (
            <div className="state-overlay fixed">
              <div className="state-card">
                <h1 ref={missingRunHeadingRef} tabIndex={-1}>
                  We couldn&apos;t find that run
                </h1>
                <p>It may have been deleted, or you may not have access to it.</p>
                <div className="state-actions">
                  <button className="primary" onClick={() => navigate({ page: "runs" }, true)}>
                    Back to runs
                  </button>
                  <button onClick={() => navigate({ page: "editor" }, true)}>Back to editor</button>
                </div>
              </div>
            </div>
          ) : (
          <RunViewer
            clusters={clusters}
            onMissing={() => setMissingRun(viewingRunId)}
            runId={viewingRunId}
            me={me}
            // The editor under a run is only a notice on a phone, so closing goes to the runs.
            onClose={() => leave(narrow && (under.page === "editor" || under.page === "workflow") ? { page: "runs" } : under)}
            onRerun={() => {
              // Re-run dispatched: the run page shows a toast linking to the new run, and the
              // aggregate refreshes so the Runs badge reflects it.
              void api.workflowsHealth(RUNS_WINDOW_DAYS).then(setRunsHealth).catch(() => {});
            }}
            onCancelled={() => {
              leave(under);
              flashStatus("Run cancelled before it reached a cluster.");
            }}
            initialStep={route.page === "run" ? route.step : undefined}
            tab={route.page === "run" ? route.tab : undefined}
            onRoute={(to) => navigate({ page: "run", runId: viewingRunId, ...to }, true)}
            onOpenWorkflow={openWorkflow}
            onWorkflowRuns={(id, wfName) => {
              leave(under);
              setExecutionsFor({ id, name: wfName });
            }}
            onOpenRun={(id) => navigate({ page: "run", runId: id }, true)}
            onOpenClusters={openClusters}
            onOpenQueued={() => navigate({ page: "runs", phase: "queued" })}
            onOpenTrigger={(trigger) => navigate({ page: "triggers", trigger })}
          />
          )}
        </ErrorBoundary>
      )}

      {subflowNode && (
        // Keyed on the node so one bad subflow does not condemn the next drilled into.
        <ErrorBoundary
          key={subflowNode.id}
          fallback={
            <PanelFallback
              title="Subflow"
              what="The subflow view"
              onClose={() => setSubflowNodeId(null)}
            />
          }
        >
        <SubflowModal
          rootId={subflowNode.id}
          nodes={nodes}
          dark={theme === "dark"}
          onNodeRawChange={onNodeRawChange}
          onOpenWorkflowTemplate={(name) => {
            setSubflowNodeId(null);
            setWftView({ name });
          }}
          onClose={() => setSubflowNodeId(null)}
        />
        </ErrorBoundary>
      )}

      {wftView && (
        <ErrorBoundary
          key={wftView.name}
          fallback={
            <PanelFallback
              title="WorkflowTemplate"
              what="The WorkflowTemplate view"
              onClose={() => setWftView(null)}
            />
          }
        >
          <WorkflowTemplateModal
            target={wftView}
            load={loadWorkflowTemplate}
            typesMap={typesMap}
            catalogMap={catalogMap}
            typeOfStep={typeOfStep}
            advancedSchema={advancedSchema}
            cluster={cluster}
            dark={theme === "dark"}
            onOpenInEditor={(id) => {
              setWftView(null);
              navigate({ page: "editor" });
              void onLoad(id);
            }}
            onImportFromCluster={
              connectors.some((c) => (c.servedInstances ?? []).length > 0)
                ? () => {
                    setWftView(null);
                    setShowImport("cluster");
                  }
                : undefined
            }
            onClose={() => setWftView(null)}
          />
        </ErrorBoundary>
      )}

      {attachingInputs && (
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Attach inputs"
              what="The attach-inputs dialog"
              onClose={() => setAttachingInputs(false)}
            />
          }
        >
        <AttachInputsDialog
          names={runArtifactNames}
          fields={pendingTest ? undefined : runFields}
          where={pendingTest ? undefined : runWhere}
          note={pendingTest ? undefined : runNote(clusters, runPlace?.connectorId)}
          onChangeWhere={() => setShowClusterRank(true)}
          onConnect={() => {
            setAttachingInputs(false);
            setPendingTest(null);
            openConnectIntent();
          }}
          uploadsRefused={uploadsRefused}
          uploadRoute={runUploadRoute}
          onClose={() => {
            setAttachingInputs(false);
            setPendingTest(null);
          }}
          onRun={async (inputArtifacts, storeFiles, runParams) => {
            if (pendingTest) await dispatchTestRun(pendingTest, inputArtifacts, storeFiles);
            else await dispatchCanvasRun(inputArtifacts, storeFiles, attachMachine ?? undefined, runParams);
            setAttachingInputs(false);
            setPendingTest(null);
          }}
        />
        </ErrorBoundary>
      )}
      {clusterWarning && (
        <ClusterRunWarning
          cluster={clusterWarning.cluster}
          warnings={clusterWarning.warnings}
          onAnswer={clusterWarning.answer}
        />
      )}
      {prompting && (
        // Closing is the answer this dialog would have collected: nothing runs.
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Prompt"
              what="The prompt dialog"
              onClose={() => setPrompting(null)}
            />
          }
        >
          <PromptDialog request={prompting} onClose={() => setPrompting(null)} />
        </ErrorBoundary>
      )}
      {naming && (
        <NameDialog
          onSave={async (newName) => {
            await onRenameWorkflow(workflowIdRef.current, newName);
            naming.proceed();
          }}
          onLeave={naming.proceed}
          onClose={() => setNaming(null)}
        />
      )}
      {confirming && (
        // Same: a confirmation that cannot be read is a confirmation not given.
        <ErrorBoundary
          fallback={
            <PanelFallback
              title="Confirm"
              what="The confirmation dialog"
              onClose={() => setConfirming(null)}
            />
          }
        >
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => {
            setConfirming(null);
            confirming.closed?.();
          }}
        />
        </ErrorBoundary>
      )}
    </div>
  );
}
