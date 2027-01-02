"use client";

import { focusNewRow } from "../focusNewRow";
import { useEffect, useState } from "react";
import type { ResourceClaim } from "../types";

// ResourcesGrid renders the 2x2 CPU/memory request+limit inputs shared by the
// raw container and script overlays.
export function ResourcesGrid({
  resources,
  onPatch,
}: {
  resources: Record<string, unknown>;
  onPatch: (bucket: "requests" | "limits", key: string, value: string) => void;
}) {
  const val = (bucket: "requests" | "limits", key: string) => {
    const b = resources[bucket] as Record<string, unknown> | undefined;
    const v = b?.[key];
    return typeof v === "string" ? v : "";
  };
  const cells: Array<["requests" | "limits", string, string, string]> = [
    ["requests", "cpu", "CPU request", "e.g. 100m"],
    ["requests", "memory", "Memory request", "e.g. 64Mi"],
    ["limits", "cpu", "CPU limit", "e.g. 500m"],
    ["limits", "memory", "Memory limit", "e.g. 128Mi"],
  ];
  return (
    <div className="raw-res-grid">
      {cells.map(([bucket, key, label, ph]) => (
        <label key={label}>
          <span>{label}</span>
          <input
            value={val(bucket, key)}
            placeholder={ph}
            onChange={(e) => onPatch(bucket, key, e.target.value)}
          />
        </label>
      ))}
    </div>
  );
}

// ResourceClaimRows renders the name / kind / reference rows shared by the
// workflow-level Resource claims section and the raw node's overlay.
export function ResourceClaimRows({
  claims,
  onChange,
}: {
  claims: ResourceClaim[];
  onChange: (next: ResourceClaim[]) => void;
}) {
  return (
    <>
      {claims.length === 0 ? (
        <p className="empty">No resource claims yet.</p>
      ) : (
        <div className="params-rows">
          {claims.map((c, i) => {
            // Which key is PRESENT picks the mode; an empty one is a row still being typed.
            const byTemplate = c.resourceClaimName === undefined;
            const patchClaim = (nc: Partial<ResourceClaim>) =>
              onChange(claims.map((x, idx) => (idx === i ? { ...x, ...nc } : x)));
            return (
              <div className="params-row" key={i}>
                <input
                  className="params-name"
                  value={c.name}
                  placeholder="name"
                  onChange={(e) => patchClaim({ name: e.target.value })}
                />
                <select
                  value={byTemplate ? "template" : "existing"}
                  onChange={(e) =>
                    patchClaim(
                      e.target.value === "template"
                        ? {
                            resourceClaimTemplateName: c.resourceClaimName ?? "",
                            resourceClaimName: undefined,
                          }
                        : {
                            resourceClaimName: c.resourceClaimTemplateName ?? "",
                            resourceClaimTemplateName: undefined,
                          },
                    )
                  }
                >
                  <option value="template">Claim template</option>
                  <option value="existing">Existing claim</option>
                </select>
                <input
                  className="params-value"
                  value={
                    (byTemplate
                      ? c.resourceClaimTemplateName
                      : c.resourceClaimName) ?? ""
                  }
                  placeholder={byTemplate ? "template name" : "claim name"}
                  onChange={(e) =>
                    patchClaim(
                      byTemplate
                        ? { resourceClaimTemplateName: e.target.value }
                        : { resourceClaimName: e.target.value },
                    )
                  }
                />
                <button
                  className="params-remove"
                  title="Remove resource claim"
                  onClick={() => onChange(claims.filter((_, idx) => idx !== i))}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
      )}
      <button
        className="insp-add-param"
        onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
        onClick={() =>
          onChange([...claims, { name: "", resourceClaimTemplateName: "" }])
        }
      >
        Add resource claim
      </button>
    </>
  );
}

// A compact key/value map editor for the hand-written settings form (podGC
// label selector today; reusable for other label maps). Local row state keeps
// rows stable while typing; empty-key rows are dropped from the emitted map.
export function MapRows({
  value,
  onChange,
  keyPlaceholder = "key",
  valPlaceholder = "value",
}: {
  value?: Record<string, string>;
  onChange: (m: Record<string, string> | undefined) => void;
  keyPlaceholder?: string;
  valPlaceholder?: string;
}) {
  const [rows, setRows] = useState<{ k: string; v: string }[]>(() =>
    Object.entries(value ?? {}).map(([k, v]) => ({ k, v: String(v) })),
  );
  // Reseed when the external value diverges from what our rows produce (for example
  // an imported workflow) without fighting in-progress typing: during typing the two
  // agree, since we set `value` from these rows.
  const external = JSON.stringify(value ?? {});
  useEffect(() => {
    const cur: Record<string, string> = {};
    for (const { k, v } of rows) if (k.trim()) cur[k.trim()] = v;
    if (JSON.stringify(cur) !== external)
      setRows(Object.entries(value ?? {}).map(([k, v]) => ({ k, v: String(v) })));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external]);
  const push = (next: { k: string; v: string }[]) => {
    setRows(next);
    const m: Record<string, string> = {};
    for (const { k, v } of next) if (k.trim()) m[k.trim()] = v;
    onChange(Object.keys(m).length ? m : undefined);
  };
  return (
    <div className="params-rows">
      {rows.map((r, i) => (
        <div className="params-row" key={i}>
          <input
            className="params-name"
            placeholder={keyPlaceholder}
            value={r.k}
            onChange={(e) =>
              push(rows.map((x, j) => (j === i ? { ...x, k: e.target.value } : x)))
            }
          />
          <input
            className="params-value"
            placeholder={valPlaceholder}
            value={r.v}
            onChange={(e) =>
              push(rows.map((x, j) => (j === i ? { ...x, v: e.target.value } : x)))
            }
          />
          <button
            className="params-remove"
            title="Remove"
            onClick={() => push(rows.filter((_, j) => j !== i))}
          >
            ×
          </button>
        </div>
      ))}
      <button
        className="insp-add-param"
        onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
        onClick={() => push([...rows, { k: "", v: "" }])}
      >
        + Add
      </button>
    </div>
  );
}

// A compact string-list editor for the hand-written settings form (dnsConfig
// nameservers/searches). Arrays are index-keyed so editing in place is stable
// without local state; an empty list emits undefined.
export function StringList({
  value,
  onChange,
  placeholder,
}: {
  value?: string[];
  onChange: (v: string[] | undefined) => void;
  placeholder?: string;
}) {
  const items = value ?? [];
  const set = (next: string[]) => onChange(next.length ? next : undefined);
  return (
    <div className="params-rows">
      {items.map((it, i) => (
        <div className="params-row" key={i}>
          <input
            value={it}
            placeholder={placeholder}
            onChange={(e) =>
              set(items.map((x, j) => (j === i ? e.target.value : x)))
            }
          />
          <button
            className="params-remove"
            title="Remove"
            onClick={() => set(items.filter((_, j) => j !== i))}
          >
            ×
          </button>
        </div>
      ))}
      <button
        className="insp-add-param"
        onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
        onClick={() => set([...items, ""])}
      >
        + Add
      </button>
    </div>
  );
}
