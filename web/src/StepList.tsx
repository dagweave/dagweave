import { useEffect, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import type { RunNode } from "./types";
import { elapsedSpan } from "./runOverlay";
import { runOrder } from "./runTimeline";
import { phaseWord } from "./runWords";
import { awaitsApproval, groupSteps, isFailedNode, stepTitle, type StepEntry } from "./stepGroups";

type Props = {
  nodes: RunNode[];
  // null is "All steps".
  selectedId: string | null;
  onSelect: (id: string | null) => void;
  // Absent when the run cannot retry a step; the button is then not drawn.
  onRetry?: (id: string) => void;
  // The id of the element that says why retrying is closed to this caller.
  retryLockedBy?: string;
  // Steps the run has not reached yet, by name.
  pending?: string[];
  // The run is rejected, so a step still paused is not waiting for anybody.
  rejected?: boolean;
};

const failedNode = isFailedNode;

// The steps of a run as one list. The rows are one tab stop: Up, Down, Home and End move between
// them, Enter opens one, and the one being read carries aria-current="step".
// Each failed step also has a real "Retry from here" button after its row.
export function StepList({ nodes, selectedId, onSelect, onRetry, retryLockedBy, pending, rejected }: Props) {
  const [order, setOrder] = useState<"run" | "failed">("run");
  const rows = useRef<(HTMLButtonElement | null)[]>([]);
  const [open, setOpen] = useState<string[]>([]);
  // A group the reader shut by hand stays shut, even while it holds the step being read.
  const [shut, setShut] = useState<string[]>([]);
  const groups = groupSteps(runOrder(nodes));
  const failedFirst = (a: StepEntry, b: StepEntry) => {
    const bad = (e: StepEntry) => (e.kind === "step" ? failedNode(e.node) : e.nodes.some(failedNode));
    return Number(bad(b)) - Number(bad(a));
  };
  const shown = order === "failed" ? [...groups].sort(failedFirst) : groups;
  // A group holding the step being read starts open, so the reader can see where it is.
  const isOpen = (g: Extract<StepEntry, { kind: "group" }>) =>
    !shut.includes(g.key) && (open.includes(g.key) || g.nodes.some((n) => n.id === selectedId));
  const childrenOf = (g: Extract<StepEntry, { kind: "group" }>) =>
    g.what === "fan-out" ? [...g.nodes].sort((a, b) => Number(failedNode(b)) - Number(failedNode(a))) : g.nodes;
  // The rows in the one list, in the order they are drawn: one id each, a group's id is its key.
  const flat: (string | null)[] = [null];
  for (const e of shown) {
    if (e.kind === "step") flat.push(e.node.id);
    else {
      flat.push(e.key);
      if (isOpen(e)) childrenOf(e).forEach((n) => flat.push(n.id));
    }
  }
  const ids = flat;
  // On a phone the list is a short scroll area: bring the chosen step's Retry button into it, not just the row.
  const list = useRef<HTMLElement>(null);
  useEffect(() => {
    const box = list.current;
    const item = box?.querySelector('[aria-current="step"]')?.closest("li");
    if (!box || !item) return;
    const under = item.getBoundingClientRect().bottom - box.getBoundingClientRect().bottom;
    if (under > 0) box.scrollTop += under;
  }, [selectedId, nodes.length]);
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
    <nav className="rp-steps" aria-label="Steps" ref={list}>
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
        {(() => {
          let k = 0;
          const stepItem = (n: RunNode, nested: boolean, label?: string) => {
            const took = elapsedSpan(n.startedAt, n.finishedAt);
            const name = n.name || n.id;
            return (
              <li key={n.id} className={nested ? "rp-nested" : undefined}>
                {row(
                  ++k,
                  n.id,
                  <>
                    <span className={"rp-dot phase-" + n.phase} aria-hidden="true" />
                    <span className="rp-step-name" title={name}>{label ?? name}</span>
                    <span className="rp-step-phase">{awaitsApproval(n) ? (rejected ? "Rejected" : "Waiting for approval") : phaseWord(n.phase)}</span>
                    {took && <span className="rp-step-took">{took}</span>}
                  </>,
                )}
                {onRetry && failedNode(n) && (
                  <button
                    className="rp-retry"
                    aria-disabled={retryLockedBy ? true : undefined}
                    aria-describedby={retryLockedBy}
                    onClick={() => {
                      if (!retryLockedBy) onRetry(n.id);
                    }}
                  >
                    Retry from {stepTitle(nodes, n)}
                  </button>
                )}
              </li>
            );
          };
          return shown.map((e) => {
            if (e.kind === "step") return stepItem(e.node, false);
            const expanded = isOpen(e);
            const failed = e.nodes.filter(failedNode).length;
            return (
              <li key={e.key}>
                <button
                  ref={(el) => {
                    rows.current[++k] = el;
                  }}
                  className="rp-step rp-group"
                  tabIndex={stop === e.key ? 0 : -1}
                  aria-expanded={expanded}
                  onClick={() => {
                    setFocused(e.key);
                    if (expanded) {
                      setOpen((o) => o.filter((x) => x !== e.key));
                      setShut((s) => [...s, e.key]);
                    } else {
                      setShut((s) => s.filter((x) => x !== e.key));
                      setOpen((o) => [...o, e.key]);
                    }
                  }}
                  onFocus={() => setFocused(e.key)}
                >
                  <span className={"rp-dot " + (failed ? "phase-FAILED" : "phase-SUCCEEDED")} aria-hidden="true" />
                  <span className="rp-step-name">{e.label}</span>
                </button>
                {expanded && (
                  <ul className="rp-group-list">
                    {childrenOf(e).map((n) =>
                      stepItem(n, true, e.what === "attempts" ? "attempt " + (e.nodes.indexOf(n) + 1) : undefined),
                    )}
                  </ul>
                )}
              </li>
            );
          });
        })()}
        {pending?.map((name) => (
          <li key={"pending:" + name}>
            <div className="rp-step rp-pending">
              <span className="rp-dot" aria-hidden="true" />
              <span className="rp-step-name" title={name}>{name}</span>
              <span className="rp-step-phase">Not started</span>
            </div>
          </li>
        ))}
      </ul>
    </nav>
  );
}
