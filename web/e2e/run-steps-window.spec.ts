import { test, expect, type Page } from "@playwright/test";
import { rowOffset, rowWindow } from "../src/rowWindow";

// The run detail's step list draws the rows in view and holds the rest of the
// scroll open with a spacer at each end. A list that draws the wrong rows is worse
// than a slow one, so the sweep below scrolls a 400-step run end to end and checks
// what is on screen at every stop: each window has to be an unbroken run of the
// expected order, with nothing dropped, nothing drawn twice, and the orchestration
// node still filtered out.
//
// The filter tests are the other half: the browser's own find reads the
// fifty-odd rows that are drawn, so the box has to search the four hundred that
// are not, and every assertion here is on what the DOM holds afterwards.

const N = 400;
const T0 = Date.parse("2026-08-09T09:00:00.000Z");
const at = (sec: number) => new Date(T0 + sec * 1000).toISOString();
// Coprime with N, so the 400 durations are a permutation of 1..400 and no two
// steps tie: the duration order is one sequence and not a family of them.
const durationSec = (i: number) => ((i * 7919) % N) + 1;

const RUN_ID = "big-run";
const runOrder = [...Array(N).keys()].map((i) => `n${i}`);
const durationOrder = [...Array(N).keys()]
  .sort((a, b) => durationSec(b) - durationSec(a) || a - b)
  .map((i) => `n${i}`);
// A step the connector gave no start for draws no bar, so it sits after the ones
// that do, in node order, whichever way the bars are stacked.
const untimed = ["u0", "u1", "u2"];

function bigRun(failing: number | null) {
  const nodes: Record<string, unknown>[] = [
    // id === name, so podLogNodes drops it: the run's own orchestration node.
    { id: "wf-big", name: "wf-big", phase: "SUCCEEDED", startedAt: at(0), finishedAt: at(9999) },
  ];
  for (let i = 0; i < N; i++) {
    nodes.push({
      id: `n${i}`,
      name: `step-${i}`,
      phase: i === failing ? "FAILED" : "SUCCEEDED",
      startedAt: at(i),
      finishedAt: at(i + durationSec(i)),
      ...(i === failing ? { message: "Error (exit code 1)" } : {}),
    });
  }
  for (const id of untimed) nodes.push({ id, name: `late-${id}`, phase: "PENDING" });
  return {
    id: RUN_ID,
    workflowId: "wf1",
    connectorId: "c1",
    phase: failing === null ? "SUCCEEDED" : "FAILED",
    startedAt: at(0),
    finishedAt: at(9999),
    nodes,
  };
}

async function openRun(page: Page, failing: number | null) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) => route.fulfill({ json: bigRun(failing) }));
  await page.route(`**/api/runs/${RUN_ID}/diff`, (route) =>
    route.fulfill({ json: { compared: [], changes: [], unknown: [] } }),
  );
  await page.route(`**/api/runs/${RUN_ID}/events`, (route) => route.abort());
  await page.route(`**/api/runs/${RUN_ID}/nodes/*/logs**`, (route) =>
    route.fulfill({ json: { kind: "content", nodeId: "x", content: "step output" } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  await expect(page.locator(".rtl-rows")).toHaveAttribute(
    "data-step-count",
    String(N + untimed.length),
  );
}

type Stop = { top: number; drawn: string[]; shown: string[] };

// One pass down the list, recording what is in the DOM and what of that is
// actually on screen at each stop.
async function sweep(page: Page): Promise<Stop[]> {
  return page.evaluate(async () => {
    const list = document.querySelector(".rtl-rows") as HTMLElement;
    let scroller: HTMLElement | null = null;
    for (let p = list.parentElement; p; p = p.parentElement) {
      const overflow = getComputedStyle(p).overflowY;
      if ((overflow === "auto" || overflow === "scroll") && p.scrollHeight > p.clientHeight) {
        scroller = p;
        break;
      }
    }
    if (!scroller) throw new Error("the step list has no scrolling ancestor");
    const settle = () =>
      new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
    const stops: { top: number; drawn: string[]; shown: string[] }[] = [];
    scroller.scrollTop = 0;
    await settle();
    for (let guard = 0; guard < 200; guard++) {
      const box = scroller.getBoundingClientRect();
      const rows = [...document.querySelectorAll<HTMLElement>(".run-node-row")];
      stops.push({
        top: scroller.scrollTop,
        drawn: rows.map((li) => li.dataset.rowId ?? ""),
        shown: rows
          .filter((li) => {
            const r = li.getBoundingClientRect();
            return r.bottom > box.top && r.top < box.bottom;
          })
          .map((li) => li.dataset.rowId ?? ""),
      });
      if (scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 1) break;
      scroller.scrollTop += Math.floor(scroller.clientHeight * 0.75);
      await settle();
    }
    return stops;
  });
}

function checkSweep(stops: Stop[], expected: string[], label: string) {
  expect(stops.length, `${label}: the sweep never moved`).toBeGreaterThan(3);
  for (const stop of stops) {
    const where = `${label} at scrollTop ${Math.round(stop.top)}`;
    expect(stop.drawn.length, `${where}: nothing drawn`).toBeGreaterThan(0);
    expect(stop.shown.length, `${where}: nothing on screen`).toBeGreaterThan(0);
    // An unbroken run of the expected order: a hole or a repeat fails here.
    const from = expected.indexOf(stop.drawn[0]);
    expect(expected.slice(from, from + stop.drawn.length), where).toEqual(stop.drawn);
    const at = expected.indexOf(stop.shown[0]);
    expect(expected.slice(at, at + stop.shown.length), `${where} (on screen)`).toEqual(stop.shown);
  }
  // The ends are where the scroll says they are, which is what a wrong spacer breaks.
  expect(stops[0].shown[0], `${label}: top of the list`).toBe(expected[0]);
  expect(stops[stops.length - 1].shown.at(-1), `${label}: bottom of the list`).toBe(
    expected.at(-1),
  );
  const seen = [...new Set(stops.flatMap((s) => s.drawn))].sort();
  expect(seen, `${label}: every step drawn once on the way down`).toEqual([...expected].sort());
  const widest = Math.max(...stops.map((s) => s.drawn.length));
  expect(widest, `${label}: the whole list was drawn at once`).toBeLessThan(expected.length / 2);
}

test("scrolls a 400-step run past every row, in order, under both sorts", async ({ page }) => {
  await openRun(page, null);

  checkSweep(await sweep(page), [...runOrder, ...untimed], "run order");

  await page.getByRole("button", { name: "Duration" }).click();
  await expect(page.locator(".rtl-name").first()).toHaveText(
    `step-${durationOrder[0].slice(1)}`,
  );
  checkSweep(await sweep(page), [...durationOrder, ...untimed], "duration order");

  // The orchestration node is filtered out of the list, not merely scrolled past.
  await expect(page.locator('[data-row-id="wf-big"]')).toHaveCount(0);
});

test("opens the failing step and brings it on screen from 300 rows down", async ({ page }) => {
  await openRun(page, 300);

  const failed = page.locator('[data-row-id="n300"]');
  await expect(failed).toHaveClass(/selected/);
  await expect(failed).toBeInViewport();
  await expect(failed.locator(".run-log-content")).toContainText("step output");
  // Its neighbours came with it, so the jump landed on the list and not past it.
  await expect(page.locator('[data-row-id="n299"]')).toHaveCount(1);
});

// n7 draws as "step-7" and u0 as "late-u0", the strings the filter reads.
const nameOf = (id: string) => (id.startsWith("n") ? `step-${id.slice(1)}` : `late-${id}`);
const matching = (order: string[], q: string) => order.filter((id) => nameOf(id).includes(q));

const drawn = (page: Page) =>
  page.locator(".run-node-row").evaluateAll((els) =>
    els.map((el) => (el as HTMLElement).dataset.rowId ?? ""),
  );

// Whatever is drawn has to be an unbroken slice of the order it should be in.
function expectSlice(ids: string[], expected: string[], label: string) {
  expect(ids.length, `${label}: nothing drawn`).toBeGreaterThan(0);
  const from = expected.indexOf(ids[0]);
  expect(expected.slice(from, from + ids.length), label).toEqual(ids);
}

test("filters over the steps the window never drew, and stays windowed", async ({ page }) => {
  await openRun(page, null);
  const filter = page.getByRole("searchbox", { name: "Filter steps by name" });

  // 397 rows down a list that draws fifty, so a filter over the drawn ones finds nothing.
  await expect(page.locator('[data-row-id="n397"]')).toHaveCount(0);
  await filter.fill("step-397");
  await expect(page.locator(".rtl-count")).toHaveText("1 of 403 steps");
  await expect(page.locator(".run-node-row")).toHaveCount(1);
  await expect(page.locator('[data-row-id="n397"]')).toHaveCount(1);

  // 400 matched and it still draws a window of them: laying them all out would defeat the window.
  await filter.fill("step-");
  await expect(page.locator(".rtl-count")).toHaveText("400 of 403 steps");
  await expect(page.locator(".rtl-rows")).toHaveAttribute("data-step-count", "400");
  const wide = await drawn(page);
  expect(wide.length, "the whole filtered list was drawn at once").toBeLessThan(N / 2);
  expectSlice(wide, matching(runOrder, "step-"), "everything matched");

  await filter.fill("");
  await expect(page.locator(".rtl-rows")).toHaveAttribute(
    "data-step-count",
    String(N + untimed.length),
  );
  await expect(page.locator(".rtl-count")).toHaveCount(0);
});

test("says nothing matched, which an empty list on its own does not", async ({ page }) => {
  await openRun(page, null);
  const filter = page.getByRole("searchbox", { name: "Filter steps by name" });

  await filter.fill("step-9999");
  await expect(page.locator(".run-node-row")).toHaveCount(0);
  await expect(page.locator(".rtl-count")).toHaveText("0 of 403 steps");
  await expect(page.locator(".rtl-none")).toHaveText('No step matches "step-9999".');
});

// Nobody filters from the top of a list they were already reading the end of.
async function readToTheEnd(page: Page) {
  await page.locator('[data-row-id="n0"]').evaluate((el) => {
    for (let p = el.parentElement; p; p = p.parentElement) {
      const overflow = getComputedStyle(p).overflowY;
      if ((overflow === "auto" || overflow === "scroll") && p.scrollHeight > p.clientHeight) {
        p.scrollTop = p.scrollHeight;
        return;
      }
    }
    throw new Error("the step list has no scrolling ancestor");
  });
  await expect(page.locator('[data-row-id="n0"]')).toHaveCount(0);
}

test("filters from the bottom of the list, under either sort", async ({ page }) => {
  await openRun(page, null);
  const filter = page.getByRole("searchbox", { name: "Filter steps by name" });
  await readToTheEnd(page);

  // step-1, step-10..19, step-100..199, and the sort still orders the survivors.
  await filter.fill("step-1");
  await expect(page.locator(".rtl-count")).toHaveText("111 of 403 steps");
  expectSlice(await drawn(page), matching(runOrder, "step-1"), "run order, filtered");

  await page.getByRole("button", { name: "Duration" }).click();
  await expect(page.locator(".rtl-count")).toHaveText("111 of 403 steps");
  expectSlice(await drawn(page), matching(durationOrder, "step-1"), "duration order, filtered");
});

// One task, so no scroll event and no retry can put it right first.
test("draws the filtered rows in the same commit that prints the count", async ({ page }) => {
  await openRun(page, null);
  await readToTheEnd(page);

  const shot = await page.evaluate(() => {
    const input = document.querySelector(".rtl-filter") as HTMLInputElement;
    // What a keystroke does: React reads the value off the element, not off the event.
    const setValue = Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!;
    setValue.call(input, "step-1");
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return {
      count: document.querySelector(".rtl-count")?.textContent ?? "",
      stepCount: (document.querySelector(".rtl-rows") as HTMLElement).dataset.stepCount ?? "",
      drawn: [...document.querySelectorAll<HTMLElement>(".run-node-row")].map(
        (el) => el.dataset.rowId ?? "",
      ),
    };
  });

  expect(shot.count).toBe("111 of 403 steps");
  expect(shot.stepCount).toBe("111");
  expectSlice(shot.drawn, matching(runOrder, "step-1"), "the commit that printed the count");
});

// The arithmetic on its own, where a dropped or repeated row is a number.
test("draws an unbroken band of rows and spaces out the rest", () => {
  const heights = Array<number>(100).fill(20);
  const win = rowWindow(heights, 20, 400, 200, 40);
  expect(win.start).toBe(18);
  expect(win.end).toBe(32);
  expect(win.padTop).toBe(360);
  expect(win.padBottom).toBe(2000 - 360 - 14 * 20);
  expect(rowOffset(heights, 20, win.start)).toBe(win.padTop);
});

test("keeps the spacers and the band adding up to the whole list", () => {
  // A taller row every seventh, and a run of rows nobody has measured yet.
  const heights = [...Array(300).keys()].map((i) => (i > 250 ? 0 : i % 7 === 0 ? 61 : 24));
  const total = heights.reduce((sum, h) => sum + (h > 0 ? h : 24), 0);
  for (const top of [-500, 0, 137, 1500, 4321, total, total + 900]) {
    const win = rowWindow(heights, 24, top, 500, 100);
    const drawn = heights
      .slice(win.start, win.end)
      .reduce((sum, h) => sum + (h > 0 ? h : 24), 0);
    expect(win.padTop + drawn + win.padBottom, `top ${top}`).toBe(total);
    expect(win.padTop, `top ${top}`).toBe(rowOffset(heights, 24, win.start));
    expect(win.end, `top ${top}`).toBeGreaterThanOrEqual(win.start);
  }
});

test("covers the band the reader can see, and the overscan either side", () => {
  const heights = Array<number>(500).fill(30);
  const win = rowWindow(heights, 30, 3000, 600, 300);
  // Everything from 300px above the viewport to 300px below it is drawn.
  expect(win.padTop).toBeLessThanOrEqual(2700);
  expect(win.padTop + (win.end - win.start) * 30).toBeGreaterThanOrEqual(3900);
  // And not much more than that.
  expect(win.end - win.start).toBeLessThan(50);
});
