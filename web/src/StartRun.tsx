"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "./api";
import { placeRun, rankedTargets } from "./ClusterRankModal";
import { ErrorState } from "./ErrorState";
import { useDialog } from "./useDialog";
import { useCan } from "./useCan";
import { runNote } from "./clusterState";
import { WORKFLOW_GONE } from "./statusSentence";
import { LaunchFieldList } from "./LaunchFieldList";
import { launchDefaults, launchError, launchFields, launchValues, type LaunchField } from "./launchParams";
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
  fields: LaunchField[];
  needsFile: boolean;
  triggers: Trigger[];
};

// Start a saved workflow without the canvas: the phone's way to press Run.
export function StartRun({ clusters, blockedReason, onStarted, onClose }: Props) {
  const dialog = useDialog(onClose);
  const { can } = useCan();
  const [workflows, setWorkflows] = useState<WorkflowSummary[] | null>(null);
  const [query, setQuery] = useState("");
  const [picked, setPicked] = useState<Picked | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A failed start, kept as the error itself so the block can say what kind it was.
  const [startFailed, setStartFailed] = useState<unknown>(null);
  // The cluster Run would go to, to say so when it has stopped answering.
  const [targetId, setTargetId] = useState<string>();
  // One key per pick: pressing Try again after a dropped answer replays the first run instead of starting a second.
  const startKey = useRef("");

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
    // A run grant covers single workflows, so only those the server would start are offered.
    const all = (workflows ?? []).filter((w) => w.can?.run ?? can.run);
    return q ? all.filter((w) => w.name.toLowerCase().includes(q)) : all;
  }, [workflows, query, can.run]);

  const pick = async (wf: WorkflowSummary) => {
    setBusy(true);
    setError(null);
    setStartFailed(null);
    startKey.current = crypto.randomUUID();
    setTargetId(undefined);
    void target(wf.id)
      .then((t) => setTargetId(t?.connectorId))
      .catch(() => {});
    try {
      const [ir, triggers] = await Promise.all([
        api.getWorkflow(wf.id),
        api.listWorkflowTriggers(wf.id).catch(() => [] as Trigger[]),
      ]);
      // Every parameter is listed with its default; one Argo would refuse to submit, or that a
      // pattern or list of choices limits, stops here when its value is bad.
      const fields = launchFields(ir.params ?? [], ir.settings?.annotations);
      setValues(launchDefaults(fields));
      setTouched(false);
      setPicked({
        wf,
        fields,
        needsFile: (ir.artifacts ?? []).some((a) => a.name),
        triggers: triggers.filter((t) => t.type === "manual" && t.enabled),
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // The same target the editor's Run picks: the first of the team's order that can take it, else the first cluster online.
  const target = async (id: string): Promise<RunWorkflowRequest | null> => {
    const listed = await api.listRunClusters(id).catch((e) => {
      if (e instanceof Error && e.message === WORKFLOW_GONE) throw e;
      return null;
    });
    const options = listed?.clusters ?? [];
    const order = rankedTargets(options);
    if (order) return { ...(placeRun(order, options).first ?? order[0]), clusters: order };
    const online = clusters.find((c) => c.status === "online");
    return online ? { connectorId: online.id, namespace: "argo" } : null;
  };

  const filled = () =>
    picked && picked.fields.length > 0 ? launchValues(picked.fields, values) : undefined;

  const run = async (): Promise<boolean> => {
    if (!picked) return false;
    setBusy(true);
    setError(null);
    setStartFailed(null);
    try {
      const t = await target(picked.wf.id);
      if (!t) {
        setError("No cluster is online, so there's nowhere to run this.");
        return false;
      }
      const { runId } = await api.runWorkflow(picked.wf.id, { ...t, params: filled() }, startKey.current);
      onStarted(runId);
      return true;
    } catch (e) {
      setStartFailed(e);
      return false;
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
  const badField = picked?.fields.find((f) => errors(f) !== null);
  const missing = badField !== undefined;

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
            <LaunchFieldList
              fields={picked.fields}
              values={values}
              touched={touched}
              onChange={(name, next) => {
                setTouched(true);
                setValues((v) => ({ ...v, [name]: next }));
              }}
            />
            {picked.needsFile ? (
              <p className="modal-hint">This workflow takes a file, so start it from a computer.</p>
            ) : blockedReason ? (
              <p className="modal-hint">{blockedReason}.</p>
            ) : (
              <>
                {badField && (
                  <p className="modal-hint" id="start-run-blocked">
                    {(values[badField.param.name] ?? "").trim() === "" ? "Fill in" : "Fix"} {badField.param.name} first.
                  </p>
                )}
                {runNote(clusters, targetId) && (
                  <p className="cluster-note" role="status">
                    {runNote(clusters, targetId)}
                  </p>
                )}
                <button
                  className="primary start-run-go"
                  disabled={busy || missing}
                  aria-describedby={badField && "start-run-blocked"}
                  onClick={() => void run()}
                >
                  {busy ? "Starting…" : "Run"}
                </button>
              </>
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
        {startFailed != null && (
          <ErrorState title="Couldn't start the run" error={startFailed} onRetry={run} />
        )}
      </div>
    </div>
  );
}
