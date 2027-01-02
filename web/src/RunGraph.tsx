"use client";

import { useMemo, useState } from "react";
import { runHasShape } from "./runOverlay";
import { phaseTitle } from "./runWords";
import type { RunNode } from "./types";

// Argo's bookkeeping nodes: a step group is a row of a steps template, and says
// nothing a reader needs. The graph steps through them.
const HIDDEN = new Set(["StepGroup"]);

// levels lays out the nodes inside one parent as columns, left to right in the
// order they ran, using Argo's children to find what follows what.
function levels(nodes: RunNode[], parentId: string): RunNode[][] {
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const inside = nodes.filter((n) => n.parentId === parentId && !HIDDEN.has(n.type ?? ""));
  const member = new Set(inside.map((n) => n.id));
  // What follows a node among the members, seen through any hidden node between.
  const next = (id: string, seen = new Set<string>()): string[] => {
    const out: string[] = [];
    for (const c of byId.get(id)?.children ?? []) {
      if (seen.has(c)) continue;
      seen.add(c);
      if (member.has(c)) out.push(c);
      else if (HIDDEN.has(byId.get(c)?.type ?? "")) out.push(...next(c, seen));
    }
    return out;
  };
  const depth = new Map<string, number>();
  const followed = new Set(inside.flatMap((n) => next(n.id)));
  let frontier = inside.filter((n) => !followed.has(n.id)).map((n) => n.id);
  frontier.forEach((id) => depth.set(id, 0));
  // Longest path, bounded by the member count so a malformed cycle still ends.
  for (let step = 0; frontier.length > 0 && step < inside.length; step++) {
    const after: string[] = [];
    for (const id of frontier) {
      for (const c of next(id)) {
        if ((depth.get(c) ?? -1) < step + 1) {
          depth.set(c, step + 1);
          after.push(c);
        }
      }
    }
    frontier = after;
  }
  const cols: RunNode[][] = [];
  for (const n of inside) {
    const d = depth.get(n.id) ?? 0;
    (cols[d] ??= []).push(n);
  }
  return cols.filter(Boolean).map((c) => c.sort((a, b) => a.name.localeCompare(b.name)));
}

// Columns cannot say which of the steps before this one it waited for, so a step with several says them.
function afterWords(nodes: RunNode[], id: string): string {
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const before = (to: string, seen = new Set<string>()): RunNode[] =>
    nodes
      .filter((n) => !seen.has(n.id) && n.children?.includes(to))
      .flatMap((n) => {
        seen.add(n.id);
        if (HIDDEN.has(n.type ?? "")) return before(n.id, seen);
        return n.parentId === byId.get(id)?.parentId ? [n] : [];
      });
  const names = before(id).map((n) => shortName(n.name)).sort((a, b) => a.localeCompare(b));
  if (names.length < 2) return "";
  if (names.length > 3) return `after ${names[0]}, ${names[1]} and ${names.length - 2} more`;
  return `after ${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

function shortName(name: string): string {
  // The root is named after the run; everything below it by its task.
  return name.includes(".") ? name.slice(name.lastIndexOf(".") + 1) : name;
}

type Props = {
  nodes: RunNode[];
  onSelect: (id: string) => void;
};

// RunGraph draws a run in the shape it ran, when the connector says what that
// shape is. A step that calls a WorkflowTemplate opens to show that one's steps.
export function RunGraph({ nodes, onSelect }: Props) {
  const roots = useMemo(() => nodes.filter((n) => !n.parentId), [nodes]);
  if (!runHasShape(nodes) || roots.length === 0) return null;
  return (
    <div className="run-graph" data-testid="run-graph">
      {roots.map((r) => (
        <Scope key={r.id} nodes={nodes} parentId={r.id} onSelect={onSelect} />
      ))}
    </div>
  );
}

function Scope({ nodes, parentId, onSelect }: Props & { parentId: string }) {
  const cols = useMemo(() => levels(nodes, parentId), [nodes, parentId]);
  const [open, setOpen] = useState<Set<string>>(new Set());
  if (cols.length === 0) return null;
  const nested = (id: string) => nodes.some((n) => n.parentId === id);
  return (
    <div className="run-graph-scope">
      <div className="run-graph-cols">
        {cols.map((col, i) => (
          <div key={i} className="run-graph-col">
            {col.map((n) => (
              <div key={n.id} className="run-graph-cell">
                <button
                  className={`run-graph-node phase-${n.phase}`}
                  title={`${phaseTitle(n.phase)}${n.message ? `: ${n.message}` : ""}`}
                  onClick={() => onSelect(n.id)}
                >
                  <span className={`phase-mark phase-mark-${n.phase}`} aria-hidden="true" />
                  {shortName(n.name)}
                  {afterWords(nodes, n.id) && <span className="run-graph-after">{afterWords(nodes, n.id)}</span>}
                </button>
                {nested(n.id) && (
                  <button
                    className="linklike run-graph-open"
                    aria-expanded={open.has(n.id)}
                    onClick={() =>
                      setOpen((s) => {
                        const next = new Set(s);
                        if (next.has(n.id)) next.delete(n.id);
                        else next.add(n.id);
                        return next;
                      })
                    }
                  >
                    {n.templateRef ? n.templateRef.name : "Steps"} {open.has(n.id) ? "▾" : "▸"}
                  </button>
                )}
              </div>
            ))}
          </div>
        ))}
      </div>
      {cols
        .flat()
        .filter((n) => open.has(n.id))
        .map((n) => (
          <div key={n.id} className="run-graph-inner">
            <div className="run-graph-inner-label">
              Inside {shortName(n.name)}
              {n.templateRef && <> ({n.templateRef.name})</>}
            </div>
            <Scope nodes={nodes} parentId={n.id} onSelect={onSelect} />
          </div>
        ))}
    </div>
  );
}
