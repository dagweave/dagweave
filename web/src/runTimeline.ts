// Layout for the run view's timeline: one bar per step against the run's own
// clock, in the order the run reached them, so the chart keeps the shape of the
// DAG. Row order is a view choice (see sortBars); the clock is not: offsets and
// widths are computed off the run's window and never move when the rows do.
//
// A bar splits at the container's own start, so waiting for a pod reads apart
// from doing the work. Time with no step running is its own set of gaps, so the
// parts add up to the run's duration.

import { podLogNodes } from "./runOverlay";
import type { RunNode, RunNodeSegments, RunPhase } from "./types";

// `running` marks a step with no finish time: its bar reaches the live edge and
// is drawn open on the right and does not imply an end nobody recorded.
// `split` is null for a step that waited no measurable time, for one with no
// pod, and for one whose wait was never reported. `queue` says which.
export type TimelineBar = {
  id: string;
  name: string;
  phase: RunPhase;
  startMs: number;
  offsetPct: number;
  widthPct: number;
  durationMs: number;
  running: boolean;
  split: TimelineSplit | null;
  queue: QueueState;
  podWait: PodWait | null;
  work: TimelineWork | null;
};

// "noPod" is a group, retry parent, suspend or cached result; "unknown" is a connector that did not say.
export type QueueState = "measured" | "noPod" | "unknown";

// A measured wait split at the pod's creation and scheduling; a part is absent unless both ends came in order.
export type PodWait = {
  createMs?: number;
  placeMs?: number;
  startMs?: number;
};

// Time in the run with no step running: before the first, between two, or after the last.
export type GapKind = "starting" | "between" | "finishing";

export type TimelineGap = {
  kind: GapKind;
  ms: number;
  offsetPct: number;
  widthPct: number;
};

// The run's duration split four ways, which always add up to windowMs.
export type TimelineTotals = {
  stepsMs: number;
  startingMs: number;
  betweenMs: number;
  finishingMs: number;
};

// Queue and work either side of the container's start. `queuePct` is the queue's
// share of the bar, not of the axis, so the view nests it inside the bar.
// `workMs` is 0 for a step that never got past the queue.
export type TimelineSplit = {
  queueMs: number;
  workMs: number;
  queuePct: number;
};

export type PartKind = "podCreation" | "artifactLoad" | "artifactSave" | "logSave";

// One named part of the work, from Argo's own spans. The length is a
// measurement; the position is not, because the connector sends durations and no
// timestamps. Each part is therefore drawn where Argo does it (loading before
// the command, saving after it), so what is left bare between them is the part
// nobody measured, which is usually the command itself.
export type TimelinePart = {
  kind: PartKind;
  ms: number;
  offsetPct: number;
  widthPct: number;
};

// `parts` holds only what was measured; a part nobody measured is not in here at
// all, while a part measured at zero is, with ms 0. `unexplainedMs` is the work
// no part accounts for, and is 0 when the parts cover it or run past it.
// `overrun` says they measure more than the step worked, which spans are allowed
// to do: they can overlap the wall clock. The strip is then cut at the bar's
// edge, and the durations stay the measured ones.
export type TimelineWork = {
  parts: TimelinePart[];
  unexplainedMs: number;
  overrun: boolean;
};

export type Timeline = {
  bars: TimelineBar[];
  // The run's own start to its finish, else the steps' own span.
  windowMs: number;
  gaps: TimelineGap[];
  totals: TimelineTotals;
};

// The run starts before its first step and ends after its last, which the steps alone cannot say.
export type RunClock = { startedAt?: string; finishedAt?: string };

// A sub-percent step still has to be visible and clickable.
const MIN_WIDTH_PCT = 0.6;

// Neither half of a split bar may vanish: a step that queued a second before an
// hour of work still has to show that second.
const MIN_SEG_PCT = 2;

// readQueue divides a bar at the container's start. A skewed container start
// (before the node started or after it finished) counts as not reported, since
// clamping it into range would invent the wait. A pod the scheduler never
// placed started no container, and its bar is all wait.
function readQueue(
  node: RunNode,
  start: number,
  end: number,
): { split: TimelineSplit | null; queue: QueueState } {
  if (node.hasPod === false) return { split: null, queue: "noPod" };
  if (!node.containerStartedAt) {
    if (node.wait?.kind === "unschedulable" && end > start) {
      return { split: { queueMs: end - start, workMs: 0, queuePct: 100 }, queue: "measured" };
    }
    return UNKNOWN;
  }
  const containerStart = Date.parse(node.containerStartedAt);
  if (Number.isNaN(containerStart)) return UNKNOWN;
  if (containerStart < start || containerStart > end) return UNKNOWN;

  const queueMs = containerStart - start;
  if (queueMs === 0) return { split: null, queue: "measured" };
  const workMs = end - containerStart;
  const rawPct = (queueMs / (end - start)) * 100;
  // A step that was all queue keeps the whole bar; there is no work to squeeze in.
  const queuePct =
    workMs === 0 ? 100 : Math.min(Math.max(rawPct, MIN_SEG_PCT), 100 - MIN_SEG_PCT);
  return { split: { queueMs, workMs, queuePct }, queue: "measured" };
}

const UNKNOWN = { split: null, queue: "unknown" } as const;

// readPodWait splits a measured wait at the pod's creation and scheduling.
function readPodWait(node: RunNode, start: number, split: TimelineSplit | null): PodWait | null {
  if (!split || !node.containerStartedAt) return null;
  const created = node.podCreatedAt ? Date.parse(node.podCreatedAt) : NaN;
  const placed = node.podScheduledAt ? Date.parse(node.podScheduledAt) : NaN;
  const started = Date.parse(node.containerStartedAt);
  const part = (a: number, b: number) =>
    Number.isNaN(a) || Number.isNaN(b) || b < a ? undefined : b - a;
  const wait: PodWait = {
    createMs: part(start, created),
    placeMs: part(created, placed),
    startMs: part(placed, started),
  };
  if (wait.createMs === undefined && wait.placeMs === undefined && wait.startMs === undefined) {
    return null;
  }
  return wait;
}

// ranPod picks the steps whose time counts as a step running. A group or retry
// parent spans its children and would hide the gaps between them. An older
// connector does not say, so any sign of a pod counts.
function ranPod(node: RunNode): boolean {
  if (node.hasPod !== undefined) return node.hasPod;
  return node.exitCode !== undefined || !!node.containerStartedAt || !!node.resources;
}

// Argo's order of operations: artifacts load before the command runs and save
// after it, whichever executor container does the work (init and wait, or 4.1's
// supervisor). Pod creation is timed by the controller, so it leads.
const LEADING: PartKind[] = ["podCreation", "artifactLoad"];
const TRAILING: PartKind[] = ["artifactSave", "logSave"];
const FIELD: Record<PartKind, keyof RunNodeSegments> = {
  podCreation: "podCreationMs",
  artifactLoad: "artifactLoadMs",
  artifactSave: "artifactSaveMs",
  logSave: "logSaveMs",
};

// readWork lays the measured parts over the working half of the bar: the leading
// ones from the container's start rightwards, the trailing ones from the bar's
// end leftwards. Widths are true to the work's own clock and are never scaled to
// fill it, so parts that measure more than the step worked are cut at the edge
// and not squeezed to fit. A part is skipped only when the field is missing
// or unusable: a negative or infinite duration is nobody's measurement.
function readWork(
  split: TimelineSplit | null,
  durationMs: number,
  node: RunNode,
): TimelineWork | null {
  if (!node.segments) return null;
  const measured: { kind: PartKind; ms: number }[] = [];
  let leadCount = 0;
  for (const kind of [...LEADING, ...TRAILING]) {
    const ms = node.segments[FIELD[kind]];
    if (typeof ms !== "number" || !Number.isFinite(ms) || ms < 0) continue;
    measured.push({ kind, ms });
    if (LEADING.includes(kind)) leadCount++;
  }
  if (measured.length === 0) return null;

  const workMs = split ? split.workMs : durationMs;
  // Dividing by a step that never got past the queue would draw every part full width.
  const spanMs = Math.max(1, workMs);
  const room = split ? 100 - split.queuePct : 100;
  const parts: TimelinePart[] = measured.map((m) => ({ ...m, offsetPct: 0, widthPct: 0 }));

  let left = split ? split.queuePct : 0;
  let right = 100;
  for (let i = 0; i < leadCount; i++) {
    const w = Math.min((parts[i].ms / spanMs) * room, right - left);
    parts[i].offsetPct = left;
    parts[i].widthPct = w;
    left += w;
  }
  for (let i = parts.length - 1; i >= leadCount; i--) {
    const w = Math.min((parts[i].ms / spanMs) * room, right - left);
    right -= w;
    parts[i].offsetPct = right;
    parts[i].widthPct = w;
  }

  const total = measured.reduce((sum, m) => sum + m.ms, 0);
  return { parts, unexplainedMs: Math.max(0, workMs - total), overrun: total > workMs };
}

// Steps with no start timestamp are left off: an older connector sends none, and
// a step that has not started owns none of the run's time yet.
export function buildTimeline(
  nodes: RunNode[] | undefined,
  now: number,
  run?: RunClock,
): Timeline | null {
  const spans: { node: RunNode; start: number; end: number; running: boolean }[] = [];
  for (const node of podLogNodes(nodes ?? [])) {
    if (!node.startedAt) continue;
    const start = Date.parse(node.startedAt);
    if (Number.isNaN(start)) continue;
    const finish = node.finishedAt ? Date.parse(node.finishedAt) : NaN;
    const running = Number.isNaN(finish);
    spans.push({ node, start, end: Math.max(start, running ? now : finish), running });
  }
  if (spans.length === 0) return null;
  // Stable, so parallel siblings keep the server's DAG order behind the clock.
  spans.sort((a, b) => a.start - b.start);

  const stepsStart = Math.min(...spans.map((s) => s.start));
  const stepsEnd = Math.max(...spans.map((s) => s.end));
  const runStart = run?.startedAt ? Date.parse(run.startedAt) : NaN;
  const runEnd = run?.finishedAt ? Date.parse(run.finishedAt) : NaN;
  const finished = !Number.isNaN(runEnd);
  // Where the run's clock and its steps disagree, the steps win.
  const windowStart = Number.isNaN(runStart) ? stepsStart : Math.min(runStart, stepsStart);
  let windowEnd = stepsEnd;
  if (finished) windowEnd = Math.max(runEnd, stepsEnd);
  else if (!Number.isNaN(runStart)) windowEnd = Math.max(now, stepsEnd);
  // A whole run inside one millisecond would divide by zero.
  const windowMs = Math.max(1, windowEnd - windowStart);

  const bars = spans.map(({ node, start, end, running }): TimelineBar => {
    const durationMs = end - start;
    const rawWidth = (durationMs / windowMs) * 100;
    const widthPct = Math.min(Math.max(rawWidth, MIN_WIDTH_PCT), 100);
    const queue = readQueue(node, start, end);
    return {
      id: node.id,
      name: node.name || node.id,
      phase: node.phase,
      startMs: start,
      // A floored bar at the far right gets nudged back inside, by under a percent.
      offsetPct: Math.min(((start - windowStart) / windowMs) * 100, 100 - widthPct),
      widthPct,
      durationMs,
      running,
      split: queue.split,
      queue: queue.queue,
      podWait: readPodWait(node, start, queue.split),
      work: readWork(queue.split, durationMs, node),
    };
  });

  const pods = spans.filter((s) => ranPod(s.node));
  const { gaps, totals } = readGaps(
    pods.length > 0 ? pods : spans,
    windowStart,
    windowStart + windowMs,
    finished,
  );
  return { bars, windowMs, gaps, totals };
}

// readGaps finds the stretches of the window when none of the given steps was
// running. A run still going has no "finishing" yet: its trailing gap is between steps.
function readGaps(
  spans: { start: number; end: number }[],
  windowStart: number,
  windowEnd: number,
  finished: boolean,
): { gaps: TimelineGap[]; totals: TimelineTotals } {
  const windowMs = windowEnd - windowStart;
  const sorted = [...spans].sort((a, b) => a.start - b.start);
  const raw: { kind: GapKind; from: number; to: number }[] = [];
  let reach = windowStart;
  for (const [i, s] of sorted.entries()) {
    if (s.start > reach) raw.push({ kind: i === 0 ? "starting" : "between", from: reach, to: s.start });
    reach = Math.max(reach, s.end);
  }
  if (windowEnd > reach) {
    raw.push({ kind: finished ? "finishing" : "between", from: reach, to: windowEnd });
  }

  const totals: TimelineTotals = { stepsMs: windowMs, startingMs: 0, betweenMs: 0, finishingMs: 0 };
  const gaps = raw.map(({ kind, from, to }): TimelineGap => {
    const ms = to - from;
    totals.stepsMs -= ms;
    totals[`${kind}Ms`] += ms;
    return {
      kind,
      ms,
      offsetPct: ((from - windowStart) / windowMs) * 100,
      widthPct: (ms / windowMs) * 100,
    };
  });
  return { gaps, totals };
}

export type BarSort = "run" | "duration";

// Row order only. Nothing here touches offsetPct or widthPct, so switching the
// sort re-stacks the rows and leaves every bar where the clock put it.
export function sortBars(bars: TimelineBar[], sort: BarSort): TimelineBar[] {
  // By the start itself: offsetPct is clamped at the right edge, where different starts tie.
  if (sort === "run") return [...bars].sort((a, b) => a.startMs - b.startMs || a.name.localeCompare(b.name));
  // Equal-length steps fall back to start order so the list holds still.
  return [...bars].sort((a, b) => b.durationMs - a.durationMs || a.offsetPct - b.offsetPct);
}

// Run order: started steps by start time, then the rest in dependency order, ties by name.
export function runOrder(all: RunNode[]): RunNode[] {
  const started = all
    .filter((n) => n.startedAt)
    .sort((a, b) => Date.parse(a.startedAt!) - Date.parse(b.startedAt!) || a.name.localeCompare(b.name));
  return [...started, ...unstartedOrder(all, all.filter((n) => !n.startedAt))];
}

// Steps with no start time, in dependency order by Argo's children, ties by name.
export function unstartedOrder(all: RunNode[], unstarted: RunNode[]): RunNode[] {
  const depth = new Map<string, number>();
  // Longest path, bounded by the node count so a malformed cycle still ends.
  for (let pass = 0, grew = true; grew && pass < all.length; pass++) {
    grew = false;
    for (const n of all) {
      for (const c of n.children ?? []) {
        const d = (depth.get(n.id) ?? 0) + 1;
        if (d > (depth.get(c) ?? 0)) {
          depth.set(c, d);
          grew = true;
        }
      }
    }
  }
  return [...unstarted].sort((a, b) => (depth.get(a.id) ?? 0) - (depth.get(b.id) ?? 0) || a.name.localeCompare(b.name));
}
