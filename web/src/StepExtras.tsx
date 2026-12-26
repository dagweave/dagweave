import { useEffect, useState } from "react";
import { api } from "./api";
import type { PodEvent } from "./types";

// What the cluster said about a step's pod, and a way to run just that step again.
export function StepExtras({
  runId,
  nodeId,
  events,
  onRetry,
  lockedBy,
}: {
  runId: string;
  nodeId: string;
  // The run detail's say that the connector reads pod events.
  events: boolean;
  // Set when this step failed and the run can be retried.
  onRetry?: () => void;
  // The id of the element that says why this caller may not retry. Set means the button stays but does nothing.
  lockedBy?: string;
}) {
  const [list, setList] = useState<PodEvent[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!events) return;
    let live = true;
    api
      .getNodeEvents(runId, nodeId)
      .then((r) => live && setList(r.events))
      .catch((e: unknown) => live && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      live = false;
    };
  }, [runId, nodeId, events]);

  if (!events && !onRetry) return null;
  return (
    <div className="run-step-extras">
      {events && (
        <div data-testid="step-events">
          <strong>Events</strong>
          {error && <p className="connector-meta">{error}</p>}
          {list && list.length === 0 && <p className="connector-meta">No events for this pod.</p>}
          {list && list.length > 0 && (
            <ul className="run-step-events">
              {list.map((e, i) => (
                <li key={i} className={e.type === "Warning" ? "warning" : undefined}>
                  {e.reason}: {e.message}
                  {e.count > 1 ? ` (x${e.count})` : ""}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      {onRetry && (
        <div>
          <button
            type="button"
            onClick={lockedBy ? undefined : onRetry}
            aria-disabled={lockedBy ? true : undefined}
            aria-describedby={lockedBy}
            title="Run this step again. Argo also restarts any other failed step of the run."
          >
            Retry step
          </button>
        </div>
      )}
    </div>
  );
}
