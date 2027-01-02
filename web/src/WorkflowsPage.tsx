"use client";

import { NoWorkflowName } from "./NoWorkflowName";
import { Fragment, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent, type ReactNode } from "react";
import { api, ApiError } from "./api";
import { routePath } from "./route";
import type { AuditEvent, RunSummary } from "./types";
import {
  ConfirmDialog,
  PromptDialog,
  type Confirmation,
  type PromptRequest,
} from "./ConfirmDialog";
import { ShareModal } from "./ShareModal";
import { ASK_TO_DELETE, useCan, VIEW_ONLY_NOTE } from "./useCan";
import { stoppedBy, type Viewer } from "./runWords";
import { ViewOnlyNote } from "./ViewOnlyNote";
import type { WorkflowSummary } from "./types";
import { unreadNotice } from "./unreadNotice";
import { useNarrow } from "./useNarrow";
import { useSiblingTeams, type TeamsState } from "./TeamMenu";

type Props = {
  // Who is looking, so their own edits read "you".
  me: Viewer;
  // The caller's teams, so an empty team with a sibling can say so.
  teams?: TeamsState;
  workflows: WorkflowSummary[];
  // True once a list request has answered. Until then the page has no right to say it is empty.
  loaded: boolean;
  // True when a list read did not arrive, which is not the user having none. After a list has loaded
  // the rows stay and the notice sits above them.
  unread?: boolean;
  // The empty state's way into the Library and the Import dialog.
  onLibrary: () => void;
  onImport: () => void;
  currentId: string;
  // The workflow whose edit history is up, or none for the list.
  history?: string;
  onHistory: (id: string | undefined) => void;
  // Opens the runs that failed in the last day.
  onFailedRuns: () => void;
  // Opens one failed run.
  onRun: (id: string) => void;
  onNew: () => void;
  onLoad: (id: string) => void;
  onRename: (id: string, name: string) => Promise<void>;
  onDuplicate: (id: string) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
  onMove: (id: string, folder: string) => Promise<void>;
  onSetLabels: (id: string, labels: string[]) => Promise<void>;
  // Open the per-workflow Runs view for a saved workflow.
  onExecutions: (id: string, name: string) => void;
};

// The distinct sorted values of a facet across the workflow set, backing the
// left-rail nav (folders, namespaces) and the label filter.
// One place for what Argo kind a stored workflow is, in the words the rest of the app uses.
// An unknown kind names nothing, so its row carries no kind part.
function kindLabel(kind: string | undefined): string | null {
  switch (kind ?? "") {
    case "":
    case "WorkflowTemplate":
      return "Template";
    case "Workflow":
      return "Workflow";
    case "ClusterWorkflowTemplate":
      return "Cluster template";
    case "CronWorkflow":
      return "Cron workflow";
    default:
      return null;
  }
}

function editedAgo(iso: string): string | null {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return null;
  const min = Math.floor((Date.now() - t) / 60_000);
  const n = (v: number, unit: string) => `${v} ${unit}${v === 1 ? "" : "s"} ago`;
  if (min < 1) return "just now";
  if (min < 60) return n(min, "minute");
  if (min < 24 * 60) return n(Math.floor(min / 60), "hour");
  return n(Math.floor(min / (24 * 60)), "day");
}

// What counts as somebody editing a workflow, in the audit trail's words. A run or a read is not an edit.
const EDIT_ACTIONS = new Set(["workflow.create", "workflow.update", "workflow.labels", "workflow.upgrade"]);
const EDIT_WORDS: Record<string, string> = {
  "workflow.create": "Created",
  "workflow.update": "Edited",
  "workflow.labels": "Changed labels",
  "workflow.upgrade": "Upgraded",
};
const isEdit = (e: AuditEvent) => EDIT_ACTIONS.has(e.action) && e.outcome === "success";
const actorOf = (e: AuditEvent) => e.actorEmail || (e.actorTokenName ? `API token "${e.actorTokenName}"` : "System");
// Saves by one person this close together are one sitting, and the autosave writes every few seconds.
const SITTING_MS = 10 * 60_000;

// The trail is newest first. One line per sitting: a run of the same action by the same actor with no
// gap above SITTING_MS between its saves.
function sittings(events: AuditEvent[]): { id: string; at: string; who: string; what: string; saves: number }[] {
  const out: { id: string; at: string; who: string; what: string; saves: number; first: number }[] = [];
  for (const e of events.filter(isEdit)) {
    const t = Date.parse(e.occurredAt);
    const last = out[out.length - 1];
    if (last && last.who === actorOf(e) && last.what === EDIT_WORDS[e.action] && last.first - t <= SITTING_MS) {
      last.saves++;
      last.first = t;
      continue;
    }
    out.push({ id: e.id, at: e.occurredAt, who: actorOf(e), what: EDIT_WORDS[e.action], saves: 1, first: t });
  }
  return out;
}

const fullTime = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" });

// Who last edited each workflow, from the team's audit trail. "off" when the trail is not on or not readable here.
// The trail is the team managers' to read, so an editor or viewer is not sent to ask: "off" without a request.
function useEditors(workflows: WorkflowSummary[], canRead: boolean | null): Map<string, string> | "off" | null {
  const [editors, setEditors] = useState<Map<string, string> | "off" | null>(null);
  useEffect(() => {
    if (canRead === null) return;
    if (!canRead) {
      setEditors("off");
      return;
    }
    let live = true;
    api
      .getAudit({ objectType: "workflow", reads: "hide", limit: 500 })
      .then((events) => {
        if (!live) return;
        const m = new Map<string, string>();
        for (const e of events) if (e.objectId && isEdit(e) && !m.has(e.objectId)) m.set(e.objectId, actorOf(e));
        setEditors(m);
      })
      .catch(() => live && setEditors("off"));
    return () => {
      live = false;
    };
  }, [workflows, canRead]);
  return editors;
}

// The runs that failed in the last day, with the step and message each died on. Nothing when none did.
// A click the app answers itself; a modified one is left to the browser (new tab, new window).
function plainClick(e: ReactMouseEvent) {
  return !(e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey);
}

function FailedLately({ me, onOpen, onRun }: { me: Viewer; onOpen: () => void; onRun: (id: string) => void }) {
  const [runs, setRuns] = useState<RunSummary[]>([]);
  useEffect(() => {
    let live = true;
    const since = new Date(Date.now() - 24 * 3_600_000).toISOString();
    api
      .listRuns({ phase: "failed", since, limit: FAILED_LIMIT })
      .then((r) => live && setRuns(r))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, []);
  if (runs.length === 0) return null;
  return (
    <section className="ws-failed" aria-label="Failed in the last 24h">
      <div className="ws-failed-head">
        <strong>Failed in the last 24h</strong>
        <span className="ws-failed-count">{runs.length >= FAILED_LIMIT ? `${FAILED_LIMIT}+` : runs.length} {runs.length === 1 ? "run" : "runs"}</span>
        <a
          href={routePath({ page: "runs", phase: "failed", range: "24h" })}
          onClick={(e) => {
            if (!plainClick(e)) return;
            e.preventDefault();
            onOpen();
          }}
        >
          See failed runs
        </a>
      </div>
      <ul className="ws-failed-list">
        {runs.slice(0, 3).map((r) => (
          <li key={r.id} title={r.stopped ? stoppedBy(r.stopped, me) : [r.rootCauseNode, r.rootCauseMessage].filter(Boolean).join(": ")}>
            <a
              className="ws-failed-run"
              href={routePath({ page: "run", runId: r.id })}
              onClick={(e) => {
                if (!plainClick(e)) return;
                e.preventDefault();
                onRun(r.id);
              }}
            >
              <span className="ws-failed-wf">{r.workflowName || <NoWorkflowName source={r.source} deletedName={r.deletedWorkflowName} id={r.workflowId} />}</span>
              {r.stopped && <span className="ws-failed-cause">{stoppedBy(r.stopped, me)}</span>}
              {!r.stopped && (r.rootCauseNode || r.rootCauseMessage) && (
                <span className="ws-failed-cause">
                  {r.rootCauseNode && <strong>{r.rootCauseNode}: </strong>}
                  {r.rootCauseMessage}
                </span>
              )}
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}
const FAILED_LIMIT = 50;

// One workflow's edits, newest first: who, and when to the second. It is the audit trail narrowed to the workflow.
function History({ id, name, onBack }: { id: string; name: string; onBack: () => void }) {
  const [events, setEvents] = useState<AuditEvent[] | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let live = true;
    setEvents(null);
    setFailed(null);
    api
      .getAudit({ objectType: "workflow", objectId: id, reads: "hide", limit: 500 })
      .then((e) => live && setEvents(e))
      .catch((e) => {
        if (!live) return;
        const status = e instanceof ApiError ? e.status : 0;
        setFailed(
          status === 404
            ? "The audit log is off on this server, so there is no history."
            : status === 403
              ? "Only an admin or owner can read workflow history."
              : "We couldn't read this workflow's history. Try again.",
        );
      });
    return () => {
      live = false;
    };
  }, [id, attempt]);
  const lines = useMemo(() => sittings(events ?? []), [events]);
  return (
    <div className="ws-history">
      <header className="ws-head">
        <h1 id="ws-title">History of {name || id}</h1>
        <div className="ws-head-actions">
          <button onClick={onBack}>Back to workflows</button>
        </div>
      </header>
      {failed ? (
        <div className="ws-empty">
          <p className="modal-error" data-testid="history-unread">
            {failed}
          </p>
          <button onClick={() => setAttempt((n) => n + 1)}>Try again</button>
        </div>
      ) : events === null ? (
        <p className="ws-empty-hint">Loading the history…</p>
      ) : lines.length === 0 ? (
        <div className="ws-empty">
          <p className="ws-empty-title">No edits recorded for this workflow</p>
        </div>
      ) : (
        <table className="ws-history-table">
          <thead>
            <tr>
              <th scope="col">When</th>
              <th scope="col">Who</th>
              <th scope="col">What</th>
            </tr>
          </thead>
          <tbody>
            {lines.map((l) => (
              <tr key={l.id}>
                <td className="ws-history-when">{fullTime(l.at)}</td>
                <td>{l.who}</td>
                <td>{l.saves > 1 ? `${l.what} (${l.saves} saves)` : l.what}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

// What tells same-named workflows apart: a short id, when it was last edited, how big it is
// and what kind it is. A part the server did not send is left out, never shown empty.
function baseMeta(w: WorkflowSummary): { key: string; node: ReactNode }[] {
  const parts: { key: string; node: ReactNode }[] = [];
  const short = w.id.slice(-6);
  parts.push({
    key: "id",
    node: (
      <span className="ws-item-id" title={w.id} aria-label={`ID ${short}`}>
        #{short}
      </span>
    ),
  });
  if (w.nodeCount !== undefined)
    parts.push({ key: "size", node: <span>{w.nodeCount === 1 ? "1 step" : `${w.nodeCount} steps`}</span> });
  const kind = kindLabel(w.kind);
  if (kind) parts.push({ key: "kind", node: <span>{kind}</span> });
  return parts;
}

function distinct(values: (string | undefined)[]): string[] {
  return [...new Set(values.filter((v): v is string => !!v))].sort((a, b) =>
    a.localeCompare(b),
  );
}

// Count how many workflows carry each value of a facet (folder / namespace),
// so the left-rail nav can show a count beside every entry.
function countBy(
  workflows: WorkflowSummary[],
  pick: (w: WorkflowSummary) => string | undefined,
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const w of workflows) {
    const key = pick(w) ?? "";
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return counts;
}

type Sort = "recent" | "name-asc" | "name-desc";
// Rows drawn at once. A longer list grows by this much on each Show more.
const PAGE_ROWS = 100;

// The Workflows page, the home of the app: a user's saved workflows, a two-pane page with
// a left rail (All workflows / Folders / Namespaces / Labels as filterable nav)
// and a main list of workflows. Each row shows the name plus its folder,
// namespace and label chips; the row body opens the workflow and a per-row
// actions menu carries rename / duplicate / move / manage labels / runs /
// delete. The facets narrow the list client-side over the owner-scoped set the
// parent loaded (the same facets are query params on GET /api/workflows).
// Mutations run through the parent (which refreshes the list), so this component
// just drives the actions and surfaces busy/error state.
//
// Said instead of the first-run empty state, which would tell the user they have
// built nothing on the strength of a request that never came back.
const UNREAD_NOTICE = unreadNotice(
  "your workflows",
  "an account without any",
  "Reload to try again.",
);

export function WorkflowsPage({
  me,
  workflows,
  loaded,
  unread,
  onLibrary,
  onImport,
  currentId,
  history,
  onHistory,
  onFailedRuns,
  onRun,
  onNew,
  onLoad,
  onRename,
  onDuplicate,
  onDelete,
  onMove,
  onSetLabels,
  onExecutions,
  teams,
}: Props) {
  const { can, status: canStatus } = useCan();
  // Unknown while the capability read is out; a failed read asks anyway, and the server decides.
  const editors = useEditors(workflows, canStatus === "loading" ? null : canStatus === "failed" || can.manage);
  const sibling = useSiblingTeams(teams);
  // The editor is a notice on a phone, so the ways into it would end where nothing can be built.
  const narrow = useNarrow();
  const [shown, setShown] = useState(PAGE_ROWS);
  // On a phone the facets fold behind a Filters button.
  const [railOpen, setRailOpen] = useState(false);
  // Back from History lands on the row it was opened from.
  const cameFrom = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (history !== undefined) {
      cameFrom.current = history;
      return;
    }
    const id = cameFrom.current;
    cameFrom.current = undefined;
    if (id) document.querySelector<HTMLElement>(`[data-actions-for="${CSS.escape(id)}"]`)?.focus();
  }, [history]);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [editing, setEditing] = useState<{ id: string; name: string } | null>(null);
  const [menuFor, setMenuFor] = useState<string | null>(null);
  // The workflow whose share dialog is open, if any.
  const [sharing, setSharing] = useState<{ id: string; name: string } | null>(null);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  const [prompting, setPrompting] = useState<PromptRequest | null>(null);

  // Filter + sort state. folder is null for "All", "" for the no-folder bucket,
  // or an exact folder name. namespace is an exact match ("" = any). activeLabels
  // AND-narrows; search is a case-insensitive name substring.
  const [search, setSearch] = useState("");
  const [folder, setFolder] = useState<string | null>(null);
  const [namespace, setNamespace] = useState("");
  const [activeLabels, setActiveLabels] = useState<string[]>([]);
  const [sort, setSort] = useState<Sort>("recent");

  const folders = useMemo(() => distinct(workflows.map((w) => w.folder)), [workflows]);
  const namespaces = useMemo(() => distinct(workflows.map((w) => w.namespace)), [workflows]);
  const allLabels = useMemo(
    () => distinct(workflows.flatMap((w) => w.labels ?? [])),
    [workflows],
  );
  const folderCounts = useMemo(() => countBy(workflows, (w) => w.folder), [workflows]);
  const nsCounts = useMemo(() => countBy(workflows, (w) => w.namespace), [workflows]);
  const labelCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const w of workflows)
      for (const l of w.labels ?? []) counts.set(l, (counts.get(l) ?? 0) + 1);
    return counts;
  }, [workflows]);
  const unfolderedCount = folderCounts.get("") ?? 0;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    const rows = workflows.filter((w) => {
      if (folder !== null && (w.folder ?? "") !== folder) return false;
      if (namespace && w.namespace !== namespace) return false;
      if (activeLabels.length && !activeLabels.every((l) => (w.labels ?? []).includes(l)))
        return false;
      if (
        q &&
        !(w.name || w.id).toLowerCase().includes(q) &&
        !w.id.toLowerCase().includes(q.replace(/^#/, "")) &&
        !(w.folder ?? "").toLowerCase().includes(q) &&
        !(w.labels ?? []).some((l) => l.toLowerCase().includes(q))
      )
        return false;
      return true;
    });
    const dir = sort === "name-desc" ? -1 : 1;
    // Newest edit first, those with no edit time last. Same name: newest edit first. Then by id so the order never wobbles.
    const at = (w: WorkflowSummary) => (w.updatedAt ? Date.parse(w.updatedAt) || 0 : 0);
    const byName = (a: WorkflowSummary, b: WorkflowSummary) => (a.name || a.id).localeCompare(b.name || b.id);
    return rows.sort((a, b) =>
      sort === "recent"
        ? at(b) - at(a) || byName(a, b) || a.id.localeCompare(b.id)
        : dir * byName(a, b) || at(b) - at(a) || a.id.localeCompare(b.id),
    );
  }, [workflows, search, folder, namespace, activeLabels, sort]);

  function toggleLabel(label: string) {
    setActiveLabels((prev) =>
      prev.includes(label) ? prev.filter((l) => l !== label) : [...prev, label],
    );
  }

  // A new filter or search starts the list from its top again.
  useEffect(() => setShown(PAGE_ROWS), [search, folder, namespace, activeLabels, sort]);

  function clearFilters() {
    setSearch("");
    setFolder(null);
    setNamespace("");
    setActiveLabels([]);
  }

  const hasFilters =
    !!search || folder !== null || !!namespace || activeLabels.length > 0;

  async function run(id: string, fn: () => Promise<void>) {
    setBusy(id);
    setError(null);
    setMenuFor(null);
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  function open(id: string) {
    onLoad(id);
  }

  function newWorkflow() {
    onNew();
  }

  const railItem = (
    key: string,
    label: string,
    count: number,
    active: boolean,
    onClick: () => void,
  ) => (
    <button
      key={key}
      className={active ? "ws-nav-item active" : "ws-nav-item"}
      onClick={onClick}
      aria-current={active ? "true" : undefined}
    >
      <span className="ws-nav-label">{label}</span>
      <span className="ws-nav-count">{count}</span>
    </button>
  );

  return (
    <>
    <div className="ws-page">
      <div className="ws-panel">
      {history !== undefined ? (
        <History
          id={history}
          name={workflows.find((w) => w.id === history)?.name ?? ""}
          onBack={() => onHistory(undefined)}
        />
      ) : (
        <>
        <header className="ws-head">
          <h1 id="ws-title">Workflows</h1>
          <div className="ws-head-actions">
            {!narrow && (
              <button
                className="primary"
                onClick={can.create ? newWorkflow : undefined}
                aria-disabled={can.create ? undefined : true}
                title={can.create ? undefined : VIEW_ONLY_NOTE}
              >
                New workflow
              </button>
            )}
          </div>
        </header>
        <ViewOnlyNote />

        <FailedLately me={me} onOpen={onFailedRuns} onRun={onRun} />

        {!loaded && unread ? (
          <div className="ws-empty">
            <p className="modal-error" data-testid="workflows-unread">
              {UNREAD_NOTICE}
            </p>
          </div>
        ) : !loaded ? (
          <div className="ws-empty">
            <p className="ws-empty-hint" role="status">
              Loading workflows…
            </p>
          </div>
        ) : workflows.length === 0 ? (
          <>
            {unread && (
              <p className="modal-error" data-testid="workflows-unread">
                {UNREAD_NOTICE}
              </p>
            )}
            <div className="ws-empty ws-empty-first">
              <h2 className="ws-empty-title">Build your first workflow</h2>
              {narrow ? (
                <p className="ws-empty-hint">Building needs a bigger screen. You can import YAML here.</p>
              ) : (
                <p className="ws-empty-hint">
                  Draw it as a graph and dagweave writes the Argo YAML. Building needs no cluster. Running does.
                </p>
              )}
              {sibling && (
                <div className="ws-empty-team">
                  <p className="ws-empty-hint">
                    {sibling.current.yours ? "This is your personal team. " : `This is ${sibling.current.name}. `}
                    You are also in {sibling.others[0].name}
                    {sibling.others.length > 1 ? ` and ${sibling.others.length - 1} more in the team menu` : ""}.
                  </p>
                  <button onClick={sibling.pick} disabled={sibling.busy}>
                    Switch to {sibling.others[0].name}
                  </button>
                  {sibling.error && <p className="modal-error">{sibling.error}</p>}
                </div>
              )}
              <div className="ws-empty-actions">
                {!narrow && <button onClick={onLibrary}>Start from an example</button>}
                {!narrow && <button onClick={newWorkflow}>Start from scratch</button>}
                <button onClick={onImport}>Import YAML</button>
              </div>
            </div>
          </>
        ) : (
          <>
          {unread && (
            <p className="modal-error" data-testid="workflows-unread">
              {UNREAD_NOTICE}
            </p>
          )}
          <div className="ws-body">
            <aside className={railOpen ? "ws-rail open" : "ws-rail"} id="ws-rail">
              <nav className="ws-nav-group">
                {railItem("all", "All workflows", workflows.length, folder === null, () =>
                  setFolder(null),
                )}
              </nav>

              {(folders.length > 0 || unfolderedCount > 0) && (
                <nav className="ws-nav-group">
                  <div className="ws-nav-title">Folders</div>
                  {folders.map((f) =>
                    railItem(`folder:${f}`, f, folderCounts.get(f) ?? 0, folder === f, () =>
                      setFolder(f),
                    ),
                  )}
                  {unfolderedCount > 0 &&
                    railItem("nofolder", "No folder", unfolderedCount, folder === "", () =>
                      setFolder(""),
                    )}
                </nav>
              )}

              {namespaces.length > 0 && (
                <nav className="ws-nav-group">
                  <div className="ws-nav-title">Namespaces</div>
                  {railItem("allns", "All namespaces", workflows.length, namespace === "", () =>
                    setNamespace(""),
                  )}
                  {namespaces.map((n) =>
                    railItem(`ns:${n}`, n, nsCounts.get(n) ?? 0, namespace === n, () =>
                      setNamespace(n),
                    ),
                  )}
                </nav>
              )}

              {allLabels.length > 0 && (
                <div className="ws-nav-group">
                  <div className="ws-nav-title">Labels</div>
                  <div className="ws-rail-labels">
                    {allLabels.map((l) => (
                      <button
                        key={l}
                        className={
                          activeLabels.includes(l)
                            ? "ws-rail-label active"
                            : "ws-rail-label"
                        }
                        onClick={() => toggleLabel(l)}
                      >
                        {l}
                        <span className="ws-rail-label-count">
                          {labelCounts.get(l) ?? 0}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </aside>

            <main className="ws-main">
              <div className="ws-toolbar">
                <button
                  className="ws-filters-btn"
                  aria-expanded={railOpen}
                  aria-controls="ws-rail"
                  onClick={() => setRailOpen((o) => !o)}
                >
                  Filters
                </button>
                <input
                  className="workflow-search ws-search"
                  type="search"
                  placeholder="Search by name, label or folder"
                  aria-label="Search workflows"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
                <label className="ws-sort">
                  <span>Sort</span>
                  <select value={sort} onChange={(e) => setSort(e.target.value as Sort)}>
                    <option value="recent">Recently edited</option>
                    <option value="name-asc">Name A to Z</option>
                    <option value="name-desc">Name Z to A</option>
                  </select>
                </label>
                <span className="ws-count">
                  {filtered.length}
                  {hasFilters ? ` of ${workflows.length}` : ""}{" "}
                  {filtered.length === 1 ? "workflow" : "workflows"}
                </span>
              </div>

              {filtered.length === 0 ? (
                <div className="ws-empty">
                  <p className="ws-empty-title">No workflows match the current filters</p>
                  <button onClick={clearFilters}>Clear filters</button>
                </div>
              ) : (
                <>
                <div className="ws-cols" aria-hidden="true">
                  <span className="ws-col-name">Name</span>
                  {editors !== "off" && <span className="ws-col-by">Edited by</span>}
                  <span className="ws-col-at">Edited</span>
                </div>
                <ul className="ws-list">
                  {filtered.slice(0, shown).map((w, i, rows) => {
                    // Anchor the actions menu upward for the last rows so a long
                    // menu is not clipped by the scrolling list's bottom edge.
                    const menuUp = rows.length > 4 && i >= rows.length - 3;
                    // A row's own grants can lift it above the team role, so the server's row answer wins.
                    const canWrite = w.can?.write ?? can.write;
                    const canDelete = w.can?.delete ?? can.delete;
                    return (
                    <li
                      key={w.id}
                      className={
                        w.id === currentId ? "ws-item current" : "ws-item"
                      }
                    >
                      {editing?.id === w.id ? (
                        <form
                          className="workflow-rename"
                          onSubmit={(e) => {
                            e.preventDefault();
                            const name = editing.name.trim();
                            setEditing(null);
                            if (name && name !== w.name)
                              void run(w.id, () => onRename(w.id, name));
                          }}
                        >
                          <input
                            autoFocus
                            value={editing.name}
                            onChange={(e) =>
                              setEditing({ id: w.id, name: e.target.value })
                            }
                          />
                          <button type="submit">Save</button>
                          <button type="button" onClick={() => setEditing(null)}>
                            Cancel
                          </button>
                        </form>
                      ) : (
                        <>
                          <a
                            className="ws-item-open"
                            href={routePath({ page: "workflow", workflowId: w.id })}
                            aria-disabled={busy !== null ? true : undefined}
                            onClick={(e) => {
                              if (!plainClick(e)) return;
                              e.preventDefault();
                              if (busy === null) open(w.id);
                            }}
                            title="Open this workflow"
                          >
                            <span className="ws-item-name">{w.name || w.id}</span>
                            <span className="ws-item-meta">
                              {baseMeta(w).map((p, i) => (
                                <Fragment key={p.key}>
                                  {i > 0 && <span aria-hidden="true">·</span>}
                                  {p.node}
                                </Fragment>
                              ))}
                              {w.folder && (
                                <span className="ws-item-tag">{w.folder}</span>
                              )}
                              {w.namespace && (
                                <span className="ws-item-ns">ns: {w.namespace}</span>
                              )}
                              {w.git && (
                                <span
                                  className="ws-item-git"
                                  data-testid="ws-item-git"
                                  role="img"
                                  aria-label={`From Git: ${w.git.repo} · ${w.git.path}`}
                                  title={`From Git: ${w.git.repo} · ${w.git.path} on ${w.git.ref}`}
                                >
                                  <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
                                    <circle cx="4" cy="3" r="1.6" fill="none" stroke="currentColor" strokeWidth="1.4" />
                                    <circle cx="4" cy="13" r="1.6" fill="none" stroke="currentColor" strokeWidth="1.4" />
                                    <circle cx="12" cy="5" r="1.6" fill="none" stroke="currentColor" strokeWidth="1.4" />
                                    <path d="M4 4.6v6.8M12 6.6c0 3-8 2-8 4.8" fill="none" stroke="currentColor" strokeWidth="1.4" />
                                  </svg>
                                  Git
                                </span>
                              )}
                              {w.id === currentId && (
                                <span className="ws-item-open-now">Open now</span>
                              )}
                            </span>
                          </a>

                          {(w.labels ?? []).length > 0 && (
                            <div className="ws-item-labels">
                              {(w.labels ?? []).map((l) => (
                                <span
                                  key={l}
                                  className={activeLabels.includes(l) ? "ws-label active" : "ws-label"}
                                >
                                  {/* A filter, the way the same chip in the rail is; removing is the x. */}
                                  <button
                                    className="ws-label-name"
                                    title={`Show only workflows labelled ${l}`}
                                    aria-pressed={activeLabels.includes(l)}
                                    onClick={() => toggleLabel(l)}
                                  >
                                    {l}
                                  </button>
                                  <button
                                    className="ws-label-x"
                                    aria-label={`Remove label ${l}`}
                                    title={`Remove label ${l}`}
                                    disabled={busy !== null}
                                    onClick={() =>
                                      void run(w.id, () =>
                                        onSetLabels(
                                          w.id,
                                          (w.labels ?? []).filter((x) => x !== l),
                                        ),
                                      )
                                    }
                                  >
                                    ✕
                                  </button>
                                </span>
                              ))}
                            </div>
                          )}

                          {editors !== "off" && (
                            <span className="ws-cell ws-item-by" title={editors?.get(w.id)}>
                              <span className="sr-only">Edited by </span>
                              {editors === null
                                ? ""
                                : me.status === "authed" && editors.get(w.id)?.toLowerCase() === me.email.toLowerCase()
                                  ? "you"
                                  : editors.get(w.id) || "Not recorded"}
                            </span>
                          )}
                          <span
                            className="ws-cell ws-item-at"
                            title={w.updatedAt ? fullTime(w.updatedAt) : undefined}
                          >
                            <span className="sr-only">Edited </span>
                            {(w.updatedAt && editedAgo(w.updatedAt)) || "Not recorded"}
                          </span>

                          <div className="ws-item-actions">
                            <button
                              className="ws-kebab"
                              aria-label={`Actions for ${w.name || w.id}`}
                              data-actions-for={w.id}
                              aria-haspopup="menu"
                              aria-expanded={menuFor === w.id}
                              disabled={busy !== null}
                              onClick={() =>
                                setMenuFor((cur) => (cur === w.id ? null : w.id))
                              }
                            >
                              ⋯
                            </button>
                            {menuFor === w.id && (
                              <>
                                <div
                                  className="ws-menu-scrim"
                                  onClick={() => setMenuFor(null)}
                                />
                                <div
                                  className={menuUp ? "ws-menu ws-menu-up" : "ws-menu"}
                                  role="menu"
                                >
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      open(w.id);
                                    }}
                                  >
                                    Open
                                  </button>
                                  {!canWrite ? null : w.git ? (
                                    <button
                                      role="menuitem"
                                      title="Git owns this workflow's name. Change it on the canvas and push it."
                                      onClick={() => {
                                        setMenuFor(null);
                                        open(w.id);
                                      }}
                                    >
                                      Open to rename (goes to Git)
                                    </button>
                                  ) : (
                                    <button
                                      role="menuitem"
                                      onClick={() => {
                                        setMenuFor(null);
                                        setEditing({ id: w.id, name: w.name });
                                      }}
                                    >
                                      Rename
                                    </button>
                                  )}
                                  {canWrite && (
                                  <button
                                    role="menuitem"
                                    onClick={() =>
                                      void run(w.id, () => onDuplicate(w.id))
                                    }
                                  >
                                    Duplicate
                                  </button>
                                  )}
                                  {(canStatus !== "ready" || can.manage) && (
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      onHistory(w.id);
                                    }}
                                  >
                                    History
                                  </button>
                                  )}
                                  {canWrite && (
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      setPrompting({
                                        title: `Move ${w.name || w.id}`,
                                        body: "Leave it blank to take the workflow out of its folder.",
                                        label: "Folder",
                                        initial: w.folder ?? "",
                                        placeholder: "No folder",
                                        action: "Move",
                                        allowEmpty: true,
                                        run: async (folder) => {
                                          if (folder === (w.folder ?? "")) return;
                                          await run(w.id, () => onMove(w.id, folder));
                                        },
                                      });
                                    }}
                                  >
                                    Move to folder
                                  </button>
                                  )}
                                  {canWrite && (
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      setPrompting({
                                        title: `Label ${w.name || w.id}`,
                                        body: "The workflow keeps the labels it already has.",
                                        label: "Label",
                                        action: "Add",
                                        run: async (label) => {
                                          if ((w.labels ?? []).includes(label)) return;
                                          await run(w.id, () =>
                                            onSetLabels(w.id, [...(w.labels ?? []), label]),
                                          );
                                        },
                                      });
                                    }}
                                  >
                                    Add label
                                  </button>
                                  )}
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      onExecutions(w.id, w.name || w.id);
                                    }}
                                  >
                                    Runs
                                  </button>
                                  {canWrite && (
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      setSharing({ id: w.id, name: w.name || w.id });
                                    }}
                                  >
                                    Share
                                  </button>
                                  )}
                                  {(canDelete || canWrite) && <div className="ws-menu-sep" />}
                                  {(canDelete || canWrite) && (
                                  <button
                                    role="menuitem"
                                    className="danger"
                                    aria-disabled={canDelete ? undefined : true}
                                    aria-describedby={canDelete ? undefined : `delete-why-${w.id}`}
                                    onClick={() => {
                                      if (!canDelete) return;
                                      setMenuFor(null);
                                      setConfirming({
                                        title: `Delete ${w.name || w.id}?`,
                                        body: `${w.folder ? `Filed under ${w.folder}. ` : ""}You can't undo this.`,
                                        action: "Delete",
                                        run: () => run(w.id, () => onDelete(w.id)),
                                      });
                                    }}
                                  >
                                    Delete
                                  </button>
                                  )}
                                  {!canDelete && canWrite && (
                                    <p className="menu-why" id={`delete-why-${w.id}`}>
                                      {ASK_TO_DELETE}
                                    </p>
                                  )}
                                </div>
                              </>
                            )}
                          </div>
                        </>
                      )}
                    </li>
                    );
                  })}
                </ul>
                {filtered.length > shown && (
                  <button className="ws-more" onClick={() => setShown((n) => n + PAGE_ROWS)}>
                    Show more ({filtered.length - shown} left)
                  </button>
                )}
                </>
              )}
            </main>
          </div>
          </>
        )}

        {error && <p className="modal-error ws-error">{error}</p>}
        </>
      )}
      </div>
    </div>

      {sharing && (
        <ShareModal
          objType="workflow"
          id={sharing.id}
          name={sharing.name}
          onClose={() => setSharing(null)}
        />
      )}

      {prompting && (
        <PromptDialog request={prompting} onClose={() => setPrompting(null)} />
      )}
      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}
    </>
  );
}
