import { test, expect, type Page, type Route } from "@playwright/test";

// The Runs screen polls every five seconds, and a poll is not something the reader
// did. Across several polls, where durations tick, counts move and one request of
// each kind fails once the way a live cluster's do, nothing on screen may change
// place, no row may be rebuilt, no error may flash and the scroll must stay put.

const POLL_MS = 5000;
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const SINCE = ago(30 * 86400);

function health(workflowId: string, over: Record<string, unknown>) {
  return {
    workflowId,
    workflowName: workflowId,
    total: 0,
    succeeded: 0,
    failed: 0,
    errored: 0,
    running: 0,
    queued: 0,
    successRate: 0,
    runtimeP50Sec: 0,
    runtimeP95Sec: 0,
    runtimeSamples: 0,
    failedRuntimeP50Sec: 0,
    failedRuntimeSamples: 0,
    recentTerminal: 0,
    recentFailed: 0,
    priorTerminal: 0,
    priorFailed: 0,
    ...over,
  };
}

// Call n of the health endpoint. nightly-etl overtakes weekly-export on runs by
// the third call, which is a count ticking over and not a workflow changing health.
function workflowsAt(n: number) {
  return [
    health("flaky-import", { total: 20 + n, succeeded: 18 + n, failed: 2, runtimeSamples: 5 }),
    health("nightly-etl", {
      total: 10 + 2 * n,
      succeeded: 10 + 2 * n - (n % 2),
      running: n % 2,
      runtimeP50Sec: 60 + n,
      runtimeSamples: 5,
    }),
    health("customer-export", { total: 13, succeeded: 13, runtimeP50Sec: 40 + n, runtimeSamples: 5 }),
  ];
}

// Twenty runs, enough to scroll. The newest is running and finishes on call 3.
function runsAt(n: number) {
  const started = Date.now() - 90_000;
  return Array.from({ length: 20 }, (_, i) => ({
    id: `run${String(i).padStart(2, "0")}xx`,
    workflowId: i % 2 ? "nightly-etl" : "customer-export",
    workflowName: i % 2 ? "nightly-etl" : "customer-export",
    connectorId: "c1",
    source: "cron",
    phase: i === 0 && n < 3 ? "RUNNING" : "SUCCEEDED",
    startedAt: i === 0 ? new Date(started).toISOString() : ago(600 * (i + 1)),
    createdAt: i === 0 ? new Date(started).toISOString() : ago(600 * (i + 1)),
    finishedAt: i === 0 ? (n < 3 ? undefined : ago(1)) : ago(600 * (i + 1) - 45),
  }));
}

type Calls = { runs: number; health: number };

async function mockApi(page: Page): Promise<Calls> {
  const calls: Calls = { runs: 0, health: 0 };
  const json = (route: Route, body: unknown) => route.fulfill({ json: body });
  await page.route(
    (url) => url.pathname.startsWith("/api/"),
    async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/runs") {
        const n = calls.runs++;
        // One request goes out without a session and comes back 401, then the next is fine.
        if (n === 2) return route.fulfill({ status: 401, json: { error: "unauthorized" } });
        return json(route, runsAt(n));
      }
      if (path === "/api/metrics/workflows") {
        const n = calls.health++;
        if (n === 2) return route.fulfill({ status: 503, json: { error: "try again" } });
        return json(route, { since: SINCE, days: 30, bucketSeconds: 86400, workflows: workflowsAt(n) });
      }
      if (path === "/api/runs/adopted") return json(route, []);
      if (path === "/api/connectors") return json(route, [{ id: "c1", name: "prod", status: "online" }]);
      return route.fallback();
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  return calls;
}

// Anything that flashes between two snapshots: an error, the empty state, a
// "Loading" on the button. Recorded as it happens, so a flash cannot hide between polls.
async function watchFlashes(page: Page) {
  await page.evaluate(() => {
    const w = window as unknown as { __flashes: string[] };
    w.__flashes = [];
    const look = () => {
      const root = document.querySelector(".exec-fullscreen");
      if (!root) return;
      for (const el of root.querySelectorAll(".modal-error, .exec-no-runs, .exec-more:disabled"))
        w.__flashes.push(`${el.className}: ${(el as HTMLElement).innerText}`);
    };
    new MutationObserver(look).observe(document.body, {
      subtree: true,
      childList: true,
      characterData: true,
      attributes: true,
    });
  });
}

// Tags each element so a later snapshot can tell a moved-in replacement from the same node.
async function tag(page: Page, selector: string) {
  await page.evaluate((sel) => {
    document.querySelectorAll(sel).forEach((el) => {
      (el as unknown as { __orig: boolean }).__orig = true;
    });
  }, selector);
}

type Snap = { tops: Record<string, number>; order: string[]; replaced: number; scroll: number };

async function snap(page: Page, selector: string, label: string): Promise<Snap> {
  return page.evaluate(
    ({ sel, label }) => {
      const top = (el: Element | null) =>
        el ? Math.round(el.getBoundingClientRect().top + window.scrollY) : -1;
      const rows = Array.from(document.querySelectorAll(sel)).slice(0, 4);
      const tops: Record<string, number> = { summary: top(document.querySelector(".exec-stats")) };
      rows.forEach((r, i) => (tops[`row${i}`] = top(r)));
      return {
        tops,
        order: rows.map((r) => (r.querySelector(label) as HTMLElement | null)?.innerText ?? ""),
        replaced: rows.filter((r) => !(r as unknown as { __orig?: boolean }).__orig).length,
        scroll: document.querySelector(".exec-fullscreen")?.scrollTop ?? 0,
      };
    },
    { sel: selector, label },
  );
}

// Lets POLL_MS pass, waits until both polls have answered, then lets React paint.
async function nextPoll(page: Page, calls: Calls, runsToo: boolean) {
  const runs = calls.runs;
  const hl = calls.health;
  await page.clock.runFor(POLL_MS);
  await expect.poll(() => (!runsToo || calls.runs > runs) && calls.health > hl).toBe(true);
  await page.evaluate(
    () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
  );
}

async function steadyAcrossPolls(
  page: Page,
  calls: Calls,
  rows: string,
  label: string,
  runsToo = true,
) {
  await tag(page, rows);
  await watchFlashes(page);
  const first = await snap(page, rows, label);
  const seen: Snap[] = [];
  for (let i = 0; i < 4; i++) {
    await nextPoll(page, calls, runsToo);
    seen.push(await snap(page, rows, label));
  }
  const flashes = await page.evaluate(() => (window as unknown as { __flashes: string[] }).__flashes);
  expect({ snaps: seen, flashes: [...new Set(flashes)] }).toEqual({
    snaps: seen.map(() => first),
    flashes: [],
  });
}

async function openRuns(page: Page) {
  await page.clock.install();
  const calls = await mockApi(page);
  await page.goto("/runs");
  await expect(page.locator(".exec-fullscreen .exec-row")).toHaveCount(20);
  await expect(page.locator(".exec-stats")).toBeVisible();
  return calls;
}

test("a poll moves nothing in the runs list on a desktop", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 });
  const calls = await openRuns(page);
  await page.locator(".exec-fullscreen").evaluate((el) => (el.scrollTop = 160));
  await steadyAcrossPolls(page, calls, ".exec-list .exec-row", ".exec-id");
});

test("a poll moves nothing in the runs list on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const calls = await openRuns(page);
  await page.locator(".exec-fullscreen").evaluate((el) => (el.scrollTop = 160));
  await steadyAcrossPolls(page, calls, ".exec-list .exec-row", ".exec-wf");
});

test("a poll keeps the by-workflow rows where they were", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 });
  const calls = await openRuns(page);
  await page.getByRole("button", { name: "By workflow" }).click();
  await expect(page.locator(".wf-health-row")).toHaveCount(3);
  // The flat list is unmounted here, so only the health poll is waited on.
  await steadyAcrossPolls(page, calls, ".wf-health-item", ".wf-name", false);
});
