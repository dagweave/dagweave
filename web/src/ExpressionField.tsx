"use client";

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { stringify as stringifyYaml } from "yaml";
import { api } from "./api";
import { ExpressionEditor } from "./ExpressionEditor";
import { complete, namesIn, snippets } from "./expressionWords";
import type { PastRun } from "./pastRunValues";
import type { ExpressionAnswer, ExpressionKind, ExpressionProblem, ExpressionScope, ExpressionVocabulary } from "./types";

let vocabulary: Promise<ExpressionVocabulary | null> | null = null;
function loadVocabulary(): Promise<ExpressionVocabulary | null> {
  vocabulary ??= api.expressionVocabulary().catch(() => {
    vocabulary = null;
    return null;
  });
  return vocabulary;
}

const DEPENDS_RESULTS = ["Succeeded", "Failed", "Errored", "Skipped", "Omitted", "Daemoned"];

// What a field needs besides its text, the same for every field on a step.
export type ExpressionFieldContext = Pick<Props, "scope" | "dark" | "defaults" | "loadPastRun" | "onRunAfter">;

type Props = {
  kind: ExpressionKind;
  value: string;
  onChange: (value: string) => void;
  scope: ExpressionScope;
  label: string;
  placeholder: string;
  dark: boolean;
  // Sample values to start Try it from, such as each parameter's default.
  defaults: Record<string, string>;
  loadPastRun?: () => Promise<PastRun | null>;
  // The plain box's own helpers, such as the step output picker.
  children?: ReactNode;
  // Draws the edge that makes a named step run first, when a problem names one.
  onRunAfter?: (step: string) => void;
  // One entry per line, as withItems takes them: a text area, and a list in "Argo gets".
  multiline?: boolean;
  // The field's name in "Argo gets", when it is not the kind, such as count.
  argoKey?: string;
  // False where the step's scope is not known, so a reference can't be judged.
  check?: boolean;
  // For the plain box only: an id a form label points at, and a class a stylesheet or test finds it by.
  inputId?: string;
  inputClass?: string;
};

// One expression field on a step: the plain box and a sentence when it won't
// parse. The builder adds suggestions, snippets, the Argo text and Try it.
export function ExpressionField(props: Props) {
  const { kind, value, onChange, scope, label, placeholder, dark, children, onRunAfter, multiline, check = true, inputId, inputClass } = props;
  const [open, setOpen] = useState(false);
  const fieldRef = useRef<HTMLDivElement>(null);
  const [checked, setProblem] = useState<ExpressionProblem | null>(null);
  const problem = value.trim() ? checked : null;
  const [vocab, setVocab] = useState<ExpressionVocabulary | null>(null);
  const scopeKey = JSON.stringify(scope);

  // Checked a moment after typing stops, so each keystroke doesn't make a request.
  useEffect(() => {
    if (!check || !value.trim()) return;
    const abort = new AbortController();
    const t = window.setTimeout(() => {
      api
        .checkExpression({ kind, text: value, scope: JSON.parse(scopeKey) as ExpressionScope }, abort.signal)
        .then((a) => setProblem(a.ok ? null : (a.problem ?? null)))
        .catch(() => {});
    }, 300);
    return () => {
      window.clearTimeout(t);
      abort.abort();
    };
  }, [check, kind, value, scopeKey]);

  useEffect(() => {
    if (open) void loadVocabulary().then(setVocab);
  }, [open]);

  const toggle = () => {
    setOpen((o) => !o);
  };

  return (
    <div className="expr-field" ref={fieldRef}>
      <div className="expr-field-row">
        {open ? (
          <ExpressionEditor
            value={value}
            onChange={onChange}
            complete={(text, pos, explicit) => complete(kind, text, pos, scope, vocab, explicit)}
            problem={problem}
            dark={dark}
            placeholder={placeholder}
            label={label}
            multiline={multiline}
          />
        ) : multiline ? (
          <textarea
            id={inputId}
            className={`foreach-items ${inputClass ?? ""}`.trim()}
            rows={4}
            aria-label={label}
            value={value}
            placeholder={placeholder}
            aria-invalid={problem ? true : undefined}
            onChange={(e) => onChange(e.target.value)}
          />
        ) : (
          <input
            id={inputId}
            className={`foreach-items ${inputClass ?? ""}`.trim()}
            aria-label={label}
            value={value}
            placeholder={placeholder}
            aria-invalid={problem ? true : undefined}
            onChange={(e) => onChange(e.target.value)}
          />
        )}
        <button
          type="button"
          className="expr-builder-toggle"
          aria-pressed={open}
          aria-label={open ? `Close the builder for ${label}` : `Open the builder for ${label}`}
          onClick={toggle}
        >
          {open ? "Plain box" : "Builder"}
        </button>
      </div>
      {problem && (
        <p className="expr-error" role="alert">
          {problem.message}
          {problem.after && onRunAfter && (
            <>
              {" "}
              <button type="button" className="expr-run-after" 
                onClick={() => {
                  onRunAfter(problem.after!);
                  // The button unmounts once the line is drawn; keep a keyboard user in the field.
                  fieldRef.current?.querySelector<HTMLElement>(".expr-field-row input, .expr-field-row textarea, .expr-field-row .cm-content")?.focus();
                }}
              >
                {kind === "depends" ? "Connect" : "Run after"} {problem.after}
              </button>
            </>
          )}
        </p>
      )}
      {children}
      {open && <BuilderPanel {...props} vocab={vocab} />}
    </div>
  );
}

function BuilderPanel({
  kind,
  multiline,
  argoKey,
  value,
  onChange,
  scope,
  defaults,
  loadPastRun,
  vocab,
}: Props & { vocab: ExpressionVocabulary | null }) {
  const argo = useMemo(() => {
    const text = kind === "depends" && !value.trim() ? [...scope.wired].sort().join(" && ") : value.trim();
    const key = argoKey ?? kind;
    return text ? stringifyYaml({ [key]: multiline ? value.split("\n") : text }).trimEnd() : `# No ${key} set.`;
  }, [kind, argoKey, multiline, value, scope.wired]);

  return (
    <div className="expr-builder">
      <div className="expr-snippets" role="group" aria-label="Snippets">
        {snippets(scope)
          .filter((s) => s.kinds.includes(kind))
          .map((s) => (
            <button key={s.id} type="button" className="expr-snippet" title={s.text} onClick={() => onChange(s.text)}>
              {s.label}
            </button>
          ))}
      </div>
      <div className="expr-argo">
        <span className="expr-argo-label">Argo gets</span>
        <pre data-testid="expr-argo">{argo}</pre>
      </div>
      <TryIt kind={kind} value={value} scope={scope} defaults={defaults} loadPastRun={loadPastRun} vocab={vocab} />
    </div>
  );
}

function TryIt({
  kind,
  value,
  scope,
  defaults,
  loadPastRun,
  vocab,
}: Pick<Props, "kind" | "value" | "scope" | "defaults" | "loadPastRun"> & { vocab: ExpressionVocabulary | null }) {
  const names = useMemo(() => namesIn(kind, value, scope, vocab), [kind, value, scope, vocab]);
  const [sample, setSample] = useState<Record<string, string>>({});
  const [past, setPast] = useState<PastRun | null>(null);
  const [answered, setAnswered] = useState<{ text: string; answer: ExpressionAnswer } | null>(null);
  const answer = answered?.text === value ? answered.answer : null;
  const setAnswer = (a: ExpressionAnswer) => setAnswered({ text: value, answer: a });
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let live = true;
    loadPastRun?.()
      .then((p) => live && setPast(p))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [loadPastRun]);

  const valueOf = (n: string) => sample[n] ?? (kind === "depends" ? "Succeeded" : (defaults[n] ?? ""));

  const usePast = () => {
    if (!past) return;
    const next: Record<string, string> = {};
    for (const n of names) {
      const v = kind === "depends" ? past.values[`tasks.${n}.status`]?.replace(/^Error$/, "Errored") : past.values[n];
      if (v !== undefined) next[n] = v;
    }
    setSample((s) => ({ ...s, ...next }));
  };

  const run = async () => {
    setBusy(true);
    try {
      const s: Record<string, string> = {};
      for (const n of names) s[n] = valueOf(n);
      setAnswer(await api.evaluateExpression({ kind, text: value, scope, sample: s }));
    } catch {
      setAnswer({ ok: false, problem: { message: "Try it isn't answering. Try again in a moment.", from: 0, to: 0 } });
    } finally {
      setBusy(false);
    }
  };

  return (
    <details className="expr-try">
      <summary>Try it</summary>
      {names.length === 0 ? (
        <p className="foreach-hint">This uses no values, so Try it runs it as it is.</p>
      ) : (
        <div className="expr-try-values">
          {names.map((n) => (
            <label key={n} className="expr-try-value">
              <span>
                {n}
                {Object.entries(scope.ports ?? {})
                  .filter(([, src]) => src === n)
                  .map(([port]) => (
                    <em key={port} className="expr-try-wired">
                      {" "}
                      wired into {port}
                    </em>
                  ))}
              </span>
              {kind === "depends" ? (
                <select className="foreach-select" value={valueOf(n)} onChange={(e) => setSample((s) => ({ ...s, [n]: e.target.value }))}>
                  {DEPENDS_RESULTS.map((r) => (
                    <option key={r} value={r}>
                      {r}
                    </option>
                  ))}
                </select>
              ) : (
                <input
                  className="foreach-items"
                  value={valueOf(n)}
                  placeholder="sample value"
                  onChange={(e) => setSample((s) => ({ ...s, [n]: e.target.value }))}
                />
              )}
            </label>
          ))}
        </div>
      )}
      <div className="expr-try-actions">
        {past && names.length > 0 && (
          <button type="button" className="expr-snippet" onClick={usePast}>
            Use values from {past.label}
          </button>
        )}
        <button type="button" className="expr-try-run" disabled={busy || !value.trim()} onClick={() => void run()}>
          {busy ? "Trying…" : "Try it"}
        </button>
      </div>
      {answer?.ok && answer.result && (
        <div className="expr-result" data-testid="expr-result">
          <p>
            Result: <code>{answer.result.value}</code> <span className="expr-result-type">({answer.result.type})</span>
          </p>
          {answer.result.resolved !== undefined && answer.result.resolved !== answer.result.value && (
            <p className="foreach-hint">
              Argo reads <code>{answer.result.resolved}</code>
            </p>
          )}
        </div>
      )}
      {answer && !answer.ok && answer.problem && (
        <p className="expr-error" role="alert">
          {answer.problem.message}
        </p>
      )}
    </details>
  );
}
