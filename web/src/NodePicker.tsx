"use client";

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useDialog } from "./useDialog";

// The origin of a picker item. Items from different sources can share an `id`
// (a Core node typeId, a catalog id, and a user's template name can all
// coincide), so `source` is the discriminator: it keys React rows and routes
// the pick, making a bare id collision harmless.
export type PickerSource = "core" | "catalog" | "user" | "team" | "trigger";

// One selectable row in the picker. `sub` is a short type/category tag, `hint`
// a one-line description used both for display and for search matching.
export type PickerItem = {
  source: PickerSource;
  id: string;
  // Optional section label. Consecutive items sharing a group render under one
  // header (e.g. "Triggers" then "Steps" on the empty-canvas start picker).
  group?: string;
  label: string;
  sub?: string;
  hint?: string;
  icon?: ReactNode;
  badge?: string;
};

type Props = {
  title: string;
  placeholder?: string;
  items: PickerItem[];
  onPick: (item: PickerItem) => void;
  onClose: () => void;
};

// A searchable, keyboard-driven command palette for choosing a trigger (empty
// canvas) or the next step (the "+" affordance). Items arrive pre-ranked; typing
// filters them, arrow keys move the highlight, Enter picks, Escape closes. This
// is the trigger-first replacement for dragging from the old palette wall.
export function NodePicker({ title, placeholder, items, onPick, onClose }: Props) {
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const dialog = useDialog(onClose);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter((it) =>
      [it.label, it.sub, it.hint].some((s) => s?.toLowerCase().includes(q)),
    );
  }, [items, query]);

  // Keep the highlight in range as the filtered list shrinks.
  useEffect(() => {
    setActive((a) => Math.min(a, Math.max(0, filtered.length - 1)));
  }, [filtered.length]);

  const pick = (i: number) => {
    const it = filtered[i];
    if (it) onPick(it);
  };

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div
        className="node-picker"
        ref={dialog.panel}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") {
            e.preventDefault();
            setActive((a) => Math.min(a + 1, filtered.length - 1));
          } else if (e.key === "ArrowUp") {
            e.preventDefault();
            setActive((a) => Math.max(a - 1, 0));
          } else if (e.key === "Enter") {
            e.preventDefault();
            pick(active);
          } else if (e.key === "Escape") {
            e.preventDefault();
            onClose();
          }
        }}
      >
        <div className="node-picker-head">
          <h2>{title}</h2>
        </div>
        <input
          ref={inputRef}
          className="node-picker-search"
          value={query}
          placeholder={placeholder ?? "Search…"}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
        />
        <ul className="node-picker-list">
          {filtered.length === 0 && (
            <li className="node-picker-empty">No matches.</li>
          )}
          {filtered.map((it, i) => (
            <li key={`${it.source}:${it.id}`}>
              {it.group && it.group !== filtered[i - 1]?.group && (
                <div className="node-picker-group">{it.group}</div>
              )}
              <button
                type="button"
                className={
                  `node-picker-item${i === active ? " active" : ""}`
                }
                // Move, not enter: filtering slides a row under a resting pointer.
                onMouseMove={() => setActive(i)}
                onClick={() => onPick(it)}
              >
                {it.icon && (
                  <span className="node-picker-icon" aria-hidden="true">
                    {it.icon}
                  </span>
                )}
                <span className="node-picker-text">
                  <span className="node-picker-label">
                    <span className="node-picker-name">{it.label}</span>
                    {it.sub && <span className="node-picker-sub">{it.sub}</span>}
                    {it.badge && (
                      <span className="node-picker-badge">{it.badge}</span>
                    )}
                  </span>
                  {it.hint && (
                    <span className="node-picker-hint">{it.hint}</span>
                  )}
                </span>
              </button>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
