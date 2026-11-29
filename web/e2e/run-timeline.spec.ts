import { test, expect } from "@playwright/test";
import { buildTimeline, sortBars } from "../src/runTimeline";
import type { RunNode } from "../src/types";

// A fixed wall clock, so a running step's bar is arithmetic and not a race.
const T0 = Date.parse("2026-07-31T10:00:00.000Z");
const at = (sec: number) => new Date(T0 + sec * 1000).toISOString();

function node(over: Partial<RunNode> & { id: string }): RunNode {
  return { name: over.id, phase: "SUCCEEDED", ...over };
}

test("orders bars the way the run reached them and places them on its clock", () => {
  const tl = buildTimeline(
    [
      node({ id: "train", startedAt: at(20), finishedAt: at(100) }),
      node({ id: "fetch", startedAt: at(0), finishedAt: at(20) }),
      node({ id: "publish", startedAt: at(100), finishedAt: at(120) }),
    ],
    T0,
  );
  expect(tl).not.toBeNull();
  expect(tl!.windowMs).toBe(120_000);
  expect(tl!.bars.map((b) => b.id)).toEqual(["fetch", "train", "publish"]);

  const train = tl!.bars[1];
  expect(train.offsetPct).toBeCloseTo(100 / 6);
  expect(train.widthPct).toBeCloseTo(200 / 3);
  expect(train.running).toBe(false);
});

// The axis belongs to the run, so only the stacking order may move between sorts.
test("re-stacks rows by duration without moving a bar on the axis", () => {
  const tl = buildTimeline(
    [
      node({ id: "fetch", startedAt: at(0), finishedAt: at(20) }),
      node({ id: "train", startedAt: at(20), finishedAt: at(100) }),
      node({ id: "publish", startedAt: at(100), finishedAt: at(120) }),
    ],
    T0,
  )!;

  expect(sortBars(tl.bars, "run").map((b) => b.id)).toEqual([
    "fetch",
    "train",
    "publish",
  ]);
  const byDuration = sortBars(tl.bars, "duration");
  expect(byDuration.map((b) => b.id)).toEqual(["train", "fetch", "publish"]);

  // Same objects, same geometry: the sort is a view of the rows, not of the clock.
  for (const bar of byDuration) {
    const same = tl.bars.find((b) => b.id === bar.id)!;
    expect(bar.offsetPct).toBe(same.offsetPct);
    expect(bar.widthPct).toBe(same.widthPct);
  }
  expect(tl.bars.map((b) => b.id)).toEqual(["fetch", "train", "publish"]);
});

// Equal durations would otherwise shuffle between renders and the eye loses the row.
test("falls back to start order when two steps ran for the same time", () => {
  const tl = buildTimeline(
    [
      node({ id: "second", startedAt: at(60), finishedAt: at(120) }),
      node({ id: "first", startedAt: at(0), finishedAt: at(60) }),
    ],
    T0,
  )!;
  expect(sortBars(tl.bars, "duration").map((b) => b.id)).toEqual(["first", "second"]);
});

test("parallel steps overlap on the axis instead of stacking end to end", () => {
  const tl = buildTimeline(
    [
      node({ id: "a", startedAt: at(0), finishedAt: at(60) }),
      node({ id: "b", startedAt: at(0), finishedAt: at(30) }),
    ],
    T0,
  );
  expect(tl!.windowMs).toBe(60_000);
  expect(tl!.bars.map((b) => b.offsetPct)).toEqual([0, 0]);
  expect(tl!.bars.map((b) => b.widthPct)).toEqual([100, 50]);
});

test("a step with no finish time runs to the live edge and stays open", () => {
  const now = T0 + 90_000;
  const tl = buildTimeline(
    [
      node({ id: "done", startedAt: at(0), finishedAt: at(30) }),
      node({ id: "going", phase: "RUNNING", startedAt: at(30) }),
    ],
    now,
  );
  expect(tl!.windowMs).toBe(90_000);

  const going = tl!.bars[1];
  expect(going.id).toBe("going");
  expect(going.running).toBe(true);
  expect(going.durationMs).toBe(60_000);
  // Reaches the right edge of the axis: the axis ends at now, and so does the bar.
  expect(going.offsetPct + going.widthPct).toBeCloseTo(100);
  expect(tl!.bars[0].running).toBe(false);
});

test("the axis grows with the clock while a step is still going", () => {
  const nodes = [node({ id: "going", phase: "RUNNING", startedAt: at(0) })];
  expect(buildTimeline(nodes, T0 + 10_000)!.windowMs).toBe(10_000);
  expect(buildTimeline(nodes, T0 + 45_000)!.windowMs).toBe(45_000);
});

test("leaves out steps with no start timestamp", () => {
  const tl = buildTimeline(
    [
      node({ id: "ran", startedAt: at(0), finishedAt: at(10) }),
      node({ id: "queued", phase: "PENDING" }),
      node({ id: "unparseable", startedAt: "not a date" }),
    ],
    T0,
  );
  expect(tl!.bars.map((b) => b.id)).toEqual(["ran"]);
});

test("returns null when no step carries a timestamp", () => {
  expect(buildTimeline([node({ id: "a" }), node({ id: "b" })], T0)).toBeNull();
  expect(buildTimeline([], T0)).toBeNull();
  expect(buildTimeline(undefined, T0)).toBeNull();
});

test("drops the orchestration root so one bar cannot span the whole axis", () => {
  const tl = buildTimeline(
    [
      { id: "nightly-etl", name: "nightly-etl", phase: "SUCCEEDED", startedAt: at(0), finishedAt: at(60) },
      node({ id: "hash1", name: "step", startedAt: at(5), finishedAt: at(55) }),
    ],
    T0,
  );
  expect(tl!.bars.map((b) => b.id)).toEqual(["hash1"]);
  expect(tl!.windowMs).toBe(50_000);
});

test("splits a bar at the container start, so queue time is not sold as work", () => {
  // The headline case: 31 minutes unschedulable, then 106 seconds of actual work.
  const tl = buildTimeline(
    [
      node({
        id: "train",
        startedAt: at(0),
        containerStartedAt: at(1860),
        finishedAt: at(1966),
      }),
    ],
    T0,
  );
  const train = tl!.bars[0];
  expect(train.durationMs).toBe(1_966_000);
  expect(train.split).not.toBeNull();
  expect(train.split!.queueMs).toBe(1_860_000);
  expect(train.split!.workMs).toBe(106_000);
  expect(train.split!.queuePct).toBeCloseTo((1860 / 1966) * 100);
  // Queue plus work is the whole bar and no more: no third segment, no overhang.
  expect(train.split!.queueMs + train.split!.workMs).toBe(train.durationMs);
});

test("leaves the bar whole when no container start was measured", () => {
  const tl = buildTimeline([node({ id: "train", startedAt: at(0), finishedAt: at(1966) })], T0);
  const train = tl!.bars[0];
  expect(train.split).toBeNull();
  expect(train.queue).toBe("unknown");
  // The fallback is one wall-clock bar, not a zero-width queue segment.
  expect(train.widthPct).toBe(100);
  expect(train.durationMs).toBe(1_966_000);
});

// The shot that found this read an unmeasured queue above "No node can take this pod for 28m58s".
test("a pod nothing ever scheduled is all queue, not an unmeasured one", () => {
  const stuck = buildTimeline(
    [
      node({
        id: "forecast-regions",
        phase: "PENDING",
        startedAt: at(0),
        wait: { kind: "unschedulable" },
      }),
    ],
    T0 + 1738 * 1000,
  )!.bars[0];

  expect(stuck.queue).toBe("measured");
  expect(stuck.split).not.toBeNull();
  expect(stuck.split!.queueMs).toBe(1_738_000);
  expect(stuck.split!.workMs).toBe(0);
  expect(stuck.split!.queuePct).toBe(100);

  // Only unschedulable earns this; a lock is a queue we still cannot split.
  for (const wait of [{ kind: "mutex" as const, holder: "other" }, undefined]) {
    const bar = buildTimeline(
      [node({ id: "waiting", phase: "PENDING", startedAt: at(0), wait })],
      T0 + 1738 * 1000,
    )!.bars[0];
    expect(bar.queue, String(wait?.kind)).toBe("unknown");
    expect(bar.split, String(wait?.kind)).toBeNull();
  }
});

// A null split is several states drawn identically; only queue separates them.
test("says whether a whole bar means no queue or an unmeasured one", () => {
  const measuredZero = buildTimeline(
    [node({ id: "quick", startedAt: at(0), containerStartedAt: at(0), finishedAt: at(60) })],
    T0,
  )!.bars[0];
  expect(measuredZero.split).toBeNull();
  expect(measuredZero.queue).toBe("measured");

  // Each way of not knowing: nothing reported, junk reported, skew either side.
  const unknowns = [
    node({ id: "none", startedAt: at(0), finishedAt: at(60) }),
    node({ id: "junk", startedAt: at(0), containerStartedAt: "not a date", finishedAt: at(60) }),
    node({ id: "late", startedAt: at(0), containerStartedAt: at(200), finishedAt: at(100) }),
    node({ id: "early", startedAt: at(100), containerStartedAt: at(20), finishedAt: at(200) }),
  ];
  for (const n of unknowns) {
    const bar = buildTimeline([n], T0)!.bars[0];
    expect(bar.split, n.id).toBeNull();
    expect(bar.queue, n.id).toBe("unknown");
  }
});

test("a measured split is a measurement, so it reports as measured", () => {
  const tl = buildTimeline(
    [node({ id: "train", startedAt: at(0), containerStartedAt: at(60), finishedAt: at(120) })],
    T0,
  );
  expect(tl!.bars[0].queue).toBe("measured");
  expect(tl!.bars[0].split!.queueMs).toBe(60_000);
});

test("a mixed run keeps each step's queue state to itself", () => {
  const tl = buildTimeline(
    [
      node({ id: "reported", startedAt: at(0), containerStartedAt: at(30), finishedAt: at(120) }),
      node({ id: "silent", startedAt: at(0), finishedAt: at(90) }),
      node({ id: "instant", startedAt: at(0), containerStartedAt: at(0), finishedAt: at(60) }),
    ],
    T0,
  );
  const by = Object.fromEntries(tl!.bars.map((b) => [b.id, b]));
  expect(by.reported.queue).toBe("measured");
  expect(by.reported.split).not.toBeNull();
  expect(by.silent.queue).toBe("unknown");
  expect(by.instant.queue).toBe("measured");
  expect(by.instant.split).toBeNull();
});

test("refuses a container start the run's own clock contradicts", () => {
  const after = buildTimeline(
    [node({ id: "skewed", startedAt: at(0), containerStartedAt: at(200), finishedAt: at(100) })],
    T0,
  );
  // Clock skew must never become a negative work segment.
  expect(after!.bars[0].split).toBeNull();
  expect(after!.bars[0].widthPct).toBeGreaterThan(0);

  const before = buildTimeline(
    [node({ id: "skewed", startedAt: at(100), containerStartedAt: at(20), finishedAt: at(200) })],
    T0,
  );
  expect(before!.bars[0].split).toBeNull();

  const unparseable = buildTimeline(
    [node({ id: "junk", startedAt: at(0), containerStartedAt: "not a date", finishedAt: at(60) })],
    T0,
  );
  expect(unparseable!.bars[0].split).toBeNull();
});

test("splits a still-running step against the live edge", () => {
  const now = T0 + 300_000;
  const tl = buildTimeline(
    [node({ id: "going", phase: "RUNNING", startedAt: at(0), containerStartedAt: at(120) })],
    now,
  );
  const going = tl!.bars[0];
  expect(going.running).toBe(true);
  expect(going.split!.queueMs).toBe(120_000);
  // Work is still accruing, so it is measured to now and not to a guessed end.
  expect(going.split!.workMs).toBe(180_000);

  // A container start ahead of the live edge is skew, not a 100% queue bar.
  const ahead = buildTimeline(
    [node({ id: "going", phase: "RUNNING", startedAt: at(0), containerStartedAt: at(600) })],
    now,
  );
  expect(ahead!.bars[0].split).toBeNull();
});

test("gives the whole bar to a step that never got past the queue", () => {
  const tl = buildTimeline(
    [node({ id: "stuck", startedAt: at(0), containerStartedAt: at(60), finishedAt: at(60) })],
    T0,
  );
  const stuck = tl!.bars[0];
  expect(stuck.split!.queueMs).toBe(60_000);
  expect(stuck.split!.workMs).toBe(0);
  // All queue: the hatch covers the bar and leaves no sliver of "work".
  expect(stuck.split!.queuePct).toBe(100);
});

test("keeps both halves of a lopsided split visible", () => {
  const sliver = buildTimeline(
    [node({ id: "a", startedAt: at(0), containerStartedAt: at(1), finishedAt: at(3600) })],
    T0,
  );
  const q = sliver!.bars[0].split!.queuePct;
  expect(q).toBeGreaterThanOrEqual(2);
  expect(q).toBeLessThanOrEqual(98);

  const mostlyQueue = buildTimeline(
    [node({ id: "b", startedAt: at(0), containerStartedAt: at(3599), finishedAt: at(3600) })],
    T0,
  );
  const q2 = mostlyQueue!.bars[0].split!.queuePct;
  expect(q2).toBeLessThanOrEqual(98);
  expect(q2).toBeGreaterThanOrEqual(2);
});

test("treats a container start flush with the node start as no queue seen", () => {
  const tl = buildTimeline(
    [node({ id: "quick", startedAt: at(0), containerStartedAt: at(0), finishedAt: at(60) })],
    T0,
  );
  // Not a zero-width hatch: nothing was queued, so nothing is drawn.
  expect(tl!.bars[0].split).toBeNull();
});

// The headline case: four of a step's five minutes went on loading an artifact.
test("draws the parts of the work the spans measured", () => {
  const tl = buildTimeline(
    [
      node({
        id: "train",
        startedAt: at(0),
        finishedAt: at(300),
        segments: { artifactLoadMs: 240_000 },
      }),
    ],
    T0,
  );
  const work = tl!.bars[0].work!;
  expect(work.parts).toEqual([{ kind: "artifactLoad", ms: 240_000, offsetPct: 0, widthPct: 80 }]);
  expect(work.unexplainedMs).toBe(60_000);
  expect(work.overrun).toBe(false);
});

// Loading runs before the command and saving after it, so the hole is the command.
test("anchors loading at the work's start and saving at the bar's end", () => {
  const tl = buildTimeline(
    [
      node({
        id: "train",
        startedAt: at(0),
        containerStartedAt: at(60),
        finishedAt: at(360),
        segments: {
          podCreationMs: 12_000,
          artifactLoadMs: 60_000,
          artifactSaveMs: 30_000,
          logSaveMs: 15_000,
        },
      }),
    ],
    T0,
  );
  const work = tl!.bars[0].work!;
  // Time order, so the legend reads the way the step ran.
  expect(work.parts.map((p) => p.kind)).toEqual([
    "podCreation",
    "artifactLoad",
    "artifactSave",
    "logSave",
  ]);
  const by = Object.fromEntries(work.parts.map((p) => [p.kind, p]));
  // The queue owns the first sixth of the bar and no part may start before it.
  expect(by.podCreation.offsetPct).toBeCloseTo(100 / 6);
  expect(by.artifactLoad.offsetPct).toBeCloseTo(100 / 6 + (12 / 300) * (500 / 6));
  // Saving is flush with the bar's end, and the last thing Argo does is rightmost.
  expect(by.logSave.offsetPct + by.logSave.widthPct).toBeCloseTo(100);
  expect(by.artifactSave.offsetPct + by.artifactSave.widthPct).toBeCloseTo(by.logSave.offsetPct);
  // The gap left in the middle is the command, and nothing is drawn over it.
  expect(work.unexplainedMs).toBe(300_000 - 117_000);
});

// The absent case is the common one: the OTLP receiver is off by default.
test("draws no shell for a step whose parts nobody measured", () => {
  const bare = buildTimeline([node({ id: "a", startedAt: at(0), finishedAt: at(60) })], T0);
  expect(bare!.bars[0].work).toBeNull();
  // A segments object with nothing usable in it is still nobody's measurement.
  const empty = buildTimeline(
    [node({ id: "b", startedAt: at(0), finishedAt: at(60), segments: {} })],
    T0,
  );
  expect(empty!.bars[0].work).toBeNull();
});

// Zero means measured and under a millisecond. Absent means nobody looked.
test("keeps a part measured at zero apart from a part nobody measured", () => {
  const tl = buildTimeline(
    [node({ id: "quick", startedAt: at(0), finishedAt: at(60), segments: { logSaveMs: 0 } })],
    T0,
  );
  const work = tl!.bars[0].work!;
  // Log saving was timed at nothing, so it is here; the other three never were.
  expect(work.parts.map((p) => p.kind)).toEqual(["logSave"]);
  expect(work.parts[0].ms).toBe(0);
  // It claims no width: a zero-length span is a mark for the view, not a band.
  expect(work.parts[0].widthPct).toBe(0);
  // And it takes nothing off the unexplained remainder either.
  expect(work.unexplainedMs).toBe(60_000);
});

// Separate spans, so together they may cover more than the node's own clock.
test("cuts the strip at the bar's edge when the parts measure more than the step worked", () => {
  const tl = buildTimeline(
    [
      node({
        id: "over",
        startedAt: at(0),
        finishedAt: at(10),
        segments: { artifactLoadMs: 8_000, artifactSaveMs: 8_000 },
      }),
    ],
    T0,
  );
  const work = tl!.bars[0].work!;
  expect(work.overrun).toBe(true);
  // Nothing is invented to fill a bar the parts overflow.
  expect(work.unexplainedMs).toBe(0);
  // Widths are true to the clock until the room runs out, then they stop.
  expect(work.parts[0].widthPct).toBe(80);
  expect(work.parts[1].widthPct).toBe(20);
  for (const p of work.parts) {
    expect(p.offsetPct).toBeGreaterThanOrEqual(0);
    expect(p.offsetPct + p.widthPct).toBeLessThanOrEqual(100);
  }
  // The numbers stay the measured ones; only the drawing was cut.
  expect(work.parts.map((p) => p.ms)).toEqual([8_000, 8_000]);
});

test("a step that never got past the queue keeps its parts inside the bar", () => {
  const tl = buildTimeline(
    [
      node({
        id: "stuck",
        startedAt: at(0),
        containerStartedAt: at(60),
        finishedAt: at(60),
        segments: { podCreationMs: 4_000 },
      }),
    ],
    T0,
  );
  const work = tl!.bars[0].work!;
  expect(work.overrun).toBe(true);
  for (const p of work.parts) {
    expect(p.offsetPct + p.widthPct).toBeLessThanOrEqual(100);
  }
});

test("ignores a duration that cannot be one", () => {
  const tl = buildTimeline(
    [
      node({
        id: "junk",
        startedAt: at(0),
        finishedAt: at(60),
        segments: {
          podCreationMs: -5,
          artifactLoadMs: Number.NaN,
          artifactSaveMs: Number.POSITIVE_INFINITY,
          logSaveMs: 1_000,
        },
      }),
    ],
    T0,
  );
  expect(tl!.bars[0].work!.parts.map((p) => p.kind)).toEqual(["logSave"]);
});

test("keeps a sub-percent step wide enough to see and inside the axis", () => {
  const tl = buildTimeline(
    [
      node({ id: "long", startedAt: at(0), finishedAt: at(1000) }),
      node({ id: "blink", startedAt: at(999.9), finishedAt: at(1000) }),
    ],
    T0,
  );
  const blink = tl!.bars.find((b) => b.id === "blink")!;
  expect(blink.durationMs).toBe(100);
  expect(blink.widthPct).toBeGreaterThan(0.5);
  expect(blink.offsetPct + blink.widthPct).toBeLessThanOrEqual(100);
});

// A recorded run: 85s of run, 57s of steps.
test("accounts for every second of a real run, gaps included", () => {
  const T = (ms: string) => `2026-09-24T08:${ms}Z`;
  const tl = buildTimeline(
    [
      node({ id: "clone", startedAt: T("55:05"), finishedAt: T("55:14"), hasPod: true }),
      node({ id: "go", startedAt: T("55:25"), finishedAt: T("55:42"), hasPod: true }),
      node({ id: "web", startedAt: T("55:45"), finishedAt: T("56:10"), hasPod: true }),
      node({ id: "summary", startedAt: T("56:20"), finishedAt: T("56:26"), hasPod: true }),
    ],
    Date.parse(T("59:00")),
    { startedAt: T("55:05"), finishedAt: T("56:30") },
  )!;
  expect(tl.windowMs).toBe(85_000);
  expect(tl.totals).toEqual({ stepsMs: 57_000, startingMs: 0, betweenMs: 24_000, finishingMs: 4_000 });
  const { stepsMs, startingMs, betweenMs, finishingMs } = tl.totals;
  expect(stepsMs + startingMs + betweenMs + finishingMs).toBe(tl.windowMs);
  expect(tl.gaps.map((g) => [g.kind, g.ms])).toEqual([
    ["between", 11_000],
    ["between", 3_000],
    ["between", 10_000],
    ["finishing", 4_000],
  ]);
  const last = tl.gaps[3];
  expect(last.offsetPct + last.widthPct).toBeCloseTo(100);
});

test("names the time before the first step as starting", () => {
  const tl = buildTimeline(
    [node({ id: "a", startedAt: at(5), finishedAt: at(20), hasPod: true })],
    T0,
    { startedAt: at(0), finishedAt: at(20) },
  )!;
  expect(tl.gaps.map((g) => [g.kind, g.ms])).toEqual([["starting", 5_000]]);
  expect(tl.bars[0].offsetPct).toBeCloseTo(25);
});

// A run still going has not started finishing, so the stretch after its last step is between steps.
test("a live run's trailing gap grows with the clock and is between steps", () => {
  const tl = buildTimeline(
    [node({ id: "a", startedAt: at(0), finishedAt: at(10), hasPod: true })],
    T0 + 16_000,
    { startedAt: at(0) },
  )!;
  expect(tl.windowMs).toBe(16_000);
  expect(tl.gaps.map((g) => [g.kind, g.ms])).toEqual([["between", 6_000]]);
});

// A group spans its children, so counting it as a running step would hide the gap between them.
test("gaps come from the pod steps, not the groups around them", () => {
  const tl = buildTimeline(
    [
      node({ id: "group", startedAt: at(0), finishedAt: at(30), hasPod: false }),
      node({ id: "a", startedAt: at(0), finishedAt: at(10), hasPod: true }),
      node({ id: "b", startedAt: at(18), finishedAt: at(30), hasPod: true }),
    ],
    T0,
  )!;
  expect(tl.gaps.map((g) => [g.kind, g.ms])).toEqual([["between", 8_000]]);
  expect(tl.bars.find((b) => b.id === "group")!.queue).toBe("noPod");
});

// An older connector does not say which nodes ran a pod, and an exit code is the sign one did.
test("without hasPod, a step with an exit code counts and a bare group does not", () => {
  const tl = buildTimeline(
    [
      node({ id: "group", startedAt: at(0), finishedAt: at(30) }),
      node({ id: "a", startedAt: at(0), finishedAt: at(10), exitCode: 0 }),
      node({ id: "b", startedAt: at(18), finishedAt: at(30), exitCode: 0 }),
    ],
    T0,
  )!;
  expect(tl.totals.betweenMs).toBe(8_000);
  expect(tl.bars.find((b) => b.id === "group")!.queue).toBe("unknown");
});

test("a node that ran no pod says so rather than showing a wait", () => {
  const bar = buildTimeline(
    [node({ id: "cached", startedAt: at(0), finishedAt: at(0), hasPod: false, containerStartedAt: at(0) })],
    T0,
  )!.bars[0];
  expect(bar.queue).toBe("noPod");
  expect(bar.split).toBeNull();
  expect(bar.podWait).toBeNull();
});

// clone-dagweave in run ba9f6d10 waited 6s for its pod before it ran.
test("splits a pod's wait into creating, placing and starting it", () => {
  const bar = buildTimeline(
    [
      node({
        id: "clone",
        startedAt: at(0),
        podCreatedAt: at(1),
        podScheduledAt: at(1),
        containerStartedAt: at(6),
        finishedAt: at(9),
        hasPod: true,
      }),
    ],
    T0,
  )!.bars[0];
  expect(bar.queue).toBe("measured");
  expect(bar.split!.queueMs).toBe(6_000);
  expect(bar.podWait).toEqual({ createMs: 1_000, placeMs: 0, startMs: 5_000 });
  const w = bar.podWait!;
  expect((w.createMs ?? 0) + (w.placeMs ?? 0) + (w.startMs ?? 0)).toBe(bar.split!.queueMs);
});

test("leaves out a part of the wait whose ends came out of order or not at all", () => {
  const bar = buildTimeline(
    [
      node({
        id: "skewed",
        startedAt: at(0),
        podCreatedAt: at(8),
        containerStartedAt: at(6),
        finishedAt: at(9),
      }),
    ],
    T0,
  )!.bars[0];
  expect(bar.podWait).toEqual({ createMs: 8_000, placeMs: undefined, startMs: undefined });
});
