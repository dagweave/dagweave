// dagweave's CodeMirror theme, replacing One Dark in the dark app and CodeMirror's
// stock defaults in the light one.
//
// Three roles carry meaning: keys, values and references. A reference is the value
// of template, depends, entrypoint or name, which is what the DAG is made of, and it
// is the only thing here allowed to stand out. Interpolation shares its colour,
// since both point somewhere else. Everything else uses the app's neutrals, because
// a deep manifest reads on indentation and key/value separation, not on hue count.

import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import type { Extension } from "@codemirror/state";
import { EditorView } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";
import { argoSemantics } from "./yamlSemantics";

type Palette = {
  fg: string;
  quiet: string;
  key: string;
  value: string;
  anchor: string;
  ref: string;
  caret: string;
  selection: string;
  match: string;
  panel: string;
  border: string;
};

const LIGHT: Palette = {
  fg: "#1a1d23",
  quiet: "#5c636e",
  key: "#3a6099",
  value: "#047857",
  anchor: "#7c3aed",
  ref: "#8a5a33",
  caret: "#2f6bff",
  selection: "rgba(47, 107, 255, 0.16)",
  match: "rgba(217, 119, 6, 0.24)",
  panel: "#f0f2f5",
  border: "#e4e7ec",
};

const DARK: Palette = {
  fg: "#e7eaf0",
  quiet: "#99a1af",
  key: "#93b4e6",
  value: "#34d399",
  anchor: "#a78bfa",
  ref: "#cf9b62",
  caret: "#4d8dff",
  selection: "rgba(77, 141, 255, 0.26)",
  match: "rgba(245, 158, 11, 0.3)",
  panel: "#1a1e27",
  border: "#262c39",
};

function highlight(p: Palette): HighlightStyle {
  return HighlightStyle.define([
    { tag: [t.definition(t.propertyName), t.propertyName], color: p.key },
    // A block manifest only yields content for values; the rest is for flow style.
    { tag: [t.content, t.string, t.special(t.string), t.attributeValue], color: p.value },
    { tag: [t.number, t.bool, t.null, t.atom], color: p.value },
    { tag: [t.labelName, t.typeName, t.keyword], color: p.anchor },
    { tag: t.comment, color: p.quiet, fontStyle: "italic" },
    {
      tag: [t.separator, t.punctuation, t.squareBracket, t.brace, t.meta],
      color: p.quiet,
    },
    { tag: t.invalid, color: p.fg, textDecoration: "underline wavy" },
  ]);
}

function chrome(p: Palette, dark: boolean): Extension {
  return EditorView.theme(
    {
      // Transparent so the editor takes whatever surface it is dropped onto.
      "&": { color: p.fg, backgroundColor: "transparent" },
      ".cm-content": { caretColor: p.caret },
      ".cm-cursor, .cm-dropCursor": { borderLeftColor: p.caret },
      "&.cm-focused .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection":
        { backgroundColor: p.selection },
      ".cm-selectionMatch": { backgroundColor: p.selection },
      ".cm-gutters": {
        backgroundColor: "transparent",
        color: p.quiet,
        border: "none",
      },
      // Read-only views outnumber editable ones, where a highlighted line is noise.
      ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "transparent" },
      ".cm-activeLineGutter": { color: p.fg },
      ".cm-foldPlaceholder": {
        backgroundColor: "transparent",
        border: "none",
        color: p.quiet,
      },
      // The grammar's own span nests inside these marks and would repaint the text.
      ".cm-argo-key, .cm-argo-key *": { color: p.key },
      ".cm-argo-userkey, .cm-argo-userkey *": { color: p.value },
      ".cm-argo-ref, .cm-argo-ref *": { color: p.ref, fontWeight: "600" },
      ".cm-argo-interp, .cm-argo-interp *": { color: p.ref },
      ".cm-searchMatch": { backgroundColor: p.match },
      ".cm-searchMatch.cm-searchMatch-selected": { outline: `1px solid ${p.caret}` },
      ".cm-panels": { backgroundColor: p.panel, color: p.fg },
      ".cm-panels.cm-panels-bottom": { borderTop: `1px solid ${p.border}` },
      ".cm-panels.cm-panels-top": { borderBottom: `1px solid ${p.border}` },
    },
    { dark },
  );
}

export function dagweaveTheme(dark: boolean): Extension {
  const p = dark ? DARK : LIGHT;
  return [chrome(p, dark), syntaxHighlighting(highlight(p)), argoSemantics];
}
