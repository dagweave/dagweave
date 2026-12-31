"use client";

import { useEffect, useState } from "react";
import { api } from "../api";
import { openLink } from "../ExecutionsModal";
import { stepOf } from "../pastRunValues";
import { routePath } from "../route";
import { timeAgo } from "../timeAgo";
import type { RunPhase } from "../types";

type Found = { runId: string; phase: RunPhase; at: string | undefined } | "none" | "unread" | null;

const WORDS: Record<RunPhase, string> = {
  QUEUED: "Queued",
  PENDING: "Pending",
  RUNNING: "Running",
  SUCCEEDED: "Succeeded",
  FAILED: "Failed",
  ERROR: "Errored",
  SUPERSEDED: "Superseded",
};

// How this step did in the workflow's newest run, and the way into that run.
export function LastRunOfStep({
  workflowId,
  names,
  onOpenRun,
}: {
  workflowId: string;
  // What the step is called in a run: its id and its display name.
  names: string[];
  onOpenRun?: (runId: string, step: string) => void;
}) {
  const [found, setFound] = useState<Found>(null);
  const key = names.join("|");
  useEffect(() => {
    let live = true;
    setFound(null);
    void (async () => {
      try {
        const latest = (await api.listWorkflowRuns(workflowId, { limit: 1 }))[0];
        if (!latest) return live && setFound("none");
        const run = await api.getRun(latest.id);
        const mine = (run.nodes ?? []).find((n) => key.split("|").includes(stepOf(n.name)));
        if (live) setFound(mine ? { runId: latest.id, phase: mine.phase, at: mine.finishedAt ?? mine.startedAt } : "none");
      } catch {
        if (live) setFound("unread");
      }
    })();
    return () => {
      live = false;
    };
  }, [workflowId, key]);

  if (found === null) return null;
  return (
    <div className="insp-lastrun" data-testid="step-last-run">
      <h4 className="node-info-sub">Last run of this step</h4>
      {found === "none" && <p className="node-info-hint">This step hasn't run yet.</p>}
      {found === "unread" && <p className="node-info-hint">The last run could not be read.</p>}
      {typeof found === "object" && (
        <p>
          <span className={`insp-lastrun-phase phase-${found.phase.toLowerCase()}`}>{WORDS[found.phase]}</span>
          {found.at && <> {timeAgo(found.at)}</>}{" "}
          {onOpenRun && (
            // A link and not a button: a viewer's panel sits in a disabled fieldset, which switches buttons off.
            <a
              className="link-button"
              href={routePath({ page: "run", runId: found.runId, step: names[0] })}
              onClick={(e) => openLink(e, () => onOpenRun(found.runId, names[0]))}
            >
              Open run
            </a>
          )}
        </p>
      )}
    </div>
  );
}
