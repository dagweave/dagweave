"use client";

import { useState, type ReactNode } from "react";
import { stepDisplayName } from "./graph";

// What a phone gets in place of the editor: the workflow's steps in run order, and the three
// things worth doing from a phone, which are running it, seeing its runs and handing the link to a laptop.
// There is no canvas here and nothing edits.

export type PhoneStep = { id: string; name: string; type: string; after: string[] };

type StepNode = { id: string; type?: string; data: { label: string; name?: string; typeId: string } };
type StepEdge = { source: string; target: string };

// Run order: a step comes after every step it waits for, and steps that do not depend on each
// other keep the order they have on the canvas. A cycle cannot run, so what it leaves is last.
export function phoneSteps(
  nodes: StepNode[],
  edges: StepEdge[],
  typeName: (typeId: string) => string | undefined,
): PhoneStep[] {
  const ids = new Set(nodes.map((n) => n.id));
  const before = new Map<string, string[]>();
  for (const e of edges) {
    if (!ids.has(e.source) || !ids.has(e.target) || e.source === e.target) continue;
    before.set(e.target, [...(before.get(e.target) ?? []), e.source]);
  }
  const byId = new Map(nodes.map((n) => [n.id, n]));
  // What the canvas card titles itself: the step's own name, else the id an import gave it, else the type label.
  const label = (id: string) => stepDisplayName(id, byId.get(id)!.data, id);
  const placed: string[] = [];
  const done = new Set<string>();
  for (let progress = true; progress && placed.length < nodes.length; ) {
    progress = false;
    for (const n of nodes) {
      if (done.has(n.id) || !(before.get(n.id) ?? []).every((b) => done.has(b))) continue;
      done.add(n.id);
      placed.push(n.id);
      progress = true;
    }
  }
  for (const n of nodes) if (!done.has(n.id)) placed.push(n.id);
  return placed.map((id) => {
    const n = byId.get(id)!;
    return {
      id,
      name: label(id),
      type: n.type === "trigger" ? "Trigger" : (typeName(n.data.typeId) ?? n.data.typeId),
      after: [...new Set(before.get(id) ?? [])].map(label),
    };
  });
}

export function PhoneWorkflowView({
  name,
  steps,
  hasWorkflow,
  canRun,
  runHidden,
  runBlockedReason,
  onRun,
  onRuns,
  runError,
  queued,
  onDismissQueued,
  onQueuedRuns,
  startsLine,
  notice,
  description,
}: {
  startsLine: ReactNode;
  notice: ReactNode;
  description?: string;
  name: string;
  steps: PhoneStep[];
  hasWorkflow: boolean;
  canRun: boolean;
  runHidden: boolean;
  runBlockedReason: string | null;
  onRun: () => void;
  onRuns: () => void;
  runError: string | null;
  queued: boolean;
  onDismissQueued: () => void;
  onQueuedRuns: () => void;
}) {
  const [copied, setCopied] = useState(false);
  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(window.location.href);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  return (
    <div className="editor-narrow phone-wf">
      <h1 className="phone-wf-name">{name || "Untitled workflow"}</h1>
      {notice}
      {description && <p className="phone-wf-note phone-wf-desc">{description}</p>}
      {startsLine}
      <p className="phone-wf-note">Editing needs a bigger screen. You can look at the workflow and run it here.</p>
      <div className="phone-wf-actions">
        {!runHidden && (
          <button
            type="button"
            className="primary"
            aria-disabled={canRun ? undefined : true}
            aria-describedby={!canRun && runBlockedReason ? "phone-wf-blocked" : undefined}
            onClick={canRun ? onRun : undefined}
          >
            Run
          </button>
        )}
        <button type="button" onClick={onRuns}>
          {hasWorkflow ? "See this workflow's runs" : "See your runs"}
        </button>
        {hasWorkflow && (
          <button type="button" onClick={() => void copyLink()}>
            Copy link
          </button>
        )}
      </div>
      {!runHidden && !canRun && runBlockedReason && (
        <p className="phone-wf-note" id="phone-wf-blocked">
          {runBlockedReason}
        </p>
      )}
      {runError && (
        <p className="modal-error" role="alert">
          {runError}
        </p>
      )}
      <div role="status">
        {queued && (
          <p className="phone-wf-note">
            Queued. It will start when a slot is free.{" "}
            <button type="button" className="link-button" onClick={onQueuedRuns}>
              See Runs
            </button>{" "}
            <button type="button" className="link-button" onClick={onDismissQueued}>
              Dismiss
            </button>
          </p>
        )}
        <p className="phone-wf-copied">{copied ? "Link copied" : ""}</p>
      </div>
      {steps.length === 0 ? (
        <p className="phone-wf-empty">This workflow has no steps yet. Open it on a bigger screen to add some.</p>
      ) : (
        <ol className="phone-wf-steps" aria-label="Steps in run order">
          {steps.map((s) => (
            <li key={s.id} className="phone-wf-step">
              <span className="phone-wf-step-name">{s.name}</span>
              {s.type !== s.name && <span className="phone-wf-step-type">{s.type}</span>}
              <span className="phone-wf-step-after">
                {s.after.length === 0 ? "Starts first" : "After: " + s.after.join(", ")}
              </span>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}
