"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import type { Source, SourceItem } from "./types";
import { unreadNotice } from "./unreadNotice";

const SOURCES_UNREAD = unreadNotice(
  "your data sources",
  "an account with none registered",
  "Try again in a minute.",
);

type Props = {
  // Called with one selected item's full field set, to drop into the test-run
  // param map (state B) exactly like a pasted sample.
  onPick: (fields: Record<string, unknown>) => void;
  // Opens Settings, Clusters on its data source form.
  onAddSource?: () => void;
};

// SourcePicker is the "From a connected source" mode of the test-run panel.
// It mirrors the ImportModal "From cluster"
// picker: a source dropdown, a paged item list with single-select, "Load more" via
// cursor, and "Use this item", which fetches the picked item's full fields and
// hands them back to the panel to pre-fill the param table.
//
// Sources are filtered to those bound to an online connector: a source is only
// readable through its connector, so an offline connector's sources cannot answer.
export function SourcePicker({ onPick, onAddSource }: Props) {
  // null while the source+connector lookup is in flight; [] once resolved-empty.
  const [sources, setSources] = useState<Source[] | null>(null);
  // A third state, because [] is ambiguous.
  const [sourcesUnread, setSourcesUnread] = useState(false);
  const [sourceId, setSourceId] = useState("");

  const [items, setItems] = useState<SourceItem[]>([]);
  const [cursor, setCursor] = useState(""); // next page cursor; "" when exhausted
  const [selected, setSelected] = useState(""); // picked item id

  const [loading, setLoading] = useState(false); // first-page / source-switch load
  const [loadingMore, setLoadingMore] = useState(false);
  const [fetching, setFetching] = useState(false); // "Use this item" fetch
  const [error, setError] = useState<string | null>(null);

  // Discover the caller's sources on mount, keeping only those whose connector is
  // online. A failed lookup says so, so that empty keeps meaning empty.
  useEffect(() => {
    let live = true;
    Promise.all([api.listSources(), api.listConnectors()])
      .then(([srcs, conns]) => {
        if (!live) return;
        const online = new Set(
          conns.filter((c) => c.status === "online").map((c) => c.id),
        );
        const usable = srcs.filter((s) => online.has(s.connectorId));
        setSources(usable);
        if (usable.length > 0) setSourceId(usable[0].id);
      })
      .catch(() => live && setSourcesUnread(true));
    return () => {
      live = false;
    };
  }, []);

  // Load the first page whenever the selected source changes (including the
  // initial pick). Switching sources abandons the prior list and selection.
  useEffect(() => {
    if (!sourceId) return;
    let live = true;
    setLoading(true);
    setError(null);
    setItems([]);
    setCursor("");
    setSelected("");
    api
      .sourceItems(sourceId, "")
      .then((res) => {
        if (!live) return;
        setItems(res.items);
        setCursor(res.nextCursor);
      })
      .catch((e) => live && setError(e instanceof Error ? e.message : String(e)))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
  }, [sourceId]);

  async function loadMore() {
    if (!sourceId || !cursor) return;
    setLoadingMore(true);
    setError(null);
    try {
      const res = await api.sourceItems(sourceId, cursor);
      setItems((prev) => [...prev, ...res.items]);
      setCursor(res.nextCursor);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoadingMore(false);
    }
  }

  async function useItem() {
    if (!sourceId || !selected) return;
    setFetching(true);
    setError(null);
    try {
      const res = await api.sourceItem(sourceId, selected);
      onPick(res.item);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setFetching(false);
    }
  }

  if (sourcesUnread) {
    return (
      <p className="trp-source-error" data-testid="source-unread">
        {SOURCES_UNREAD}
      </p>
    );
  }
  if (sources === null) {
    return <p className="trp-source-hint">Loading sources…</p>;
  }
  if (sources.length === 0) {
    return (
      <p className="trp-source-hint">
        No data sources on a connected cluster yet.{" "}
        {onAddSource ? (
          <button type="button" className="link-button" onClick={onAddSource}>
            Add a data source
          </button>
        ) : (
          "Add one in Settings, Clusters"
        )}{" "}
        to pick a sample record from it.
      </p>
    );
  }

  return (
    <div className="trp-source-picker">
      <label className="trp-label" htmlFor="trp-source-select">
        Source
      </label>
      <select
        id="trp-source-select"
        className="trp-source-select"
        value={sourceId}
        onChange={(e) => setSourceId(e.target.value)}
      >
        {sources.map((s) => (
          <option key={s.id} value={s.id}>
            {s.name} ({s.type})
          </option>
        ))}
      </select>

      <div className="trp-source-listhead">Pick one item to test with:</div>
      {loading ? (
        <p className="trp-source-hint">Loading items…</p>
      ) : items.length === 0 && !error ? (
        // A failed first page clears the list too, so this would claim the source is empty above the reason it is not.
        <p className="trp-source-hint">No items found in this source.</p>
      ) : (
        <ul className="trp-source-list">
          {items.map((it) => (
            <li key={it.id}>
              <label className="trp-source-item">
                <input
                  type="radio"
                  name="trp-source-item"
                  checked={selected === it.id}
                  onChange={() => setSelected(it.id)}
                />
                <span className="trp-source-item-preview">
                  {previewText(it)}
                </span>
              </label>
            </li>
          ))}
        </ul>
      )}

      {cursor !== "" && !loading && (
        <button
          type="button"
          className="trp-source-more"
          onClick={loadMore}
          disabled={loadingMore}
        >
          {loadingMore ? "Loading…" : "Load more"}
        </button>
      )}

      <div className="trp-source-foot">
        <button
          type="button"
          className="primary trp-source-use"
          onClick={useItem}
          disabled={!selected || fetching}
        >
          {fetching ? (
            <>
              <span className="trp-spinner" aria-hidden="true" /> Fetching…
            </>
          ) : (
            "Use this item →"
          )}
        </button>
      </div>

      {/* Fetching a full row goes to the live connector and can take a few seconds;
          keep the user informed so it doesn't read
          as a hang. */}
      {fetching && (
        <p className="trp-source-hint" aria-live="polite">
          Fetching the item from your cluster…
        </p>
      )}

      {error && <p className="trp-source-error">{error}</p>}
    </div>
  );
}

// previewText renders an item's thin preview columns as "k=v  k=v", the id first
// so rows are visually anchored by their key.
function previewText(it: SourceItem): string {
  const parts = [`id=${it.id}`];
  for (const [k, v] of Object.entries(it.preview)) parts.push(`${k}=${v}`);
  return parts.join("   ");
}
