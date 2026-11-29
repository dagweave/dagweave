import { test, expect, type Page } from "@playwright/test";

// The runs-over-time sparkline in the per-workflow runs header. Its x-axis has to
// be time. The server groups by day and returns only the days that had runs, so
// plotting those rows evenly would make the axis the ordinal of a day with
// activity: two runs a fortnight apart would draw two adjacent equal bars and
// read as sustained daily traffic. Every case below is about how many bars a
// window holds, not about whether one renders.

const DAY = 24 * 3600 * 1000;

// The UTC midnight that many days back, which is the key the server buckets on.
function dayStart(daysAgo: number): string {
  return new Date(Math.floor((Date.now() - daysAgo * DAY) / DAY) * DAY).toISOString();
}

const METRICS = {
  since: new Date(Date.now() - 30 * DAY).toISOString(),
  total: 0,
  succeeded: 0,
  failed: 0,
  errored: 0,
  queued: 0,
  successRate: 0,
  runtimeAvgSec: 0,
  runtimeP50Sec: 0,
  runtimeP95Sec: 0,
  runtimeSamples: 0,
  failedRuntimeP50Sec: 0,
  failedRuntimeSamples: 0,
  daily: [] as { day: string; count: number; failures: number }[],
  sources: [] as { source: string; count: number }[],
};

async function openWorkflowModal(page: Page, metrics: Partial<typeof METRICS>) {
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) => route.fulfill({ json: [{ id: "wf", name: "nightly-load" }] }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/metrics",
    (route) => route.fulfill({ json: { ...METRICS, ...metrics } }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs",
    (route) => route.fulfill({ json: [] }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  await page
    .locator(".ws-item")
    .filter({ hasText: "nightly-load" })
    .getByRole("button", { name: "Actions" })
    .click();
  await page
    .getByRole("menu")
    .getByRole("menuitem", { name: "Runs", exact: true })
    .click();
  const modal = page.locator(".modal.code");
  await expect(modal.locator(".exec-health")).toBeVisible();
  return modal;
}

test("a week holding two runs six days apart draws a week, not two bars", async ({
  page,
}) => {
  const modal = await openWorkflowModal(page, {
    since: new Date(Date.now() - 6 * DAY).toISOString(),
    total: 2,
    succeeded: 2,
    successRate: 1,
    daily: [
      { day: dayStart(6), count: 1, failures: 0 },
      { day: dayStart(0), count: 1, failures: 0 },
    ],
  });

  const bars = modal.locator(".exec-spark rect");
  await expect(bars).toHaveCount(7);

  // The five silent days keep their place as baseline ticks, so the gap is visible.
  const heights = await bars.evaluateAll((els) =>
    els.map((el) => Number(el.getAttribute("height"))),
  );
  expect(heights.slice(1, 6)).toEqual([1, 1, 1, 1, 1]);
  expect(heights[0]).toBeGreaterThan(1);
  expect(heights[6]).toBeGreaterThan(1);
});

test("a single run in a month is one day of it, not the whole chart", async ({ page }) => {
  const modal = await openWorkflowModal(page, {
    total: 1,
    failed: 1,
    daily: [{ day: dayStart(9), count: 1, failures: 1 }],
  });

  // A 30 day window spans 31 UTC days, one of which had the run.
  await expect(modal.locator(".exec-spark rect")).toHaveCount(31);
  await expect(modal.locator(".exec-spark rect.fail")).toHaveCount(1);
});

test("no runs at all still says so rather than drawing an empty month", async ({ page }) => {
  const modal = await openWorkflowModal(page, {});
  await expect(modal.locator(".exec-spark")).toHaveCount(0);
  await expect(modal.locator(".exec-spark-cell")).toContainText("no data");
});
