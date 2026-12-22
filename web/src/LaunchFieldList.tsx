"use client";

import { launchError, selectedOptions, type LaunchField } from "./launchParams";

// The inputs of the launch form, one per workflow parameter: a select for a list of choices,
// a multi-select when the default is a JSON array, else a text box. Shared by the phone's
// start-a-run panel and the editor's Run dialog so the two cannot drift apart.
export function LaunchFieldList({
  fields,
  values,
  touched,
  onChange,
}: {
  fields: LaunchField[];
  values: Record<string, string>;
  // Until the person has edited something, an empty required field is not yet an error.
  touched: boolean;
  onChange: (name: string, next: string) => void;
}) {
  return (
    <>
      {fields.map((f) => {
        const name = f.param.name;
        const value = values[name] ?? "";
        const set = (next: string) => onChange(name, next);
        const err = touched || value !== "" ? launchError(f, value) : null;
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
    </>
  );
}
