// Pure helpers behind the "test with sample data" panel: they
// map a pasted sample record onto a workflow's declared parameters by name-match, so
// the panel can pre-fill the values a test run is launched with. Kept free of React
// so the mapping is trivially testable in isolation.

import type { WorkflowParam } from "./types";

// Where a resolved test-param value came from: a matching key in the pasted sample,
// or the parameter's own declared default when the sample had no such key.
export type PrefillSource = "sample" | "default";

// One row of the panel's "this workflow's inputs" table: the declared parameter's
// name, the value the test run will use, and that value's provenance.
export type PrefillRow = {
  name: string;
  value: string;
  source: PrefillSource;
};

// stringifySampleValue renders a parsed JSON value as the string an Argo parameter
// always carries (spec.arguments.parameters values are strings): a string passes
// through, null/number/boolean become their literal, and an object/array becomes
// compact JSON.
export function stringifySampleValue(v: unknown): string {
  if (typeof v === "string") return v;
  if (v === null || v === undefined) return "";
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  return JSON.stringify(v);
}

// prefillTestParams maps a workflow's declared parameters onto the values a test run
// should use, drawing each from a matching top-level key in the sample (stringified)
// or falling back to the parameter's declared default. Row order follows the declared
// parameters, so the table is stable as the sample changes.
export function prefillTestParams(
  declared: WorkflowParam[],
  sample: Record<string, unknown>,
): PrefillRow[] {
  return declared.map((p) => {
    if (Object.prototype.hasOwnProperty.call(sample, p.name)) {
      return { name: p.name, value: stringifySampleValue(sample[p.name]), source: "sample" };
    }
    return { name: p.name, value: p.value ?? "", source: "default" };
  });
}

// unusedSampleKeys returns the top-level sample keys that match no declared
// parameter. The panel shows them as a hint that the workflow may need to expose
// that input as a {{workflow.parameters.*}} parameter to be testable.
export function unusedSampleKeys(
  declared: WorkflowParam[],
  sample: Record<string, unknown>,
): string[] {
  const names = new Set(declared.map((p) => p.name));
  return Object.keys(sample).filter((k) => !names.has(k));
}

// The parsed form of the pasted sample text: an object to map from, or an error the
// panel shows next to the textarea. Empty text is valid and yields an empty object
// (every param then resolves to its default).
export type ParsedSample = { obj: Record<string, unknown>; error: null } | { obj: null; error: string };

// parseSampleObject parses the pasted text as a top-level JSON object. Only an object
// maps to named parameters, so a JSON array/scalar is rejected with a clear message.
export function parseSampleObject(text: string): ParsedSample {
  const trimmed = text.trim();
  if (trimmed === "") return { obj: {}, error: null };
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return { obj: null, error: "Not valid JSON" };
  }
  if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
    return { obj: null, error: "Sample must be a JSON object" };
  }
  return { obj: parsed as Record<string, unknown>, error: null };
}
