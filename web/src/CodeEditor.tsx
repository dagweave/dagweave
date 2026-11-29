"use client";

import dynamic from "next/dynamic";

// CodeMirror and its YAML mode are about a fifth of the JavaScript this app ships,
// and none of it is needed to draw the canvas somebody lands on. It loads when an
// editor is actually rendered: opening the YAML view, or a node whose config holds
// a script.
//
// The placeholder wears the same class as the editor, so the CSS that sizes it in
// each pane sizes the gap too and nothing moves when the real one swaps in.
export const CodeEditor = dynamic(
  () => import("./CodeEditorImpl").then((m) => m.CodeEditorImpl),
  {
    ssr: false,
    loading: () => <div className="code-editor" aria-hidden="true" />,
  },
);
