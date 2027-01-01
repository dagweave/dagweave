"use client";

import { useEffect, useState } from "react";
import { api, ApiError } from "./api";
import { useDialog } from "./useDialog";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import type { BlueprintEntry, IR, MarketplaceListing } from "./types";

type Tab = "blueprints" | "marketplace";

type Props = {
  onClose: () => void;
  onUseBlueprint: (ir: IR) => Promise<void>;
  // Called after a successful install so the caller can refresh "My Templates".
  onInstalled: () => void;
  // The empty editor, for when there is nothing to pick from.
  onStartFromScratch: () => void;
  // Opens a WorkflowTemplate, a listing or an installed copy, in the template view.
  onView: (name: string) => void;
  hasNodes: boolean;
  // False when the mount probe found no listing at all. The tab is then hidden,
  // because there is genuinely nothing behind it on this deployment.
  hasMarketplace: boolean;
};

// The gallery loads a single bounded page (the server caps this anyway) instead of scanning.
const MARKETPLACE_LIMIT = 200;

// The 8hz categories in their canonical order, for the blueprint tab.
const BLUEPRINT_CATEGORIES = [
  "CI/CD",
  "Data / ETL",
  "ML / AI",
  "Notifications / Alerts",
  "Kubernetes Ops",
  "Git Ops",
  "HTTP / API integration",
  "Scheduled / Cron jobs",
  "Approval / Human-in-the-loop",
  "Fan-out / Map-reduce",
  "Testing",
];

// What each tab holds and who wrote it. Galleries that never said this on
// screen were indistinguishable, so every tab states it before its first row.
const LEAD: Record<Tab, string> = {
  blueprints:
    "Complete workflows written by the Dagweave team. Open one to edit it on the canvas.",
  marketplace:
    "WorkflowTemplates your teams have listed, plus any listed for everyone here. Install one to copy it into this team's WorkflowTemplates.",
};

// Split rows into a Featured section then one per category, categories in
// `order` first and the rest alphabetically after them.
function sections<T>(
  rows: T[],
  order: string[],
  categoryOf: (r: T) => string | undefined,
  featuredOf: (r: T) => boolean,
): [string, T[]][] {
  const byCategory = new Map<string, T[]>();
  for (const r of rows) {
    if (featuredOf(r)) continue;
    const cat = categoryOf(r) || "Other";
    (byCategory.get(cat) ?? byCategory.set(cat, []).get(cat)!).push(r);
  }
  const cats = [...byCategory.keys()].sort((a, b) => {
    const ia = order.indexOf(a);
    const ib = order.indexOf(b);
    if (ia !== -1 && ib !== -1) return ia - ib;
    if (ia !== -1) return -1;
    if (ib !== -1) return 1;
    return a.localeCompare(b);
  });
  const featured = rows.filter(featuredOf);
  const out: [string, T[]][] = featured.length > 0 ? [["Featured", featured]] : [];
  for (const c of cats) out.push([c, byCategory.get(c)!]);
  return out;
}

function matches(query: string, fields: (string | undefined)[]): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return fields.some((f) => (f ?? "").toLowerCase().includes(q));
}

// The single browsable library: everything you can start from or install, behind
// one menu entry with a source tab. Blueprints are whole workflows that replace
// the canvas; marketplace listings are single templates that install into your
// registry. The steps we author stay in the node picker under Catalog, and the
// footer says so, so no source is reachable from two places.
export function LibraryModal({
  onClose,
  onUseBlueprint,
  onInstalled,
  onStartFromScratch,
  onView,
  hasNodes,
  hasMarketplace,
}: Props) {
  const dialog = useDialog(onClose);
  const [tab, setTab] = useState<Tab>("blueprints");
  const [query, setQuery] = useState("");
  const [blueprints, setBlueprints] = useState<BlueprintEntry[] | null>(null);
  // The examples request failed. Its reason stays out of sight: it is a status code, not help.
  const [blueprintsFailed, setBlueprintsFailed] = useState(false);
  const [listings, setListings] = useState<MarketplaceListing[] | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [installed, setInstalled] = useState<Record<string, string>>({});
  const [confirming, setConfirming] = useState<Confirmation | null>(null);

  // Fetch per tab on first visit, so an unvisited tab costs nothing.
  useEffect(() => {
    const fail = (e: unknown) =>
      setError(e instanceof Error ? e.message : String(e));
    if (tab === "blueprints" && blueprints === null && !blueprintsFailed) {
      api
        .blueprints()
        .then(setBlueprints)
        .catch(() => setBlueprintsFailed(true));
    } else if (tab === "marketplace" && listings === null) {
      api
        .marketplaceListings({ limit: MARKETPLACE_LIMIT })
        .then(setListings)
        .catch(fail);
    }
  }, [tab, blueprints, blueprintsFailed, listings]);

  function openBlueprint(entry: BlueprintEntry) {
    if (!hasNodes) {
      void loadBlueprint(entry);
      return;
    }
    setConfirming({
      title: `Replace the canvas with ${entry.title}?`,
      body: "Everything on the canvas is replaced by this blueprint.",
      action: "Replace",
      run: () => loadBlueprint(entry),
    });
  }

  async function loadBlueprint(entry: BlueprintEntry) {
    setBusy(entry.id);
    setError(null);
    try {
      await onUseBlueprint(entry.ir);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function install(listing: MarketplaceListing) {
    setBusy(listing.name);
    setError(null);
    try {
      const res = await api.installListing(listing.name);
      setInstalled((m) => ({ ...m, [listing.name]: res.name }));
      onInstalled();
    } catch (e) {
      if (e instanceof ApiError && e.status === 400) {
        // Self-install: the listing is already the caller's own template.
        setError(e.message);
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusy(null);
    }
  }

  const openable = (
    key: string,
    title: string,
    description: string | undefined,
    pick: () => void,
  ) => (
    <li key={key}>
      <button className="example-item" onClick={pick} disabled={busy !== null}>
        <span className="example-title">{busy === key ? "Loading…" : title}</span>
        {description && <span className="example-desc">{description}</span>}
      </button>
    </li>
  );

  const tabButton = (id: Tab, label: string) => (
    <button
      className={tab === id ? "library-tab active" : "library-tab"}
      aria-pressed={tab === id}
      onClick={() => setTab(id)}
    >
      {label}
    </button>
  );

  let groups: [string, React.ReactNode[]][] = [];
  let loading = false;
  let empty: string | null = null;
  if (tab === "blueprints") {
    loading = blueprints === null && !blueprintsFailed;
    if (blueprintsFailed) {
      empty = "Examples couldn't be loaded. Start from scratch instead, or close this and try again.";
    } else if (blueprints !== null && blueprints.length === 0) {
      empty = "No examples here yet.";
    }
    const rows = (blueprints ?? []).filter((e) =>
      matches(query, [e.title, e.description, e.category, e.id]),
    );
    groups = sections(
      rows,
      BLUEPRINT_CATEGORIES,
      (e) => e.category,
      (e) => !!e.featured,
    ).map(([cat, es]) => [
      cat,
      es.map((e) => openable(e.id, e.title, e.description, () => openBlueprint(e))),
    ]);
  } else {
    loading = listings === null;
    const rows = (listings ?? []).filter((l) => matches(query, [l.base, l.ownerName ?? l.owner]));
    if (!loading && (listings ?? []).length === 0) {
      empty =
        "No marketplace listings yet. Publish a WorkflowTemplate to your team's marketplace to list it here.";
    }
    groups = [
      [
        "",
        rows.map((l) => {
          const done = installed[l.name];
          return (
            <li key={`${l.owner} ${l.name}`}>
              <div className="example-item" style={{ cursor: "default" }}>
                <span className="example-title">{l.base}</span>
                <span className="example-desc">
                  {l.ownerName ? `Published by ${l.ownerName}${l.organisation ? " for your organisation" : ""} · ` : ""}
                  latest v{l.version}
                </span>
                <span className="library-listing-actions">
                  <button title="See its steps before you install it" onClick={() => onView(l.name)}>
                    View
                  </button>
                  {l.own ? (
                    <span className="workspace-shared">Your team&apos;s listing</span>
                  ) : done ? (
                    <span className="library-installed">
                      <span className="workspace-vetted">✓ installed as {done}</span>{" "}
                      Find it under My WorkflowTemplates in the step picker.{" "}
                      <button onClick={() => onView(done)}>Open</button>
                    </span>
                  ) : (
                    <button disabled={busy !== null} onClick={() => void install(l)}>
                      {busy === l.name ? "Installing…" : "Install"}
                    </button>
                  )}
                </span>
              </div>
            </li>
          );
        }),
      ],
    ];
  }
  const total = groups.reduce((n, [, items]) => n + items.length, 0);

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal modal-gallery" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label="Library" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Library</h2>
          <div className="code-actions">
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        {hasMarketplace && (
          <div className="library-tabs">
            {tabButton("blueprints", "Blueprints")}
            {tabButton("marketplace", "Marketplace")}
          </div>
        )}

        <p className="modal-lead">{LEAD[tab]}</p>

        <input
          className="modal-search"
          type="search"
          placeholder="Search the library"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          autoFocus
        />

        {error && <p className="modal-error">{error}</p>}

        <div className="examples-scroll">
          {loading && !empty && (
            <p className="examples-empty" role="status">
              {tab === "blueprints" ? "Loading examples…" : "Loading…"}
            </p>
          )}
          {empty && (
            <p className="examples-empty">
              {empty}
            </p>
          )}
          {empty && tab === "blueprints" && <button onClick={onStartFromScratch}>Start from scratch</button>}
          {!loading && !empty && total === 0 && query.trim() !== "" && (
            <p className="examples-empty">Nothing matches "{query}".</p>
          )}
          {groups.map(([cat, items]) =>
            items.length === 0 ? null : (
              <div key={cat}>
                {cat && <h3 className="examples-heading">{cat}</h3>}
                <ul className="examples-list">{items}</ul>
              </div>
            ),
          )}
        </div>

        <p className="modal-lead">
          Looking for a single step? Find it in the step picker, under Catalog.
        </p>
      </div>

      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}
    </div>
  );
}
