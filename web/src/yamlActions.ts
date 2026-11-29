// Small helpers for grabbing the generated YAML.

import { parse, parseAllDocuments, stringify } from "yaml";

// Given a full compiled one-node workflow document, return just the selected
// node's own task and template block(s) as YAML. The task comes out of the
// synthesized entrypoint wrapper (the template whose name equals spec.entrypoint),
// because that is where the step's arguments live. The wrapper itself is dropped,
// so the view covers the step and not the whole document.
//
// Falls back to the full document if parsing fails or the shape is unexpected.
export function extractNodeTemplates(fullYaml: string): string {
  let doc: unknown;
  try {
    doc = parse(fullYaml);
  } catch {
    return fullYaml;
  }
  if (!doc || typeof doc !== "object") return fullYaml;
  const spec = (doc as Record<string, unknown>).spec;
  if (!spec || typeof spec !== "object") return fullYaml;
  const s = spec as Record<string, unknown>;
  const templates = s.templates;
  if (!Array.isArray(templates) || templates.length === 0) return fullYaml;

  const entrypoint =
    typeof s.entrypoint === "string" ? s.entrypoint : undefined;
  const wrapper = templates.find(
    (t) => t && typeof t === "object" && (t as Record<string, unknown>).name === entrypoint,
  ) as Record<string, unknown> | undefined;
  // A bare leaf entrypoint is the step's own template and has no task to lift.
  const task = firstTask(wrapper);

  try {
    if (!task) return stringify(templates);
    const kept = templates.filter((t) => t !== wrapper);
    return stringify(kept.length ? { task, templates: kept } : { task });
  } catch {
    return fullYaml;
  }
}

function firstTask(t: Record<string, unknown> | undefined): unknown {
  const dag = t?.dag as { tasks?: unknown[] } | undefined;
  if (Array.isArray(dag?.tasks) && dag.tasks.length) return dag.tasks[0];
  const steps = t?.steps as unknown[][] | undefined;
  if (Array.isArray(steps) && Array.isArray(steps[0]) && steps[0].length) return steps[0][0];
  return undefined;
}

export async function copyText(text: string): Promise<void> {
  await navigator.clipboard.writeText(text);
}

export function downloadYaml(text: string, filename: string): void {
  const blob = new Blob([text], { type: "text/yaml;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

export function yamlFilename(name: string): string {
  const base =
    name
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "") || "workflow";
  return `${base}.yaml`;
}

// The templates a compiled workflow's exit handler and hooks run, as YAML, keyed
// "onExit" and by hook event. Read off the compiled document because the
// compiler may rename a template, and spec.onExit follows the rename.
export function lifecycleTemplateYaml(fullYaml: string): Record<string, string> {
  const out: Record<string, string> = {};
  try {
    for (const d of parseAllDocuments(fullYaml)) {
      const spec = (d.toJS() as { spec?: Record<string, unknown> } | null)?.spec;
      if (!spec || !Array.isArray(spec.templates)) continue;
      const body = (name: unknown) => {
        const t = (spec.templates as { name?: unknown }[]).find((x) => x?.name === name);
        return t ? stringify(t) : "";
      };
      if (spec.onExit) out.onExit = body(spec.onExit);
      for (const [ev, h] of Object.entries((spec.hooks ?? {}) as Record<string, { template?: unknown }>)) {
        if (h?.template) out[`hook:${ev}`] = body(h.template);
      }
      break;
    }
  } catch {
    /* an unparseable document has no templates to show */
  }
  return out;
}
