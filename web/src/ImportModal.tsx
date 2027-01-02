"use client";

import { useDialog } from "./useDialog";
import { useEffect, useRef, useState } from "react";
import { useCan } from "./useCan";
import { api, ApiError } from "./api";
import type { BulkImportResponse } from "./api";
import {
  repoLoadFailedNotice,
  unreachableAccountNotice,
} from "./gitAccountNotice";
import { GitConnectPrompt } from "./GitConnectPrompt";
import type {
  ClusterImportRequest,
  ClusterResource,
  GitImportRequest,
  GitRepo,
  GitStatus,
  ImportFidelity,
} from "./types";

type Props = {
  onClose: () => void;
  // Single-canvas import: reconstruct one manifest onto the canvas.
  onImport: (yaml: string) => Promise<void>;
  // Bulk import: create one saved workflow per manifest, returning the summary.
  onBulkImport: (yaml: string) => Promise<BulkImportResponse>;
  // Import from a GitHub repo the dagweave App can reach, returning the summary.
  onGithubImport: (req: GitImportRequest) => Promise<BulkImportResponse>;
  // Link instead of copy: each file stays in step with Git and is read-only here.
  onGithubLink: (req: { repo: string; ref: string; path: string }) => Promise<BulkImportResponse>;
  // Import selected Argo definitions from a cluster a connector serves.
  onClusterImport: (req: ClusterImportRequest) => Promise<BulkImportResponse>;
  // The canvas holds work no saved workflow has, so opening an import there would lose it.
  canvasUnsaved?: boolean;
  initialMode?: Mode;
  initialRepo?: string;
  // Open a workflow the import just made.
  onOpen: (id: string) => void;
};

type Mode = "canvas" | "bulk" | "github" | "cluster";

// One importable target: a connector's served Argo instance in a namespace,
// flattened from the connectors list. Its key uniquely addresses one namespace.
type ClusterTarget = {
  connectorId: string;
  connectorName: string;
  argoInstanceId: string;
  namespace: string;
};

function targetKey(t: ClusterTarget): string {
  return `${t.connectorId}|${t.argoInstanceId}|${t.namespace}`;
}

// Paste (or fetch) Argo manifests to import. Three modes:
//   canvas: a single WorkflowTemplate reconstructed onto the live canvas.
//   bulk: several `---`-separated manifests and/or dropped .yaml files, each
//         created as its own saved workflow; the per-item results render below.
//   github: pull every Argo manifest from a repo the dagweave GitHub App can
//           reach, each created as its own saved workflow. Only offered when the
//           App reaches at least one repo (else the tab is hidden).
export function ImportModal({
  onClose,
  onImport,
  onBulkImport,
  onGithubImport,
  onGithubLink,
  onClusterImport,
  canvasUnsaved = false,
  initialMode = "canvas",
  initialRepo,
  onOpen,
}: Props) {
  const dialog = useDialog(onClose);
  const [mode, setMode] = useState<Mode>(initialMode);
  const [yaml, setYaml] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [results, setResults] = useState<BulkImportResponse | null>(null);
  const [replaceAsked, setReplaceAsked] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  // An error or a replace question is about the input as it was, so changing any of it takes both away.
  const [errorDetail, setErrorDetail] = useState<string | null>(null);
  function edited() {
    setError(null);
    setErrorDetail(null);
    setReplaceAsked(false);
  }

  // Repos the dagweave GitHub App can reach. null while loading; an empty list
  // (App unconfigured or reaches none) hides the "From GitHub" tab entirely.
  const [repos, setRepos] = useState<GitRepo[] | null>(null);
  const [missing, setMissing] = useState<string | null>(null);
  const [repo, setRepo] = useState("");
  const [branch, setBranch] = useState("");
  const [path, setPath] = useState("");
  // On by default: WorkflowTemplates are managed from Git.
  const [keepLinked, setKeepLinked] = useState(true);
  const [resultsLinked, setResultsLinked] = useState(false);
  const [gitStatus, setGitStatus] = useState<GitStatus | null>(null);
  const caps = useCan();
  const canManage = caps.ready && caps.can.manage;

  // Discover the App-accessible repos on open. A failed lookup is treated as
  // "none" so the GitHub tab stays hidden (never a dead modal).
  useEffect(() => {
    let live = true;
    api
      .listGitRepos()
      .then(({ repos: list, unreachable }) => {
        if (!live) return;
        setRepos(list);
        setMissing(unreachableAccountNotice(unreachable));
        const first = list.find((r) => r.fullName === initialRepo) ?? list[0];
        if (first) {
          setRepo(first.fullName);
          setBranch(first.defaultBranch || "");
        }
      })
      .catch(() => {
        if (!live) return;
        setRepos([]);
        setMissing(repoLoadFailedNotice);
      });
    api
      .gitStatus()
      .then((st) => live && setGitStatus(st))
      .catch(() => live && setGitStatus({ configured: false }));
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const noRepos = repos !== null && repos.length === 0 && missing === null;

  // Connectors' served instances flattened into importable targets. null while
  // loading; an empty list (no connector serves a namespace) hides the "From
  // cluster" tab. `target` is the selected target's key; `defs` is the last
  // listed set of definitions (null before "List resources" runs); `checked` is
  // the names selected for import; `listing` is the list-call busy state.
  const [targets, setTargets] = useState<ClusterTarget[] | null>(null);
  const [target, setTarget] = useState("");
  const [defs, setDefs] = useState<ClusterResource[] | null>(null);
  const [clipped, setClipped] = useState(false);
  const [checked, setChecked] = useState<Set<string>>(new Set());
  const [listing, setListing] = useState(false);

  // Discover the connector-served targets on open. A failed lookup is treated as
  // "none" so the cluster tab stays hidden (never a dead modal).
  useEffect(() => {
    let live = true;
    api
      .listConnectors()
      .then((list) => {
        if (!live) return;
        const flat = list.flatMap((c) =>
          (c.servedInstances ?? []).map((s) => ({
            connectorId: c.id,
            connectorName: c.name,
            argoInstanceId: s.argoInstanceId,
            namespace: s.namespace,
          })),
        );
        setTargets(flat);
        if (flat.length > 0) setTarget(targetKey(flat[0]));
      })
      .catch(() => live && setTargets([]));
    return () => {
      live = false;
    };
  }, []);

  const clusterAvailable = targets !== null && targets.length > 0;
  const selectedTarget = (targets ?? []).find((t) => targetKey(t) === target);
  const allChecked = !!defs && defs.length > 0 && checked.size === defs.length;

  function pickRepo(fullName: string) {
    edited();
    setRepo(fullName);
    const match = repos?.find((r) => r.fullName === fullName);
    if (match) setBranch(match.defaultBranch || "");
  }

  // Switching target abandons any listed definitions + selection: they belong to
  // a different namespace and must be re-listed.
  function pickTarget(key: string) {
    setTarget(key);
    setDefs(null);
    setClipped(false);
    setChecked(new Set());
    setResults(null);
    setResultsLinked(false);
    setError(null);
  }

  async function listResources() {
    if (!selectedTarget) return;
    setListing(true);
    setError(null);
    setResults(null);
    setResultsLinked(false);
    try {
      const found = await api.clusterList({
        connectorId: selectedTarget.connectorId,
        argoInstanceId: selectedTarget.argoInstanceId,
        namespace: selectedTarget.namespace,
      });
      setDefs(found.items);
      setClipped(found.truncated);
      setChecked(new Set());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setListing(false);
    }
  }

  function toggleDef(name: string) {
    edited();
    setChecked((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  }

  function toggleAll() {
    if (!defs) return;
    edited();
    setChecked(allChecked ? new Set() : new Set(defs.map((d) => d.name)));
  }

  async function submitCanvas() {
    if (canvasUnsaved && !replaceAsked) {
      setReplaceAsked(true);
      return;
    }
    setBusy(true);
    setError(null);
    setErrorDetail(null);
    try {
      await onImport(yaml);
      onClose();
    } catch (e) {
      setErrorDetail(e instanceof ApiError ? (e.detail ?? null) : null);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function submitBulk() {
    setBusy(true);
    setError(null);
    setResults(null);
    setResultsLinked(false);
    try {
      // Concatenate every uploaded file and the pasted text into one multi-doc
      // stream; the server splits it back on `---` boundaries. Each file may
      // itself hold several documents, so no per-file parsing is needed here.
      const parts: string[] = [];
      for (const f of files) parts.push(await f.text());
      if (yaml.trim()) parts.push(yaml);
      const combined = parts.join("\n---\n");
      if (!combined.trim()) {
        setError("Paste YAML or choose files to import.");
        return;
      }
      setResults(await onBulkImport(combined));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function submitGithub() {
    setBusy(true);
    setError(null);
    setResults(null);
    setResultsLinked(false);
    try {
      setResultsLinked(keepLinked);
      setResults(
        keepLinked
          ? await onGithubLink({ repo, ref: branch.trim(), path: path.trim() })
          : await onGithubImport({
              repo,
              branch: branch.trim() || undefined,
              path: path.trim() || undefined,
            }),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function submitCluster() {
    if (!selectedTarget) return;
    setBusy(true);
    setError(null);
    setResults(null);
    setResultsLinked(false);
    try {
      setResults(
        await onClusterImport({
          connectorId: selectedTarget.connectorId,
          argoInstanceId: selectedTarget.argoInstanceId,
          namespace: selectedTarget.namespace,
          names: Array.from(checked),
        }),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  function onFilesChosen(list: FileList | null) {
    if (!list) return;
    // Copy before setState, not inside it. list is e.target.files, a live
    // FileList, and the onChange handler clears e.target.value the moment this
    // returns so the same file can be picked twice. React runs the updater
    // afterwards, and Array.from would read the collection it had already
    // emptied, so every pick would land as nothing.
    const picked = Array.from(list);
    edited();
    setFiles((prev) => [...prev, ...picked]);
    setResults(null);
    setResultsLinked(false);
  }

  function submit() {
    if (mode === "canvas") return submitCanvas();
    if (mode === "bulk") return submitBulk();
    if (mode === "github") return submitGithub();
    return submitCluster();
  }

  const canSubmit =
    mode === "canvas"
      ? !!yaml.trim()
      : mode === "bulk"
        ? !!yaml.trim() || files.length > 0
        : mode === "github"
          ? !!repo && (!keepLinked || !!branch.trim())
          : !!selectedTarget && checked.size > 0;

  const submitLabel = busy
    ? "Importing…"
    : mode === "canvas"
      ? replaceAsked
        ? "Replace canvas"
        : "Import"
      : mode === "bulk"
        ? "Import all"
        : mode === "github"
          ? keepLinked
            ? "Link"
            : "Import"
          : "Import selected";

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal code import-modal" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label="Import Argo YAML" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Import Argo YAML</h2>
          <div className="code-actions">
            <button className="primary" onClick={submit} disabled={busy || !canSubmit}>
              {submitLabel}
            </button>
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        <div className="import-tabs">
          <button
            className={mode === "canvas" ? "active" : ""}
            onClick={() => {
              setMode("canvas");
              edited();
            }}
          >
            Open one on the canvas
          </button>
          <button
            className={mode === "bulk" ? "active" : ""}
            onClick={() => {
              setMode("bulk");
              edited();
            }}
          >
            Save many as workflows
          </button>
          <button
            className={mode === "github" ? "active" : ""}
            onClick={() => {
              setMode("github");
              edited();
            }}
          >
            From GitHub
          </button>
          {clusterAvailable && (
            <button
              className={mode === "cluster" ? "active" : ""}
              onClick={() => {
                setMode("cluster");
                edited();
              }}
            >
              From cluster
            </button>
          )}
        </div>

        {mode === "canvas" && (
          <p className="modal-hint">
            Opens one manifest on the canvas, in place of what is there now.
          </p>
        )}
        {mode === "bulk" && (
          <p className="modal-hint">
            Saves each manifest as its own workflow. The canvas is left as it is.
          </p>
        )}

        {mode === "bulk" && (
          <div className="import-bulk-controls">
            <input
              ref={fileInput}
              type="file"
              accept=".yaml,.yml"
              multiple
              style={{ display: "none" }}
              onChange={(e) => {
                onFilesChosen(e.target.files);
                e.target.value = "";
              }}
            />
            <button onClick={() => fileInput.current?.click()}>
              Choose files…
            </button>
            {files.length > 0 && (
              <ul className="import-file-list">
                {files.map((f, i) => (
                  <li key={`${f.name}-${i}`}>
                    <span className="import-file-name">{f.name}</span>
                    <button
                      className="import-file-remove"
                      onClick={() => {
                        edited();
                        setFiles((prev) => prev.filter((_, j) => j !== i));
                      }}
                    >
                      Remove
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}

        {mode === "github" && (repos === null || gitStatus === null) ? (
          <p className="modal-hint">Checking connected repositories…</p>
        ) : mode === "github" && noRepos ? (
          gitStatus?.configured ? (
            <GitConnectPrompt
              status={gitStatus}
              canManage={canManage}
              lead="Connect GitHub to import or link files from your repositories."
            />
          ) : (
            <p className="modal-hint">
              This server has no GitHub App, so there&apos;s nothing to import from here. Paste the
              YAML under Save many as workflows instead.
            </p>
          )
        ) : mode === "github" ? (
          <div className="import-github">
            <p className="modal-hint">
              {keepLinked
                ? "Link every Argo manifest in a repository the Dagweave GitHub App can see. Each one becomes a workflow in your team that follows its file."
                : "Import every Argo manifest in a repository the Dagweave GitHub App can see. Each one is saved as a workflow in your team."}
            </p>
            {missing && <p className="modal-error">{missing}</p>}
            <label>
              Repository
              <select value={repo} onChange={(e) => pickRepo(e.target.value)}>
                {(repos ?? []).map((r) => (
                  <option key={r.fullName} value={r.fullName}>
                    {r.fullName}
                  </option>
                ))}
              </select>
            </label>
            <label>
              Branch
              <input
                value={branch}
                placeholder="default branch"
                onChange={(e) => {
                  edited();
                  setBranch(e.target.value);
                }}
              />
            </label>
            <label>
              Path (optional)
              <input
                value={path}
                placeholder="e.g. workflows/"
                onChange={(e) => {
                  edited();
                  setPath(e.target.value);
                }}
              />
            </label>
            <label className="import-sync">
              <input
                type="checkbox"
                checked={keepLinked}
                onChange={(e) => {
                  edited();
                  setKeepLinked(e.target.checked);
                }}
              />
              Keep in sync with Git
            </label>
            <p className="modal-hint">
              {keepLinked
                ? "Each file stays linked. Dagweave picks up every push, and your edits go back to Git as a pull request or commit."
                : "Each file is copied once. Later changes in Git don't reach the copy."}
            </p>
          </div>
        ) : mode === "cluster" ? (
          <div className="import-github import-cluster">
            <p className="modal-hint">
              Pick a cluster and namespace, then choose which WorkflowTemplates and
              CronWorkflows to save as workflows. A large namespace can take up to a
              minute to list.
            </p>
            <label>
              Cluster and namespace
              <select
                value={target}
                onChange={(e) => pickTarget(e.target.value)}
              >
                {(targets ?? []).map((t) => (
                  <option key={targetKey(t)} value={targetKey(t)}>
                    {t.connectorName} — {t.argoInstanceId} ({t.namespace})
                  </option>
                ))}
              </select>
            </label>
            <button onClick={listResources} disabled={listing || !selectedTarget}>
              {listing ? "Listing…" : "List resources"}
            </button>
            {clipped && (
              <p className="modal-hint import-cluster-clipped">
                This namespace is too big to list in full, so you&apos;re seeing {defs?.length ?? 0}{" "}
                definitions. Import these, or pick a namespace with fewer.
              </p>
            )}
            {defs && defs.length > 0 && (
              <div className="import-cluster-list">
                <label className="import-cluster-check">
                  <input
                    type="checkbox"
                    checked={allChecked}
                    onChange={toggleAll}
                  />
                  Select all / none
                </label>
                <ul>
                  {defs.map((d) => (
                    <li key={`${d.kind}/${d.name}`}>
                      <label className="import-cluster-check">
                        <input
                          type="checkbox"
                          checked={checked.has(d.name)}
                          onChange={() => toggleDef(d.name)}
                        />
                        <span className="import-cluster-kind">{d.kind}:</span>
                        {d.name}
                        <FidelityBadge f={d.fidelity} />
                      </label>
                      <FidelityDetail f={d.fidelity} />
                    </li>
                  ))}
                </ul>
                <FidelityTally defs={defs} />
              </div>
            )}
            {defs && defs.length === 0 && !clipped && (
              <p className="modal-hint">
                No importable definitions found in this namespace.
              </p>
            )}
          </div>
        ) : (
          <textarea
            className="code-block import-input"
            value={yaml}
            placeholder={
              mode === "canvas"
                ? "Paste a Workflow, WorkflowTemplate or CronWorkflow…"
                : "Paste one or more `---`-separated Argo manifests…"
            }
            spellCheck={false}
            onChange={(e) => {
              edited();
              setYaml(e.target.value);
            }}
          />
        )}

        {results && (
          <div className="import-results" role="region" aria-label="Import results" tabIndex={0}>
            <p className="import-results-head">
              {resultsLinked ? "Linked" : "Imported"} {results.imported} of {results.results.length}
            </p>
            <ul>
              {results.results.map((r, i) => (
                <li key={i} className={`import-result import-${r.status}`}>
                  <span className="import-result-status">
                    {resultsLinked && r.status === "imported" ? "linked" : r.status}
                  </span>
                  {r.id && r.status === "imported" ? (
                    <button
                      className="import-result-name import-result-open"
                      title="Open this workflow"
                      onClick={() => onOpen(r.id!)}
                    >
                      {r.name}
                    </button>
                  ) : (
                    <span className="import-result-name">{r.name}</span>
                  )}
                  {r.fidelity && <FidelityBadge f={r.fidelity} />}
                  {r.error && (
                    <span className="import-result-reason">
                      {r.error}
                    </span>
                  )}
                  {r.fidelity && <FidelityDetail f={r.fidelity} />}
                </li>
              ))}
            </ul>
          </div>
        )}

        {mode === "canvas" && replaceAsked && (
          <p className="modal-error" role="alert">
            The workflow on your canvas isn't saved, and importing replaces it. Press
            Replace canvas to go ahead.
          </p>
        )}
        {error && <p className="modal-error" role="alert">{error}</p>}
        {error && errorDetail && (
          <details className="raw-detail">
            <summary>Details</summary>
            <pre>{errorDetail}</pre>
          </details>
        )}
      </div>
    </div>
  );
}

// The one-word label per grade, and the sentence behind it. "read-only" is the
// one worth reading twice: nothing is lost and the workflow runs exactly as it
// does on the cluster, so the cost is editing, not fidelity.
const gradeLabel: Record<ImportFidelity["grade"], string> = {
  full: "editable",
  "read-only": "read-only",
  refused: "would not run",
  lossy: "loses fields",
  failed: "cannot import",
  unscored: "not checked",
};

function FidelityBadge({ f }: { f: ImportFidelity }) {
  return (
    <span className={`import-fidelity import-fidelity-${f.grade}`}>
      {gradeLabel[f.grade]}
    </span>
  );
}

// Why the badge says what it says. A grade with no consequence to explain shows
// nothing, so a namespace that imports cleanly stays a plain list.
function FidelityDetail({ f }: { f: ImportFidelity }) {
  // A clean import still has something to say if Argo already rejects the source.
  if (f.grade === "full" && !f.sourceRefusal) return null;
  const readOnly = f.readOnlyTemplates ?? [];
  return (
    <p className="import-fidelity-detail">
      {f.grade === "read-only" && (
        <>
          Runs exactly as it does now. {readOnly.length} of {f.templates}{" "}
          {readOnly.length === 1 ? "template comes" : "templates come"} in as-is (
          {readOnly.join(", ")}). You can move and reconnect{" "}
          {readOnly.length === 1 ? "it" : "them"} but not edit{" "}
          {readOnly.length === 1 ? "it" : "them"}.
        </>
      )}
      {f.grade === "lossy" && (
        <>
          Read this before you import. These fields get dropped:{" "}
          {(f.lostPaths ?? []).join(", ")}.
          {f.refusal ? ` After that, Argo would reject it: ${f.refusal}` : ""}
        </>
      )}
      {f.grade === "refused" && (
        <>Nothing is lost, but the cluster would reject it: {f.refusal}</>
      )}
      {f.grade === "failed" && <>Can&apos;t import this: {f.error}</>}
      {f.grade === "unscored" && (
        <>
          Not checked, because the namespace is too big. Pick a namespace with fewer definitions
          to see what imports cleanly.
        </>
      )}
      {f.sourceRefusal && (
        <>
          {" "}
          Argo already rejects this manifest on the cluster, so this isn&apos;t
          caused by the import: {f.sourceRefusal}
        </>
      )}
    </p>
  );
}

// The count a user actually asks for, before they tick anything.
function FidelityTally({ defs }: { defs: ClusterResource[] }) {
  const n = (g: ImportFidelity["grade"]) =>
    defs.filter((d) => d.fidelity.grade === g).length;
  return (
    <p className="import-fidelity-tally">
      Of {defs.length} in this namespace: {n("full")} come in fully editable,{" "}
      {n("read-only")} read-only, {n("refused")} would not run, {n("lossy")} lose
      a field, {n("failed")} cannot be imported
      {n("unscored") > 0 ? `, ${n("unscored")} weren't checked` : ""}.
    </p>
  );
}
