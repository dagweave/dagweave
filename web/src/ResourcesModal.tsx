"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { usePane } from "./useDialog";
import { ASK_TO_DELETE } from "./useCan";
import type { LiveResource, LiveResourceKind, ClusterResourceRef, ClusterResourcesResponse, Connector, NodeType } from "./types";

type Props = {
  connectors: Connector[];
};

type Target = { connectorId: string; argoInstanceId: string; namespace: string };

const GROUPS: { kind: LiveResourceKind; title: string }[] = [
  { kind: "WorkflowTemplate", title: "Workflow templates" },
  { kind: "ClusterWorkflowTemplate", title: "Cluster workflow templates (cluster-wide)" },
  { kind: "CronWorkflow", title: "Cron workflows" },
];

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// What is live on a cluster right now: open each object's YAML, edit or delete a
// template, suspend, resume or delete a cron workflow.
export function ResourcesModal({ connectors }: Props) {
  const dialog = usePane();
  const targets = useMemo(
    () =>
      connectors.flatMap((c) =>
        (c.servedInstances ?? []).map((s) => ({
          key: `${c.id}|${s.argoInstanceId}|${s.namespace}`,
          label: `${c.name} / ${s.namespace}`,
          target: { connectorId: c.id, argoInstanceId: s.argoInstanceId, namespace: s.namespace } as Target,
        })),
      ),
    [connectors],
  );
  const [pickedKey, setPickedKey] = useState("");
  const current = targets.find((t) => t.key === pickedKey) ?? targets[0];
  const [listing, setListing] = useState<ClusterResourcesResponse | null>(null);
  const [open, setOpen] = useState<LiveResource | null>(null);
  const [yaml, setYaml] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const errorRef = useRef<HTMLParagraphElement>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  useEffect(() => {
    if (error) errorRef.current?.focus();
  }, [error]);
  const [catalogItems, setCatalogItems] = useState<NodeType[]>([]);
  const [itemId, setItemId] = useState("");

  useEffect(() => {
    api
      .catalog()
      .then((items) => setCatalogItems([...items].sort((a, b) => a.label.localeCompare(b.label))))
      .catch(() => setCatalogItems([]));
  }, []);

  const refresh = useCallback(async () => {
    if (!current) return;
    setError(null);
    try {
      setListing(await api.clusterResources(current.target));
    } catch (e) {
      setListing({ items: [], truncated: false, clusterTemplatesListed: false });
      setError(message(e));
    }
  }, [current]);

  useEffect(() => {
    setListing(null);
    setOpen(null);
    setYaml(null);
    void refresh();
  }, [refresh]);

  const ref = (r: LiveResource): ClusterResourceRef => ({ ...current!.target, kind: r.kind, name: r.name });

  const view = async (r: LiveResource) => {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const res = await api.clusterResourceYaml(ref(r));
      setOpen(r);
      setYaml(res.yaml);
      setDraft(res.yaml);
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  };

  // Runs one change against the cluster and reloads what is live; a refusal stays on screen.
  const change = async (what: string, call: () => Promise<void>, after?: () => void) => {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await call();
      setNotice(what);
      after?.();
      await refresh();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  };

  const remove = (r: LiveResource) =>
    setConfirming({
      title: `Delete ${r.name}?`,
      body: `This removes the ${r.kind} from the cluster. Anything that uses it stops finding it.`,
      action: "Delete",
      run: () =>
        change(`Deleted ${r.name}.`, () => api.deleteClusterResource(ref(r)), () => {
          if (open?.name === r.name && open.kind === r.kind) {
            setOpen(null);
            setYaml(null);
          }
        }),
    });

  const suspend = (r: LiveResource, on: boolean) =>
    change(on ? `Suspended ${r.name}.` : `Resumed ${r.name}.`, () => api.suspendClusterResource(ref(r), on));

  const install = () => {
    const it = catalogItems.find((i) => i.typeId === itemId);
    if (!it || !current) return;
    void change(`Installed ${it.label} in ${current.target.namespace}.`, async () => {
      await api.installCatalogItem(it.typeId, current.target);
    });
  };

  const save = () =>
    open && change(`Saved ${open.name}.`, () => api.updateClusterResource(ref(open), draft), () => setYaml(draft));

  return (
    <div className="settings-pane">
      <div className="modal wide resources-modal" role="region" aria-label="Resources" tabIndex={-1} ref={dialog.panel}>
        <div className="code-header">
          <h2>Resources</h2>
          <div className="code-actions">
            <button onClick={() => void refresh()} disabled={busy || !current}>
              Refresh
            </button>
          </div>
        </div>

        {error && (
          <p className="modal-error" role="alert" tabIndex={-1} ref={errorRef}>
            {error}
          </p>
        )}

        {targets.length === 0 ? (
          <p className="modal-hint">No connected cluster serves a namespace yet. Connect one under Clusters.</p>
        ) : (
          <>
            <label>
              Cluster and namespace
              <select value={current?.key ?? ""} onChange={(e) => setPickedKey(e.target.value)}>
                {targets.map((t) => (
                  <option key={t.key} value={t.key}>
                    {t.label}
                  </option>
                ))}
              </select>
            </label>

            {catalogItems.length > 0 && (
              <section aria-label="Install from the catalogue">
                <label>
                  Install from the catalogue
                  <select value={itemId} onChange={(e) => setItemId(e.target.value)}>
                    <option value="">Pick an item</option>
                    {catalogItems.map((i) => (
                      <option key={i.typeId} value={i.typeId}>
                        {i.version ? `${i.label} ${i.version}` : i.label}
                      </option>
                    ))}
                  </select>
                </label>
                <div className="code-actions">
                  <button className="primary" disabled={busy || !itemId} onClick={install}>
                    Install
                  </button>
                </div>
              </section>
            )}

            {listing === null ? (
              <p className="modal-hint">Loading…</p>
            ) : (
              GROUPS.map((g) => {
                const rows = listing.items.filter((i) => i.kind === g.kind);
                return (
                  <section key={g.kind} aria-label={g.title}>
                    <h3 className="run-section">{g.title}</h3>
                    {rows.length === 0 ? (
                      <p className="modal-hint">
                        {g.kind === "ClusterWorkflowTemplate" && !listing.clusterTemplatesListed
                          ? "None listed. Older connectors don't list cluster-wide templates."
                          : "None."}
                      </p>
                    ) : (
                      rows.map((r) => (
                        <div className="resources-row" key={`${r.kind}/${r.name}`}>
                          <span className="row-name">{r.name}</span>
                          {r.kind === "CronWorkflow" && (
                            <>
                              <span className="row-mono">{r.schedule}</span>
                              <span className="row-state">{r.suspended ? "Suspended" : "Active"}</span>
                            </>
                          )}
                          <button className="link-button" disabled={busy} onClick={() => void view(r)}>
                            View YAML
                          </button>
                          {r.kind === "CronWorkflow" && (
                            <button className="link-button" disabled={busy} onClick={() => void suspend(r, !r.suspended)}>
                              {r.suspended ? "Resume" : "Suspend"}
                            </button>
                          )}
                          <button
                            className="link-button"
                            disabled={busy}
                            aria-disabled={listing.canDelete === false ? true : undefined}
                            aria-describedby={listing.canDelete === false ? "resources-delete-why" : undefined}
                            onClick={() => listing.canDelete !== false && remove(r)}
                          >
                            Delete
                          </button>
                        </div>
                      ))
                    )}
                  </section>
                );
              })
            )}
            {listing?.canDelete === false && listing.items.length > 0 && (
              <p className="modal-hint" id="resources-delete-why">
                {ASK_TO_DELETE}
              </p>
            )}
            {listing?.truncated && <p className="modal-hint">The list was cut short. Some objects are not shown.</p>}

            {open && yaml !== null && (
              <section aria-label={`Editing ${open.name}`}>
                <h3 className="run-section">{open.name}</h3>
                <textarea
                  className="resources-yaml"
                  aria-label={`YAML of ${open.name}`}
                  spellCheck={false}
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                />
                <div className="code-actions">
                  <button className="primary" disabled={busy || draft === yaml} onClick={() => void save()}>
                    Save to cluster
                  </button>
                  <button
                    onClick={() => {
                      setOpen(null);
                      setYaml(null);
                    }}
                  >
                    Close YAML
                  </button>
                </div>
              </section>
            )}
          </>
        )}

        {notice && <p className="modal-hint" role="status">{notice}</p>}
      </div>

      {confirming && <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />}
    </div>
  );
}
