"use client";

import { useEffect, useState } from "react";
import { api } from "./api";

// The newest run of one workflow, but only when it failed: the editor header says so and links to it.
// Kept out of App state; the header owns what it shows. A failed fetch shows nothing, not an error.
export function useLastFailedRun(workflowId: string | null | undefined): { id: string; at: string } | null {
  const [found, setFound] = useState<{ id: string; at: string } | null>(null);
  useEffect(() => {
    setFound(null);
    if (!workflowId) return;
    let live = true;
    const load = () =>
      api
        .listWorkflowRuns(workflowId, { limit: 1 })
        .then((runs) => {
          if (!live) return;
          const last = runs[0];
          const at = last?.finishedAt ?? last?.startedAt ?? last?.createdAt;
          setFound(last && at && !last.rejection && (last.phase === "FAILED" || last.phase === "ERROR") ? { id: last.id, at } : null);
        })
        .catch(() => {});
    void load();
    const t = setInterval(() => void load(), 30_000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [workflowId]);
  return found;
}
