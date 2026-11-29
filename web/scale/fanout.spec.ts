import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { buildTimeline, sortBars } from "../src/runTimeline";
import type { RunNode } from "../src/types";

// How the browser holds up when a large Argo fan-out arrives: the run detail's
// step list, which lays out one row per node and draws the ones in view, and the
// editor canvas, which draws a card per authored node whether you can see it or
// not.
// Run it with `make scale`. It is not in the e2e gate.

const SIZES = [500, 2000, 5000, 10000];
const REPS = 3;
const T0 = Date.parse("2026-08-09T12:00:00.000Z");
const at = (sec: number) => new Date(T0 + sec * 1000).toISOString();

// The same fixture as api/fanout_scale_test.go, node for node.
function fanoutNodes(n: number): RunNode[] {
  const out: RunNode[] = [
    { id: "big-fanout-3160451575", name: "fan-out", phase: "RUNNING", startedAt: at(0) },
  ];
  for (let i = 1; i < n; i++) {
    const started = i % 97;
    const node: RunNode = {
      id: `big-fanout-${String(1000000000 + i * 7919)}`,
      name: `fan-out(${i - 1}:item-${i - 1})`,
      phase: "SUCCEEDED",
      startedAt: at(started),
    };
    if (i % 10 === 7 || i % 10 === 8) {
      node.phase = "RUNNING";
      node.containerStartedAt = at(started + 4);
    } else if (i % 10 === 9) {
      node.phase = "PENDING";
      delete node.startedAt;
    } else {
      node.containerStartedAt = at(started + 4);
      node.finishedAt = at(started + 30 + (i % 180));
    }
    if (i % 250 === 0) {
      node.phase = "FAILED";
      node.finishedAt = at(started + 30 + (i % 180));
      node.message = "Error (exit code 1)";
    }
    out.push(node);
  }
  return out;
}

function fanoutRun(n: number, phase: string) {
  return {
    id: "run-fanout",
    workflowId: "wf-fanout",
    connectorId: "conn",
    source: "manual",
    phase,
    progress: `${Math.floor(n / 2)}/${n}`,
    startedAt: at(0),
    finishedAt: phase === "SUCCEEDED" ? at(600) : undefined,
    nodes: fanoutNodes(n),
  };
}

// Everything the run view asks for, so nothing below is ever waiting on a server.
async function stubRun(page: Page | BrowserContext, run: unknown) {
  await page.route("**/api/runs/run-fanout", (route) => route.fulfill({ json: run }));
  // Empty but well formed: a diff missing its arrays takes the whole page down.
  await page.route("**/api/runs/run-fanout/diff", (route) =>
    route.fulfill({ json: { compared: [], changes: [], unknown: [] } }),
  );
  // Refused so that a terminal run's viewer stops after one poll.
  await page.route("**/api/runs/run-fanout/events", (route) => route.abort());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
}

// Resolves at the first frame with `count` matches, timed from navigation start.
async function watchFor(page: Page | BrowserContext, selector: string, count: number) {
  await page.addInitScript(
    ({ selector, count }) => {
      (window as unknown as { __painted: Promise<number> }).__painted = new Promise((resolve) => {
        const tick = () => {
          if (document.querySelectorAll(selector).length >= count) resolve(performance.now());
          else requestAnimationFrame(tick);
        };
        requestAnimationFrame(tick);
      });
    },
    { selector, count },
  );
}

// A long task is the tab not answering the mouse, which is what "unpleasant" means.
async function armLongTasks(page: Page | BrowserContext) {
  await page.addInitScript(() => {
    const w = window as unknown as { __long: number[] };
    w.__long = [];
    new PerformanceObserver((list) => {
      for (const e of list.getEntries()) w.__long.push(e.duration);
    }).observe({ entryTypes: ["longtask"] });
  });
}

// A blocked page runs its own timer late, so the window has to be measured, not assumed.
async function observe(page: Page, wantMs: number) {
  const [elapsed, long] = await page.evaluate(async (want: number) => {
    const w = window as unknown as { __long: number[] };
    // Whatever the load blocked on is already in here, and it belongs to the paint number.
    w.__long.length = 0;
    const t0 = performance.now();
    await new Promise((r) => setTimeout(r, want));
    return [performance.now() - t0, w.__long] as const;
  }, wantMs);
  return {
    elapsed,
    count: long.length,
    blocked: long.reduce((a, b) => a + b, 0),
    longest: Math.max(0, ...long),
  };
}

const painted = (page: Page) =>
  page.evaluate(() => (window as unknown as { __painted: Promise<number> }).__painted);

function median(xs: number[]): number {
  const s = [...xs].sort((a, b) => a - b);
  return s[Math.floor(s.length / 2)];
}

const round = (x: number) => Math.round(x);

const heapMB = (page: Page) =>
  page.evaluate(() => {
    const m = (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory;
    return m ? Math.round(m.usedJSHeapSize / (1 << 20)) : -1;
  });

// Where a fan-out actually lands: one row per pod node. Paint is the first frame
// where the list has laid out all n steps and put rows on the screen, so it still
// counts boot, fetch, parse, timeline and layout for every node.
const listPainted = (n: number) => `.rtl-rows[data-step-count="${n}"] .run-node-row`;

for (const n of SIZES) {
  test(`run detail draws ${n} steps`, async ({ context }) => {
    await stubRun(context, fanoutRun(n, "SUCCEEDED"));
    await watchFor(context, listPainted(n), 1);
    // Two frames is the floor of the timings below, so typing is weighed here instead.
    await armLongTasks(context);
    // A fresh tab per sample, so no sample pays for the last one's garbage.
    const samples: number[] = [];
    let heap = -1;
    let page: Page | null = null;
    for (let i = 0; i < REPS; i++) {
      if (page) await page.close();
      page = await context.newPage();
      await page.goto("/runs/run-fanout");
      samples.push(await painted(page));
      heap = await heapMB(page);
    }
    page = page as Page;
    await expect(page.locator(".rtl-rows")).toHaveAttribute("data-step-count", String(n));
    const drawn = await page.locator(".run-node-row").count();

    // Re-sorting is the only interaction the list offers and it restacks all of it.
    const sortMs = await page.evaluate(async () => {
      const frame = () => new Promise((r) => requestAnimationFrame(r));
      const find = () =>
        [...document.querySelectorAll(".rtl-sort button")].find((b) =>
          b.textContent?.includes("Duration"),
        ) as HTMLButtonElement | undefined;
      let btn = find();
      for (let i = 0; i < 120 && !btn; i++) {
        await frame();
        btn = find();
      }
      if (!btn) return -1;
      const t0 = performance.now();
      btn.click();
      await frame();
      await frame();
      return performance.now() - t0;
    });
    const dom = await page.evaluate(() => document.querySelectorAll("*").length);
    console.log(
      `run-detail ${n}: first paint ${round(median(samples))}ms (${samples.map(round).join("/")}), re-sort ${round(sortMs)}ms, ${dom} DOM elements, ${drawn} rows drawn, ${heap}MB heap`,
    );
    expect(sortMs).toBeGreaterThanOrEqual(0);

    // Every step is named fan-out(i:item-i), so this is the filter matching all of them.
    const f = await page.evaluate(async () => {
      const frame = () => new Promise((r) => requestAnimationFrame(r));
      const box = document.querySelector(".rtl-filter") as HTMLInputElement | null;
      if (!box) return null;
      // React listens for the input event, and only a native setter gets one out of it.
      const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      const long = (window as unknown as { __long: number[] }).__long;
      long.length = 0;
      // Taken off the same page seconds apart, so the before and after compare.
      const wasDom = document.querySelectorAll("*").length;
      const wasDrawn = document.querySelectorAll(".run-node-row").length;
      const keys: number[] = [];
      for (const ch of "fan-out") {
        const t0 = performance.now();
        set.call(box, box.value + ch);
        box.dispatchEvent(new Event("input", { bubbles: true }));
        await frame();
        await frame();
        keys.push(performance.now() - t0);
      }
      const rows = document.querySelector(".rtl-rows");
      return {
        slowest: Math.max(...keys),
        tasks: long.length,
        blocked: long.reduce((a, b) => a + b, 0),
        matched: Number(rows?.getAttribute("data-step-count") ?? -1),
        wasDom,
        wasDrawn,
        dom: document.querySelectorAll("*").length,
        drawn: document.querySelectorAll(".run-node-row").length,
      };
    });
    expect(f, "the step list has no filter box").not.toBeNull();
    console.log(
      `run-detail ${n} filtered on "fan-out": ${f!.matched} matched, ${round(f!.slowest)}ms slowest keystroke over 7, ${f!.tasks} long tasks and ${round(f!.blocked)}ms blocked, ${f!.wasDom} -> ${f!.dom} DOM elements, ${f!.wasDrawn} -> ${f!.drawn} rows drawn`,
    );
  });
}

// The same list with the 1Hz clock tick and the poll a running fan-out gives it.
for (const n of [2000, 5000, 10000]) {
  test(`live run detail keeps up with ${n} steps`, async ({ page }) => {
    await stubRun(page, fanoutRun(n, "RUNNING"));
    await armLongTasks(page);
    await watchFor(page, listPainted(n), 1);
    await page.goto("/runs/run-fanout");
    await painted(page);
    const o = await observe(page, 6000);
    console.log(
      `live run-detail ${n}: ${o.count} long tasks over a 6s wait that took ${round(o.elapsed)}ms, ${round(o.blocked)}ms blocked, longest ${round(o.longest)}ms`,
    );
  });
}

// A different question: a fan-out's children never reach the canvas, a big authored graph does.
for (const n of [500, 2000, 5000]) {
  test(`editor canvas draws ${n} authored nodes`, async ({ page }) => {
    await page.addInitScript((count: number) => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      const nodes = [];
      const edges = [];
      for (let i = 0; i < count; i++) {
        nodes.push({
          id: `n${i}`,
          typeId: "run-script",
          name: `step ${i}`,
          config: { language: "bash", source: `echo ${i}` },
          position: { x: (i % 40) * 320, y: Math.floor(i / 40) * 180 },
        });
        if (i > 0) {
          edges.push({
            id: `e${i}`,
            kind: "data",
            from: { nodeId: "n0", port: "repo" },
            to: { nodeId: `n${i}`, port: "repo" },
          });
        }
      }
      localStorage.setItem(
        "dagweave:draft:v1",
        JSON.stringify({ workflowId: "", name: "fan-out", nodes, edges }),
      );
    }, n);
    await armLongTasks(page);
    await watchFor(page, ".react-flow__node", n);
    await page.goto("/");
    const first = await painted(page);
    const o = await observe(page, 4000);
    console.log(
      `canvas ${n}: first paint ${round(first)}ms, then ${o.count} long tasks over a 4s wait that took ${round(o.elapsed)}ms, ${round(o.blocked)}ms blocked, longest ${round(o.longest)}ms`,
    );
  });
}

// No browser: what one render spends before drawing, and what one frame costs to parse.
test("per-render and per-frame cost of the node list", () => {
  const out: string[] = [];
  for (const n of SIZES) {
    const nodes = fanoutNodes(n);
    const frame = JSON.stringify({ id: "run-fanout", phase: "RUNNING", nodes });
    const time = (f: () => void) => {
      const ds: number[] = [];
      for (let i = 0; i < 5; i++) {
        const t = performance.now();
        f();
        ds.push(performance.now() - t);
      }
      return round(median(ds));
    };
    const tl = time(() => {
      const t = buildTimeline(nodes, T0 + 600_000);
      if (t) sortBars(t.bars, "duration");
    });
    const parse = time(() => JSON.parse(frame));
    out.push(
      `${n}: buildTimeline+sort ${tl}ms, JSON.parse of a ${round(frame.length / 1024)}KiB frame ${parse}ms`,
    );
  }
  console.log(out.join("\n"));
  expect(out).toHaveLength(SIZES.length);
});
