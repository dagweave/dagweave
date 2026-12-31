"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import { cleanCron } from "./graph";
import type { CronConfig, ScheduleDeployment } from "./types";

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
  // Where the schedule is deployed, and as what; null when that could not be read.
  deployed: ScheduleDeployment[] | null;
}) {
  const [triggered, setTriggered] = useState(false);
  const [next, setNext] = useState("");
  // Read as it is saved, so a stray space is not a change.
  const saved = cleanCron(cron) ?? {};
  const specs = saved.schedules ?? (saved.schedule ? [saved.schedule] : []);
  const key = specs.join("\n");
  const tz = saved.timezone || "UTC";
  const off = !!saved.suspend;
  // A changed schedule does nothing until it is deployed again. A null field is unknown, so it matches nothing.
  const current = !!deployed?.every(
    (d) =>
      d.suspended === off &&
      // Off is off, whatever else changed.
      (off || ((d.schedules ?? []).join("\n") === key && d.timezone !== null && (d.timezone || "UTC") === tz)),
  );
  const live = isCron && !!deployed?.length && current && !off;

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
  else if (!deployed) text = "Couldn't check where this schedule is deployed";
  else if (off) text = current ? "Schedule is turned off" : "Schedule is turned off once deployed again";
  else if (specs.length === 0)
    text = deployed.length === 0 ? "Schedule not deployed" : current ? "No schedule set" : "No schedule once deployed again";
  else {
    const when = specs.length === 1 ? scheduleWords(specs[0]) : `Runs on ${specs.length} schedules`;
    const pending = deployed.length === 0 ? " once deployed" : current ? "" : " once deployed again";
    text = `${when} (${tz})${pending}.${next}`;
  }
  return <p className="starts-line">{text}</p>;
}
