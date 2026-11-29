// Argo-aware colouring on top of the YAML grammar. On a real manifest lang-yaml
// only emits propertyName, content, separator and squareBracket, and every value
// is "content", so the grammar cannot tell a task name from an image tag. This
// marks what you scan a manifest for: the schema's own keys against ones you
// chose, the task and template names that form the DAG edges, and parameter
// interpolation, which is a reference and not a literal.

import { Decoration, EditorView, ViewPlugin, type DecorationSet } from "@codemirror/view";
import { RangeSetBuilder } from "@codemirror/state";

// Keys Argo defines. Anything else at key position is a name someone chose.
const SCHEMA_KEYS = new Set([
  "apiVersion", "kind", "metadata", "spec", "status", "name", "generateName",
  "namespace", "labels", "annotations", "entrypoint", "templates", "templateRef",
  "template", "dag", "tasks", "steps", "container", "containerSet", "script",
  "resource", "suspend", "http", "data", "plugin", "inputs", "outputs",
  "parameters", "artifacts", "value", "valueFrom", "path", "depends", "dependencies",
  "when", "withItems", "withParam", "withSequence", "arguments", "image", "command",
  "args", "source", "env", "resources", "requests", "limits", "cpu", "memory",
  "volumes", "volumeMounts", "serviceAccountName", "podGC", "ttlStrategy",
  "retryStrategy", "limit", "backoff", "activeDeadlineSeconds", "parallelism",
  "schedule", "workflowSpec", "concurrencyPolicy", "onExit", "archiveLogs",
  "continueOn", "workflowTemplateRef", "podResources", "executorPlugins",
]);

// Values that name a node or the template it runs, which is what the DAG is made of.
const REFERENCE_KEYS = new Set(["template", "depends", "dependencies", "entrypoint", "name"]);

const schemaKey = Decoration.mark({ class: "cm-argo-key" });
const userKey = Decoration.mark({ class: "cm-argo-userkey" });
const reference = Decoration.mark({ class: "cm-argo-ref" });
const interpolation = Decoration.mark({ class: "cm-argo-interp" });

const KEY_LINE = /^(\s*(?:-\s+)?)([A-Za-z_][\w.\-/]*)(\s*:)/;
const INTERP = /\{\{[^{}]*\}\}/g;

function decorate(view: EditorView): DecorationSet {
  const marks: { from: number; to: number; deco: Decoration }[] = [];
  for (const { from, to } of view.visibleRanges) {
    for (let pos = from; pos <= to; ) {
      const line = view.state.doc.lineAt(pos);
      const text = line.text;

      const m = KEY_LINE.exec(text);
      if (m) {
        const keyFrom = line.from + m[1].length;
        const keyTo = keyFrom + m[2].length;
        marks.push({ from: keyFrom, to: keyTo, deco: SCHEMA_KEYS.has(m[2]) ? schemaKey : userKey });

        // The value after the colon, when this key names part of the graph.
        if (REFERENCE_KEYS.has(m[2])) {
          const rest = text.slice(m[0].length);
          const trimmed = rest.trimStart();
          if (trimmed && !trimmed.startsWith("#")) {
            const vFrom = line.from + m[0].length + (rest.length - trimmed.length);
            marks.push({ from: vFrom, to: vFrom + trimmed.trimEnd().length, deco: reference });
          }
        }
      }

      // Interpolation wins wherever it appears, including inside a reference value.
      INTERP.lastIndex = 0;
      for (let i = INTERP.exec(text); i; i = INTERP.exec(text)) {
        marks.push({ from: line.from + i.index, to: line.from + i.index + i[0].length, deco: interpolation });
      }

      pos = line.to + 1;
    }
  }
  marks.sort((a, b) => a.from - b.from || a.to - b.to);
  const b = new RangeSetBuilder<Decoration>();
  for (const m of marks) b.add(m.from, m.to, m.deco);
  return b.finish();
}

export const argoSemantics = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;
    constructor(view: EditorView) {
      this.decorations = decorate(view);
    }
    update(u: { docChanged: boolean; viewportChanged: boolean; view: EditorView }) {
      if (u.docChanged || u.viewportChanged) this.decorations = decorate(u.view);
    }
  },
  { decorations: (v) => v.decorations },
);
