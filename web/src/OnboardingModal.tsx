"use client";

import { useEffect, useState } from "react";

type Props = {
  onClose: () => void;
  onOpenLibrary: () => void;
};

const STEPS = [
  {
    title: "Welcome to Dagweave",
    body: "Draw your workflow here and Dagweave writes the Argo YAML for you. It's standard YAML, so it runs on any Argo install.",
  },
  {
    title: "Add a step",
    body: "Click Add a step to put your first step on the canvas. The + under a step adds the next one.",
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
export function OnboardingModal({ onClose, onOpenLibrary }: Props) {
  const [step, setStep] = useState(0);
  const last = step === STEPS.length - 1;
  const current = STEPS[step];

  // Close on Escape, matching the rest of the overlay surfaces.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onClose]);

  // The first-run walkthrough is a soft prompt, not a gate: the backdrop passes
  // pointer events through to the canvas (see .onboarding-backdrop), so a click
  // meant for the canvas isn't trapped. Dismiss via Skip / Get started / Esc.
  return (
    <div className="modal-backdrop onboarding-backdrop" onClick={onClose}>
      <div className="modal onboarding" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>{current.title}</h2>
          <div className="code-actions">
            <button onClick={onClose}>Skip</button>
          </div>
        </div>

        <p className="onboarding-body">{current.body}</p>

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
    </div>
  );
}
