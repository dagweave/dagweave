// The names, completions and snippets the expression builder offers on one
// step. Pure, so the editor and the Try it panel read the same list.
import type { ExpressionKind, ExpressionScope, ExpressionVocabulary, ExpressionWord } from "./types";

export type Offer = { label: string; detail: string; info?: string; apply?: string; type: "variable" | "function" | "keyword" };

// funcInfo is the signature, example and where-it-works for a function's expanded completion panel.
function funcInfo(f: ExpressionWord): string | undefined {
  if (!f.signature) return undefined;
  return [f.signature, f.example && `Example: ${f.example}`, f.where].filter(Boolean).join("\n");
}

const RESULTS = ["Succeeded", "Failed", "Errored", "Skipped", "Omitted", "Daemoned", "AnySucceeded", "AllFailed"];

// tasks.x in a {{...}} tag, tasks['x'] inside {{=...}} when the name has a dash.
function taskRef(step: string, inExpr: boolean): string {
  return inExpr && step.includes("-") ? `tasks['${step}']` : `tasks.${step}`;
}

// Every variable this step can read, with what it is.
export function variables(scope: ExpressionScope, vocab: ExpressionVocabulary | null, inExpr: boolean): Offer[] {
  const out: Offer[] = [];
  for (const p of scope.params) out.push({ label: `workflow.parameters.${p}`, detail: "Workflow parameter", type: "variable" });
  for (const p of scope.inputs ?? []) out.push({ label: `inputs.parameters.${p}`, detail: "Input of this subflow", type: "variable" });
  for (const s of scope.steps) {
    const t = taskRef(s.name, inExpr);
    out.push({ label: `${t}.outputs.result`, detail: `What ${s.name} printed`, type: "variable" });
    for (const p of s.parameters) out.push({ label: `${t}.outputs.parameters.${p}`, detail: `Output of ${s.name}`, type: "variable" });
    for (const a of s.artifacts) out.push({ label: `${t}.outputs.artifacts.${a}`, detail: `File from ${s.name}`, type: "variable" });
    out.push({ label: `${t}.status`, detail: `How ${s.name} ended`, type: "variable" });
    out.push({ label: `${t}.exitCode`, detail: `${s.name}'s exit code`, type: "variable" });
  }
  if (scope.loop) {
    out.push({ label: "item", detail: "The current loop item", type: "variable" });
    for (const k of scope.itemKeys ?? []) out.push({ label: `item.${k}`, detail: "Field of the loop item", type: "variable" });
  }
  for (const g of vocab?.globals ?? []) out.push({ label: g.name, detail: g.detail, type: "variable" });
  // A wire into this step is read through its source, so say which port it feeds.
  for (const [port, src] of Object.entries(scope.ports ?? {})) {
    const step = src.split(".")[1];
    const label = src.replace(`tasks.${step}`, taskRef(step, inExpr));
    const o = out.find((x) => x.label === label);
    if (o) o.detail = `${o.detail}, wired into ${port}`;
    else out.push({ label, detail: `Wired into ${port}`, type: "variable" });
  }
  return out;
}

export type Completion = { from: number; options: Offer[] };

// What to offer at pos in text, or null when nothing fits there.
export function complete(
  kind: ExpressionKind,
  text: string,
  pos: number,
  scope: ExpressionScope,
  vocab: ExpressionVocabulary | null,
  explicit: boolean,
): Completion | null {
  const before = text.slice(0, pos);
  if (kind === "depends") {
    const m = /([A-Za-z0-9][-A-Za-z0-9]*)\.([A-Za-z]*)$/.exec(before);
    if (m) {
      return {
        from: pos - m[2].length,
        options: RESULTS.map((r) => ({ label: r, detail: `${m[1]} ended ${r}`, type: "keyword" })),
      };
    }
    const w = /[-A-Za-z0-9]*$/.exec(before)![0];
    if (!w && !explicit) return null;
    return {
      from: pos - w.length,
      options: scope.wired.map((s) => ({ label: s, detail: "Succeeded or skipped", type: "variable" })),
    };
  }
  const open = before.lastIndexOf("{{");
  const inTag = open >= 0 && before.indexOf("}}", open) < 0;
  if (!inTag) {
    const w = /[A-Za-z][\w.]*$/.exec(before)?.[0] ?? "";
    if (!w && !explicit) return null;
    return {
      from: pos - w.length,
      options: variables(scope, vocab, false).map((o) => ({ ...o, apply: `{{${o.label}}}` })),
    };
  }
  const inExpr = before[open + 2] === "=";
  const w = /[A-Za-z][\w.\-[\]']*$/.exec(before)?.[0] ?? "";
  if (!w && !explicit && !/(\{\{=?\s*)$/.test(before)) return null;
  const options = variables(scope, vocab, inExpr);
  if (inExpr) {
    for (const f of vocab?.functions ?? []) options.push({ label: f.name, detail: f.detail, info: funcInfo(f), apply: `${f.name}(`, type: "function" });
  }
  return { from: pos - w.length, options };
}

export type Snippet = { id: string; label: string; text: string; kinds: ExpressionKind[] };

// Starting points for the patterns people get wrong, filled with names from this step where it has them.
export function snippets(scope: ExpressionScope): Snippet[] {
  const step = scope.steps[0]?.name ?? "fetch";
  const out = scope.steps[0]?.parameters[0];
  const param = scope.params[0] ?? "config";
  const t = step.includes("-") ? `tasks['${step}']` : `tasks.${step}`;
  const wired = scope.wired.length ? scope.wired : ["fetch"];
  return [
    {
      id: "compare",
      label: "Compare an output",
      text: out ? `{{tasks.${step}.outputs.parameters.${out}}} == "yes"` : `{{tasks.${step}.outputs.result}} == "yes"`,
      kinds: ["when"],
    },
    {
      id: "succeeded-or-skipped",
      label: "Succeeded or skipped",
      text: wired.map((s) => `(${s}.Succeeded || ${s}.Skipped)`).join(" && "),
      kinds: ["depends"],
    },
    {
      id: "json-path",
      label: "JSON path into a parameter",
      text: `{{=jsonpath(workflow.parameters.${param}, '$.region') == 'eu'}}`,
      kinds: ["when"],
    },
    {
      id: "json-path-list",
      label: "JSON path into a parameter",
      text: `{{=toJson(jsonpath(workflow.parameters.${param}, '$.items'))}}`,
      kinds: ["withParam"],
    },
    {
      id: "default",
      label: "A default when it's missing",
      text: `{{=sprig.default('dev', workflow.parameters.${param}) == 'prod'}}`,
      kinds: ["when"],
    },
    {
      id: "default-list",
      label: "A default when it's missing",
      text: `{{=sprig.default('[]', workflow.parameters.${param})}}`,
      kinds: ["withParam"],
    },
    {
      id: "number",
      label: "Text to a number",
      text: `{{=asInt(${t}.outputs.result) > 10}}`,
      kinds: ["when"],
    },
  ];
}

// The names a text reads, so Try it can ask for a value for each one.
export function namesIn(kind: ExpressionKind, text: string, scope: ExpressionScope, vocab: ExpressionVocabulary | null): string[] {
  if (kind === "depends") return scope.wired.filter((s) => new RegExp(`(^|[^-\\w])${s.replace(/[-]/g, "\\-")}($|[^-\\w])`).test(text));
  const known = variables(scope, vocab, false).map((o) => o.label);
  const found = new Set<string>();
  for (const m of text.matchAll(/\{\{(=?)([^}]*)\}\}/g)) {
    const body = m[2].replace(/tasks\['([^']+)'\]/g, "tasks.$1");
    if (!m[1]) {
      found.add(body.trim());
      continue;
    }
    for (const w of body.matchAll(/[A-Za-z_][\w.-]*/g)) {
      const hit = known.filter((k) => w[0] === k || w[0].startsWith(k + ".")).sort((a, b) => b.length - a.length)[0];
      if (hit) found.add(hit);
      else if (/^(workflow|tasks|item)\b/.test(w[0])) found.add(w[0]);
    }
  }
  return [...found];
}
