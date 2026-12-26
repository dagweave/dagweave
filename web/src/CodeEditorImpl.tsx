"use client";

import { useContext, useEffect, useRef } from "react";
import { EditorState } from "@codemirror/state";
import { EditorView } from "@codemirror/view";
import { basicSetup } from "codemirror";
import { yaml } from "@codemirror/lang-yaml";
import { dagweaveTheme } from "./codeTheme";
import { ReadOnlyContext } from "./readOnly";

type Props = {
  value: string;
  onChange?: (value: string) => void;
  readOnly?: boolean;
  dark?: boolean;
};

// Reusable YAML code editor (CodeMirror 6): syntax highlighting, built-in search
// (Ctrl-F), theme-matched. Used by the YAML view and the manifest/script
// editors. Uncontrolled internally: external `value` changes are diffed in so we
// don't fight the user's cursor while they type.
export function CodeEditorImpl({ value, onChange, readOnly: asked, dark }: Props) {
  const forced = useContext(ReadOnlyContext);
  const readOnly = asked || forced;
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  // True while the value prop is being diffed in, so onChange reports typing and not that echo.
  const syncing = useRef(false);

  // Build the editor once per readOnly/dark config (extensions differ).
  useEffect(() => {
    if (!host.current) return;
    const state = EditorState.create({
      doc: value,
      extensions: [
        basicSetup,
        yaml(),
        EditorView.editable.of(!readOnly),
        EditorState.readOnly.of(!!readOnly),
        EditorView.lineWrapping,
        dagweaveTheme(!!dark),
        EditorView.updateListener.of((u) => {
          if (u.docChanged && !syncing.current) onChangeRef.current?.(u.state.doc.toString());
        }),
      ],
    });
    const v = new EditorView({ state, parent: host.current });
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
    // value is excluded; see the sync effect below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [readOnly, dark]);

  // External value changes (e.g. "revert to generated") replace the doc, but only
  // when they differ from what's shown, so typing never triggers a self-replace.
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const current = v.state.doc.toString();
    if (value !== current) {
      syncing.current = true;
      try {
        v.dispatch({
          changes: { from: 0, to: current.length, insert: value },
        });
      } finally {
        syncing.current = false;
      }
    }
  }, [value]);

  return <div ref={host} className="code-editor" />;
}
