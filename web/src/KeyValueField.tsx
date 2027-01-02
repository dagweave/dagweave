"use client";

import { focusNewRow } from "./focusNewRow";
import { useState } from "react";
import type { FieldProps } from "@rjsf/utils";

// rjsf custom Field for a string-to-string map (an object with
// additionalProperties: string, e.g. nodeSelector / labels / annotations).
// rjsf's default additionalProperties UI is clunky; this renders plain
// key/value rows with add/remove. Bound via ui:field, not ui:widget: widgets
// are for scalar leaves, Fields own object rendering.
//
// Entries are held in local state (seeded once from formData) so editing a key
// doesn't reorder or remount rows mid-keystroke. Empty-key rows are dropped from
// the emitted object; a later duplicate key wins.
type Entry = { k: string; v: string };

export function KeyValueField({
  formData,
  schema,
  readonly,
  disabled,
  onChange,
}: FieldProps) {
  const initial = formData ?? {};
  const [entries, setEntries] = useState<Entry[]>(() =>
    Object.entries(initial as Record<string, string>).map(([k, v]) => ({
      k,
      v: String(v),
    })),
  );

  const locked = readonly || disabled;

  function push(next: Entry[]) {
    setEntries(next);
    const obj: Record<string, string> = {};
    for (const { k, v } of next) {
      if (k.trim() !== "") obj[k] = v;
    }
    // Empty path: replace this field's whole value with the rebuilt map.
    onChange(obj, []);
  }

  const title = schema.title;

  return (
    <div className="kv-field">
      {title && <label className="kv-label">{title}</label>}
      <div className="kv-rows">
        {entries.map((e, i) => (
          <div className="kv-row" key={i}>
            <input
              className="kv-key"
              placeholder="key"
              value={e.k}
              disabled={locked}
              onChange={(ev) =>
                push(entries.map((x, j) => (j === i ? { ...x, k: ev.target.value } : x)))
              }
            />
            <input
              className="kv-val"
              placeholder="value"
              value={e.v}
              disabled={locked}
              onChange={(ev) =>
                push(entries.map((x, j) => (j === i ? { ...x, v: ev.target.value } : x)))
              }
            />
            <button
              type="button"
              className="kv-remove"
              aria-label="Remove"
              disabled={locked}
              onClick={() => push(entries.filter((_, j) => j !== i))}
            >
              ×
            </button>
          </div>
        ))}
      </div>
      {!locked && (
        <button
          type="button"
          className="kv-add"
          onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
          onClick={() => push([...entries, { k: "", v: "" }])}
        >
          + Add
        </button>
      )}
    </div>
  );
}
