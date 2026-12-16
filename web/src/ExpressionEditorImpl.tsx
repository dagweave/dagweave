"use client";

import { useEffect, useRef } from "react";
import { EditorState, StateEffect, StateField } from "@codemirror/state";
import { Decoration, EditorView, keymap, placeholder as cmPlaceholder, type DecorationSet } from "@codemirror/view";
import { autocompletion, completionKeymap, type CompletionContext } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { dagweaveTheme } from "./codeTheme";
import type { Completion } from "./expressionWords";
import type { ExpressionProblem } from "./types";

type Props = {
  value: string;
  onChange: (value: string) => void;
  complete: (text: string, pos: number, explicit: boolean) => Completion | null;
  problem: ExpressionProblem | null;
  dark: boolean;
  placeholder: string;
  label: string;
  // One entry per line, as withItems takes them. Otherwise Argo reads one line.
  multiline?: boolean;
};

const setProblem = StateEffect.define<ExpressionProblem | null>();
const problemMark = Decoration.mark({ class: "expr-problem" });

// The span the last check complained about, underlined until the text changes or the next answer lands.
const problemField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(marks, tr) {
    marks = marks.map(tr.changes);
    for (const e of tr.effects) {
      if (!e.is(setProblem)) continue;
      const p = e.value;
      const len = tr.state.doc.length;
      const from = p ? Math.min(p.from, len) : 0;
      const to = p ? Math.min(Math.max(p.to, from + 1), len) : 0;
      marks = p && to > from ? Decoration.set([problemMark.range(from, to)]) : Decoration.none;
    }
    return marks;
  },
  provide: (f) => EditorView.decorations.from(f),
});

// A one-line CodeMirror for an Argo expression, with the step's names offered as you type.
export function ExpressionEditorImpl({ value, onChange, complete, problem, dark, placeholder, label, multiline }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const completeRef = useRef(complete);
  completeRef.current = complete;

  useEffect(() => {
    if (!host.current) return;
    const source = (ctx: CompletionContext) => {
      const c = completeRef.current(ctx.state.doc.toString(), ctx.pos, ctx.explicit);
      if (!c || !c.options.length) return null;
      return { from: c.from, options: c.options, validFor: /^[\w.\-[\]']*$/ };
    };
    const v = new EditorView({
      parent: host.current,
      state: EditorState.create({
        doc: value,
        extensions: [
          history(),
          autocompletion({ override: [source], activateOnTyping: true, icons: false }),
          // Each row carries its description, so an uncapped list fills the window and its info panel lands on top of it.
          EditorView.theme({ ".cm-tooltip.cm-tooltip-autocomplete > ul": { maxWidth: "min(440px, 60vw)" } }),
          keymap.of([...completionKeymap, ...historyKeymap, ...defaultKeymap.filter((k) => multiline || k.key !== "Enter")]),
          // Argo reads these as one line, so a pasted newline becomes a space.
          EditorState.transactionFilter.of((tr) => {
            if (multiline || !tr.docChanged || !tr.newDoc.toString().includes("\n")) return tr;
            const text = tr.newDoc.toString().replace(/\n/g, " ");
            return [tr, { changes: { from: 0, to: tr.newDoc.length, insert: text }, sequential: true }];
          }),
          EditorView.lineWrapping,
          EditorView.contentAttributes.of({ "aria-label": label }),
          cmPlaceholder(placeholder),
          problemField,
          dagweaveTheme(dark),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) onChangeRef.current(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
    // Rebuilt only when the theme flips; value is synced below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dark]);

  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const current = v.state.doc.toString();
    if (value !== current) v.dispatch({ changes: { from: 0, to: current.length, insert: value } });
  }, [value]);

  useEffect(() => {
    view.current?.dispatch({ effects: setProblem.of(problem) });
  }, [problem]);

  return <div ref={host} className="expr-editor" data-testid="expr-editor" />;
}
