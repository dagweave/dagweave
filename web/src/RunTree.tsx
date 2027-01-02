import { useEffect, useState } from "react";
import { api } from "./api";
import { noNameWords } from "./runWords";
import type { RunSummary, RunTree as Tree } from "./types";

// The runs started by, or starting, this one. Renders nothing for a run that stands alone.
// rev changes when the run moves on, which is when a step may have started another run.
export function RunTree({ runId, rev, onOpenRun }: { runId: string; rev?: string; onOpenRun?: (runId: string) => void }) {
  const [tree, setTree] = useState<Tree | null>(null);

  useEffect(() => {
    let live = true;
    api
      .getRunTree(runId)
      .then((t) => live && setTree(t))
      .catch(() => live && setTree(null));
    return () => {
      live = false;
    };
  }, [runId, rev]);

  if (!tree || tree.runs.length < 2) return null;
  const kids = new Map<string, RunSummary[]>();
  for (const r of tree.runs) {
    if (r.id === tree.rootId) continue;
    const key = r.parentRunId ?? tree.rootId;
    kids.set(key, [...(kids.get(key) ?? []), r]);
  }
  const byId = new Map(tree.runs.map((r) => [r.id, r]));
  const parent = byId.get(byId.get(runId)?.parentRunId ?? "");

  const label = (r: RunSummary) =>
    r.workflowName || (r.deletedWorkflowName ? noNameWords(r.source, r.deletedWorkflowName) : r.argoName || r.id);
  const node = (r: RunSummary) => (
    <li key={r.id}>
      {r.id === runId ? (
        <span className="current" aria-current="true">
          {label(r)} · {r.phase}
        </span>
      ) : (
        <button type="button" className="link-button" onClick={() => onOpenRun?.(r.id)}>
          {label(r)}
        </button>
      )}
      {r.id !== runId && <span className="connector-meta"> · {r.phase}</span>}
      {(kids.get(r.id) ?? []).length > 0 && <ul>{(kids.get(r.id) ?? []).map(node)}</ul>}
    </li>
  );
  const root = byId.get(tree.rootId);

  return (
    <section className="run-tree" data-testid="run-tree" aria-label="Parent and child runs">
      <h3>Related runs</h3>
      {parent && (
        <p className="connector-meta">
          Started by{" "}
          <button type="button" className="link-button" onClick={() => onOpenRun?.(parent.id)}>
            {label(parent)}
          </button>
        </p>
      )}
      <ul>{root && node(root)}</ul>
    </section>
  );
}
