"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import type { CronConfig } from "./types";

// A daily schedule reads as a time; anything else is quoted as written.
function scheduleWords(spec: string): string {
  const daily = /^(\d{1,2}) (\d{1,2}) \* \* \*$/.exec(spec.trim());
  if (!daily) return `Runs on the schedule ${spec.trim()}`;
  return `Runs at ${daily[2].padStart(2, "0")}:${daily[1].padStart(2, "0")} every day`;
}

// One line saying what starts a saved workflow, and when it next will.
export function StartsLine({
  workflowId,
  isCron,
  cron,
  deployed,
}: {
  workflowId: string;
  isCron: boolean;
  cron: CronConfig;
  // The schedules each deployment was installed with; empty when there is none.
  deployed: string[][];
}) {
  const [triggered, setTriggered] = useState(false);
  const [next, setNext] = useState("");
  const specs = cron.schedules?.length ? cron.schedules : cron.schedule?.trim() ? [cron.schedule] : [];
  const key = specs.join("\n");
  const tz = cron.timezone?.trim() || "UTC";
  // A changed schedule does nothing until it is deployed again.
  const current = deployed.every((d) => d.join("\n") === key);
  const live = isCron && deployed.length > 0 && current && !cron.suspend;

  useEffect(() => {
    setTriggered(false);
    if (isCron) return;
    let alive = true;
    api
      .listWorkflowTriggers(workflowId)
      .then((t) => alive && setTriggered(t.some((x) => x.enabled)))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [workflowId, isCron]);

  useEffect(() => {
    setNext("");
    if (!live || !key) return;
    let alive = true;
    Promise.all(key.split("\n").map((s) => api.schedulePreview(s, tz))).then(
      (all) => {
        const first = all.flatMap((p) => p.next.slice(0, 1)).map((t) => Date.parse(t));
        if (!alive || first.length === 0) return;
        const at = new Intl.DateTimeFormat("en-GB", {
          timeZone: tz,
          day: "numeric",
          month: "short",
          hour: "2-digit",
          minute: "2-digit",
        }).format(Math.min(...first));
        setNext(` Next: ${at}`);
      },
      () => {},
    );
    return () => {
      alive = false;
    };
  }, [live, key, tz]);

  let text: string;
  if (!isCron) text = triggered ? "Runs when a trigger fires or someone starts it" : "Runs when someone starts it";
  else if (cron.suspend) text = "Schedule is turned off";
  else if (deployed.length === 0 && specs.length === 0) text = "Schedule not deployed";
  else {
    const when = specs.length === 1 ? scheduleWords(specs[0]) : `Runs on ${specs.length} schedules`;
    const pending = deployed.length === 0 ? " once deployed" : current ? "" : " once deployed again";
    text = `${when} (${tz})${pending}.${next}`;
  }
  return <p className="starts-line">{text}</p>;
}
