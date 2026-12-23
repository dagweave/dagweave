"use client";

import { useEffect, useState } from "react";

type Props = {
  onClose: () => void;
  onOpenLibrary: () => void;
  // The step now showing, so App can ring the control that step names.
  onStep?: (step: number) => void;
  // The card's element, so App can reserve its height in Fit View.
  rootRef?: (el: HTMLDivElement | null) => void;
};

const STEPS = [
  {
    title: "Welcome to Dagweave",
    body: "Draw your workflow here and Dagweave writes the Argo YAML for you. It's standard YAML, so it runs on any Argo install.",
  },
  {
    title: "Add a step",
    body: "Click Add a step to put your first step on the canvas, or Add a trigger to start from an event. The + under a step adds the next one.",
  },
  {
    title: "Connect steps",
    body: "Drag from one step's output to another step's input. The second step then waits for the first and gets its output. Click a step to change its settings.",
  },
  {
    title: "Get the YAML",
    body: "Click the arrow next to Run, then Get YAML. Copy it or download it.",
  },
];

// First-run walkthrough of the core loop. Dismissible; also reopenable from the
// Help button. The last step opens the library so the user lands in a working
// graph and not a blank canvas.
export function OnboardingModal({ onClose, onOpenLibrary, onStep, rootRef }: Props) {
  const [step, setStep] = useState(0);
  const last = step === STEPS.length - 1;
  const current = STEPS[step];

  useEffect(() => {
    onStep?.(step);
  }, [step, onStep]);

  // Close on Escape, matching the rest of the overlay surfaces.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onClose]);

  // The tour is a soft prompt, not a gate: it sits inside the canvas pane, under the banner column,
  // and nothing around it is blocked. Dismiss via Skip / Get started / Esc.
  return (
    <div
      ref={rootRef}
      className="modal onboarding"
      role="dialog"
      aria-modal="false"
      aria-labelledby="onboarding-title"
    >
      <div className="code-header">
        <h2 id="onboarding-title">{current.title}</h2>
        <div className="code-actions">
          <button onClick={onClose}>Skip</button>
        </div>
      </div>

      <p className="onboarding-body">{current.body}</p>
      <div className="sr-only" role="status">
        {`Tour, step ${step + 1} of ${STEPS.length}: ${current.title}`}
      </div>

      <div className="onboarding-dots">
        {STEPS.map((s, i) => (
          <span
            key={s.title}
            className={i === step ? "onboarding-dot active" : "onboarding-dot"}
          />
        ))}
      </div>

      <div className="modal-actions">
        <button onClick={() => setStep((s) => s - 1)} disabled={step === 0}>
          Back
        </button>
        {last ? (
          <>
            <button
              onClick={() => {
                onClose();
                onOpenLibrary();
              }}
            >
              Start from an example
            </button>
            <button className="primary" onClick={onClose}>
              Start from scratch
            </button>
          </>
        ) : (
          <button className="primary" onClick={() => setStep((s) => s + 1)}>
            Next
          </button>
        )}
      </div>
    </div>
  );
}
