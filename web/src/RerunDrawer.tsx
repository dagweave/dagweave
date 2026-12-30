import { useEffect, useRef, useState } from "react";
import { api } from "./api";

// The side drawer Re-run opens: every parameter the run started with in a full-width field, a marker on each
// value that was edited, and the two ways to go on. Esc or Close hands focus back to the Re-run button.

type Props = {
  runId: string;
  params: Record<string, string>;
  // The workflow the run came from, for the description of each parameter.
  workflowId?: string;
  // The run being re-run failed.
  sourceFailed?: boolean;
  // Called with the new run's id once it is dispatched; the drawer closes itself.
  onStarted: (newRunId: string) => void;
  onClose: () => void;
};

export function RerunDrawer({ runId, params, workflowId, sourceFailed, onStarted, onClose }: Props) {
  const [described, setDescribed] = useState<Record<string, string>>({});
  useEffect(() => {
    if (!workflowId) return;
    let alive = true;
    api
      .getWorkflow(workflowId)
      .then((ir) => {
        if (!alive) return;
        const m: Record<string, string> = {};
        for (const p of ir.params ?? []) if (p.description) m[p.name] = p.description;
        setDescribed(m);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [workflowId]);
  const names = Object.keys(params).sort();
  const [values, setValues] = useState<Record<string, string>>(params);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const first = useRef<HTMLTextAreaElement>(null);
  const panel = useRef<HTMLElement>(null);

  useEffect(() => {
    // Focus without scrolling, so the sheet opens at its title.
    (first.current ?? panel.current)?.focus({ preventScroll: true });
  }, []);

  // Esc closes from anywhere: the button just pressed is disabled while the request runs, and focus falls to the page.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onClose]);

  const changed = names.filter((n) => values[n] !== params[n]);

  const go = (withChanges: boolean) => {
    setBusy(true);
    setError(null);
    const edits: Record<string, string> = {};
    if (withChanges) for (const n of changed) edits[n] = values[n];
    api
      .rerunRun(runId, edits)
      .then((res) => onStarted(res.runId))
      .catch((e: unknown) => {
        setError(e instanceof Error ? e.message : String(e));
        setBusy(false);
      });
  };

  return (
    <aside
      ref={panel}
      className="rp-drawer"
      role="dialog"
      aria-label="Re-run"
      tabIndex={-1}
    >
      <header className="rp-drawer-head">
        <h2>Re-run from step one</h2>
        <button type="button" className="rp-btn" onClick={onClose}>
          Close
        </button>
      </header>
      {sourceFailed && (
        <p className="modal-hint run-failed-note">
          This run failed with these inputs. Running it again with the same inputs will probably fail the same way.
        </p>
      )}
      {names.length === 0 ? (
        <p>This run was started with no parameters.</p>
      ) : (
        <div className="rp-drawer-fields">
          {names.map((n, i) => (
            <div key={n} className="rp-field">
              <label htmlFor={"rerun-" + n}>{n}</label>
              {described[n] && (
                <p className="rp-param-desc" id={"rerun-desc-" + n}>
                  {described[n]}
                </p>
              )}
              <textarea
                id={"rerun-" + n}
                aria-describedby={described[n] ? "rerun-desc-" + n : undefined}
                ref={i === 0 ? first : undefined}
                rows={Math.min(8, Math.max(2, values[n].split("\n").length))}
                value={values[n]}
                onChange={(e) => setValues((v) => ({ ...v, [n]: e.target.value }))}
              />
              {values[n] !== params[n] && (
                <p className="rp-changed">
                  changed from <code>{params[n] === "" ? "(empty)" : params[n]}</code>
                </p>
              )}
            </div>
          ))}
        </div>
      )}
      {error && (
        <p className="modal-error" role="alert">
          Re-run failed: {error}
        </p>
      )}
      <footer className="rp-drawer-foot">
        <button type="button" className="rp-primary" disabled={busy || changed.length === 0} onClick={() => go(true)}>
          Re-run with changes
        </button>
        <button type="button" className="rp-btn" disabled={busy} onClick={() => go(false)}>
          Re-run with the same inputs
        </button>
      </footer>
    </aside>
  );
}
