"use client";

// The values one step passes to the template it runs: Argo's task arguments.
// A raw or subflow step keeps them verbatim on the node, a reference step with
// no schema keeps its literal ones in config.params.
import { focusNewRow } from "./focusNewRow";
import { stringify as stringifyYaml } from "yaml";
import { ExpressionField } from "./ExpressionField";
import type { PastRun } from "./pastRunValues";
import type { ExpressionScope } from "./types";

export type ArgoParam = { name?: string; value?: unknown; [k: string]: unknown };
export type ArgoArgs = {
  parameters?: ArgoParam[];
  artifacts?: { name?: string; [k: string]: unknown }[];
  [k: string]: unknown;
};

// The Argo arguments block a raw or subflow node carries, or an empty one.
export function argoArgs(v: unknown): ArgoArgs {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as ArgoArgs) : {};
}

// A reference step's literal params, as the parameter list the rows edit.
export function paramsFromMap(m: unknown): ArgoParam[] {
  if (!m || typeof m !== "object") return [];
  return Object.entries(m as Record<string, unknown>).map(([name, value]) => ({
    name,
    value: value == null ? "" : String(value),
  }));
}

export function mapFromParams(ps: ArgoParam[]): Record<string, string> {
  return Object.fromEntries(ps.map((p) => [p.name ?? "", editableValue(p) ?? ""]));
}

// The text a row edits, or undefined when the value comes from somewhere else.
function editableValue(p: ArgoParam): string | undefined {
  if (p.value === undefined) return p.valueFrom === undefined ? "" : undefined;
  return typeof p.value === "string" ? p.value : JSON.stringify(p.value);
}

// Everything but the name, for a value the rows only show.
function sourceText(v: Record<string, unknown>): string {
  const { name: _name, ...rest } = v;
  try {
    return stringifyYaml(rest, { lineWidth: 0 }).trim();
  } catch {
    return JSON.stringify(rest);
  }
}

type ExprProps = {
  scope: ExpressionScope;
  dark: boolean;
  loadPastRun?: () => Promise<PastRun | null>;
  defaults: Record<string, string>;
  onRunAfter?: (step: string) => void;
};

export function StepArguments({
  params,
  artifacts,
  onChange,
  exprProps,
}: {
  params: ArgoParam[];
  artifacts?: ArgoArgs["artifacts"];
  // Absent when the panel is read-only.
  onChange?: (next: ArgoParam[]) => void;
  exprProps: ExprProps;
}) {
  const set = (i: number, p: ArgoParam) =>
    onChange?.(params.map((x, idx) => (idx === i ? p : x)));
  const unnamed = params.some((p) => !p.name);
  return (
    <div className="params-rows step-args">
      {params.length === 0 && !artifacts?.length && (
        <p className="empty">This step passes no arguments.</p>
      )}
      {params.map((p, i) => {
        const value = editableValue(p);
        return (
          <div className="params-row step-arg-row" key={i}>
            <input
              className="params-name params-name-wide"
              aria-label="Argument name"
              value={p.name ?? ""}
              placeholder="name"
              readOnly={!onChange}
              onChange={(e) => set(i, { ...p, name: e.target.value })}
            />
            {onChange && (
              <button
                className="params-remove"
                title="Remove argument"
                onClick={() => onChange(params.filter((_, idx) => idx !== i))}
              >
                ×
              </button>
            )}
            {value === undefined ? (
              <pre className="step-arg-from" title="Set in the step's YAML">
                {sourceText(p)}
              </pre>
            ) : onChange ? (
              <ExpressionField
                kind="value"
                label={`Value of ${p.name || "this argument"}`}
                value={value}
                placeholder="value"
                onChange={(v) => set(i, { ...p, value: v })}
                {...exprProps}
              />
            ) : (
              <input className="foreach-items" aria-label={`Value of ${p.name}`} value={value} readOnly />
            )}
          </div>
        );
      })}
      {artifacts?.map((a, i) => (
        <div className="params-row step-arg-row" key={`a${i}`}>
          <span className="params-name params-name-wide step-arg-file">{a.name || "(file)"}</span>
          <pre className="step-arg-from" title="A file argument, set in the step's YAML">
            {sourceText(a)}
          </pre>
        </div>
      ))}
      {onChange && (
        <button
          className="insp-add-param"
          disabled={unnamed}
          title={unnamed ? "Name the empty argument first" : undefined}
          onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
          onClick={() => onChange([...params, { name: "", value: "" }])}
        >
          Add argument
        </button>
      )}
    </div>
  );
}
