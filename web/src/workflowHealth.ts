// What a workflow's health row is allowed to say, given how few runs are behind
// it. Every rule here stops the table printing a number it has not
// earned: a p95 over four runs is the slowest run under another name, a trend
// off two runs a side is noise, and a rounded 100% over 382 runs hides the one
// and a half failures that are the whole reason anyone opened this screen. Each
// suppressed value carries the reason it was suppressed, so "we cannot tell"
// reads differently from "there is nothing to report".

import { fmtDuration } from "./runOverlay";
import { noNameWords } from "./runWords";
import type { RunBucket, WorkflowHealth } from "./types";

// Below this many timed runs, percentile_cont(0.95) interpolates between the top
// two values, so the answer is the slowest run wearing a percentile's name.
export const P95_MIN_SAMPLES = 20;

// A trend compares the two halves of the window and needs this many finished
// runs in each; below it one run flipping decides the verdict.
export const TREND_MIN_PER_HALF = 5;

// And it moves only on a change of this many percentage points of failure rate.
export const TREND_MIN_DELTA_PP = 5;

// A value the row can show, with the sentence that justifies it either way.
export type Cell = { text: string; title: string };

// The fields the runtime cells read. The table's row and the per-workflow modal's
// metrics both carry them and both print the same statistic over the same runs, so
// both go through the rules below instead of each keeping its own idea of when a
// p95 has been earned.
type Runtime = Pick<
  WorkflowHealth,
  | "failed"
  | "errored"
  | "failedRuntimeP50Sec"
  | "failedRuntimeSamples"
  | "runtimeSamples"
  | "runtimeP50Sec"
  | "runtimeP95Sec"
>;

export type TrendVerdict = "worse" | "better" | "flat" | "unknown";
export type Trend = Cell & { verdict: TrendVerdict };

// The em dash every suppressed value uses, so a missing number always looks the
// same whatever suppressed it.
const NONE = "—";

// successCell is a ratio of counts, which is fine at any sample size, but it
// never rounds a workflow with failures up to a clean 100%, nor one with
// successes down to 0%.
export function successCell(h: WorkflowHealth): Cell {
  const terminal = h.succeeded + h.failed + h.errored;
  if (h.total === 0) return { text: NONE, title: "No runs in this window." };
  if (terminal === 0)
    return {
      text: NONE,
      title: `${h.total} run${h.total === 1 ? "" : "s"} in this window, none finished yet.`,
    };
  const failures = h.failed + h.errored;
  const title = `${h.succeeded} of ${terminal} finished runs succeeded (${failures} failed).`;
  if (failures === 0) return { text: "100%", title };
  if (h.succeeded === 0) return { text: "0%", title };
  const pct = Math.min(99, Math.max(1, Math.round((h.succeeded / terminal) * 100)));
  return { text: `${pct}%`, title };
}

// Only successful runs have a duration, so a slowdown that ends in timeouts drops
// the runs that got slow. Say how many the number left out and how long they ran:
// "failed at 8 seconds" and "failed at 40 minutes" are different findings, and
// only the second one is the timing regression the percentile is hiding.
export function excludedNote(failures: number, timed: number, p50Sec: number): string {
  if (failures === 0) return "";
  const runs = `${failures} failed run${failures === 1 ? "" : "s"}`;
  if (timed === 0) return ` Excludes ${runs}, none of them timed.`;
  if (timed < failures)
    return ` Excludes ${runs}. The ${timed} with a duration ran a median of ${fmtDuration(p50Sec)} before failing.`;
  return ` Excludes ${runs}, which ran a median of ${fmtDuration(p50Sec)} before failing.`;
}

function excludedFrom(h: Runtime): string {
  return excludedNote(failureCount(h), h.failedRuntimeSamples, h.failedRuntimeP50Sec);
}

// A queued run is in the list because it exists and cancelling it is the only move
// left; it is out of the numbers above the list because nothing has been sent to a
// cluster, so it has no outcome and no duration. Say that where the two meet, and
// count from the server's figure and not from whichever page is loaded, so
// paging through the list cannot make the sentence wrong.
export function queuedNote(queued: number): string {
  if (!queued) return "";
  const runs = `${queued} queued run${queued === 1 ? "" : "s"}`;
  return `${runs} in this list ${queued === 1 ? "isn't" : "aren't"} counted above, because ${queued === 1 ? "it hasn't" : "they haven't"} been sent to a cluster.`;
}

// The median is a real median at any sample size, so it shows whenever a run was
// actually timed.
export function p50Cell(h: Runtime): Cell {
  if (h.runtimeSamples === 0)
    return { text: NONE, title: "No successful run in this window was timed." };
  return {
    text: fmtDuration(h.runtimeP50Sec),
    title: `Median of ${h.runtimeSamples} timed successful run${h.runtimeSamples === 1 ? "" : "s"}.${excludedFrom(h)}`,
  };
}

export function p95Cell(h: Runtime): Cell {
  if (h.runtimeSamples < P95_MIN_SAMPLES)
    return {
      text: NONE,
      title: `A p95 needs ${P95_MIN_SAMPLES} successful runs. This workflow has ${h.runtimeSamples}.`,
    };
  return {
    text: fmtDuration(h.runtimeP95Sec),
    title: `95th percentile of ${h.runtimeSamples} timed successful runs.${excludedFrom(h)}`,
  };
}

// trendCell compares the failure rate in the newer half of the window with the
// older half. It refuses a verdict until both halves hold enough finished runs,
// and the title always carries the counts the verdict came from.
export function trendCell(h: WorkflowHealth): Trend {
  if (h.recentTerminal < TREND_MIN_PER_HALF || h.priorTerminal < TREND_MIN_PER_HALF)
    return {
      verdict: "unknown",
      text: NONE,
      title: `A trend needs ${TREND_MIN_PER_HALF} finished runs in each half of the window. This one has ${h.recentTerminal} recent and ${h.priorTerminal} earlier.`,
    };
  const recent = (h.recentFailed / h.recentTerminal) * 100;
  const prior = (h.priorFailed / h.priorTerminal) * 100;
  const delta = recent - prior;
  const title = `${h.recentFailed} of ${h.recentTerminal} failed in the newer half of the window, against ${h.priorFailed} of ${h.priorTerminal} in the older half.`;
  if (delta >= TREND_MIN_DELTA_PP) return { verdict: "worse", text: "worse", title };
  if (delta <= -TREND_MIN_DELTA_PP) return { verdict: "better", text: "better", title };
  return { verdict: "flat", text: "steady", title };
}

// Runs waiting at a Suspend step for an approval, which the server counts apart from running.
export function approvalCount(h: Pick<WorkflowHealth, "needsApproval">): number {
  return h.needsApproval ?? 0;
}

export function failureCount(h: Pick<WorkflowHealth, "failed" | "errored">): number {
  return h.failed + h.errored;
}

// What one mark of the runs strip can be. There is no fifth state and no scale:
// the mark says a run happened in that slice of the window and how it ended, never
// how many, so three runs cannot draw a slope and thirty cannot draw a rise. So
// the strip has no minimum sample the way p95 and the trend do: one
// run is all the evidence "a run happened here" needs, and it is the only claim
// being made. The counts stay in the title, where a number reads as a number.
export type StripState = "none" | "ok" | "failed" | "running";

export type Strip = {
  marks: StripState[];
  // Short enough to be read out as part of the row it sits in.
  label: string;
  // The long form, in the cell's tooltip like every other value on the row.
  title: string;
  // Set only when there is no series to draw, and then it is the em dash.
  text?: string;
};

// runStrip turns one workflow's buckets into the marks the row draws and the two
// sentences that say the same thing in words.
export function runStrip(h: WorkflowHealth, bucketSeconds?: number): Strip {
  const buckets = h.buckets ?? [];
  if (buckets.length === 0 || !bucketSeconds)
    return {
      marks: [],
      label: "No run history for this window.",
      title: "No run history for this window.",
      text: NONE,
    };

  const marks = buckets.map(bucketState);
  const noun = bucketNoun(bucketSeconds);
  const n = buckets.length;
  const total = buckets.reduce((sum, b) => sum + b.total, 0);
  if (total === 0) {
    const sentence = `No runs in any of the ${n} ${noun}s this window covers.`;
    return { marks, label: sentence, title: sentence };
  }

  const active = marks.filter((s) => s !== "none").length;
  const bad = marks.filter((s) => s === "failed").length;
  const inFlight = buckets.reduce((sum, b) => sum + b.running, 0);
  const ran = `${total} run${total === 1 ? "" : "s"} across ${active} of ${n} ${noun}s`;
  const broke = bad === 0 ? "none had a failed run" : `${bad} had a failed run`;
  const flight =
    inFlight > 0 ? ` ${inFlight} run${inFlight === 1 ? "" : "s"} not finished yet.` : "";
  return {
    marks,
    label: `${ran}, and ${broke}.${flight}`,
    title: `${ran}, and ${broke}.${flight} Each mark is a ${noun} with at least one run.`,
  };
}

// A bucket holding a failure is a failure whatever else it holds, and a bucket
// whose runs have all still to finish has not earned the clean mark.
function bucketState(b: RunBucket): StripState {
  if (b.total === 0) return "none";
  if (b.failed > 0) return "failed";
  if (b.running === b.total) return "running";
  return "ok";
}

// What one mark stands for, so the sentence can name it instead of saying "bucket".
function bucketNoun(sec: number): string {
  if (sec === 3600) return "hour";
  if (sec === 86400) return "day";
  if (sec % 86400 === 0) return `${sec / 86400}-day block`;
  if (sec % 3600 === 0) return `${sec / 3600}-hour block`;
  return `${Math.round(sec / 60)}-minute block`;
}

const band = (h: WorkflowHealth) => (failureCount(h) > 0 ? 0 : h.total > 0 ? 1 : 2);

// Worst first, because the screen's question is which workflow is unhealthy.
// Anything that failed leads, ranked by how often; then the workflows that ran
// clean, busiest first; then the ones that did not run at all, which is its own
// kind of finding and belongs at the bottom.
export function rankWorkflows(rows: WorkflowHealth[]): WorkflowHealth[] {
  const failRate = (h: WorkflowHealth) => {
    const terminal = h.succeeded + h.failed + h.errored;
    return terminal > 0 ? failureCount(h) / terminal : 0;
  };
  return [...rows].sort((a, b) => {
    if (band(a) !== band(b)) return band(a) - band(b);
    if (band(a) === 0 && failRate(a) !== failRate(b)) return failRate(b) - failRate(a);
    if (band(a) === 0 && failureCount(a) !== failureCount(b))
      return failureCount(b) - failureCount(a);
    if (a.total !== b.total) return b.total - a.total;
    return name(a).localeCompare(name(b));
  });
}

// The ranking a poll applies. A row changes place only when it changes band, so a
// count ticking over does not reshuffle the table under the reader; a new row
// goes where the full ranking would put it within its band.
export function keepOrder(prev: WorkflowHealth[], next: WorkflowHealth[]): WorkflowHealth[] {
  const at = new Map(prev.map((h, i) => [h.workflowId, i]));
  return rankWorkflows(next)
    .map((h, i) => ({ h, place: at.get(h.workflowId) ?? prev.length + i }))
    .sort((a, b) => band(a.h) - band(b.h) || a.place - b.place)
    .map((x) => x.h);
}

export function name(h: WorkflowHealth): string {
  if (h.workflowName) return h.workflowName;
  const words = noNameWords(undefined, h.deletedWorkflowName);
  return h.deletedWorkflowName ? words : `${words} #${h.workflowId.slice(0, 8)}`;
}
