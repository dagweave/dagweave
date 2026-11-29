"use client";

import { useEffect, useState } from "react";

// The raw canvas signals the checklist reads. These are the same values App
// already tracks (nodes/edges arrays, the YAML slide-out toggle, the copy
// action); the checklist derives progress from them and does not own any.
export type ChecklistSignals = {
  nodeCount: number;
  edgeCount: number;
  // Whether the YAML/output viewer has been opened at least once.
  yamlViewed: boolean;
  // Whether the generated YAML has been copied at least once.
  yamlCopied: boolean;
};

export type ChecklistStep = {
  key: "node" | "connect" | "yaml" | "copy";
  label: string;
  done: boolean;
};

// Pure mapping from canvas signals to the four onboarding steps and their
// completion. Side-effect free so the completion logic is testable in
// isolation from React.
//
// The terminal step is "copy your Argo YAML", not "save": copying the real,
// portable YAML is reachable by any user, whereas an unverified account can
// never complete a save, and an onboarding step you cannot finish is worse than
// none.
export function computeChecklist(s: ChecklistSignals): ChecklistStep[] {
  return [
    { key: "node", label: "Add your first step", done: s.nodeCount >= 1 },
    {
      key: "connect",
      label: "Connect two steps",
      // An edge is the real "connected" signal; fall back to a second node so a
      // two-node graph the user hasn't wired yet still reads as progress.
      done: s.edgeCount >= 1 || s.nodeCount >= 2,
    },
    { key: "yaml", label: "View the generated YAML", done: s.yamlViewed },
    { key: "copy", label: "Copy your Argo YAML", done: s.yamlCopied },
  ];
}

export function allDone(steps: ChecklistStep[]): boolean {
  return steps.every((step) => step.done);
}

type Props = {
  nodeCount: number;
  edgeCount: number;
  // The live YAML slide-out toggle and a "YAML just copied" pulse. The checklist
  // latches each into a "has ever happened" flag internally, since both are
  // transient.
  yamlOpen: boolean;
  yamlCopied: boolean;
  onDismiss: () => void;
  onConnect: () => void;
};

// A small, dismissible corner card that guides a first-time user through
// building and seeing their first workflow. It ticks steps off automatically as
// it observes the real canvas state, then shows a brief success state with a
// soft connector CTA.
export function OnboardingChecklist({
  nodeCount,
  edgeCount,
  yamlOpen,
  yamlCopied,
  onDismiss,
  onConnect,
}: Props) {
  // Latch the transient signals: once the YAML has been viewed or copied, the
  // step stays complete even after the drawer closes / the copy pulse resets.
  const [yamlViewed, setYamlViewed] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (yamlOpen) setYamlViewed(true);
  }, [yamlOpen]);
  useEffect(() => {
    if (yamlCopied) setCopied(true);
  }, [yamlCopied]);

  const steps = computeChecklist({ nodeCount, edgeCount, yamlViewed, yamlCopied: copied });
  const complete = allDone(steps);
  const doneCount = steps.filter((s) => s.done).length;

  return (
    <div className="onboarding-checklist" role="complementary" aria-label="Getting started">
      <div className="onboarding-checklist-head">
        <strong>{complete ? "Your first workflow is built" : "Get started"}</strong>
        <button
          className="onboarding-checklist-close"
          onClick={onDismiss}
          aria-label={complete ? "Close" : "Dismiss getting started"}
          title={complete ? "Close" : "Dismiss"}
        >
          ✕
        </button>
      </div>

      {complete ? (
        <>
          <p className="onboarding-checklist-success">
            Connect a cluster to run it, or keep building.
          </p>
          <div className="onboarding-checklist-cta">
            <button className="primary" onClick={onConnect}>
              Connect a cluster
            </button>
            <button onClick={onDismiss}>Dismiss</button>
          </div>
        </>
      ) : (
        <>
          <ul className="onboarding-checklist-steps">
            {steps.map((step) => (
              <li key={step.key} className={step.done ? "done" : undefined}>
                <span className="onboarding-checklist-tick" aria-hidden="true">
                  {step.done ? "✓" : ""}
                </span>
                <span className="sr-only">{step.done ? "Done: " : "To do: "}</span>
                {step.label}
              </li>
            ))}
          </ul>
          <div className="onboarding-checklist-progress" aria-live="polite">
            {doneCount} of {steps.length} done
          </div>
        </>
      )}
    </div>
  );
}
