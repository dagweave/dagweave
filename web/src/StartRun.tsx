"use client";

import { useEffect, useMemo, useState } from "react";
import { api } from "./api";
import { useDialog } from "./useDialog";
import { launchDefaults, launchError, launchFields, selectedOptions, type LaunchField } from "./launchParams";
import type { Connector, RunWorkflowRequest, Trigger, WorkflowSummary } from "./types";

type Props = {
  // Online-or-not clusters, from the app's own list; a laptop is never a target here.
  clusters: Connector[];
  // Why nothing can run yet (an unverified email), or null.
  blockedReason: string | null;
  onStarted: (runId: string) => void;
  onClose: () => void;
};

type Picked = {
  wf: WorkflowSummary;
  required: LaunchField[];
  needsFile: boolean;
  triggers: Trigger[];
};

// Start a saved workflow without the canvas: the phone's way to press Run.
export function StartRun({ clusters, blockedReason, onStarted, onClose }: Props) {
  const dialog = useDialog(onClose);
  const [workflows, setWorkflows] = useState<WorkflowSummary[] | null>(null);
  const [query, setQuery] = useState("");
  const [picked, setPicked] = useState<Picked | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    api
      .listWorkflows()
      .then(setWorkflows)
      .catch((e: unknown) => {
        setWorkflows([]);
        setError(e instanceof Error ? e.message : String(e));
      });
  }, []);

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    const all = workflows ?? [];
    return q ? all.filter((w) => w.name.toLowerCase().includes(q)) : all;
  }, [workflows, query]);

  const pick = async (wf: WorkflowSummary) => {
    setBusy(true);
    setError(null);
    try {
      const [ir, triggers] = await Promise.all([
        api.getWorkflow(wf.id),
        api.listWorkflowTriggers(wf.id).catch(() => [] as Trigger[]),
      ]);
      // A parameter with no value and nothing to read one from is what Argo refuses to submit;
      // one with a list of choices or a pattern is asked about too, so a bad value stops here.
      const required = launchFields(ir.params ?? [], ir.settings?.annotations);
      setValues(launchDefaults(required));
      setTouched(false);
      setPicked({
        wf,
        required,
        needsFile: (ir.artifacts ?? []).some((a) => a.name),
        triggers: triggers.filter((t) => t.type === "manual" && t.enabled),
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // The same target the editor's Run picks: the team's ranking if it has one, else the first cluster online.
  const target = async (id: string): Promise<RunWorkflowRequest | null> => {
    const res = await api.listRunClusters(id).catch(() => null);
    const ranked = (res?.clusters ?? [])
      .filter((c) => (c.rank ?? 0) > 0)
      .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0))
      .map((c) => ({ connectorId: c.connectorId, argoInstanceId: c.argoInstanceId, namespace: c.namespace }));
    if (ranked.length > 0) return { ...ranked[0], clusters: ranked };
    const online = clusters.find((c) => c.status === "online");
    return online ? { connectorId: online.id, namespace: "argo" } : null;
  };

  const filled = () =>
    picked && picked.required.length > 0
      ? Object.fromEntries(picked.required.map((f) => [f.param.name, values[f.param.name] ?? ""]))
      : undefined;

  const run = async () => {
    if (!picked) return;
    setBusy(true);
    setError(null);
    try {
      const t = await target(picked.wf.id);
      if (!t) {
        setError("No cluster is online, so there's nowhere to run this.");
        return;
      }
      const { runId } = await api.runWorkflow(picked.wf.id, { ...t, params: filled() });
      onStarted(runId);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const fire = async (t: Trigger) => {
    setBusy(true);
    setError(null);
    try {
      const { runId } = await api.fireTrigger(t.id, filled());
      onStarted(runId);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const clusterName = (id: string) => clusters.find((c) => c.id === id)?.name ?? "a cluster";
  const errors = (f: LaunchField) => launchError(f, values[f.param.name] ?? "");
  const missing = picked?.required.some((f) => errors(f) !== null) ?? false;

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div
        className="modal start-run"
        role="dialog"
        aria-modal="true"
        aria-label="Start a run"
        tabIndex={-1}
        ref={dialog.panel}
      >
        <div className="code-header">
          <h2>{picked ? picked.wf.name : "Start a run"}</h2>
          <div className="code-actions">
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        {!picked ? (
          <>
            {workflows === null ? (
              <p className="modal-hint">Loading workflows…</p>
            ) : workflows.length === 0 ? (
              !error && <p className="modal-hint">No saved workflows yet. Build one on a computer first.</p>
            ) : (
              <>
                <input
                  type="search"
                  placeholder="Find a workflow"
                  aria-label="Find a workflow"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
                <ul className="start-run-list">
                  {shown.map((w) => (
                    <li key={w.id}>
                      <button className="start-run-pick" disabled={busy} onClick={() => void pick(w)}>
                        <span className="start-run-name">{w.name}</span>
                        {w.folder && <span className="start-run-folder">{w.folder}</span>}
                      </button>
                    </li>
                  ))}
                </ul>
                {shown.length === 0 && <p className="modal-hint">Nothing matches "{query.trim()}".</p>}
              </>
            )}
          </>
        ) : (
          <>
            <button className="link-button start-run-back" onClick={() => setPicked(null)} disabled={busy}>
              ‹ All workflows
            </button>
            {picked.required.map((f) => {
              const name = f.param.name;
              const value = values[name] ?? "";
              const set = (next: string) => {
                setTouched(true);
                setValues((v) => ({ ...v, [name]: next }));
              };
              const err = touched || value !== "" ? errors(f) : null;
              return (
                <label key={name} className={err ? "launch-field invalid" : "launch-field"}>
                  {name}
                  {f.kind === "enum" ? (
                    <select value={value} aria-invalid={!!err} onChange={(e) => set(e.target.value)}>
                      {(f.required || value === "") && <option value="">Choose…</option>}
                      {f.options.map((o) => (
                        <option key={o} value={o}>
                          {o}
                        </option>
                      ))}
                    </select>
                  ) : f.kind === "array" ? (
                    <select
                      multiple
                      size={Math.min(f.options.length, 6)}
                      value={selectedOptions(value)}
                      aria-invalid={!!err}
                      onChange={(e) => set(JSON.stringify(Array.from(e.target.selectedOptions, (o) => o.value)))}
                    >
                      {f.options.map((o) => (
                        <option key={o} value={o}>
                          {o}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <input value={value} aria-invalid={!!err} onChange={(e) => set(e.target.value)} />
                  )}
                  {f.param.description && <span className="modal-hint">{f.param.description}</span>}
                  {err && (
                    <span className="modal-error" role="alert">
                      {err}
                    </span>
                  )}
                </label>
              );
            })}
            {picked.needsFile ? (
              <p className="modal-hint">This workflow takes a file, so start it from a computer.</p>
            ) : blockedReason ? (
              <p className="modal-hint">{blockedReason}.</p>
            ) : (
              <button className="primary start-run-go" disabled={busy || missing} onClick={() => void run()}>
                {busy ? "Starting…" : "Run"}
              </button>
            )}
            {picked.triggers.length > 0 && (
              <>
                <h3 className="run-section">Or use a trigger</h3>
                <ul className="start-run-list">
                  {picked.triggers.map((t) => (
                    <li key={t.id} className="start-run-trigger">
                      <span className="start-run-name">
                        {clusterName(t.connectorId)}
                        <span className="start-run-folder">{t.namespace}</span>
                      </span>
                      <button disabled={busy || missing} onClick={() => void fire(t)}>
                        Run now
                      </button>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </>
        )}

        {error && <p className="modal-error">{error}</p>}
      </div>
    </div>
  );
}
