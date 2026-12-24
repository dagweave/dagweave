import { useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import type { RunNode } from "./types";
import { elapsedSpan } from "./runOverlay";
import { phaseWord } from "./runWords";

type Props = {
  nodes: RunNode[];
  // null is "All steps".
  selectedId: string | null;
  onSelect: (id: string | null) => void;
  // Absent when the run cannot retry a step; the button is then not drawn.
  onRetry?: (id: string) => void;
};

const failedNode = (n: RunNode) => n.phase === "FAILED" || n.phase === "ERROR";

// The steps of a run as one list. The rows are one tab stop: Up, Down, Home and End move between
// them, Enter opens one, and the one being read carries aria-current="step".
// Each failed step also has a real "Retry from here" button after its row.
export function StepList({ nodes, selectedId, onSelect, onRetry }: Props) {
  const [order, setOrder] = useState<"run" | "failed">("run");
  const rows = useRef<(HTMLButtonElement | null)[]>([]);
  const shown = order === "failed" ? [...nodes].sort((a, b) => Number(failedNode(b)) - Number(failedNode(a))) : nodes;
  const ids: (string | null)[] = [null, ...shown.map((n) => n.id)];
  const [focused, setFocused] = useState<string | null | undefined>(undefined);
  // The tab stop is the row last moved to, else the one being read.
  const stop = focused !== undefined && ids.includes(focused) ? focused : selectedId;

  const move = (to: number) => {
    const i = Math.max(0, Math.min(ids.length - 1, to));
    setFocused(ids[i]);
    rows.current[i]?.focus();
  };
  const onKey = (e: KeyboardEvent) => {
    const at = rows.current.findIndex((r) => r === document.activeElement);
    if (at < 0) return;
    if (e.key === "ArrowDown") move(at + 1);
    else if (e.key === "ArrowUp") move(at - 1);
    else if (e.key === "Home") move(0);
    else if (e.key === "End") move(ids.length - 1);
    else return;
    e.preventDefault();
  };

  const row = (i: number, id: string | null, content: ReactNode, extra?: string) => (
    <button
      ref={(el) => {
        rows.current[i] = el;
      }}
      className={"rp-step" + (extra ? " " + extra : "")}
      tabIndex={stop === id ? 0 : -1}
      aria-current={selectedId === id ? "step" : undefined}
      onClick={() => {
        setFocused(id);
        onSelect(id);
      }}
      onFocus={() => setFocused(id)}
    >
      {content}
    </button>
  );

  return (
    <nav className="rp-steps" aria-label="Steps">
      <div className="rp-steps-head">
        <h2>Steps</h2>
        <label className="rp-order">
          Order
          <select value={order} onChange={(e) => setOrder(e.target.value as "run" | "failed")}>
            <option value="run">Run order</option>
            <option value="failed">Failed first</option>
          </select>
        </label>
      </div>
      <ul className="rp-step-list" onKeyDown={onKey}>
        <li>{row(0, null, <span className="rp-step-name">All steps</span>)}</li>
        {shown.map((n, k) => {
          const took = elapsedSpan(n.startedAt, n.finishedAt);
          const name = n.name || n.id;
          return (
            <li key={n.id}>
              {row(
                k + 1,
                n.id,
                <>
                  <span className={"rp-dot phase-" + n.phase} aria-hidden="true" />
                  <span className="rp-step-name">{name}</span>
                  <span className="rp-step-phase">{phaseWord(n.phase)}</span>
                  {took && <span className="rp-step-took">{took}</span>}
                </>,
              )}
              {onRetry && failedNode(n) && (
                <button className="rp-retry" onClick={() => onRetry(n.id)} aria-label={"Retry from " + name}>
                  Retry from here
                </button>
              )}
            </li>
          );
        })}
      </ul>
    </nav>
  );
}
