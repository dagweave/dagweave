"use client";

// The data sources half of Settings, Clusters. A source is a Postgres table or an
// S3 bucket a test run can take a sample record from, read through one cluster.
// Dagweave keeps its name, type and cluster. The connection lives in a Secret in
// that cluster, which the connector finds by the label shown here.
import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { copyText } from "./yamlActions";
import { unreadNotice } from "./unreadNotice";
import { useCan } from "./useCan";
import type { Connector, Source } from "./types";

const DOCS_URL = "https://docs.dagweave.com/test-with-real-data/#set-up-a-source";

const UNREAD = unreadNotice("this team's data sources", "a team without one", "Reload to try again.");

export function DataSourcesSection({
  connectors,
  openForm = false,
}: {
  connectors: Connector[];
  // Set when the test panel's "Add a data source" opened Clusters, so the form is what it lands on.
  openForm?: boolean;
}) {
  const clusters = connectors.filter((c) => c.kind !== "local");
  const [sources, setSources] = useState<Source[] | null>(null);
  const [unread, setUnread] = useState(false);
  const { can } = useCan();
  const [adding, setAdding] = useState(openForm);
  const [name, setName] = useState("");
  const [type, setType] = useState<Source["type"]>("postgres");
  const [picked, setPicked] = useState("");
  // The list can arrive after the first render, so an untouched select means its first cluster.
  const connectorId = picked || clusters[0]?.id || "";
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [added, setAdded] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  const section = useRef<HTMLElement>(null);

  useEffect(() => {
    let live = true;
    api
      .listSources()
      .then((s) => live && setSources(s))
      .catch(() => live && setUnread(true));
    return () => {
      live = false;
    };
  }, []);

  useEffect(() => {
    if (openForm) section.current?.scrollIntoView({ block: "nearest" });
  }, [openForm]);

  async function add() {
    setBusy(true);
    setError(null);
    try {
      const src = await api.createSource({ name: name.trim(), type, connectorId });
      setSources((prev) => [...(prev ?? []), src]);
      setAdded(src.id);
      setName("");
      setAdding(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function remove(id: string) {
    setError(null);
    try {
      await api.deleteSource(id);
      setSources((prev) => (prev ?? []).filter((s) => s.id !== id));
      if (added === id) setAdded(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  async function copy(label: string) {
    await copyText(label);
    setCopied(label);
    window.setTimeout(() => setCopied(null), 1500);
  }

  const clusterName = (id: string) => connectors.find((c) => c.id === id)?.name ?? id;

  return (
    <section className="sources-section" ref={section} aria-label="Data sources">
      <div className="connector-section-head">
        <h3 className="connector-step">Data sources</h3>
        {!adding && clusters.length > 0 && (
          <button onClick={() => setAdding(true)} disabled={busy}>
            Add data source
          </button>
        )}
      </div>
      <p className="modal-hint">
        A test run can start from a real Postgres row or S3 object, read through one of
        your clusters. The credential stays in that cluster.{" "}
        <a href={DOCS_URL} target="_blank" rel="noreferrer">
          How to set one up
        </a>
      </p>

      {clusters.length === 0 && (
        <p className="modal-hint">Add a cluster first. Dagweave reads a source through one.</p>
      )}

      {adding && clusters.length > 0 && (
        <form
          className="source-add"
          onSubmit={(e) => {
            e.preventDefault();
            void add();
          }}
        >
          <label>
            Name
            <input
              value={name}
              placeholder="e.g. orders"
              onChange={(e) => setName(e.target.value)}
              autoFocus
            />
          </label>
          <label>
            Type
            <select value={type} onChange={(e) => setType(e.target.value as Source["type"])}>
              <option value="postgres">Postgres table</option>
              <option value="s3">S3 bucket</option>
            </select>
          </label>
          <label>
            Cluster
            <select value={connectorId} onChange={(e) => setPicked(e.target.value)}>
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
          <button className="primary" type="submit" disabled={busy || !name.trim() || !connectorId}>
            {busy ? "Adding…" : "Add"}
          </button>
          <button type="button" onClick={() => setAdding(false)}>
            Cancel
          </button>
        </form>
      )}

      {error && <p className="modal-error">{error}</p>}

      {unread ? (
        <p className="modal-error">{UNREAD}</p>
      ) : sources === null ? null : sources.length === 0 ? (
        <p className="modal-hint">No data sources yet.</p>
      ) : (
        <>
        {!can.delete && (
          <p className="modal-hint" id="source-delete-why">
            Ask an admin or owner to remove a data source.
          </p>
        )}
        <ul className="workflow-list data-list source-list">
          <li className="data-head">
            <span className="conn-name">Source</span>
            <span className="source-type">Type</span>
            <span className="conn-name">Cluster</span>
            <span className="source-label">Secret label</span>
            <span className="row-acts" />
          </li>
          {sources.map((s) => {
            const label = s.secretLabel ?? `sources.connector.dagweave.io/id=${s.id}`;
            return (
              <li key={s.id} className="data-row source-item">
                <span className="conn-name row-name" title={s.name}>
                  {s.name}
                </span>
                <span className="source-type row-mono">{s.type}</span>
                <span className="conn-name row-mono" title={clusterName(s.connectorId)}>
                  {clusterName(s.connectorId)}
                </span>
                <span className="source-label row-mono" title={label}>
                  {label}
                </span>
                <div className="row-acts">
                  <button onClick={() => void copy(label)}>
                    {copied === label ? "Copied" : "Copy label"}
                  </button>
                  <button
                    className="danger"
                    aria-disabled={can.delete ? undefined : true}
                    aria-describedby={can.delete ? undefined : "source-delete-why"}
                    onClick={() =>
                      can.delete &&
                      setConfirming({
                        title: `Remove the data source ${s.name}?`,
                        body: "Test runs stop offering it. The Secret stays in the cluster until you delete it there.",
                        action: "Remove",
                        run: () => remove(s.id),
                      })
                    }
                  >
                    Remove
                  </button>
                </div>
                {added === s.id && (
                  <div className="connector-hint">
                    <p className="modal-hint">
                      Now put this label on a Secret in the connector&apos;s namespace that holds
                      the connection and a read-only credential. The source shows up in test runs
                      once the connector can read it.
                    </p>
                    <pre className="connector-helm">{`kubectl label secret <secret-name> -n <connector-namespace> ${label}`}</pre>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
        </>
      )}

      {confirming && <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />}
    </section>
  );
}
