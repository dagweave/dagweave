"use client";

import { useState } from "react";
import type { AvailableOutput } from "../types";

// The faithful-import leaf node types that carry their template's declared I/O in
// config (config.outputs), so an author can declare an output that becomes a
// wireable port. Mirrors the backend registry.DeclaredPorts coverage.
export const DECLARABLE_OUTPUT_TYPES = new Set([
  "container",
  "script",
  "resource",
  "http",
  "data",
]);

// insertToken appends an interpolation token to a reference field's current
// value, adding a separating space when the field already has content, so picking
// "<step> -> <field>" for a `when` like `... == heads` lands the token where the
// author continues typing, and fills an empty field outright.
export function insertToken(current: string | undefined, token: string): string {
  const c = current ?? "";
  if (!c.trim()) return token;
  return c.endsWith(" ") ? c + token : `${c} ${token}`;
}

// StepOutputPicker is the "use the output of step X" control: a dropdown of
// upstream steps' outputs that, on pick, hands back the exact Argo token, so an
// author references data by choosing "<step> -> <field>" and does not hand-type
// {{tasks.x.outputs.parameters.y}}. Says so when no step runs before this one, and
// renders nothing when those that do have no outputs.
export function StepOutputPicker({
  outputs,
  noneBefore,
  onPick,
}: {
  outputs: AvailableOutput[];
  noneBefore: boolean;
  onPick: (token: string) => void;
}) {
  if (noneBefore) return <p className="foreach-hint">No step runs before this one. Connect one first.</p>;
  if (outputs.length === 0) return null;
  return (
    <select
      className="step-output-picker"
      value=""
      aria-label="Use the output of a previous step"
      onChange={(e) => {
        const v = e.target.value;
        if (v) onPick(v);
        e.currentTarget.selectedIndex = 0;
      }}
    >
      <option value="">Use a previous step's output…</option>
      {outputs.map((o) => (
        <option key={`${o.nodeId}:${o.port}`} value={o.token}>
          {o.fieldLabel}
        </option>
      ))}
    </select>
  );
}

export type DeclaredOutParam = { name: string; valueFrom?: { path?: string } };
export type DeclaredOutArtifact = { name: string; path?: string };
export type DeclaredOutputs = {
  parameters?: DeclaredOutParam[];
  artifacts?: DeclaredOutArtifact[];
};

// DeclaredOutputsEditor lets an author declare an output a step produces: a
// value (parameter, captured from a file path) or a file (artifact), written into
// config.outputs. App recomputes the node's ports on config change, so the
// declared output appears as a wireable output port on the canvas.
export function DeclaredOutputsEditor({
  config,
  onChange,
}: {
  config: Record<string, unknown>;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const outputs = (config.outputs ?? {}) as DeclaredOutputs;
  const params = outputs.parameters ?? [];
  const arts = outputs.artifacts ?? [];
  const [lane, setLane] = useState<"parameter" | "artifact">("parameter");
  const [name, setName] = useState("");
  const [path, setPath] = useState("");

  const commit = (
    nextParams: DeclaredOutParam[],
    nextArts: DeclaredOutArtifact[],
  ) => {
    const next: DeclaredOutputs = {};
    if (nextParams.length) next.parameters = nextParams;
    if (nextArts.length) next.artifacts = nextArts;
    const nextConfig = { ...config };
    if (next.parameters || next.artifacts) nextConfig.outputs = next;
    else delete nextConfig.outputs;
    onChange(nextConfig);
  };

  const add = () => {
    const n = name.trim();
    if (!n) return;
    // Named after the output, so two outputs left blank never read the same file.
    const p = path.trim() || `/tmp/${n}`;
    if (lane === "parameter")
      commit([...params, { name: n, valueFrom: { path: p } }], arts);
    else commit(params, [...arts, { name: n, path: p }]);
    setName("");
    setPath("");
  };

  return (
    <div className="declared-outputs">
      {(params.length > 0 || arts.length > 0) && (
        <div className="params-rows">
          {params.map((p, i) => (
            <div className="raw-child-row" key={`p${i}`}>
              <span className="raw-child-name" title={p.name}>
                {p.name} <em>(value)</em>
              </span>
              <button
                type="button"
                className="declared-output-remove"
                aria-label={`Remove output ${p.name}`}
                onClick={() =>
                  commit(
                    params.filter((_, x) => x !== i),
                    arts,
                  )
                }
              >
                Remove
              </button>
            </div>
          ))}
          {arts.map((a, i) => (
            <div className="raw-child-row" key={`a${i}`}>
              <span className="raw-child-name" title={a.name}>
                {a.name} <em>(file)</em>
              </span>
              <button
                type="button"
                className="declared-output-remove"
                aria-label={`Remove output ${a.name}`}
                onClick={() =>
                  commit(
                    params,
                    arts.filter((_, x) => x !== i),
                  )
                }
              >
                Remove
              </button>
            </div>
          ))}
        </div>
      )}
      <div className="declared-output-add">
        <select
          className="foreach-select"
          value={lane}
          aria-label="Output kind"
          onChange={(e) => setLane(e.target.value as "parameter" | "artifact")}
        >
          <option value="parameter">A value (parameter)</option>
          <option value="artifact">A file (artifact)</option>
        </select>
        <input
          className="foreach-items"
          value={name}
          placeholder="output name, e.g. sha"
          onChange={(e) => setName(e.target.value)}
        />
        <input
          className="foreach-items"
          value={path}
          aria-label="File the step writes this to"
          placeholder={`file the step writes it to (default /tmp/${name.trim() || "<name>"})`}
          onChange={(e) => setPath(e.target.value)}
        />
        <button
          type="button"
          className="declared-output-add-btn"
          disabled={!name.trim()}
          onClick={add}
        >
          Add output
        </button>
      </div>
      <p className="foreach-hint">
        Your step must write the value to this file. Leave it blank to use
        /tmp/ followed by the output name.
      </p>
    </div>
  );
}

// A template for the exit handler or a hook, picked from the workflow's own. A
// name it doesn't have stays listed, so opening the panel never drops it.
// Without names nothing is known, and the current value is the only choice.
export function TemplatePick({
  label,
  value,
  names,
  onChange,
}: {
  label: string;
  value: string | undefined;
  names?: string[];
  onChange: (name: string | undefined) => void;
}) {
  const unknown = !!value && !names?.includes(value);
  return (
    <select aria-label={label} value={value ?? ""} onChange={(e) => onChange(e.target.value || undefined)}>
      <option value="">None</option>
      {unknown && (
        <option value={value}>{names ? `${value} (not in this workflow)` : value}</option>
      )}
      {(names ?? []).map((n) => (
        <option key={n} value={n}>
          {n}
        </option>
      ))}
    </select>
  );
}

// The chosen template's body, as the compiled workflow has it.
export function TemplateBody({ name, names, body }: { name?: string; names?: string[]; body?: string }) {
  if (!name) return null;
  if (names && !names.includes(name)) {
    return (
      <p className="foreach-hint">
        This workflow has no template called <code>{name}</code>, so Argo will refuse it.
      </p>
    );
  }
  if (!body) return <p className="foreach-hint">Its YAML shows here once the workflow compiles.</p>;
  return (
    <details className="raw-detail" key={name}>
      <summary>Show {name}&apos;s YAML</summary>
      <pre>{body}</pre>
    </details>
  );
}
