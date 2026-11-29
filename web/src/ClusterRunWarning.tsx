// Shown once before a run goes to a cluster when its images look like ones that
// only worked on the author's laptop. It warns and gets out of the way: running
// anyway is one click, because the names are a guess and the author knows better.
"use client";

import { useDialog } from "./useDialog";
import type { LocalOnlyWarning } from "./localOnlyImages";

export function ClusterRunWarning({
  cluster,
  warnings,
  onAnswer,
}: {
  cluster: string;
  warnings: LocalOnlyWarning[];
  onAnswer: (run: boolean) => void;
}) {
  const dialog = useDialog(() => onAnswer(false));
  return (
    <div
      className="confirm-overlay"
      onPointerDown={dialog.backdrop.onPointerDown}
      onClick={(e) => {
        e.stopPropagation();
        dialog.backdrop.onClick(e);
      }}
    >
      <div
        className="confirm-dialog cluster-warning"
        role="alertdialog"
        aria-modal="true"
        aria-label={`Before this runs on ${cluster}`}
        ref={dialog.panel}
        tabIndex={-1}
      >
        <h3 className="confirm-title">Before this runs on {cluster}</h3>
        <p className="confirm-body">Some of this workflow may only have worked on your laptop.</p>
        <ul className="cluster-warning-list">
          {warnings.map((w) => (
            <li key={w.image}>
              <code>{w.image}</code>{" "}
              {w.why === "built-here"
                ? `looks like an image built on your laptop. ${cluster} pulls images from a registry, so push it to one first or the step won't start.`
                : `${w.image.includes(":") ? "is" : "has no tag, so it means"} :latest. ${cluster} may pull a different image from the one on your laptop, so pin a version to run the same thing in both places.`}
            </li>
          ))}
        </ul>
        <p className="confirm-body cluster-warning-note">
          This is a guess from the image names. If these images are in a registry {cluster}{" "}
          can reach, go ahead.
        </p>
        <div className="confirm-actions">
          <button onClick={() => onAnswer(false)}>Cancel</button>
          <button className="primary" onClick={() => onAnswer(true)}>
            Run on {cluster} anyway
          </button>
        </div>
      </div>
    </div>
  );
}
