"use client";

import { Fragment, useMemo, useState, type ReactNode } from "react";
import {
  ConfirmDialog,
  PromptDialog,
  type Confirmation,
  type PromptRequest,
} from "./ConfirmDialog";
import { ShareModal } from "./ShareModal";
import { useDialog } from "./useDialog";
import type { WorkflowSummary } from "./types";
import { unreadNotice } from "./unreadNotice";

type Props = {
  workflows: WorkflowSummary[];
  // True when the list never arrived, which is not the user having none.
  unread?: boolean;
  currentId: string;
  onClose: () => void;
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
  const n = (v: number, unit: string) => `edited ${v} ${unit}${v === 1 ? "" : "s"} ago`;
  if (min < 1) return "edited just now";
  if (min < 60) return n(min, "minute");
  if (min < 24 * 60) return n(Math.floor(min / 60), "hour");
  return n(Math.floor(min / (24 * 60)), "day");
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
  const edited = w.updatedAt ? editedAgo(w.updatedAt) : null;
  if (edited)
    parts.push({ key: "edited", node: <span title={new Date(w.updatedAt!).toLocaleString()}>{edited}</span> });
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

type Sort = "name-asc" | "name-desc";

// The workspace browser for a user's saved workflows: a wide two-pane panel with
// a left rail (All workflows / Folders / Namespaces / Labels as filterable nav)
// and a main list of workflows. Each row shows the name plus its folder,
// namespace and label chips; the row body opens the workflow and a per-row
// actions menu carries rename / duplicate / move / manage labels / runs /
// delete. The facets narrow the list client-side over the owner-scoped set the
// parent loaded (the same facets are query params on GET /api/workflows).
// Mutations run through the parent (which refreshes the list), so this component
// just drives the actions and surfaces busy/error state.
//
// Follow-up: WorkflowSummary carries no last-modified timestamp, so sort is by
// name only. Add a "recently updated" sort once the API returns one.
// Said instead of the first-run empty state, which would tell the user they have
// built nothing on the strength of a request that never came back.
const UNREAD_NOTICE = unreadNotice(
  "your workflows",
  "an account without any",
  "Reload to try again.",
);

export function WorkflowsModal({
  workflows,
  unread,
  currentId,
  onClose,
  onNew,
  onLoad,
  onRename,
  onDuplicate,
  onDelete,
  onMove,
  onSetLabels,
  onExecutions,
}: Props) {
  const dialog = useDialog(onClose);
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
  const [sort, setSort] = useState<Sort>("name-asc");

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
      if (q && !(w.name || w.id).toLowerCase().includes(q) && !w.id.toLowerCase().includes(q.replace(/^#/, "")))
        return false;
      return true;
    });
    const dir = sort === "name-desc" ? -1 : 1;
    // Same name: newest edit first, those with no edit time last, then by id so the order never wobbles.
    const at = (w: WorkflowSummary) => (w.updatedAt ? Date.parse(w.updatedAt) || 0 : 0);
    return rows.sort(
      (a, b) =>
        dir * (a.name || a.id).localeCompare(b.name || b.id) || at(b) - at(a) || a.id.localeCompare(b.id),
    );
  }, [workflows, search, folder, namespace, activeLabels, sort]);

  function toggleLabel(label: string) {
    setActiveLabels((prev) =>
      prev.includes(label) ? prev.filter((l) => l !== label) : [...prev, label],
    );
  }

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
    onClose();
  }

  function newWorkflow() {
    onClose();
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
    <div className="ws-overlay" {...dialog.backdrop}>
      <div
        className="ws-panel"
        ref={dialog.panel}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby="ws-title"
      >
        <header className="ws-head">
          <h2 id="ws-title">Workflows</h2>
          <div className="ws-head-actions">
            <button className="primary" onClick={newWorkflow}>
              New workflow
            </button>
            <button onClick={onClose}>Close</button>
          </div>
        </header>

        {workflows.length === 0 && unread ? (
          <div className="ws-empty">
            <p className="modal-error" data-testid="workflows-unread">
              {UNREAD_NOTICE}
            </p>
          </div>
        ) : workflows.length === 0 ? (
          <div className="ws-empty ws-empty-first">
            <p className="ws-empty-title">No workflows yet</p>
            <p className="ws-empty-hint">
              Create one to start building, then save it to see it here.
            </p>
            <button className="primary" onClick={newWorkflow}>
              New workflow
            </button>
          </div>
        ) : (
          <div className="ws-body">
            <aside className="ws-rail">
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
                <input
                  className="workflow-search ws-search"
                  type="search"
                  placeholder="Search workflows by name…"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
                <label className="ws-sort">
                  <span>Sort</span>
                  <select value={sort} onChange={(e) => setSort(e.target.value as Sort)}>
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
                <ul className="ws-list">
                  {filtered.map((w, i) => {
                    // Anchor the actions menu upward for the last rows so a long
                    // menu is not clipped by the scrolling list's bottom edge.
                    const menuUp = filtered.length > 4 && i >= filtered.length - 3;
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
                          <button
                            className="ws-item-open"
                            onClick={() => open(w.id)}
                            disabled={busy !== null}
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
                          </button>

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

                          <div className="ws-item-actions">
                            <button
                              className="ws-kebab"
                              aria-label="Actions"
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
                                  {w.git ? (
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
                                  <button
                                    role="menuitem"
                                    onClick={() =>
                                      void run(w.id, () => onDuplicate(w.id))
                                    }
                                  >
                                    Duplicate
                                  </button>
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
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      onExecutions(w.id, w.name || w.id);
                                    }}
                                  >
                                    Runs
                                  </button>
                                  <button
                                    role="menuitem"
                                    onClick={() => {
                                      setMenuFor(null);
                                      setSharing({ id: w.id, name: w.name || w.id });
                                    }}
                                  >
                                    Share
                                  </button>
                                  <div className="ws-menu-sep" />
                                  <button
                                    role="menuitem"
                                    className="danger"
                                    onClick={() => {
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
              )}
            </main>
          </div>
        )}

        {error && <p className="modal-error ws-error">{error}</p>}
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
