"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import "./runsList.css";
import { api, AuthError, type RunListFilter } from "./api";
import { elapsedSpan, fmtDuration as fmtSpan } from "./runOverlay";
import { useDialog } from "./useDialog";
import { ErrorState } from "./ErrorState";
import {
  excludedNote,
  failureCount,
  approvalCount,
  keepOrder,
  name as workflowLabel,
  p50Cell,
  p95Cell,
  queuedNote,
  rankWorkflows,
  runStrip,
  successCell,
  trendCell,
} from "./workflowHealth";
import type { Strip, StripState } from "./workflowHealth";
import { LocalMachine, LocalTag } from "./localRun";
import { HistoryGlyph } from "./TopBar";
import { causeMessage } from "./causeMessage";
import { actorWords, decidedBy, stoppedBy, fmtAt, phaseTitle, phaseWord, sourceWord, noNameWords, withToken, type Viewer } from "./runWords";
import { ViewOnlyNote } from "./ViewOnlyNote";
import { NoWorkflowName } from "./NoWorkflowName";
import type {
  Connector,
  RunDayBucket,
  RunEvent,
  RunMetrics,
  RunPhase,
  RunSummary,
  WorkflowHealth,
  WorkflowsHealth,
} from "./types";
import { timeAgo } from "./timeAgo";
import { ClustersContext, listNote, seenAt, troubleOf, waitingWords } from "./clusterState";

type Props = {
  // The workflow whose runs we show, or null/absent for the GLOBAL view.
  // Per-workflow mode is a dismissable modal; global mode is a full-screen
  // destination rendered in the app body, and the two are different screens
  // answering different questions, so they are different components.
  workflowId?: string | null;
  workflowName?: string;
  onClose: () => void;
  // Open the live RunViewer for a run (drill into a single run's detail).
  onOpenRun: (runId: string) => void;
  // Global view only: the link to Analysis, which the avatar menu no longer lists.
  onAnalysis?: () => void;
  // Global view only: whether anything can serve a run, and the way to get one.
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  // Global view only: pick a saved workflow and run it, for a phone that has no editor.
  onStartRun?: () => void;
  // Global view only: what this caller may start: "none" holds Start a run off, "some" is a run grant on some workflows.
  startAccess?: "none" | "some";
  // Global view only: the list's filters, which live in the URL, and the way to change them.
  phase?: string;
  connector?: string;
  // What the connector filter is called, so the chip names a machine and not an id.
  connectorName?: string;
  workflow?: string;
  // "workflow" opens the by-workflow view; absent is the run list.
  group?: string;
  // The period ("24h", "7d", "30d"), the Filters drawer's three and the search text, all read from the URL.
  range?: string;
  ns?: string;
  argoName?: string;
  test?: string;
  q?: string;
  // One calendar day, YYYY-MM-DD, that the run list is narrowed to.
  day?: string;
  onFilter?: (f: RunsFilter) => void;
  // Open a workflow in the editor; absent when there is nowhere to open it.
  onOpenWorkflow?: (workflowId: string) => void;
};

// What the list's URL carries: it narrows the runs or picks the view (group), so a reload or a shared link opens the same list.
export type RunsFilter = {
  phase?: string;
  connector?: string;
  workflow?: string;
  group?: string;
  range?: string;
  namespace?: string;
  name?: string;
  test?: string;
  q?: string;
  day?: string;
};

const RANGE_DAYS: Record<string, number> = { "24h": 1, "7d": 7, "30d": 30 };

type Filter = "all" | "queued" | "failed" | "running";

// Which object the global destination lists: runs, or the workflows they ran on.
type GlobalView = "runs" | "workflows";

const PAGE = 25;

// How often the global view re-polls for live updates. Per-workflow mode uses
// SSE instead; there is no global SSE endpoint yet.
const POLL_MS = 5000;

// Failed polls in a row before the screen says its numbers stopped updating. One
// miss is gone by the next poll, and a banner for it only shoves the list down.
const STALE_AFTER = 3;

// What a failed request shows. A 401 shows nothing: api.ts has already asked the
// server who is signed in, and the sign-in screen is the only thing to show for it.
function errorText(e: unknown): string | null {
  if (e instanceof AuthError) return null;
  return e instanceof Error ? e.message : String(e);
}
function listFailure(e: unknown): unknown {
  return e instanceof AuthError ? null : e;
}

// The ?phase= value each tab requests. "all" sends no filter; "failed" is the
// backend's failed-set keyword, matching BOTH terminal-failure phases (FAILED and
// ERROR); "running" matches RUNNING and PENDING, less runs waiting for approval.
const PHASE_PARAM: Record<Filter, string | undefined> = {
  all: undefined,
  queued: "QUEUED",
  failed: "failed",
  running: "RUNNING",
};

const RUNNING: RunPhase[] = ["RUNNING", "PENDING"];

// Who is reading, so a run they rejected says "you".
const ViewerContext = createContext<Viewer>({ status: "disabled" });

export function ExecutionsModal({
  me,
  clusters,
  ...props
}: Parameters<typeof Executions>[0] & { me: Viewer; clusters: Connector[] }) {
  return (
    <ViewerContext.Provider value={me}>
      <ClustersContext.Provider value={clusters}>
        <Executions {...props} />
      </ClustersContext.Provider>
    </ViewerContext.Provider>
  );
}

// Runs, two screens off one prop.
function Executions({
  workflowId,
  workflowName,
  onClose,
  onOpenRun,
  onAnalysis,
  hasConnector,
  onConnectCluster,
  onStartRun,
  startAccess,
  phase,
  connector,
  connectorName,
  workflow,
  group,
  range,
  ns,
  argoName,
  test,
  q,
  day,
  onFilter,
  onOpenWorkflow,
}: Props) {
  if (workflowId == null)
    return (
      <GlobalExecutions
        onOpenRun={onOpenRun}
        onAnalysis={onAnalysis}
        hasConnector={hasConnector}
        onConnectCluster={onConnectCluster}
        onStartRun={onStartRun}
        startAccess={startAccess}
        phase={phase}
        connector={connector}
        connectorName={connectorName}
        workflow={workflow}
        group={group}
        range={range}
        ns={ns}
        argoName={argoName}
        test={test}
        q={q}
        day={day}
        onFilter={onFilter ?? (() => {})}
        onOpenWorkflow={onOpenWorkflow}
      />
    );
  return (
    <WorkflowExecutions
      workflowId={workflowId}
      workflowName={workflowName}
      onClose={onClose}
      onOpenRun={onOpenRun}
      onOpenWorkflow={onOpenWorkflow}
    />
  );
}

// The Runs list's phase filters, as the URL spells them. "failed" and "running"
// are the server's keywords, so each takes the phases its count adds up.
const RUN_PHASES: { phase?: string; label: string; title: string }[] = [
  { label: "All", title: "Every run." },
  { phase: "failed", label: "Failed", title: "Runs that failed or hit an error." },
  { phase: "running", label: "Running", title: "Runs on a cluster now, started or waiting for their first step. Runs waiting for approval have their own tab." },
  { phase: "queued", label: "Queued", title: "Waiting in Dagweave's queue for a free slot." },
  { phase: "approval", label: "Needs approval", title: "Runs paused at a step until someone approves them." },
  { phase: "rejected", label: "Rejected", title: "Runs someone rejected at an approval step." },
];

// A year typed digit by digit passes through real dates such as 0002-12-22, so a day starts at this one.
const FIRST_DAY_YEAR = 2000;

// A day's two midnights in the reader's time zone, by calendar date so a clock change is right. Anything
// that is not a complete, real date up to today is no day at all.
function dayBounds(day: string | undefined): { from: Date; since: string; until: string } | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day ?? "");
  if (!m) return null;
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  const from = new Date(y, mo - 1, d);
  if (y < FIRST_DAY_YEAR || from.getMonth() !== mo - 1 || from.getDate() !== d || from.getTime() > Date.now()) return null;
  return { from, since: from.toISOString(), until: new Date(y, mo - 1, d + 1).toISOString() };
}

// Today as the date field spells it.
function todayValue(): string {
  const d = new Date();
  const two = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
}

// --- The global destination: two views over the same window ------------------

// The screen answers two questions that want different tables, so it has two.
// Runs is the flat list, newest first, every workflow, and the screen opens on it.
// By workflow is the health table below, where the object is the workflow: one
// blended headline across every workflow answers nothing, since a p95 mixing a
// nightly warehouse load with a 90-second export means little, so each workflow
// carries its own runs, success rate, p50, p95 and trend, with its runs as the
// drill-down inside it.
//
// Every number on this screen (the totals line, the three tab counts, each row)
// comes from the one /api/metrics/workflows response for the selected window, so
// the figures cannot disagree. The Runs list is a second population and publishes
// no count.
function GlobalExecutions({
  onOpenRun,
  onAnalysis,
  hasConnector,
  onConnectCluster,
  onStartRun,
  startAccess,
  phase,
  connector,
  connectorName,
  workflow,
  group,
  range,
  ns,
  argoName,
  test,
  q,
  day,
  onFilter,
  onOpenWorkflow,
}: {
  onOpenRun: (runId: string) => void;
  onAnalysis?: () => void;
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
  startAccess?: "none" | "some";
  phase?: string;
  connector?: string;
  connectorName?: string;
  workflow?: string;
  group?: string;
  range?: string;
  ns?: string;
  argoName?: string;
  test?: string;
  q?: string;
  day?: string;
  onFilter: (f: RunsFilter) => void;
  onOpenWorkflow?: (workflowId: string) => void;
}) {
  const [health, setHealth] = useState<WorkflowsHealth | null>(null);
  const [failed, setFailed] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  // The runs list failing too: one alert is enough for a server that is down.
  const [listFailed, setListFailed] = useState(false);
  const [stale, setStale] = useState(false);
  const [filter, setFilter] = useState<Filter>("all");
  // The view is in the URL, so a reload and a shared link open the same one.
  const view: GlobalView = group === "workflow" ? "workflows" : "runs";
  // Every filter is in the URL. go() changes some and keeps the rest.
  const go = (patch: RunsFilter) =>
    onFilter({ phase, connector, workflow, group, range, namespace: ns, name: argoName, test, q, day, ...patch });
  const setView = (v: GlobalView) =>
    go({ phase: v === "runs" ? phase : undefined, workflow: v === "runs" ? workflow : undefined, group: v === "workflows" ? "workflow" : undefined, day: v === "runs" ? day : undefined });
  // Test runs are held back from every list here until asked for, as on one workflow's screen.
  const includeTest = test === "1";
  // Namespace and Argo name narrow the run list, live and archived rows alike. They sit in the Filters drawer.
  const namespace = ns ?? "";
  const namePrefix = argoName ?? "";
  // By workflow has no day.
  const picked = view === "runs" ? dayBounds(day) : null;
  const [drawer, setDrawer] = useState(!!(ns || argoName || test || picked));
  // The date field keeps what is being typed until it is a day worth asking for.
  const [dayText, setDayText] = useState(picked ? day! : "");
  const [seenDay, setSeenDay] = useState(day);
  if (day !== seenDay) {
    setSeenDay(day);
    setDayText(picked ? day! : "");
  }
  const filtersButton = useRef<HTMLButtonElement>(null);
  // What the list found for the workflow it is filtered to: undefined until it has answered, null for no run.
  const [found, setFound] = useState<RunSummary | null>();
  // Search matches what is loaded: the workflow's name, the Argo name and the error text.
  const query = q ?? "";
  const showRuns = (p?: string) => go({ phase: p });
  const drawerCount = (namespace.trim() ? 1 : 0) + (namePrefix.trim() ? 1 : 0) + (includeTest ? 1 : 0) + (picked ? 1 : 0);
  const days = (range && RANGE_DAYS[range]) || RUNS_WINDOW_DAYS;
  const setDays = (d: number) => go({ range: d === RUNS_WINDOW_DAYS ? undefined : windowLabel(d) });
  const [expanded, setExpanded] = useState<string | null>(null);
  // The window's start, taken once per window and not off each poll's clock.
  const [windowSince, setWindowSince] = useState<string | undefined>();

  const retryHealth = async () => {
    try {
      const h = await api.workflowsHealth(days);
      setHealth({ ...h, workflows: rankWorkflows(h.workflows) });
      setWindowSince((s) => s ?? h.since);
      setFailed(false);
      return true;
    } catch (e) {
      setFailure(e);
      return false;
    }
  };

  useEffect(() => {
    let live = true;
    let misses = 0;
    setFailed(false);
    setStale(false);
    const first = () => {
      api
        .workflowsHealth(days)
        .then((h) => {
          if (!live) return;
          setHealth({ ...h, workflows: rankWorkflows(h.workflows) });
          setWindowSince(h.since);
          setFailed(false);
        })
        .catch((e: unknown) => {
          if (!live) return;
          if (e instanceof AuthError) return;
          setHealth(null);
          setFailure(e);
          setFailed(true);
        });
    };
    first();
    const t = setInterval(() => {
      api
        .workflowsHealth(days)
        .then((h) => {
          if (!live) return;
          setHealth((prev) => ({ ...h, workflows: keepOrder(prev?.workflows ?? [], h.workflows) }));
          // Only if the first request never landed; a poll must not move the window.
          setWindowSince((s) => s ?? h.since);
          misses = 0;
          setStale(false);
        })
        .catch((e: unknown) => {
          if (!live) return;
          if (e instanceof AuthError) return;
          if (++misses >= STALE_AFTER) setStale(true);
        });
    }, POLL_MS);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [days]);

  // Ranked as each response lands, so a poll keeps the rows where the reader saw them.
  const rows = useMemo(() => health?.workflows ?? [], [health]);
  const failing = useMemo(() => rows.filter((h) => failureCount(h) > 0), [rows]);
  const running = useMemo(() => rows.filter((h) => h.running > 0), [rows]);
  const visible = filter === "failed" ? failing : filter === "running" ? running : rows;
  // With a workflow picked, the card counts that workflow's runs alone.
  const row = rows.find((h) => h.workflowId === workflow);
  const cardRows = workflow ? rows.filter((h) => h.workflowId === workflow) : rows;
  // The summary's row names it, else a run the list found. With neither, and both answered, nothing here has the ID.
  const unknown = !!workflow && !!health && !row && found === null;
  const filteredName = row?.workflowName || found?.workflowName;
  const deletedName = row?.deletedWorkflowName || found?.deletedWorkflowName;
  const noName = !!health && !!(row || found) && !filteredName;
  const filteredLabel =
    filteredName ||
    (unknown ? "Unknown workflow" : noName ? (row ? workflowLabel(row) : runLabel(found!)) : undefined);
  const cardName = !workflow ? (
    "All workflows"
  ) : noName ? (
    <NoWorkflowName source={found?.source} deletedName={deletedName} id={workflow} />
  ) : (
    (filteredLabel ?? "One workflow")
  );
  // The tab counts are the tiles' sums, so a tab never names a number the tiles above do not.
  const phaseCount: Record<string, number> = {
    failed: cardRows.reduce((n, h) => n + failureCount(h), 0),
    running: cardRows.reduce((n, h) => n + h.running, 0),
    queued: cardRows.reduce((n, h) => n + h.queued, 0),
    approval: cardRows.reduce((n, h) => n + approvalCount(h), 0),
  };
  // A phone scrolls the chips sideways, so the selected one is brought into view. Counts widen the chips when they land.
  const chips = useRef<HTMLDivElement>(null);
  const counted = !!health;
  useEffect(() => {
    const strip = chips.current;
    const on = strip?.querySelector<HTMLElement>('[aria-pressed="true"]');
    if (!strip || !on) return;
    const [r, o] = [strip.getBoundingClientRect(), on.getBoundingClientRect()];
    if (o.right > r.right) strip.scrollLeft += o.right - r.right;
    else if (o.left < r.left) strip.scrollLeft -= r.left - o.left;
  }, [phase, view, counted]);
  // The list is cut where the tiles are.
  const listFilter: RunListFilter = {
    phase,
    connectorId: connector,
    workflowId: workflow,
    since: picked ? picked.since : windowSince,
    until: picked?.until,
    includeTest,
    namespace: namespace.trim() || undefined,
    namePrefix: namePrefix.trim() || undefined,
    archived: "include",
  };
  const drillPhase = filter === "failed" ? "failed" : filter === "running" ? "running" : undefined;
  const analysisLink = onAnalysis && (
    <a className="exec-analysis-link" data-testid="runs-analysis-link" href="/analysis" onClick={(e) => openLink(e, onAnalysis)}>
      Analysis
    </a>
  );

  return (
    <div className="exec-fullscreen code">
      <div className="code-header">
        <h2>Runs</h2>
        <div className="code-actions">
          {onStartRun && (
            <button
              className={(hasConnector || !onConnectCluster ? "primary " : "") + "exec-start"}
              onClick={startAccess === "none" ? undefined : onStartRun}
              aria-disabled={startAccess === "none" || undefined}
              aria-describedby={startAccess === "none" ? "runs-view-only" : undefined}
            >
              Start a run
            </button>
          )}
        </div>
      </div>
      <ViewOnlyNote id="runs-view-only" someRun={startAccess === "some"} />

      {picked ? (
        // The summary covers the period and not one day, so it goes and its link stays.
        analysisLink && <div className="exec-links">{analysisLink}</div>
      ) : (
        <div className="exec-health">
          <div className="exec-health-head">
            <span className="exec-eyebrow">
              {cardName}
              <span className="exec-period"> · last {windowLabel(days)}</span>
            </span>
            <WindowSelector days={days} onDays={setDays} />
          </div>
          {!health ? (
            <MetricsPlaceholder failed={failed} error={failure} quiet={listFailed} onRetry={retryHealth} />
          ) : (
            <WorkspaceTotals
              rows={cardRows}
              phase={view === "runs" ? phase : undefined}
              onRuns={showRuns}
              onWorkflows={() => setView("workflows")}
            />
          )}
          {/* Outside the branch above, so the link is not replaced under a click or focus when the counts land. */}
          {(health || analysisLink) && (
            <div className="exec-foot">
              {health && <SuccessRate rows={cardRows} period={windowLabel(days)} />}
              {analysisLink}
            </div>
          )}
        </div>
      )}

      <div className={view === "runs" ? "exec-tabs exec-tabs-runs" : "exec-tabs"}>
        <div className="exec-views" role="group" aria-label="Executions view">
          <FilterTab
            active={view === "runs"}
            onClick={() => setView("runs")}
            label="Runs"
            title="Every run, newest first, across all workflows."
          />
          <FilterTab
            active={view === "workflows"}
            onClick={() => setView("workflows")}
            label="By workflow"
            title="One row per workflow, least healthy first."
          />
        </div>
        {view === "runs" && (
          <div ref={chips} className="exec-filters" role="group" aria-label="Filter runs">
            {RUN_PHASES.map((p) => (
              <FilterTab
                key={p.label}
                active={phase === p.phase}
                onClick={() => go({ phase: p.phase })}
                label={p.label}
                count={p.phase && !picked ? phaseCount[p.phase] : undefined}
                title={p.title}
              />
            ))}
          </div>
        )}
        {view === "workflows" && (
          <div className="exec-filters" role="group" aria-label="Filter workflows">
            <FilterTab
              active={filter === "all"}
              onClick={() => setFilter("all")}
              label="All workflows"
              count={rows.length}
            />
            <FilterTab
              active={filter === "failed"}
              onClick={() => setFilter("failed")}
              label="Failed"
              count={failing.length}
              title={`Workflows with at least one failed run in the last ${windowLabel(days)}.`}
            />
            <FilterTab
              active={filter === "running"}
              onClick={() => setFilter("running")}
              label="Running"
              count={running.length}
              title="Workflows with a run on a cluster now. Runs waiting for approval aren't counted."
            />
          </div>
        )}
        {view === "runs" && (
          <div className="exec-find" role="group" aria-label="Find runs">
            <input
              type="search"
              aria-label="Search runs"
              placeholder="Search name or error"
              value={query}
              onChange={(e) => go({ q: e.target.value || undefined })}
            />
            <WorkflowPicker rows={rows} workflow={workflow} fallback={filteredLabel} onPick={(id) => go({ workflow: id })} />
          </div>
        )}
        <button
          ref={filtersButton}
          type="button"
          className={drawerCount > 0 || drawer ? "exec-tab active" : "exec-tab"}
          aria-expanded={drawer}
          aria-controls="exec-filter-drawer"
          onClick={() => setDrawer((v) => !v)}
        >
          Filters {drawerCount > 0 && <span className="exec-tab-count" aria-label={`${drawerCount} active`}>{drawerCount}</span>}
        </button>
      </div>

      {drawer && (
        <div
          id="exec-filter-drawer"
          className="exec-drawer"
          role="group"
          aria-label="More filters"
          onKeyDown={(e) => {
            if (e.key === "Escape") setDrawer(false);
          }}
        >
          <label>
            Day
            <input
              type="date"
              min={`${FIRST_DAY_YEAR}-01-01`}
              max={todayValue()}
              value={dayText}
              onChange={(e) => {
                const v = e.target.value;
                setDayText(v);
                if (!v) go({ day: undefined });
                else if (dayBounds(v)) go({ day: v });
              }}
            />
          </label>
          <label>
            Namespace
            <input type="search" value={namespace} onChange={(e) => go({ namespace: e.target.value || undefined })} />
          </label>
          <label title="Matches the start of the name Argo generated, as kubectl get does.">
            Argo name
            <input type="search" value={namePrefix} onChange={(e) => go({ name: e.target.value || undefined })} />
          </label>
          <label className="exec-drawer-check" title="Test runs don't count towards your quota or health figures, so they're hidden until you show them.">
            <input type="checkbox" checked={includeTest} onChange={(e) => go({ test: e.target.checked ? "1" : undefined })} />
            Show test runs
          </label>
        </div>
      )}

      {picked && (
        <p className="modal-hint exec-filter-chip" role="status">
          Runs on <strong>{picked.from.toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" })}</strong>.{" "}
          <button
            type="button"
            className="link-button"
            onClick={() => {
              go({ day: undefined });
              filtersButton.current?.focus();
            }}
          >
            Show every day
          </button>
        </p>
      )}

      {workflow && (
        <p className="modal-hint exec-filter-chip">
          {unknown ? (
            <>No workflow here has the ID {workflow}. </>
          ) : (
            <>
              Runs of{" "}
              {!health || filteredName ? (
                <strong>{filteredName || workflow}</strong>
              ) : noName ? (
                <strong>
                  <NoWorkflowName source={found?.source} deletedName={deletedName} id={workflow} />
                </strong>
              ) : (
                <strong>one workflow</strong>
              )}
              .{" "}
            </>
          )}
          <button type="button" className="link-button" onClick={() => go({ workflow: undefined })}>
            Show every workflow
          </button>
        </p>
      )}

      {connector && (
        <p className="modal-hint exec-filter-chip">
          Runs on <strong>{connectorName || connector}</strong>.{" "}
          <button type="button" className="link-button" onClick={() => go({ connector: undefined })}>
            Show every cluster
          </button>
        </p>
      )}

      {stale && (
        <p className="modal-error">
          These numbers stopped updating. Reload to try again.
        </p>
      )}

      {view === "runs" ? (
        <>
          <RecentRuns
            days={picked ? undefined : days}
            filter={listFilter}
            query={query}
            onOpenRun={onOpenRun}
            hasConnector={hasConnector}
            onConnectCluster={onConnectCluster}
            onStartRun={onStartRun}
            startLocked={startAccess === "none"}
            onClearFilters={() => onFilter({ range })}
            onFailed={setListFailed}
            onFound={setFound}
          />
          <AdoptedRuns filter={{ ...listFilter, includeTest: undefined }} onOpenRun={onOpenRun} />
        </>
      ) : health && visible.length === 0 ? (
        <p className="modal-hint">{emptyCopy(filter, rows.length, days)}</p>
      ) : (
        <ul className="workflow-list wf-health-list">
          <li className="wf-health-head">
            <span />
            <span>Workflow</span>
            <span>Runs</span>
            <span>Success</span>
            <span>p50</span>
            <span>p95</span>
            <span>Trend</span>
            <span title={STRIP_LEGEND}>When</span>
          </li>
          {visible.map((h) => (
            <WorkflowHealthRow
              key={h.workflowId}
              health={h}
              since={windowSince}
              bucketSeconds={health?.bucketSeconds}
              expanded={expanded === h.workflowId}
              onToggle={() =>
                setExpanded((cur) => (cur === h.workflowId ? null : h.workflowId))
              }
              onOpenRun={onOpenRun}
              phase={drillPhase}
              includeTest={includeTest}
              onOpenWorkflow={h.workflowName ? onOpenWorkflow : undefined}
              onWorkflowRuns={h.workflowName ? (id) => go({ workflow: id, group: undefined, phase: undefined }) : undefined}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

// What a run is, where it comes from, and the one next step when the workspace lacks the
// cluster every run needs. With a cluster there is nothing to press here: runs come from
// the editor or a trigger, so the screen says so and offers no button.
function EmptyRuns({
  heading,
  children,
  action,
}: {
  heading: string;
  children: string;
  action?: React.ReactNode;
}) {
  return (
    <div className="exec-no-runs">
      <span className="exec-no-runs-icon">
        <HistoryGlyph size={32} />
      </span>
      <h2>{heading}</h2>
      <p className="modal-hint">{children}</p>
      {action}
    </div>
  );
}

function NoRunsYet({
  hasConnector,
  onConnectCluster,
  onStartRun,
  startLocked,
}: {
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
  startLocked?: boolean;
}) {
  const needsCluster = !hasConnector && !!onConnectCluster;
  return needsCluster ? (
    <EmptyRuns
      heading="No runs yet"
      action={
        <button className="primary" onClick={onConnectCluster}>
          Connect a cluster
        </button>
      }
    >
      Runs show up here once this team connects an Argo cluster and a workflow runs.
    </EmptyRuns>
  ) : (
    <EmptyRuns
      heading="No runs yet"
      action={
        // The topbar has no Run or Test on this page, so this is the way in. On a phone the header carries it.
        onStartRun && (
          <button
            className="primary exec-start-empty"
            onClick={startLocked ? undefined : onStartRun}
            aria-disabled={startLocked || undefined}
            aria-describedby={startLocked ? "runs-view-only" : undefined}
          >
            Start a run
          </button>
        )
      }
    >
      Runs land here when you press Run or Test in the editor, or when a trigger fires.
    </EmptyRuns>
  );
}

// Every run this workspace started, newest first, across every workflow. It
// carries no count, so there is no second arithmetic to disagree with the tiles
// above it, and it asks GET /api/runs, which is authz-only, so a team without the
// metrics feature gets a 403 for the health table and still gets this. It is cut
// at the window the tiles were taken over once that response lands, which is the
// instant the server named and not this clock's.
type RetryState = "busy" | "done";
type Toast = { id: string; kind: "error" | "ok"; runId: string; text: string };
type SortKey = "when" | "took";

function runMatches(r: RunSummary, q: string): boolean {
  const hay = [runLabel(r), r.argoName, r.id, r.workflowId, r.rootCauseNode, r.rootCauseMessage, r.actorEmail]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
  return hay.includes(q.toLowerCase());
}

function runTook(r: RunSummary): number {
  if (!r.startedAt || !r.finishedAt) return -1;
  return new Date(r.finishedAt).getTime() - new Date(r.startedAt).getTime();
}

function runWhen(r: RunSummary): number {
  return new Date(r.startedAt || r.createdAt || 0).getTime();
}

function RecentRuns({
  days,
  filter,
  query,
  onOpenRun,
  hasConnector,
  onConnectCluster,
  onStartRun,
  startLocked,
  onClearFilters,
  onFailed,
  onFound,
}: {
  // The window in days, or undefined when there is no window to name.
  days?: number;
  filter: RunListFilter;
  // A search over what is loaded.
  query?: string;
  onOpenRun: (runId: string) => void;
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
  startLocked?: boolean;
  // Drops every filter but the time window.
  onClearFilters?: () => void;
  onFailed?: (failed: boolean) => void;
  onFound?: (run: RunSummary | null | undefined) => void;
}) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    onFailed?.(error != null);
  }, [error, onFailed]);

  const { phase, connectorId, workflowId, since, until, includeTest, namespace, namePrefix, archived } = filter;
  const q = (query ?? "").trim();
  const filtered = !!(phase || connectorId || namespace || namePrefix || workflowId || until || q);

  // While the pointer or focus is in the table the rows stay where they are: a poll's page waits in
  // `incoming`, and the new runs in it wait behind a button until the reader asks for them.
  const holding = useRef(false);
  const [incoming, setIncoming] = useState<RunSummary[] | null>(null);
  const [sort, setSort] = useState<{ key: SortKey; dir: "asc" | "desc" } | null>(null);
  const [retries, setRetries] = useState<Record<string, RetryState>>({});
  const [toasts, setToasts] = useState<Toast[]>([]);

  // The workflow the rows on screen were asked for, so rows of the last one say nothing about the next.
  const [loadedFor, setLoadedFor] = useState<{ id?: string } | null>(null);
  useEffect(() => {
    const answered = loadedFor && loadedFor.id === workflowId && !loading && error == null;
    onFound?.(answered ? (runs.find((r) => r.workflowId === workflowId) ?? null) : undefined);
  }, [runs, loadedFor, workflowId, loading, error, onFound]);

  // A poll is quiet: no Loading, and a miss keeps the last page until the next one lands.
  const load = useCallback(
    async (offset: number, poll = false) => {
      if (!poll) setLoading(true);
      try {
        const page = await api.listRuns({ limit: PAGE, offset, phase, connectorId, workflowId, since, until, includeTest, namespace, namePrefix, archived });
        if (poll && holding.current) {
          setIncoming(page);
        } else {
          setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
          setIncoming(null);
          setLoadedFor({ id: workflowId });
        }
        setHasMore(page.length === PAGE);
        setError(null);
        return true;
      } catch (e) {
        if (!poll) setError(listFailure(e));
        return false;
      } finally {
        if (!poll) setLoading(false);
      }
    },
    [phase, connectorId, workflowId, since, until, includeTest, namespace, namePrefix, archived],
  );

  // Try again reloads the first page and says whether it came back.
  const retryList = async () => {
    return load(0);
  };

  // Archived runs are pulled in once as the list opens. A connector that can't read the archive answers 501, and the list is then the live runs alone.
  const [archiveSynced, setArchiveSynced] = useState(false);
  useEffect(() => {
    api
      .syncArchive()
      .catch(() => undefined)
      .finally(() => setArchiveSynced(true));
  }, []);

  useEffect(() => {
    if (archiveSynced) void load(0);
  }, [load, archiveSynced]);

  // Refetching page 0 under a reader who paged would throw away what they asked for.
  const paged = runs.length > PAGE;
  useEffect(() => {
    if (paged) return;
    const t = setInterval(() => void load(0, true), POLL_MS);
    return () => clearInterval(t);
  }, [load, paged]);

  const known = useMemo(() => new Set(runs.map((r) => r.id)), [runs]);
  const fresh = incoming ? incoming.filter((r) => !known.has(r.id)).length : 0;
  const release = () => {
    holding.current = false;
    // Nothing new to announce: take the page, so a status that changed meanwhile shows.
    if (incoming && fresh === 0) {
      setRuns(incoming);
      setIncoming(null);
    }
  };
  const showNew = () => {
    if (incoming) setRuns(incoming);
    setIncoming(null);
  };

  const retry = async (r: RunSummary) => {
    setRetries((s) => ({ ...s, [r.id]: "busy" }));
    try {
      await api.retryRun(r.id);
      setRetries((s) => ({ ...s, [r.id]: "done" }));
      const toast: Toast = { id: `ok-${r.id}`, kind: "ok", runId: r.id, text: `Retrying ${runLabel(r)}.` };
      setToasts((t) => [...t.filter((x) => x.id !== toast.id), toast]);
      setTimeout(() => setToasts((t) => t.filter((x) => x.id !== toast.id)), 8000);
      void load(0, true);
    } catch (e) {
      setRetries((s) => {
        const { [r.id]: _gone, ...rest } = s;
        return rest;
      });
      const toast: Toast = {
        id: `err-${r.id}`,
        kind: "error",
        runId: r.id,
        text: `Could not retry ${runLabel(r)}. ${errorText(e) ?? ""}`.trim(),
      };
      setToasts((t) => [...t.filter((x) => x.id !== toast.id), toast]);
    }
  };

  const shown = useMemo(() => {
    let list = runs;
    if (q) list = list.filter((r) => runMatches(r, q));
    if (sort) {
      const key = sort.key === "when" ? runWhen : runTook;
      const sign = sort.dir === "asc" ? 1 : -1;
      list = [...list].sort((x, y) => sign * (key(x) - key(y)));
    }
    return list;
  }, [runs, q, sort]);
  const toggleSort = (key: SortKey) =>
    setSort((s) => (s?.key === key ? (s.dir === "desc" ? { key, dir: "asc" } : null) : { key, dir: "desc" }));
  const ariaSort = (key: SortKey) => (sort?.key === key ? (sort.dir === "asc" ? "ascending" : "descending") : "none");

  return (
    <>
      {error != null && <ErrorState title="Runs didn't load" error={error} onRetry={retryList} recoverFocus=".code-header h2" />}
      {shown.length === 0 && !loading && !error && filtered ? (
        <EmptyRuns
          heading={phase === "approval" && !until ? "No runs need approval." : phase === "rejected" ? "No rejected runs match." : "No runs match"}
          action={
            onClearFilters && (
              <button type="button" onClick={onClearFilters}>
                Clear filters
              </button>
            )
          }
        >
          Change or clear the filters above.
        </EmptyRuns>
      ) : runs.length === 0 && !loading && !error ? (
        <NoRunsYet
          hasConnector={hasConnector}
          onConnectCluster={onConnectCluster}
          onStartRun={onStartRun}
          startLocked={startLocked}
        />
      ) : error != null && runs.length === 0 ? null : (
        <>
          <p className="modal-hint exec-list-hint">
            {!until && (days ? `Every run in the last ${windowLabel(days)}, newest first.` : "Every run, newest first.")}
            {fresh > 0 && (
              <button type="button" className="exec-new-runs" onClick={showNew}>
                {fresh} new {fresh === 1 ? "run" : "runs"}, show
              </button>
            )}
          </p>
          <ClusterListNote runs={shown} />
          <div
            role="table"
            aria-label="Runs"
            aria-busy={(loading && runs.length === 0) || undefined}
            className="exec-table"
            onPointerEnter={() => (holding.current = true)}
            onPointerLeave={release}
            onFocus={() => (holding.current = true)}
            onBlur={(e) => {
              if (!e.currentTarget.contains(e.relatedTarget as Node | null)) release();
            }}
          >
            <div role="row" className="exec-head">
              <span role="columnheader">Status</span>
              <span role="columnheader">Workflow</span>
              <span role="columnheader">Why</span>
              <span role="columnheader" className="runs-col-by">Started by</span>
              <span role="columnheader" aria-sort={ariaSort("when")}>
                <button type="button" onClick={() => toggleSort("when")} title="Sort by when it started">
                  When{sort?.key === "when" ? (sort.dir === "asc" ? " \u25B2" : " \u25BC") : ""}
                </button>
              </span>
              <span role="columnheader" aria-sort={ariaSort("took")}>
                <button type="button" onClick={() => toggleSort("took")} title="Sort by how long it took">
                  Took{sort?.key === "took" ? (sort.dir === "asc" ? " \u25B2" : " \u25BC") : ""}
                </button>
              </span>
              <span role="columnheader" className="runs-col-act">
                <span className="sr-only">Action</span>
              </span>
            </div>
            <ul className="workflow-list exec-list runs-grid" role="rowgroup">
              {loading && runs.length === 0 && [0, 1, 2, 3, 4, 5].map((i) => <li key={i} className="runs-skel" aria-hidden="true" />)}
              {shown.map((r) => (
                <GlobalRunRow
                  key={r.id}
                  run={r}
                  onOpen={() => onOpenRun(r.id)}
                  retry={retries[r.id]}
                  onRetry={() => void retry(r)}
                />
              ))}
            </ul>
          </div>
        </>
      )}
      {hasMore && q && <p className="modal-hint">Searched the newest {runs.length} runs.</p>}
      {hasMore && (
        <button className="exec-more" disabled={loading} onClick={() => void load(runs.length)}>
          {loading ? "Loading…" : "Load more"}
        </button>
      )}
      {toasts.length > 0 && (
        <div className="exec-toasts">
          {toasts.map((t) => (
            <div key={t.id} role={t.kind === "error" ? "alert" : "status"} className={`exec-toast exec-toast-${t.kind}`}>
              <span>{t.text}</span>
              <a href={`/runs/${encodeURIComponent(t.runId)}`} onClick={(e) => openLink(e, () => onOpenRun(t.runId))}>
                {t.kind === "error" ? "Details" : "Open run"}
              </a>
              <button type="button" aria-label="Dismiss" onClick={() => setToasts((s) => s.filter((x) => x.id !== t.id))}>
                ×
              </button>
            </div>
          ))}
        </div>
      )}
    </>
  );
}

// A plain click opens the run in the app; a modified one keeps the browser's own behaviour.
export function openLink(e: React.MouseEvent, open: () => void) {
  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  open();
}

// The workflow filter: 100 workflows do not fit a select, so it is a search box with the matches listed.
function WorkflowPicker({
  rows,
  workflow,
  fallback,
  onPick,
}: {
  rows: WorkflowHealth[];
  workflow?: string;
  // What to call a picked workflow that is not among the choices.
  fallback?: string;
  onPick: (id?: string) => void;
}) {
  const named = rows.filter((h) => h.workflowName || h.deletedWorkflowName);
  const labels = pickerLabels(named.map((h) => [h.workflowId, workflowLabel(h)] as const));
  const current = labels.get(workflow ?? "") ?? fallback ?? workflow ?? "";
  const [text, setText] = useState(current);
  const [seen, setSeen] = useState(current);
  if (current !== seen) {
    setSeen(current);
    setText(current);
  }
  return (
    <>
      <input
        type="search"
        role="combobox"
        aria-label="Workflow"
        aria-expanded={false}
        placeholder="Workflow"
        list="exec-workflow-options"
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          const hit = named.find((h) => labels.get(h.workflowId) === e.target.value);
          if (hit) onPick(hit.workflowId);
          else if (e.target.value === "") onPick(undefined);
        }}
      />
      <datalist id="exec-workflow-options">
        {named.map((h) => (
          <option key={h.workflowId} value={labels.get(h.workflowId)} />
        ))}
      </datalist>
    </>
  );
}

function GlobalRunRow({
  run,
  onOpen,
  retry,
  onRetry,
}: {
  run: RunSummary;
  onOpen: () => void;
  retry?: RetryState;
  onRetry: () => void;
}) {
  const me = useContext(ViewerContext);
  useTick(15_000);
  // Retry turns into the Retried link: a keyboard user who pressed the button keeps their place on the new control.
  const retriedRef = useRef<HTMLAnchorElement>(null);
  const hadFocus = useRef(false);
  useEffect(() => {
    if (retry === "done" && hadFocus.current) retriedRef.current?.focus();
  }, [retry]);
  const failed = run.phase === "FAILED" || run.phase === "ERROR";
  const label = runLabel(run);
  const href = `/runs/${encodeURIComponent(run.id)}`;
  const when = relTime(run);
  const causeMsg = causeMessage(run.rootCauseNode, run.rootCauseMessage);
  const cause = [run.rootCauseNode ? `${run.rootCauseNode}: ` : "", causeMsg].join("");
  const queued = run.phase === "QUEUED" || run.phase === "PENDING";
  const waiting = (run.phase === "RUNNING" || run.phase === "PENDING") && !!run.awaitingStep && !run.rejection;
  const suspended = !!run.suspended && !waiting && (run.phase === "RUNNING" || run.phase === "PENDING");
  const stopped = failed && run.stopped ? stoppedBy(run.stopped, me) : "";
  const running = run.phase === "RUNNING" && !waiting && !suspended;
  const canRetry = failed && !run.rejection && !run.adopted && !run.archived && run.canRun !== false;
  const source = run.archived ? "Archived" : run.local ? run.local.machine : sourceLabel(run);
  const { trouble, took, asOf } = useHeld(run);
  const stuck = !!trouble && run.phase === "PENDING" && !run.startedAt;
  // A person's token run: two lines that wrap, so the token name can be read.
  const byToken =
    !run.archived && !run.local && !run.adopted && (run.source || "manual") === "manual" && !!withToken(run.actorEmail, run.actorToken);
  return (
    <li
      role="row"
      className={`workflow-name exec-row exec-row-${run.rejection ? "SUPERSEDED" : run.phase} exec-row-global runs-row${run.rejection ? " runs-rejected" : ""}`}
      onClick={(e) => {
        if (!(e.target as HTMLElement).closest("a,button")) onOpen();
      }}
    >
      <span
        role="cell"
        className={`phase-tag phase-tag-${waiting || suspended ? "APPROVAL" : run.rejection ? "SUPERSEDED" : run.phase}`}
        title={waiting ? "The run is paused at " + run.awaitingStep + " until someone approves it." : run.rejection ? undefined : phaseTitle(run.phase)}
      >
        {waiting ? "Needs approval" : run.rejection ? "Rejected" : suspended ? "Suspended" : phaseWord(run.phase)}
      </span>
      <span role="cell" className="runs-name">
        <span className="exec-wf" title={label}>
          {run.local && <LocalTag local={run.local} />}
          <a
            href={href}
            className={run.adopted || run.workflowName ? undefined : "runs-noname"}
            onClick={(e) => openLink(e, onOpen)}
          >
            {run.adopted || run.workflowName ? (
              label
            ) : (
              <NoWorkflowName source={run.source} deletedName={run.deletedWorkflowName} id={run.workflowId} />
            )}
          </a>
        </span>
        <span className="exec-id" title={`Run ${run.id}`}>
          #{shortId(run.id)}
        </span>
      </span>
      <span
        role="cell"
        className={failed && !run.rejection ? "exec-cause" : "exec-cause exec-why-note"}
        title={run.rejection ? undefined : failed ? stopped || cause : queued || running ? run.message : undefined}
      >
        {run.rejection ? (
          `${decidedBy("Rejected", run.rejection, me)} at ${run.rejection.steps}`
        ) : stopped ? (
          stopped
        ) : failed ? (
          cause && (
            <>
              {run.rootCauseNode && <strong>{run.rootCauseNode}: </strong>}
              {causeMsg}
            </>
          )
        ) : waiting ? (
          <>
            Waiting for approval at {run.awaitingStep}.{" "}
            <a href={href} onClick={(e) => openLink(e, onOpen)}>
              Review
            </a>
          </>
        ) : trouble && stuck ? (
          <>
            {waitingWords(trouble)}.{" "}
            <a href={href} onClick={(e) => openLink(e, onOpen)}>
              Details
            </a>
          </>
        ) : trouble && (running || run.phase === "PENDING") ? (
          <>
            Last known: {phaseWord(run.phase).toLowerCase()}{" "}
            <a href={href} onClick={(e) => openLink(e, onOpen)}>
              Logs
            </a>
          </>
        ) : running ? (
          <>
            Running{" "}
            <a href={href} onClick={(e) => openLink(e, onOpen)}>
              Logs
            </a>
          </>
        ) : queued ? (
          <>
            {run.message || "Waiting for a free slot."}{" "}
            <a href={href} onClick={(e) => openLink(e, onOpen)}>
              Details
            </a>
          </>
        ) : null}
      </span>
      <span role="cell" className={`exec-source-cell runs-col-by${byToken ? " runs-by-token" : ""}`} title={source}>
        {run.archived ? (
          <span className="archived-badge" title="Read from Argo's workflow archive. Its cluster no longer holds it.">
            Archived
          </span>
        ) : run.local ? (
          <LocalMachine local={run.local} />
        ) : byToken && run.actorEmail ? (
          <>
            {actorWords(run.actorEmail)}
            <span className="runs-token">token {run.actorToken}</span>
          </>
        ) : (
          source
        )}
      </span>
      <span role="cell" className={waiting ? "exec-when runs-when-waiting" : "exec-when"} title={fmtAt(run.startedAt || run.createdAt)}>
        {when}
        {waiting && <span className="runs-started">{startClock(run.startedAt || run.createdAt)}</span>}
      </span>
      <span role="cell" className="exec-dur" title={took}>
        {took}
        {asOf && <span className="dur-at">{asOf}</span>}
      </span>
      <span role="cell" className="runs-col-act">
        {canRetry &&
          (retry === "done" ? (
            <a
              ref={retriedRef}
              className="exec-retried"
              href={href}
              title={`Retried ${label}. Open the run to follow it.`}
              onClick={(e) => openLink(e, onOpen)}
            >
              Retried: #{shortId(run.id)}
            </a>
          ) : (
            <button
              type="button"
              className="exec-retry"
              aria-label={`Retry ${label}, run ${when}`}
              aria-disabled={retry === "busy" || undefined}
              aria-busy={retry === "busy" || undefined}
              title={`Retries ${run.rootCauseNode || "the failed step"}. Steps after it run again; output from steps that passed is reused.`}
              onClick={(e) => {
                hadFocus.current = document.activeElement === e.currentTarget;
                if (retry !== "busy") onRetry();
              }}
            >
              {retry === "busy" ? "Retrying…" : "Retry"}
            </button>
          ))}
      </span>
    </li>
  );
}

// Runs the connector found on the cluster that dagweave never started. They get
// their own section under the flat list because these rows belong to no workflow
// and the two lists page separately: merging them would mean interleaving two
// cursors by timestamp, and Load more would misreport. A reader with no dispatch
// grant gets an empty list from the server and sees nothing here.
function AdoptedRuns({
  filter,
  onOpenRun,
}: {
  filter: RunListFilter;
  onOpenRun: (runId: string) => void;
}) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const { phase, connectorId, workflowId, since, until, namespace, namePrefix } = filter;
  // A poll is quiet: no Loading, and a miss keeps the last page until the next one lands.
  const load = useCallback(
    async (offset: number, poll = false) => {
      if (!poll) setLoading(true);
      try {
        const page = await api.listAdoptedRuns({ limit: PAGE, offset, phase, connectorId, workflowId, since, until, namespace, namePrefix });
        setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
        setHasMore(page.length === PAGE);
        setError(null);
      } catch (e) {
        if (!poll) setError(errorText(e));
      } finally {
        if (!poll) setLoading(false);
      }
    },
    [phase, connectorId, workflowId, since, until, namespace, namePrefix],
  );

  useEffect(() => {
    void load(0);
  }, [load]);

  // Refetching page 0 under a reader who paged would throw away what they asked for.
  const paged = runs.length > PAGE;
  useEffect(() => {
    if (paged) return;
    const t = setInterval(() => void load(0, true), POLL_MS);
    return () => clearInterval(t);
  }, [load, paged]);

  // No cluster traffic, no clearance to read it, or no endpoint: none of the three is worth a banner on a screen about the table above.
  if (runs.length === 0) return null;
  // One page, split for reading: a laptop's runs are not the cluster's, and the copy for one is wrong for the other.
  const onMachines = runs.filter((r) => r.local);
  const onClusters = runs.filter((r) => !r.local);

  return (
    <div className="exec-health">
      {onMachines.length > 0 && (
        <div className="exec-local-runs">
          <div className="exec-health-head">
            <span className="exec-eyebrow">Dagweave Local</span>
          </div>
          <p className="modal-hint">
            Your local runs, plus any a teammate has shared. Only you can see yours
            until you share them.
          </p>
          <ul className="workflow-list exec-list">
            {onMachines.map((r) => (
              <RunRow key={r.id} run={r} global onOpen={() => onOpenRun(r.id)} />
            ))}
          </ul>
        </div>
      )}
      {onClusters.length > 0 && (
        <>
          <div className="exec-health-head">
            <span className="exec-eyebrow">Not started from Dagweave</span>
          </div>
          <p className="modal-hint">
            Runs Dagweave found on your clusters but didn&apos;t start, such as CronWorkflow
            runs or argo submit. They aren&apos;t counted above. A run from a schedule you
            deployed from Dagweave is also listed under its workflow.
          </p>
          <ul className="workflow-list exec-list">
            {onClusters.map((r) => (
              <RunRow key={r.id} run={r} global onOpen={() => onOpenRun(r.id)} />
            ))}
          </ul>
        </>
      )}
      {error && <p className="modal-error">{error}</p>}
      {hasMore && (
        <button className="exec-more" disabled={loading} onClick={() => void load(runs.length)}>
          {loading ? "Loading…" : "Load more"}
        </button>
      )}
    </div>
  );
}

// The workspace line is counts only: "how much ran and how much broke" is a
// question a sum can answer. A blended success rate, p50, p95 or average is
// absent because a percentile over unlike populations is not a statistic. Every
// figure here is summed from the rows below it, so the header and the table
// cannot disagree. Each tile opens the list it counted.
function WorkspaceTotals({
  rows,
  phase,
  onRuns,
  onWorkflows,
}: {
  rows: WorkflowHealth[];
  // The phase the runs list is filtered to, so its tile reads as pressed.
  phase?: string;
  onRuns: (phase?: string) => void;
  onWorkflows: () => void;
}) {
  const runs = rows.reduce((n, h) => n + h.total, 0);
  const failures = rows.reduce((n, h) => n + failureCount(h), 0);
  const inFlight = rows.reduce((n, h) => n + h.running, 0);
  const active = rows.filter((h) => h.total > 0).length;
  return (
    <div className="exec-stats exec-totals">
      <Stat label="Runs" value={String(runs)} onClick={() => onRuns()} title="Show every run" />
      <Stat
        label="Failed"
        value={String(failures)}
        onClick={() => onRuns("failed")}
        pressed={phase === "failed"}
        title="Show the failed runs. Failed plus errored, in the same period as the success rate."
      />
      <Stat
        label="Running"
        value={String(inFlight)}
        onClick={() => onRuns("running")}
        pressed={phase === "running"}
        title="Show the runs on a cluster now. Runs waiting for approval are under Needs approval."
      />
      {/* A phone has no room for this tile otherwise, and it is the quickest way to what needs a person. */}
      <Stat
        label="Needs approval"
        className="exec-stat-approval"
        value={String(rows.reduce((n, h) => n + approvalCount(h), 0))}
        onClick={() => onRuns("approval")}
        pressed={phase === "approval"}
        title="Show the runs paused until someone approves them"
      />
      <Stat
        label="Workflows ran"
        className="exec-stat-ran"
        value={`${active}/${rows.length}`}
        onClick={onWorkflows}
        title="Show each workflow's health"
      />
    </div>
  );
}

function SuccessRate({ rows, period }: { rows: WorkflowHealth[]; period: string }) {
  const failures = rows.reduce((n, h) => n + failureCount(h), 0);
  const succeeded = rows.reduce((n, h) => n + h.succeeded, 0);
  const finished = succeeded + failures;
  return (
    <p className="exec-rate">
      {finished === 0
        ? `No finished runs in the last ${period}.`
        : `${finished} finished, ${successPct({ succeeded, failed: failures, errored: 0 } as RunMetrics)} success (${succeeded} of ${finished})`}
      <button
        type="button"
        className="exec-rate-help"
        aria-label="How the success rate is counted"
        title={`Succeeded divided by succeeded plus failed, over runs that finished in the last ${period}. Running, queued and cancelled runs are not counted, and a retried run counts once. The chips above use the same period.`}
      >
        ?
      </button>
    </p>
  );
}

// The legend for the strip's three marks, on the column head so it is stated once
// and not once per row.
const STRIP_LEGEND =
  "When this workflow ran. A bar on the baseline means every run in that slice passed, a full-height bar means one failed, and a floating bar means runs still going. Height isn't a count.";

// One workflow's health, and its own runs underneath when opened.
function WorkflowHealthRow({
  health,
  since,
  bucketSeconds,
  expanded,
  onToggle,
  onOpenRun,
  phase,
  includeTest,
  onOpenWorkflow,
  onWorkflowRuns,
}: {
  health: WorkflowHealth;
  since?: string;
  bucketSeconds?: number;
  expanded: boolean;
  onToggle: () => void;
  onOpenRun: (runId: string) => void;
  // The workflows filter's phase, so a Failed row opens on its failures.
  phase?: string;
  includeTest: boolean;
  onOpenWorkflow?: (workflowId: string) => void;
  onWorkflowRuns?: (workflowId: string, workflowName: string) => void;
}) {
  const success = successCell(health);
  const p50 = p50Cell(health);
  const p95 = p95Cell(health);
  const trend = trendCell(health);
  const strip = runStrip(health, bucketSeconds);
  return (
    <li className="wf-health-item">
      <button
        className="workflow-name wf-health-row"
        aria-expanded={expanded}
        onClick={onToggle}
      >
        <span className="wf-caret" aria-hidden="true">
          {expanded ? "▾" : "▸"}
        </span>
        <span className="wf-name">
          {health.workflowName || <NoWorkflowName deletedName={health.deletedWorkflowName} id={health.workflowId} />}
        </span>
        <span className="wf-num" title={runsTitle(health)}>
          {runsText(health)}
        </span>
        <span className="wf-num" title={success.title}>
          {success.text}
        </span>
        <span className="wf-num" title={p50.title}>
          {p50.text}
        </span>
        <span className="wf-num" title={p95.title}>
          {p95.text}
        </span>
        <span
          className={trend.verdict === "worse" ? "wf-num wf-bad" : "wf-num"}
          title={trend.title}
        >
          {trend.text}
        </span>
        <span className="wf-strip" title={strip.title}>
          {strip.marks.length === 0 ? (
            <span className="wf-strip-empty">{strip.text}</span>
          ) : (
            <RunsStrip strip={strip} />
          )}
        </span>
      </button>
      {expanded && (
        <>
          {(onOpenWorkflow || onWorkflowRuns) && (
            <div className="wf-health-acts">
              {onOpenWorkflow && (
                <button onClick={() => onOpenWorkflow(health.workflowId)}>Open workflow</button>
              )}
              {onWorkflowRuns && (
                <button onClick={() => onWorkflowRuns(health.workflowId, workflowLabel(health))}>
                  Runs for this workflow
                </button>
              )}
            </div>
          )}
          <WorkflowRuns
            workflowId={health.workflowId}
            since={since}
            queued={health.queued}
            phase={phase}
            includeTest={includeTest}
            onOpenRun={onOpenRun}
          />
        </>
      )}
    </li>
  );
}

// The runs cell carries the queued count beside the total and not only inside
// the drill-down, because the row is collapsed until opened and a total with no
// sign of what it left out misleads.
function runsText(h: WorkflowHealth): string {
  if (h.queued > 0) return h.total === 0 ? `${h.queued} queued` : `${h.total} +${h.queued} queued`;
  return h.total === 0 ? "no runs" : String(h.total);
}

function runsTitle(h: WorkflowHealth): string {
  const q = h.queued;
  const are = (n: number) => (n === 1 ? "run is" : "runs are");
  if (h.total === 0) {
    if (q === 0) return "This workflow hasn't run in this window.";
    return `This workflow hasn't run in this window. ${q} ${are(q)} queued, not yet sent to a cluster.`;
  }
  const last = h.lastRunAt ? ` Last run ${timeAgo(h.lastRunAt)}.` : "";
  const waiting =
    q > 0
      ? ` ${q} more ${are(q)} queued, not yet sent to a cluster or counted.`
      : "";
  return `${h.total} runs in this window: ${h.succeeded} succeeded, ${h.failed + h.errored} failed, ${h.running} still in flight${approvalCount(h) > 0 ? `, ${approvalCount(h)} waiting for approval` : ""}.${last}${waiting}`;
}

// The drill-down: this workflow's own runs, newest first, cut at the same instant
// the health row's counts were, and paged. The window rides on the request, so a
// short page is the end of the list and not a trim.
function WorkflowRuns({
  workflowId,
  since,
  queued,
  phase,
  includeTest,
  onOpenRun,
}: {
  workflowId: string;
  since?: string;
  queued: number;
  phase?: string;
  includeTest: boolean;
  onOpenRun: (runId: string) => void;
}) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(
    async (offset: number, poll = false) => {
      if (!poll) {
        setLoading(true);
        setError(null);
      }
      try {
        const page = await api.listWorkflowRuns(workflowId, { limit: PAGE, offset, since, phase, includeTest });
        setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
        setHasMore(page.length === PAGE);
        setError(null);
      } catch (e) {
        if (!poll) setError(errorText(e));
      } finally {
        if (!poll) setLoading(false);
      }
    },
    [workflowId, since, phase, includeTest],
  );

  useEffect(() => {
    void load(0);
  }, [load]);

  // Refetching page 0 under a reader who paged would throw away what they asked for.
  const paged = runs.length > PAGE;
  useEffect(() => {
    if (paged) return;
    const t = setInterval(() => void load(0, true), POLL_MS);
    return () => clearInterval(t);
  }, [load, paged]);

  return (
    <div className="wf-runs">
      {error && <p className="modal-error">{error}</p>}
      {queued > 0 && !phase && <p className="modal-hint exec-queued-note">{queuedNote(queued)}</p>}
      {runs.length === 0 && !loading && !error ? (
        <p className="modal-hint">No {phase ? `${phase} ` : ""}runs in this window.</p>
      ) : (
        <ul className="workflow-list exec-list">
          {runs.map((r) => (
            <RunRow key={r.id} run={r} global={false} onOpen={() => onOpenRun(r.id)} />
          ))}
        </ul>
      )}
      {hasMore && (
        <button className="exec-more" disabled={loading} onClick={() => void load(runs.length)}>
          {loading ? "Loading…" : "Load more"}
        </button>
      )}
    </div>
  );
}

function emptyCopy(filter: Filter, total: number, days: number): string {
  if (total === 0) return "No workflows yet. Save one and its runs land here.";
  if (filter === "failed")
    return `Nothing failed in the last ${windowLabel(days)}.`;
  return "Nothing is running right now.";
}

// --- The per-workflow modal --------------------------------------------------

// One workflow's health header (success rate, p50/p95, total, a runs-over-time
// sparkline, source breakdown) over its own runs, its run list, and live SSE
// updates. A failed row shows its root-cause node inline so a failure reads at a
// glance.
function WorkflowExecutions({
  workflowId,
  workflowName,
  onClose,
  onOpenRun,
  onOpenWorkflow,
}: {
  workflowId: string;
  workflowName?: string;
  onClose: () => void;
  onOpenRun: (runId: string) => void;
  onOpenWorkflow?: (workflowId: string) => void;
}) {
  const dialog = useDialog(onClose);
  const [metrics, setMetrics] = useState<RunMetrics | null>(null);
  // Null metrics alone cannot say whether the fetch is running or gave up.
  const [metricsFailed, setMetricsFailed] = useState(false);
  const [metricsError, setMetricsError] = useState<unknown>(null);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [filter, setFilter] = useState<Filter>("all");
  // Asks for the test runs the server holds back; excluding them stays the default.
  const [includeTest, setIncludeTest] = useState(false);
  // Metrics window in days (24h / 7d / 30d selector). Drives the ?days= request.
  const [days, setDays] = useState(30);
  const [loading, setLoading] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The window's start, held for the window and not read off each refetch's clock.
  const [since, setSince] = useState<string | undefined>();
  // Bumped when a run moves from one of the header's counts to another, which is when they went stale.
  const [metricsEpoch, setMetricsEpoch] = useState(0);
  // Where each run's last frame counted it, so a repeated frame or a reconnect asks for nothing. A run's
  // first frame asks: the stream does not say what came before it, and the list may not hold the run.
  const lastCounted = useRef(new Map<string, string>());

  // Load a page. offset 0 replaces the list (a tab switch / initial load);
  // a later offset appends (load more).
  // The list is cut where the stat tiles were, so both describe one window.
  const loadPage = useCallback(
    async (f: Filter, offset: number) => {
      setLoading(true);
      setError(null);
      try {
        const page = await api.listWorkflowRuns(workflowId, {
          phase: PHASE_PARAM[f],
          limit: PAGE,
          offset,
          since,
          includeTest,
        });
        setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
        setHasMore(page.length === PAGE);
      } catch (e) {
        setError(errorText(e));
      } finally {
        setLoading(false);
      }
    },
    [workflowId, since, includeTest],
  );

  useEffect(() => {
    void loadPage(filter, 0);
  }, [filter, loadPage]);

  // A new window is a new lower bound, and a new workflow a fresh set of runs.
  useEffect(() => {
    setSince(undefined);
  }, [workflowId, days]);

  const retryMetrics = async () => {
    try {
      const m = await api.workflowMetrics(workflowId, days);
      setMetrics(m);
      setSince((s) => s ?? m.since);
      setMetricsFailed(false);
      setMetricsError(null);
      return true;
    } catch (e) {
      setMetricsError(e);
      return false;
    }
  };

  // Health/trend metrics over the window, and again once a run below has changed count.
  useEffect(() => {
    setMetricsFailed(false);
    api
      .workflowMetrics(workflowId, days)
      .then((m) => {
        setMetrics(m);
        // Only if this is the window's first response; a refetch must not move it.
        setSince((s) => s ?? m.since);
        setMetricsFailed(false);
      })
      .catch((e: unknown) => {
        if (e instanceof AuthError) return;
        setMetrics(null);
        setMetricsError(e);
        setMetricsFailed(true);
      });
  }, [workflowId, days, metricsEpoch]);

  // Live list updates over SSE: a frame either updates an existing row in place
  // (phase/root-cause change) or, for a run not yet in the list, prepends a
  // minimal row when the active tab admits it. Best-effort: if the stream errors
  // the list still shows what was loaded, and EventSource retries on its own.
  const filterRef = useRef(filter);
  filterRef.current = filter;
  useEffect(() => {
    let es: EventSource;
    try {
      es = new EventSource(api.workflowRunEventsUrl(workflowId), {
        withCredentials: true,
      });
    } catch {
      return;
    }
    const onRun = (m: MessageEvent) => {
      let ev: RunEvent;
      try {
        ev = JSON.parse(m.data as string) as RunEvent;
      } catch {
        return;
      }
      // The header is a server aggregate, so a run that changes count only reaches it by asking.
      const waits = !!ev.awaitingStep && RUNNING.includes(ev.phase);
      const counted = waits ? "WAITING" : RUNNING.includes(ev.phase) ? "RUNNING" : ev.phase;
      if (counted !== lastCounted.current.get(ev.id)) {
        lastCounted.current.set(ev.id, counted);
        setMetricsEpoch((n) => n + 1);
      }
      setRuns((prev) => {
        if (waits && filterRef.current === "running") return prev.filter((r) => r.id !== ev.id);
        const i = prev.findIndex((r) => r.id === ev.id);
        if (i >= 0) {
          const next = [...prev];
          next[i] = {
            ...next[i],
            phase: ev.phase,
            awaitingStep: ev.awaitingStep,
            rejection: ev.rejection ?? next[i].rejection,
            suspended: ev.suspended,
            stopped: ev.stopped,
            startedAt: ev.startedAt ?? next[i].startedAt,
            finishedAt: ev.finishedAt ?? next[i].finishedAt,
            rootCauseNode: ev.rootCauseNode ?? next[i].rootCauseNode,
            rootCauseMessage: ev.rootCauseMessage ?? next[i].rootCauseMessage,
          };
          return next;
        }
        // A new run: admit it only on the tab that would list it.
        const f = filterRef.current;
        const admit =
          f === "all" ||
          (f === "queued" && ev.phase === "QUEUED") ||
          (f === "running" && RUNNING.includes(ev.phase)) ||
          (f === "failed" && (ev.phase === "FAILED" || ev.phase === "ERROR"));
        if (!admit) return prev;
        const row: RunSummary = {
          id: ev.id,
          workflowId: ev.workflowId,
          connectorId: "",
          phase: ev.phase,
          awaitingStep: ev.awaitingStep,
          suspended: ev.suspended,
          stopped: ev.stopped,
          rootCauseNode: ev.rootCauseNode,
          rootCauseMessage: ev.rootCauseMessage,
          startedAt: ev.startedAt,
          finishedAt: ev.finishedAt,
          createdAt: ev.startedAt,
        };
        return [row, ...prev];
      });
    };
    es.addEventListener("run", onRun as EventListener);
    return () => {
      es.removeEventListener("run", onRun as EventListener);
      es.close();
    };
  }, [workflowId]);

  // The list is server-filtered per tab, so the failure count comes from the
  // windowed metrics and not from whichever tab is loaded. Counting the list would
  // make Running read 0 whenever the Failed tab is open.
  const failures = metrics ? metrics.failed + metrics.errored : 0;
  const runningCount = metrics?.running ?? 0;
  // Only the tabs that can list a queued run owe the sentence; the other two hold none.
  const queuedHere = metrics && (filter === "all" || filter === "queued") ? metrics.queued : 0;
  // The note is owed to a list that actually holds one, not to the toggle being on.
  const showingTest = includeTest && runs.some((r) => r.source === "test");

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div
        className="modal code"
        role="dialog"
        aria-modal="true"
        aria-label="Runs"
        tabIndex={-1}
        ref={dialog.panel}
      >
        <div className="code-header">
          <h2>
            {workflowName || workflowId} <span className="exec-sep">▸</span> Runs
          </h2>
          <div className="code-actions">
            {onOpenWorkflow && (
              <button onClick={() => onOpenWorkflow(workflowId)}>Open workflow</button>
            )}
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        <HealthHeader
          metrics={metrics}
          failed={metricsFailed}
          error={metricsError}
          onRetry={retryMetrics}
          days={days}
          onDays={setDays}
        />

        <div className="exec-tabs" role="group" aria-label="Filter runs">
          <FilterTab active={filter === "all"} onClick={() => setFilter("all")} label="All" />
          <FilterTab
            active={filter === "queued"}
            onClick={() => setFilter("queued")}
            label="Queued"
            count={metrics?.queued ?? 0}
            title="Waiting for a free slot. Not sent to a cluster yet, so not in the counts above."
          />
          <FilterTab
            active={filter === "failed"}
            onClick={() => setFilter("failed")}
            label="Failed"
            count={failures}
            title="Runs that failed or hit an error."
          />
          <FilterTab
            active={filter === "running"}
            onClick={() => setFilter("running")}
            label="Running"
            count={runningCount}
            title="Runs on a cluster now. Runs waiting for approval are under All."
          />
          {/* A toggle, not a fifth tab: it widens whichever tab is open. */}
          <button
            aria-pressed={includeTest}
            className={includeTest ? "exec-tab active" : "exec-tab"}
            onClick={() => setIncludeTest((v) => !v)}
            title="Test runs don't count towards your quota or health figures, so they're hidden until you show them."
          >
            Show test runs
          </button>
        </div>

        {error && <p className="modal-error">{error}</p>}

        {queuedHere > 0 && (
          <p className="modal-hint exec-queued-note">{queuedNote(queuedHere)}</p>
        )}

        {filter === "running" && <p className="modal-hint">Runs waiting for approval are under All.</p>}

        {showingTest && (
          <p className="modal-hint exec-test-note">
            Test runs aren&apos;t in the counts above. They don&apos;t use your quota or change
            your success rate.
          </p>
        )}

        {runs.length === 0 && !loading && !error ? (
          <p className="modal-hint">
            {filter === "all"
              ? "No runs yet. Start a run to see it here."
              : `No ${filter} runs.`}
          </p>
        ) : (
          <>
            <ClusterListNote runs={runs} />
            <ul className="workflow-list exec-list">
              {runs.map((r) => (
                <RunRow key={r.id} run={r} global={false} onOpen={() => onOpenRun(r.id)} />
              ))}
            </ul>
          </>
        )}

        {hasMore && (
          <button
            className="exec-more"
            disabled={loading}
            onClick={() => void loadPage(filter, runs.length)}
          >
            {loading ? "Loading…" : "Load more"}
          </button>
        )}
      </div>
    </div>
  );
}

// The per-workflow health header: stat tiles, a runs-over-time sparkline, and the
// trigger source breakdown. All from GET /metrics, all over one workflow's runs,
// which is what makes the percentiles here mean something.
function HealthHeader({
  metrics,
  failed,
  error,
  onRetry,
  days,
  onDays,
}: {
  metrics: RunMetrics | null;
  failed: boolean;
  error?: unknown;
  onRetry?: () => Promise<boolean>;
  days: number;
  onDays: (d: number) => void;
}) {
  return (
    <div className="exec-health">
      <div className="exec-health-head">
        <span className="exec-eyebrow">Last {windowLabel(days)}</span>
        <WindowSelector days={days} onDays={onDays} />
      </div>
      {!metrics ? (
        <MetricsPlaceholder failed={failed} error={error} onRetry={onRetry} />
      ) : (
        <>
          <div className="exec-stats">
            <Stat label="Success" value={successPct(metrics)} />
            <Stat
              label="p50"
              value={fmtMetric(metrics.runtimeP50Sec)}
              title={runtimeTitle(metrics, "Median")}
            />
            <P95Stat metrics={metrics} />
            <Stat
              label="Avg"
              value={fmtMetric(metrics.runtimeAvgSec)}
              title={runtimeTitle(metrics, "Mean")}
            />
            <Stat label={`Runs / ${windowLabel(days)}`} value={String(metrics.total)} />
            <div className="exec-spark-cell">
              <Sparkline daily={metrics.daily} since={metrics.since} />
            </div>
          </div>
          {metrics.sources.length > 0 && (
            <div className="exec-sources">
              <span className="exec-stat-label">Triggers</span>
              {metrics.sources.map((s) => (
                <span className="exec-source" key={s.source || "unknown"}>
                  {sourceWord(s.source)} <strong>{pct(s.count, metrics.total)}</strong>
                </span>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  );
}

// The p95 tile goes through the health table's rule and has none of its own. Both
// are the 95th percentile of one workflow's timed successes, so whether you get a
// p95 over three runs does not depend on which screen you opened.
function P95Stat({ metrics }: { metrics: RunMetrics }) {
  const p95 = p95Cell(metrics);
  return <Stat label="p95" value={p95.text} title={p95.title} />;
}

// Why the stat tiles are missing. A failed fetch must not leave "Loading metrics…"
// on screen forever.
function MetricsPlaceholder({
  failed,
  error,
  quiet,
  onRetry,
}: {
  failed: boolean;
  error?: unknown;
  quiet?: boolean;
  onRetry?: () => Promise<boolean>;
}) {
  if (!failed) return <p className="modal-hint">Loading metrics…</p>;
  if (quiet) return null;
  return <ErrorState
      compact
      title="Run metrics didn't load"
      error={error ?? new Error("")}
      onRetry={onRetry}
      recoverFocus=".code-header h2"
    />;
}

// The metrics time-window selector (24h / 7d / 30d). Re-requests metrics with the
// matching days=1/7/30 on click. Reuses the tab-button styling.
const WINDOWS: { days: number; label: string }[] = [
  { days: 1, label: "24h" },
  { days: 7, label: "7d" },
  { days: 30, label: "30d" },
];

// The window this screen opens on, and the one the topbar badge counts over, so
// the badge and the screen behind it show the same figure.
export const RUNS_WINDOW_DAYS = 30;

function WindowSelector({
  days,
  onDays,
}: {
  days: number;
  onDays: (d: number) => void;
}) {
  return (
    <div className="exec-window" role="group" aria-label="Period">
      {WINDOWS.map((w) => (
        <button
          key={w.days}
          aria-pressed={days === w.days}
          className={days === w.days ? "exec-tab active" : "exec-tab"}
          onClick={() => onDays(w.days)}
        >
          {w.label}
        </button>
      ))}
    </div>
  );
}

function FilterTab({
  active,
  onClick,
  label,
  count,
  title,
}: {
  active: boolean;
  onClick: () => void;
  label: string;
  count?: number;
  title?: string;
}) {
  return (
    <button
      aria-pressed={active}
      className={active ? "exec-tab active" : "exec-tab"}
      onClick={onClick}
      title={title}
    >
      {label} {count != null && count > 0 && <span className="exec-tab-count">{count}</span>}
    </button>
  );
}

// The short label for a metrics window, matching the WindowSelector buttons.
export function windowLabel(days: number): string {
  return WINDOWS.find((w) => w.days === days)?.label ?? `${days}d`;
}

function Stat({
  label,
  value,
  title,
  onClick,
  pressed,
  className,
}: {
  label: string;
  value: string;
  className?: string;
  title?: string;
  onClick?: () => void;
  pressed?: boolean;
}) {
  const body = (
    <>
      <span className="exec-stat-value">{value}</span>
      <span className="exec-stat-label">{label}</span>
    </>
  );
  if (!onClick)
    return (
      <div className="exec-stat" title={title}>
        {body}
      </div>
    );
  return (
    <button type="button" className={"exec-stat exec-stat-link" + (className ? " " + className : "")} title={title} aria-pressed={pressed} onClick={onClick}>
      {body}
    </button>
  );
}

const DAY_MS = 24 * 3600 * 1000;

// The server groups by day, so its series holds only the days that had runs.
// Plotted as is, the axis becomes the ordinal of a day with activity and not a
// date: two runs a fortnight apart draw two adjacent equal bars. This puts the
// silent days back, from the window's own lower bound to today, so a fortnight of
// silence occupies a fortnight of the chart.
function densifyDaily(daily: RunDayBucket[], since: string): RunDayBucket[] {
  const from = Date.parse(since);
  if (Number.isNaN(from)) return daily;
  const byDay = new Map<number, RunDayBucket>();
  for (const b of daily) {
    const t = Date.parse(b.day);
    if (!Number.isNaN(t)) byDay.set(Math.floor(t / DAY_MS) * DAY_MS, b);
  }
  const end = Math.floor(Date.now() / DAY_MS) * DAY_MS;
  const out: RunDayBucket[] = [];
  for (let t = Math.floor(from / DAY_MS) * DAY_MS; t <= end; t += DAY_MS) {
    out.push(byDay.get(t) ?? { day: new Date(t).toISOString(), count: 0, failures: 0 });
  }
  return out;
}

// A small inline-SVG bar sparkline of daily run counts. A day with any failure
// is tinted danger, otherwise accent. Colours come from the app's theme tokens
// (read at render) so it matches light and dark like the rest of the UI.
function Sparkline({ daily, since }: { daily: RunDayBucket[]; since: string }) {
  if (daily.length === 0) {
    return <span className="exec-stat-label">no data</span>;
  }
  const days = densifyDaily(daily, since);
  const w = 120;
  const h = 28;
  // A month of days is 31 bars in 120px, so a 2px gap would outweigh the bar.
  const gap = days.length > 12 ? 1 : 2;
  const bw = Math.max(1, (w - gap * (days.length - 1)) / days.length);
  const max = Math.max(...days.map((d) => d.count), 1);
  return (
    <svg
      className="exec-spark"
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      role="img"
      aria-label={`runs over the last ${days.length} days`}
    >
      {days.map((d, i) => {
        const bh = Math.max(1, (d.count / max) * h);
        return (
          <rect
            key={i}
            x={i * (bw + gap)}
            y={h - bh}
            width={bw}
            height={bh}
            className={d.failures > 0 ? "exec-spark-bar fail" : "exec-spark-bar"}
          />
        );
      })}
    </svg>
  );
}

// The per-workflow runs strip: one mark per slice of the selected window, inside
// the health row. Outcome is carried by the mark's shape as well as its colour: a
// slice that ran clean is a short bar on the baseline, one holding a failed run is
// full height, one whose runs are all still going floats clear of the baseline,
// and a slice with no runs keeps its place as a faint tick, because the gaps matter
// too. Nothing here is a magnitude: the three heights are three categories, so a
// workflow with three runs cannot be read as trending.
const STRIP_H = 12;
const STRIP_BAR = 4;
const STRIP_W = 2;
const STRIP_GAP = 1;

function markRect(s: StripState): { y: number; height: number } {
  if (s === "failed") return { y: 0, height: STRIP_H };
  if (s === "running") return { y: 0, height: STRIP_BAR };
  if (s === "ok") return { y: STRIP_H - STRIP_BAR, height: STRIP_BAR };
  return { y: STRIP_H - 1, height: 1 };
}

function RunsStrip({ strip }: { strip: Strip }) {
  const pitch = STRIP_W + STRIP_GAP;
  const w = Math.max(1, strip.marks.length * pitch - STRIP_GAP);
  return (
    <svg
      className="wf-strip-chart"
      width={w}
      height={STRIP_H}
      viewBox={`0 0 ${w} ${STRIP_H}`}
      role="img"
      aria-label={strip.label}
    >
      {strip.marks.map((s, i) => {
        const { y, height } = markRect(s);
        return (
          <rect
            key={i}
            className={`wf-strip-mark ${s}`}
            x={i * pitch}
            y={y}
            width={STRIP_W}
            height={height}
          />
        );
      })}
    </svg>
  );
}

function RunRow({
  run,
  global,
  onOpen,
}: {
  run: RunSummary;
  global: boolean;
  onOpen: () => void;
}) {
  const me = useContext(ViewerContext);
  useTick(15_000);
  const { took, asOf } = useHeld(run);
  const failed = run.phase === "FAILED" || run.phase === "ERROR";
  const waiting = (run.phase === "RUNNING" || run.phase === "PENDING") && !!run.awaitingStep && !run.rejection;
  const suspended = !!run.suspended && !waiting && (run.phase === "RUNNING" || run.phase === "PENDING");
  return (
    <li>
      <button
        className={`workflow-name exec-row exec-row-${run.rejection ? "SUPERSEDED" : run.phase}${global ? " exec-row-global" : ""}`}
        onClick={onOpen}
      >
        <span className={`phase-tag phase-tag-${waiting || suspended ? "APPROVAL" : run.rejection ? "SUPERSEDED" : run.phase}`} title={waiting || suspended || run.rejection ? undefined : phaseTitle(run.phase)}>
          {waiting ? "Needs approval" : run.rejection ? "Rejected" : suspended ? "Suspended" : phaseWord(run.phase)}
        </span>
        {global && (
          <span className="exec-wf">
            {run.local && <LocalTag local={run.local} />}
            {runLabel(run)}
          </span>
        )}
        <span className="exec-id">#{shortId(run.id)}</span>
        <span className="exec-source-cell">
          {run.archived ? (
            <span className="archived-badge" title="Read from Argo's workflow archive. Its cluster no longer holds it.">
              Archived
            </span>
          ) : run.local ? (
            <LocalMachine local={run.local} />
          ) : (
            sourceLabel(run)
          )}
        </span>
        <span className="exec-when" title={fmtAt(run.startedAt || run.createdAt)}>
          {relTime(run)}
        </span>
        <span className="exec-dur">
          {took}
          {asOf && <span className="dur-at">{asOf}</span>}
        </span>
        {run.rejection && (
          <span className="exec-cause exec-why-note">
            {decidedBy("Rejected", run.rejection, me)} at {run.rejection.steps}
          </span>
        )}
        {failed && run.stopped && <span className="exec-cause">{stoppedBy(run.stopped, me)}</span>}
        {failed && !run.rejection && !run.stopped && (run.rootCauseNode || run.rootCauseMessage) && (
          <span className="exec-cause">
            {run.rootCauseNode && <strong>{run.rootCauseNode}: </strong>}
            {causeMessage(run.rootCauseNode, run.rootCauseMessage)}
          </span>
        )}
      </button>
    </li>
  );
}

// --- formatting helpers -------------------------------------------------

// A run's duration, stopped at its cluster's last message while that cluster is not answering.
function useHeld(run: RunSummary) {
  const trouble = troubleOf(useContext(ClustersContext), run.finishedAt ? undefined : run.connectorId);
  const seen = run.startedAt && (run.phase === "RUNNING" || run.phase === "PENDING") ? trouble?.lastSeenAt : undefined;
  const took = elapsedSpan(run.startedAt, run.finishedAt ?? seen) ?? "";
  return { trouble, took, asOf: seen && took ? "at " + seenAt(seen) : "" };
}

function ClusterListNote({ runs }: { runs: RunSummary[] }) {
  const note = listNote(useContext(ClustersContext), runs);
  return note ? (
    <p className="cluster-note" role="status">
      {note}
    </p>
  ) : null;
}

function shortId(id: string): string {
  return id.length > 8 ? id.slice(0, 8) : id;
}

// Each workflow's label in a picker: where two share a name, each gets the short id the workflows list shows.
export function pickerLabels(entries: ReadonlyArray<readonly [string, string]>): Map<string, string> {
  return new Map(
    entries.map(([id, name]) => [id, entries.some((e) => e[0] !== id && e[1] === name) ? `${name} #${id.slice(-6)}` : name]),
  );
}

// What a row is called. An adopted run has no workflow, so it goes by the Argo
// object it is: namespace and name, the two things you would kubectl get it by.
function runLabel(run: RunSummary): string {
  if (!run.adopted) {
    if (run.workflowName) return run.workflowName;
    const words = noNameWords(run.source, run.deletedWorkflowName);
    return run.deletedWorkflowName || run.source === "test" || !run.workflowId ? words : `${words} #${shortId(run.workflowId)}`;
  }
  const name = run.argoName || run.id;
  return run.argoNamespace ? `${run.argoNamespace}/${name}` : name;
}

function sourceLabel(run: RunSummary): string {
  // Empty source means "before we recorded it" on a dispatched run and "not ours to know" on this one.
  if (run.adopted) return run.workflowId ? "Deployed schedule" : "Adopted";
  const src = run.source || "manual";
  if (src === "manual" && run.actorEmail) return actorWords(run.actorEmail) + withToken(run.actorEmail, run.actorToken);
  return sourceWord(src);
}

// Rounding must never turn a workflow that failed into a perfect record.
function successPct(m: RunMetrics): string {
  const failures = m.failed + m.errored;
  const terminal = m.succeeded + failures;
  if (terminal === 0) return "—";
  if (failures === 0) return "100%";
  if (m.succeeded === 0) return "0%";
  return `${Math.min(99, Math.max(1, Math.round((m.succeeded / terminal) * 100)))}%`;
}

// The three runtime tiles sit beside a success rate taken over every finished
// run, and they are not: they are over the timed successes. Say so on each.
function runtimeTitle(m: RunMetrics, stat: string): string {
  const n = m.runtimeSamples;
  const over = `${stat} of ${n} timed successful run${n === 1 ? "" : "s"}.`;
  return over + excludedNote(m.failed + m.errored, m.failedRuntimeSamples, m.failedRuntimeP50Sec);
}

function pct(n: number, total: number): string {
  if (total <= 0) return "0%";
  return `${Math.round((n / total) * 100)}%`;
}

// A metric with nothing behind it (no runs in the window) reads as an em dash
// and not 0s; the span itself comes from the app's one formatter.
function fmtMetric(sec: number): string {
  return sec > 0 ? fmtSpan(sec) : "—";
}

// Coarse relative time for the row ("40s ago", "3m ago", "2h ago", "5d ago").
// "3m ago" and a running run's duration must move even when a poll fails or nothing new arrives.
function useTick(ms: number) {
  const [, setN] = useState(0);
  useEffect(() => {
    const t = setInterval(() => setN((n) => n + 1), ms);
    return () => clearInterval(t);
  }, [ms]);
}

// The time of day for today, the date and time for anything older.
function startClock(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  return d.toDateString() === new Date().toDateString() ? d.toLocaleTimeString() : fmtAt(iso, true);
}

function relTime(run: RunSummary): string {
  const ref = run.startedAt || run.createdAt;
  return ref ? timeAgo(ref) : "";
}
