"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, AuthError, type RunListFilter } from "./api";
import { elapsedSpan, fmtDuration as fmtSpan } from "./runOverlay";
import { useDialog } from "./useDialog";
import { ErrorState } from "./ErrorState";
import {
  excludedNote,
  failureCount,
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
import { fmtAt, phaseTitle, phaseWord, sourceWord } from "./runWords";
import type {
  RunDayBucket,
  RunEvent,
  RunMetrics,
  RunPhase,
  RunSummary,
  WorkflowHealth,
  WorkflowsHealth,
} from "./types";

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
  // Global view only: whether anything can serve a run, and the way to get one.
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  // Global view only: pick a saved workflow and run it, for a phone that has no editor.
  onStartRun?: () => void;
  // Global view only: the list's filters, which live in the URL, and the way to change them.
  phase?: string;
  connector?: string;
  // What the connector filter is called, so the chip names a machine and not an id.
  connectorName?: string;
  onFilter?: (f: { phase?: string; connector?: string }) => void;
  // Open a workflow in the editor; absent when there is nowhere to open it.
  onOpenWorkflow?: (workflowId: string) => void;
  // Global view only: one workflow's own runs screen.
  onWorkflowRuns?: (workflowId: string, workflowName: string) => void;
};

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
// ERROR); "running" is an exact-phase match.
const PHASE_PARAM: Record<Filter, string | undefined> = {
  all: undefined,
  queued: "QUEUED",
  failed: "failed",
  running: "RUNNING",
};

const RUNNING: RunPhase[] = ["RUNNING", "PENDING"];
const TERMINAL: RunPhase[] = ["SUCCEEDED", "FAILED", "ERROR", "SUPERSEDED"];

// Runs, two screens off one prop.
export function ExecutionsModal({
  workflowId,
  workflowName,
  onClose,
  onOpenRun,
  hasConnector,
  onConnectCluster,
  onStartRun,
  phase,
  connector,
  connectorName,
  onFilter,
  onOpenWorkflow,
  onWorkflowRuns,
}: Props) {
  if (workflowId == null)
    return (
      <GlobalExecutions
        onClose={onClose}
        onOpenRun={onOpenRun}
        hasConnector={hasConnector}
        onConnectCluster={onConnectCluster}
        onStartRun={onStartRun}
        phase={phase}
        connector={connector}
        connectorName={connectorName}
        onFilter={onFilter ?? (() => {})}
        onOpenWorkflow={onOpenWorkflow}
        onWorkflowRuns={onWorkflowRuns}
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
  { phase: "running", label: "Running", title: "Runs on a cluster now, started or waiting for their first step." },
  { phase: "queued", label: "Queued", title: "Waiting in Dagweave's queue for a free slot." },
];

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
  onClose,
  onOpenRun,
  hasConnector,
  onConnectCluster,
  onStartRun,
  phase,
  connector,
  connectorName,
  onFilter,
  onOpenWorkflow,
  onWorkflowRuns,
}: {
  onClose: () => void;
  onOpenRun: (runId: string) => void;
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
  phase?: string;
  connector?: string;
  connectorName?: string;
  onFilter: (f: { phase?: string; connector?: string }) => void;
  onOpenWorkflow?: (workflowId: string) => void;
  onWorkflowRuns?: (workflowId: string, workflowName: string) => void;
}) {
  const [health, setHealth] = useState<WorkflowsHealth | null>(null);
  const [failed, setFailed] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  // The runs list failing too: one alert is enough for a server that is down.
  const [listFailed, setListFailed] = useState(false);
  const [stale, setStale] = useState(false);
  const [filter, setFilter] = useState<Filter>("all");
  const [view, setView] = useState<GlobalView>("runs");
  // Test runs are held back from every list here until asked for, as on one workflow's screen.
  const [includeTest, setIncludeTest] = useState(false);
  // Namespace and name prefix narrow the run list, live and archived rows alike.
  const [namespace, setNamespace] = useState("");
  const [namePrefix, setNamePrefix] = useState("");
  // A filter arriving in the URL is a filter on the runs, so the runs are what shows.
  const urlFilter = `${phase ?? ""}|${connector ?? ""}`;
  const [seenFilter, setSeenFilter] = useState(urlFilter);
  if (urlFilter !== seenFilter) {
    setSeenFilter(urlFilter);
    if (phase || connector) setView("runs");
  }
  const showRuns = (p?: string) => {
    setView("runs");
    onFilter({ phase: p, connector });
  };
  const [days, setDays] = useState(RUNS_WINDOW_DAYS);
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
  // The tab counts are the tiles' sums, so a tab never names a number the tiles above do not.
  const phaseCount: Record<string, number> = {
    failed: rows.reduce((n, h) => n + failureCount(h), 0),
    running: rows.reduce((n, h) => n + h.running, 0),
    queued: rows.reduce((n, h) => n + h.queued, 0),
  };
  // The list is cut where the tiles are.
  const listFilter: RunListFilter = {
    phase,
    connectorId: connector,
    since: windowSince,
    includeTest,
    namespace: namespace.trim() || undefined,
    namePrefix: namePrefix.trim() || undefined,
    archived: "include",
  };
  const drillPhase = filter === "failed" ? "failed" : filter === "running" ? "running" : undefined;

  return (
    <div className="exec-fullscreen code">
      <div className="code-header">
        <h2>Runs</h2>
        <div className="code-actions">
          {onStartRun && (
            <button className={(hasConnector || !onConnectCluster ? "primary " : "") + "exec-start"} onClick={onStartRun}>
              Start a run
            </button>
          )}
          <button className="exec-back" onClick={onClose}>Back to editor</button>
        </div>
      </div>

      <div className="exec-health">
        <div className="exec-health-head">
          <span className="exec-eyebrow">All workflows · last {windowLabel(days)}</span>
          <WindowSelector days={days} onDays={setDays} />
        </div>
        {!health ? (
          <MetricsPlaceholder failed={failed} error={failure} quiet={listFailed} onRetry={retryHealth} />
        ) : (
          <WorkspaceTotals
            rows={rows}
            phase={view === "runs" ? phase : undefined}
            onRuns={showRuns}
            onWorkflows={() => setView("workflows")}
          />
        )}
      </div>

      <div className="exec-tabs">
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
          <div className="exec-filters" role="group" aria-label="Filter runs">
            {RUN_PHASES.map((p) => (
              <FilterTab
                key={p.label}
                active={phase === p.phase}
                onClick={() => onFilter({ phase: p.phase, connector })}
                label={p.label}
                count={p.phase ? phaseCount[p.phase] : undefined}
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
              title="Workflows with a run in flight right now."
            />
          </div>
        )}
        {view === "runs" && (
          <div className="exec-name-filters" role="group" aria-label="Filter runs by name">
            <input
              type="search"
              aria-label="Namespace"
              placeholder="Namespace"
              value={namespace}
              onChange={(e) => setNamespace(e.target.value)}
            />
            <input
              type="search"
              aria-label="Name prefix"
              placeholder="Name prefix"
              value={namePrefix}
              onChange={(e) => setNamePrefix(e.target.value)}
            />
          </div>
        )}
        {/* A toggle, not another tab: it widens whichever list is open. */}
        <button
          aria-pressed={includeTest}
          className={includeTest ? "exec-tab active" : "exec-tab"}
          onClick={() => setIncludeTest((v) => !v)}
          title="Test runs don't count towards your quota or health figures, so they're hidden until you show them."
        >
          Show test runs
        </button>
      </div>

      {connector && (
        <p className="modal-hint exec-filter-chip">
          Runs on <strong>{connectorName || connector}</strong>.{" "}
          <button type="button" className="link-button" onClick={() => onFilter({ phase })}>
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
            days={days}
            filter={listFilter}
            onOpenRun={onOpenRun}
            hasConnector={hasConnector}
            onConnectCluster={onConnectCluster}
            onStartRun={onStartRun}
            onClearFilters={() => {
              setNamespace("");
              setNamePrefix("");
              onFilter({});
            }}
            onFailed={setListFailed}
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
              onWorkflowRuns={h.workflowName ? onWorkflowRuns : undefined}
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
}: {
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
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
          <button className="primary exec-start-empty" onClick={onStartRun}>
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
function RecentRuns({
  days,
  filter,
  onOpenRun,
  hasConnector,
  onConnectCluster,
  onStartRun,
  onClearFilters,
  onFailed,
}: {
  // The window in days, or undefined when there is no window to name.
  days?: number;
  filter: RunListFilter;
  onOpenRun: (runId: string) => void;
  hasConnector?: boolean;
  onConnectCluster?: () => void;
  onStartRun?: () => void;
  // Drops every filter but the time window.
  onClearFilters?: () => void;
  onFailed?: (failed: boolean) => void;
}) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    onFailed?.(error != null);
  }, [error, onFailed]);

  const { phase, connectorId, since, includeTest, namespace, namePrefix, archived } = filter;
  const filtered = !!(phase || connectorId || namespace || namePrefix);
  // A poll is quiet: no Loading, and a miss keeps the last page until the next one lands.
  const load = useCallback(
    async (offset: number, poll = false) => {
      if (!poll) setLoading(true);
      try {
        const page = await api.listRuns({ limit: PAGE, offset, phase, connectorId, since, includeTest, namespace, namePrefix, archived });
        setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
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
    [phase, connectorId, since, includeTest, namespace, namePrefix, archived],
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

  return (
    <>
      {error != null && <ErrorState title="Runs didn't load" error={error} onRetry={retryList} recoverFocus=".code-header h2" />}
      {runs.length === 0 && !loading && !error && filtered ? (
        <EmptyRuns
          heading="No runs match"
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
        <NoRunsYet hasConnector={hasConnector} onConnectCluster={onConnectCluster} onStartRun={onStartRun} />
      ) : error != null && runs.length === 0 ? null : (
        <>
          <p className="modal-hint">
            {days ? `Every run in the last ${windowLabel(days)}, newest first.` : "Every run, newest first."}
          </p>
          <ul className="workflow-list exec-list">
            {runs.map((r) => (
              <RunRow key={r.id} run={r} global onOpen={() => onOpenRun(r.id)} />
            ))}
          </ul>
        </>
      )}
      {hasMore && (
        <button className="exec-more" disabled={loading} onClick={() => void load(runs.length)}>
          {loading ? "Loading…" : "Load more"}
        </button>
      )}
    </>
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

  const { phase, connectorId, since, namespace, namePrefix } = filter;
  // A poll is quiet: no Loading, and a miss keeps the last page until the next one lands.
  const load = useCallback(
    async (offset: number, poll = false) => {
      if (!poll) setLoading(true);
      try {
        const page = await api.listAdoptedRuns({ limit: PAGE, offset, phase, connectorId, since, namespace, namePrefix });
        setRuns((prev) => (offset === 0 ? page : [...prev, ...page]));
        setHasMore(page.length === PAGE);
        setError(null);
      } catch (e) {
        if (!poll) setError(errorText(e));
      } finally {
        if (!poll) setLoading(false);
      }
    },
    [phase, connectorId, since, namespace, namePrefix],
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
    <div className="exec-stats">
      <Stat label="Runs" value={String(runs)} onClick={() => onRuns()} title="Show every run" />
      <Stat
        label="Failed"
        value={String(failures)}
        onClick={() => onRuns("failed")}
        pressed={phase === "failed"}
        title="Show the failed runs"
      />
      <Stat
        label="Running"
        value={String(inFlight)}
        onClick={() => onRuns("running")}
        pressed={phase === "running"}
        title="Show the runs in flight"
      />
      <Stat
        label="Workflows ran"
        value={`${active}/${rows.length}`}
        onClick={onWorkflows}
        title="Show each workflow's health"
      />
    </div>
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
        <span className="wf-name">{workflowLabel(health)}</span>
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
  const last = h.lastRunAt ? ` Last run ${relSince(h.lastRunAt)}.` : "";
  const waiting =
    q > 0
      ? ` ${q} more ${are(q)} queued, not yet sent to a cluster or counted.`
      : "";
  return `${h.total} runs in this window: ${h.succeeded} succeeded, ${h.failed + h.errored} failed, ${h.running} still in flight.${last}${waiting}`;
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
  // Bumped when a run finishes, which is when the header's numbers went stale.
  const [metricsEpoch, setMetricsEpoch] = useState(0);
  // The runs already counted, so a repeated frame or a reconnect asks for nothing.
  const finished = useRef(new Set<string>());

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
    finished.current = new Set();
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

  // Health/trend metrics over the window, and again once a run below has finished.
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
      // The header is a server aggregate, so a finished run only reaches it by asking.
      if (TERMINAL.includes(ev.phase) && !finished.current.has(ev.id)) {
        finished.current.add(ev.id);
        setMetricsEpoch((n) => n + 1);
      }
      setRuns((prev) => {
        const i = prev.findIndex((r) => r.id === ev.id);
        if (i >= 0) {
          const next = [...prev];
          next[i] = {
            ...next[i],
            phase: ev.phase,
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
  const runningCount = metrics
    ? metrics.total - (metrics.succeeded + metrics.failed + metrics.errored)
    : 0;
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
          <ul className="workflow-list exec-list">
            {runs.map((r) => (
              <RunRow key={r.id} run={r} global={false} onOpen={() => onOpenRun(r.id)} />
            ))}
          </ul>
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
    <div className="exec-window">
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
}: {
  label: string;
  value: string;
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
    <button type="button" className="exec-stat exec-stat-link" title={title} aria-pressed={pressed} onClick={onClick}>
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
  useTick(15_000);
  const failed = run.phase === "FAILED" || run.phase === "ERROR";
  return (
    <li>
      <button
        className={`workflow-name exec-row exec-row-${run.phase}${global ? " exec-row-global" : ""}`}
        onClick={onOpen}
      >
        <span className={`phase-tag phase-tag-${run.phase}`} title={phaseTitle(run.phase)}>
          {phaseWord(run.phase)}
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
          {elapsedSpan(run.startedAt, run.finishedAt) ?? ""}
        </span>
        {failed && (run.rootCauseNode || run.rootCauseMessage) && (
          <span className="exec-cause">
            {run.rootCauseNode && <strong>{run.rootCauseNode}: </strong>}
            {run.rootCauseMessage}
          </span>
        )}
      </button>
    </li>
  );
}

// --- formatting helpers -------------------------------------------------

function shortId(id: string): string {
  return id.length > 4 ? id.slice(0, 4) : id;
}

// What a row is called. An adopted run has no workflow, so it goes by the Argo
// object it is: namespace and name, the two things you would kubectl get it by.
function runLabel(run: RunSummary): string {
  if (!run.adopted) return run.workflowName || run.workflowId;
  const name = run.argoName || run.id;
  return run.argoNamespace ? `${run.argoNamespace}/${name}` : name;
}

function sourceLabel(run: RunSummary): string {
  // Empty source means "before we recorded it" on a dispatched run and "not ours to know" on this one.
  if (run.adopted) return run.workflowId ? "Deployed schedule" : "Adopted";
  const src = run.source || "manual";
  if (src === "manual" && run.actorEmail) return run.actorEmail;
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

function relTime(run: RunSummary): string {
  const ref = run.startedAt || run.createdAt;
  if (!ref) return "";
  return relSince(ref);
}

function relSince(iso: string): string {
  const diff = (Date.now() - new Date(iso).getTime()) / 1000;
  if (diff < 60) return `${Math.max(0, Math.round(diff))}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}
