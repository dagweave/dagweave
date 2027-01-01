"use client";

import { useEffect, useState } from "react";
import { api, GateError } from "./api";
import { useDialog } from "./useDialog";
import type { TemplateEntry, WorkflowSummary } from "./types";

// The workspace view of a user's WorkflowTemplates: each base name, its
// versions, the workflows that use it, and a button to move those workflows to
// the newest published version.
export function WorkspaceModal({
  onClose,
  onOpen,
  onOpenWorkflow,
  workflows,
}: {
  onClose: () => void;
  // Look inside one version, read only.
  onOpen: (name: string) => void;
  onOpenWorkflow: (id: string) => void;
  workflows: WorkflowSummary[];
}) {
  const dialog = useDialog(onClose);
  const [entries, setEntries] = useState<TemplateEntry[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [teamNames, setTeamNames] = useState<Record<string, string>>({});

  useEffect(() => {
    api
      .templates()
      .then(setEntries)
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
    // Team names, so a shared row can say whose it is.
    api
      .listTeams()
      .then(({ teams }) => setTeamNames(Object.fromEntries(teams.map((t) => [t.id, t.name]))))
      .catch(() => {});
  }, []);

  const workflowName = (id: string) => workflows.find((w) => w.id === id)?.name || id;

  async function upgradeUsers(entry: TemplateEntry) {
    setBusy(entry.base);
    setError(null);
    setNote(null);
    let fromGit = 0;
    try {
      for (const id of entry.behind ?? entry.usedBy) {
        try {
          await api.upgradeWorkflow(id, entry.base);
        } catch (e) {
          // Git owns a linked workflow: skip it and keep going.
          if (!(e instanceof GateError && e.code === "git_linked")) throw e;
          fromGit++;
        }
      }
      setEntries(await api.templates());
      if (fromGit > 0) {
        setNote(
          `${fromGit === 1 ? "One workflow comes" : `${fromGit} workflows come`} from Git, so ${fromGit === 1 ? "it wasn't" : "they weren't"} changed here. Open ${fromGit === 1 ? "it" : "each one"} and push the new version to Git.`,
        );
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  // Publish/unpublish the latest version of a template.
  // Published makes a version referenceable in the "My Templates" picker;
  // unpublishing removes it from the picker.
  async function togglePublished(name: string, published: boolean, base: string) {
    setBusy(base);
    setError(null);
    try {
      await api.setPublished(name, published);
      setEntries(await api.templates());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal workspace" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label="WorkflowTemplates" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>WorkflowTemplates</h2>
          <button onClick={onClose}>Close</button>
        </div>
        {error && <p className="yaml-error">{error}</p>}
        {note && <p className="modal-hint">{note}</p>}
        {entries === null && !error && <p className="empty">Loading…</p>}
        {entries !== null && entries.length === 0 && (
          <p className="empty">
            No WorkflowTemplates yet. Use Publish as WorkflowTemplate in the Workflow actions menu to
            make one.
          </p>
        )}
        {entries !== null && entries.length > 0 && (
          <ul className="workspace-list">
            {entries.map((e) => {
              const latestVersion = e.versions[e.versions.length - 1];
              const latest = latestVersion?.version;
              // Update goes to the newest published version, which may not be the newest.
              const target = [...e.versions].reverse().find((v) => v.published)?.version;
              const published = !!latestVersion?.published;
              const nUsed = e.usedBy.length;
              const nBehind = (e.behind ?? e.usedBy).length;
              const key = `${e.owner ?? ""} ${e.base}`;
              const open = expanded === key;
              return (
                <li key={key} className="workspace-row">
                  <span className="workspace-name">
                    {e.base}
                    {published && (
                      <span className="workspace-vetted" title="Latest version is published">
                        ✓ published
                      </span>
                    )}
                    {e.shared && (
                      <span className="workspace-shared">
                        Shared by {(e.owner && teamNames[e.owner]) || "another team"}
                      </span>
                    )}
                  </span>
                  <button
                    className="workspace-meta linklike"
                    aria-expanded={open}
                    onClick={() => setExpanded(open ? null : key)}
                  >
                    {e.versions.length} version{e.versions.length === 1 ? "" : "s"}
                    , latest v{latest}
                    {!e.shared && ` · used by ${nUsed} workflow${nUsed === 1 ? "" : "s"}`}
                  </button>
                  {latestVersion && (
                    <button
                      title={`See the steps in v${latest}`}
                      onClick={() => onOpen(latestVersion.name)}
                    >
                      Open
                    </button>
                  )}
                  {/* Only the owning team can publish its template; the server refuses everyone else. */}
                  {latestVersion && !e.shared && (
                    <button
                      disabled={busy === e.base}
                      onClick={() => togglePublished(latestVersion.name, !published, e.base)}
                    >
                      {busy === e.base ? "…" : published ? "Unpublish latest" : "Publish latest"}
                    </button>
                  )}
                  {nBehind > 0 && target !== undefined && (
                    <button
                      disabled={busy === e.base}
                      onClick={() => upgradeUsers(e)}
                    >
                      {busy === e.base
                        ? "Upgrading…"
                        : `Update ${nBehind} workflow${nBehind === 1 ? "" : "s"} to v${target}`}
                    </button>
                  )}
                  {open && (
                    <div className="workspace-detail">
                      {!e.shared && (
                        <div>
                          <h4>Used by</h4>
                          {nUsed === 0 ? (
                            <p className="modal-hint">No saved workflow uses this yet.</p>
                          ) : (
                            <ul>
                              {e.usedBy.map((id) => (
                                <li key={id}>
                                  <button className="linklike" onClick={() => onOpenWorkflow(id)}>
                                    {workflowName(id)}
                                  </button>
                                </li>
                              ))}
                            </ul>
                          )}
                        </div>
                      )}
                      <div>
                        <h4>Versions</h4>
                        <ul>
                          {[...e.versions].reverse().map((v) => (
                            <li key={v.name}>
                              <span className="workspace-version">
                                v{v.version}
                                {v.published ? " · published" : v.vetted ? "" : " · not published"}
                              </span>
                              <button onClick={() => onOpen(v.name)} title={`See the steps in v${v.version}`}>
                                Open
                              </button>
                            </li>
                          ))}
                        </ul>
                      </div>
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </div>
  );
}
