import type { WorkflowParam } from "./types";

// A workflow setting that binds a parameter to a regular expression. Argo has no
// pattern field, so the rule rides in the workflow's annotations next to the params.
export const PATTERN_ANNOTATION = "ui.dagweave.com/pattern.";

export type LaunchField = {
  param: WorkflowParam;
  kind: "text" | "enum" | "array";
  required: boolean;
  options: string[];
  pattern?: string;
};

// A parameter whose default is a JSON array and which lists its choices takes several of them.
function arrayDefault(p: WorkflowParam): boolean {
  if (!p.enum?.length || p.value === undefined) return false;
  try {
    return Array.isArray(JSON.parse(p.value));
  } catch {
    return false;
  }
}

// Every parameter the launch form shows, each starting at its default. `required` marks
// the ones Argo cannot submit without a value; the rest can be left as they are.
export function launchFields(params: WorkflowParam[], annotations?: Record<string, string>): LaunchField[] {
  const out: LaunchField[] = [];
  for (const p of params) {
    const required = p.value === undefined && !p.valueFrom;
    const pattern = annotations?.[PATTERN_ANNOTATION + p.name] || undefined;
    const options = p.enum ?? [];
    const kind = arrayDefault(p) ? "array" : options.length > 0 ? "enum" : "text";
    out.push({ param: p, kind, required, options, pattern });
  }
  return out;
}

// What the form starts each field at: the workflow's own default.
export function launchDefaults(fields: LaunchField[]): Record<string, string> {
  return Object.fromEntries(fields.map((f) => [f.param.name, f.param.value ?? ""]));
}

// The params a run carries: what the form holds, minus a field with no default left empty,
// which would otherwise override a ConfigMap the parameter reads its value from.
export function launchValues(fields: LaunchField[], values: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) {
    const v = values[f.param.name] ?? "";
    if (v !== "" || f.param.value !== undefined) out[f.param.name] = v;
  }
  return out;
}

export function selectedOptions(value: string): string[] {
  try {
    const v: unknown = JSON.parse(value);
    return Array.isArray(v) ? v.map(String) : [];
  } catch {
    return [];
  }
}

// The reason a value would be refused, or null when it is fine to submit.
export function launchError(f: LaunchField, value: string): string | null {
  if (f.kind === "array") {
    const picked = selectedOptions(value);
    if (f.required && picked.length === 0) return "Pick at least one.";
    const bad = picked.find((v) => !f.options.includes(v));
    return bad === undefined ? null : `"${bad}" isn't one of the choices.`;
  }
  if (value.trim() === "") return f.required ? "A value is needed." : null;
  if (f.kind === "enum" && !f.options.includes(value)) return "Pick one of the choices.";
  if (f.pattern) {
    let re: RegExp | null = null;
    try {
      re = new RegExp(`^(?:${f.pattern})$`);
    } catch {
      // A rule that is not a regular expression cannot refuse anything.
    }
    if (re && !re.test(value)) return `Has to match ${f.pattern}`;
  }
  return null;
}
