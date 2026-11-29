"use client";

import dynamic from "next/dynamic";

// Loads CodeMirror only when somebody opens the builder, as CodeEditor does.
export const ExpressionEditor = dynamic(
  () => import("./ExpressionEditorImpl").then((m) => m.ExpressionEditorImpl),
  {
    ssr: false,
    loading: () => <div className="expr-editor" aria-hidden="true" />,
  },
);
