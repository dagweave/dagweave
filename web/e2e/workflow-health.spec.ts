import { test, expect, type Page } from "@playwright/test";

// E2E for the per-workflow health table on the global Runs view. The rules
// under test are the ones that stop the screen inventing numbers: a p95 is
// withheld below twenty timed runs, a trend is withheld until both halves of the
// window hold enough finished runs, a rounded success rate never reaches 100%
// while a failure exists, a percentile owns up to the failed runs it left out,
// and a workflow that has not run says so and does not read as healthy. Health
// and the run list are stubbed so each rule is exercised against an exact
// population.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();

type Row = Record<string, unknown>;

// A row with sensible zeros, so each case states only the field it is about.
function row(over: Row): Row {
  return {
    workflowId: "wf",
    workflowName: "wf",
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

// A dense bucket array of length n, with runs only in the slices named.
function strip(n: number, at: Record<number, [number, number, number]>) {
  return Array.from({ length: n }, (_, i) => {
    const [total, failed, running] = at[i] ?? [0, 0, 0];
    return { total, failed, running };
  });
}

async function openRuns(page: Page, workflows: Row[]) {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  // The screen opens on the flat run list; this table is the other view.
  await page.getByRole("button", { name: "By workflow" }).click();
}

function cells(page: Page, name: string) {
  const r = page.locator(".wf-health-row", { hasText: name });
  return {
    runs: r.locator(".wf-num").nth(0),
    success: r.locator(".wf-num").nth(1),
    p50: r.locator(".wf-num").nth(2),
    p95: r.locator(".wf-num").nth(3),
    trend: r.locator(".wf-num").nth(4),
    row: r,
  };
}

test("a small sample shows a median but withholds a p95", async ({ page }) => {
  await openRuns(page, [
    row({
      workflowId: "few",
      workflowName: "customer-data-export",
      total: 3,
      succeeded: 3,
      successRate: 1,
      runtimeP50Sec: 58,
      runtimeP95Sec: 900,
      runtimeSamples: 3,
    }),
    row({
      workflowId: "many",
      workflowName: "nightly-warehouse-load",
      total: 30,
      succeeded: 30,
      successRate: 1,
      runtimeP50Sec: 2287,
      runtimeP95Sec: 2463,
      runtimeSamples: 30,
      recentTerminal: 15,
      priorTerminal: 15,
    }),
  ]);

  const few = cells(page, "customer-data-export");
  await expect(few.p50).toHaveText("58s");
  await expect(few.p95).toHaveText("—");
  await expect(few.p95).toHaveAttribute("title", /needs 20 successful runs\. This workflow has 3/);

  const many = cells(page, "nightly-warehouse-load");
  await expect(many.p50).toHaveText("38m07s");
  await expect(many.p95).toHaveText("41m03s");
});

test("a trend needs both halves of the window and names its evidence", async ({ page }) => {
  await openRuns(page, [
    row({
      workflowId: "thin",
      workflowName: "thin-history",
      total: 6,
      succeeded: 6,
      successRate: 1,
      recentTerminal: 4,
      priorTerminal: 2,
    }),
    row({
      workflowId: "worse",
      workflowName: "payments-reconciliation",
      total: 32,
      succeeded: 27,
      failed: 5,
      successRate: 27 / 32,
      recentTerminal: 16,
      recentFailed: 5,
      priorTerminal: 16,
      priorFailed: 0,
    }),
    row({
      workflowId: "steady",
      workflowName: "release-pipeline",
      total: 30,
      succeeded: 30,
      successRate: 1,
      recentTerminal: 15,
      priorTerminal: 15,
    }),
  ]);

  const thin = cells(page, "thin-history");
  await expect(thin.trend).toHaveText("—");
  await expect(thin.trend).toHaveAttribute("title", /5 finished runs in each half/);

  const worse = cells(page, "payments-reconciliation");
  await expect(worse.trend).toHaveText("worse");
  await expect(worse.trend).toHaveAttribute("title", /5 of 16 failed.*0 of 16/);
  await expect(worse.trend).toHaveClass(/wf-bad/);

  await expect(cells(page, "release-pipeline").trend).toHaveText("steady");
});

test("a workflow with one failure in hundreds is never rounded to a clean 100%", async ({
  page,
}) => {
  await openRuns(page, [
    row({
      workflowId: "near",
      workflowName: "search-index-rebuild",
      total: 382,
      succeeded: 381,
      failed: 1,
      successRate: 381 / 382,
      runtimeSamples: 381,
      runtimeP50Sec: 292,
      runtimeP95Sec: 640,
      recentTerminal: 191,
      priorTerminal: 191,
      recentFailed: 1,
    }),
  ]);
  const near = cells(page, "search-index-rebuild");
  await expect(near.success).toHaveText("99%");
  await expect(near.success).toHaveAttribute("title", /381 of 382.*1 failed/);
});

test("a percentile says it is over successes and how long the failures ran", async ({
  page,
}) => {
  await openRuns(page, [
    row({
      workflowId: "slow",
      workflowName: "nightly-warehouse-load",
      total: 35,
      succeeded: 30,
      failed: 5,
      successRate: 30 / 35,
      runtimeP50Sec: 480,
      runtimeP95Sec: 542,
      runtimeSamples: 30,
      failedRuntimeP50Sec: 2400,
      failedRuntimeSamples: 5,
      recentTerminal: 18,
      recentFailed: 5,
      priorTerminal: 17,
    }),
  ]);
  const slow = cells(page, "nightly-warehouse-load");
  await expect(slow.p50).toHaveAttribute(
    "title",
    "Median of 30 timed successful runs. Excludes 5 failed runs, which ran a median of 40m00s before failing.",
  );
  await expect(slow.p95).toHaveAttribute(
    "title",
    "95th percentile of 30 timed successful runs. Excludes 5 failed runs, which ran a median of 40m00s before failing.",
  );
});

// A median needs a timed failure, and it never speaks for the untimed ones.
test("the excluded runs are never given a duration they do not have", async ({ page }) => {
  await openRuns(page, [
    row({
      workflowId: "untimed",
      workflowName: "quarterly-close",
      total: 25,
      succeeded: 22,
      failed: 3,
      successRate: 22 / 25,
      runtimeP50Sec: 300,
      runtimeSamples: 22,
    }),
    row({
      workflowId: "partial",
      workflowName: "customer-data-export",
      total: 26,
      succeeded: 22,
      failed: 3,
      errored: 1,
      successRate: 22 / 26,
      runtimeP50Sec: 300,
      runtimeSamples: 22,
      failedRuntimeP50Sec: 8,
      failedRuntimeSamples: 2,
    }),
  ]);
  await expect(cells(page, "quarterly-close").p50).toHaveAttribute(
    "title",
    "Median of 22 timed successful runs. Excludes 3 failed runs, none of them timed.",
  );
  await expect(cells(page, "customer-data-export").p50).toHaveAttribute(
    "title",
    "Median of 22 timed successful runs. Excludes 4 failed runs. The 2 with a duration ran a median of 8s before failing.",
  );
});

test("a workflow that has not run says so instead of reading as healthy", async ({
  page,
}) => {
  await openRuns(page, [
    row({ workflowId: "idle", workflowName: "quarterly-close" }),
  ]);
  const idle = cells(page, "quarterly-close");
  await expect(idle.runs).toHaveText("no runs");
  await expect(idle.success).toHaveText("—");
  await expect(idle.p50).toHaveText("—");
  await expect(idle.p95).toHaveText("—");
  await expect(idle.trend).toHaveText("—");
});

test("the totals line and the tab counts come from the rows they sit above", async ({
  page,
}) => {
  await openRuns(page, [
    row({
      workflowId: "a",
      workflowName: "alpha",
      total: 20,
      succeeded: 18,
      failed: 2,
      successRate: 0.9,
    }),
    row({ workflowId: "b", workflowName: "beta", total: 5, succeeded: 4, running: 1 }),
    row({ workflowId: "c", workflowName: "gamma" }),
  ]);

  const stats = page.locator(".exec-stats");
  await expect(stats.locator(".exec-stat", { hasText: "Runs" }).first()).toContainText("25");
  await expect(stats.locator(".exec-stat", { hasText: "Failed" })).toContainText("2");
  await expect(stats.locator(".exec-stat", { hasText: "Running" })).toContainText("1");
  await expect(stats.locator(".exec-stat", { hasText: "Workflows ran" })).toContainText("2/3");

  // One failing workflow, one with something in flight: the same rows, counted.
  await expect(page.getByRole("button", { name: /^Failed/ })).toContainText("1");
  await expect(page.getByRole("button", { name: /^Running/ })).toContainText("1");

  await page.getByRole("button", { name: /^Failed/ }).click();
  await expect(page.locator(".wf-health-row")).toHaveCount(1);
  await expect(page.locator(".wf-health-row")).toContainText("alpha");
});

test("the worst workflow leads, and expanding one shows its own runs", async ({ page }) => {
  const runs = [
    {
      id: "aaaa1111bbbb2222cccc3333dddd4444",
      workflowId: "bad",
      workflowName: "payments-reconciliation",
      connectorId: "c1",
      phase: "FAILED",
      source: "cron",
      startedAt: new Date(Date.now() - 3600 * 1000).toISOString(),
      finishedAt: new Date(Date.now() - 3400 * 1000).toISOString(),
      createdAt: new Date(Date.now() - 3600 * 1000).toISOString(),
      rootCauseNode: "post-ledger-entries",
      rootCauseMessage: "exit 1 (2 unmatched settlements)",
    },
    {
      id: "eeee5555ffff6666aaaa7777bbbb8888",
      workflowId: "bad",
      workflowName: "payments-reconciliation",
      connectorId: "c1",
      phase: "SUCCEEDED",
      source: "cron",
      startedAt: new Date(Date.now() - 7200 * 1000).toISOString(),
      finishedAt: new Date(Date.now() - 7000 * 1000).toISOString(),
      createdAt: new Date(Date.now() - 7200 * 1000).toISOString(),
    },
    // Older than the window the health row counted, and the server keeps it.
    {
      id: "9999aaaa8888bbbb7777cccc6666dddd",
      workflowId: "bad",
      workflowName: "payments-reconciliation",
      connectorId: "c1",
      phase: "SUCCEEDED",
      source: "cron",
      startedAt: new Date(Date.now() - 60 * 24 * 3600 * 1000).toISOString(),
      finishedAt: new Date(Date.now() - 60 * 24 * 3600 * 1000).toISOString(),
      createdAt: new Date(Date.now() - 60 * 24 * 3600 * 1000).toISOString(),
    },
  ];
  // Standing in for the server: the window has to arrive, and the cut is made here.
  const asked: (string | null)[] = [];
  await page.route(/\/api\/workflows\/bad\/runs/, (route) => {
    const since = new URL(route.request().url()).searchParams.get("since");
    asked.push(since);
    const floor = since ? Date.parse(since) : NaN;
    route.fulfill({
      json: Number.isNaN(floor)
        ? runs
        : runs.filter((r) => Date.parse(r.createdAt) >= floor),
    });
  });
  await openRuns(page, [
    row({ workflowId: "good", workflowName: "release-pipeline", total: 40, succeeded: 40, successRate: 1 }),
    row({
      workflowId: "bad",
      workflowName: "payments-reconciliation",
      total: 20,
      succeeded: 17,
      failed: 3,
      successRate: 0.85,
    }),
  ]);

  // Worst first: the failing workflow leads regardless of who ran more.
  await expect(page.locator(".wf-health-row").first()).toContainText("payments-reconciliation");

  const bad = cells(page, "payments-reconciliation");
  await expect(bad.row).toHaveAttribute("aria-expanded", "false");
  await bad.row.click();
  await expect(bad.row).toHaveAttribute("aria-expanded", "true");

  const nested = page.locator(".wf-runs .exec-row");
  await expect(nested).toHaveCount(2);
  await expect(page.locator(".wf-runs .exec-cause")).toContainText("post-ledger-entries");

  // Two rows because the request carried the window, not because the browser cut.
  expect(asked).toEqual([SINCE]);
});

// --- Queued runs: in the list, out of the total, said out loud ----------------

// A queued run is in the list because it exists and out of the totals because it has not run, and the row owes the reader both numbers.
test("a queued run is on the row, in the list, and named as uncounted", async ({ page }) => {
  const at = new Date(Date.now() - 60 * 1000).toISOString();
  const run = (id: string, phase: string) => ({
    id,
    workflowId: "busy",
    workflowName: "nightly-load",
    connectorId: "c1",
    phase,
    source: "cron",
    createdAt: at,
    startedAt: phase === "QUEUED" ? undefined : at,
    finishedAt: phase === "SUCCEEDED" ? at : undefined,
  });
  await page.route(
    (url) => url.pathname === "/api/workflows/busy/runs",
    (route) =>
      route.fulfill({
        json: [
          run("aaaa1111", "QUEUED"),
          run("bbbb2222", "SUCCEEDED"),
          run("cccc3333", "SUCCEEDED"),
        ],
      }),
  );

  await openRuns(page, [
    row({
      workflowId: "busy",
      workflowName: "nightly-load",
      total: 2,
      succeeded: 2,
      successRate: 1,
      queued: 1,
    }),
    row({ workflowId: "idle", workflowName: "customer-data-export", queued: 1 }),
  ]);

  const busy = cells(page, "nightly-load");
  await expect(busy.runs).toHaveText("2 +1 queued");
  await expect(busy.runs).toHaveAttribute(
    "title",
    /1 more run is queued, not yet sent to a cluster or counted/,
  );

  // A window holding only a waiting run does not read as never having run.
  await expect(cells(page, "customer-data-export").runs).toHaveText("1 queued");

  await busy.row.click();
  await expect(page.locator(".wf-runs .exec-row")).toHaveCount(3);
  await expect(page.locator(".wf-runs .exec-queued-note")).toHaveText(
    "1 queued run in this list isn't counted above, because it hasn't been sent to a cluster.",
  );
});

// --- The per-workflow modal --------------------------------------------------

const METRICS = {
  since: SINCE,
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
  daily: [],
  sources: [],
};

// Reached the way the app reaches it: the Workflows list, then the row's Runs action.
async function openWorkflowModal(page: Page, metrics: Row, runs: unknown[]) {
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
    (route) => route.fulfill({ json: runs }),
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
  await page.getByRole("menu").getByRole("menuitem", { name: "Runs", exact: true }).click();
  const modal = page.locator(".modal.code");
  await expect(modal.locator(".exec-health")).toBeVisible();
  return modal;
}

// One rule for the 95th percentile: the table withheld it under twenty timed successes while the modal printed one over three.
test("the modal withholds a p95 on the same evidence the table does", async ({ page }) => {
  const modal = await openWorkflowModal(
    page,
    {
      total: 3,
      succeeded: 3,
      successRate: 1,
      runtimeAvgSec: 58,
      runtimeP50Sec: 58,
      runtimeP95Sec: 900,
      runtimeSamples: 3,
    },
    [],
  );
  const p95 = modal.locator(".exec-stat", { hasText: "p95" });
  await expect(p95.locator(".exec-stat-value")).toHaveText("—");
  await expect(p95).toHaveAttribute("title", /needs 20 successful runs\. This workflow has 3/);
  // A median over three runs is a real median, so it is not withheld alongside it.
  await expect(
    modal.locator(".exec-stat", { hasText: "p50" }).locator(".exec-stat-value"),
  ).toHaveText("58s");
});

test("the modal counts its queued tab and says the tiles leave those runs out", async ({
  page,
}) => {
  const at = new Date(Date.now() - 60 * 1000).toISOString();
  const queuedRun = (id: string) => ({
    id,
    workflowId: "wf",
    workflowName: "nightly-load",
    connectorId: "",
    phase: "QUEUED",
    source: "manual",
    createdAt: at,
  });
  const modal = await openWorkflowModal(
    page,
    { total: 1, succeeded: 1, successRate: 1, queued: 2 },
    [queuedRun("aaaa1111"), queuedRun("bbbb2222")],
  );

  await expect(modal.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Queued/ })).toContainText("2");
  await expect(modal.locator(".exec-queued-note")).toHaveText(
    "2 queued runs in this list aren't counted above, because they haven't been sent to a cluster.",
  );

  // The failed tab lists none of them, so it is owed no sentence about them.
  await modal.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Failed/ }).click();
  await expect(modal.locator(".exec-queued-note")).toHaveCount(0);
});

// --- The runs-over-time strip ------------------------------------------------

// The strip's resolution is the window's, not a fixed span: an hour a mark over a
// day, six hours over a week, a day over a month.
async function openRunsPerWindow(
  page: Page,
  byDays: Record<number, { bucketSeconds: number; count: number }>,
) {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) => {
      const days = Number(new URL(route.request().url()).searchParams.get("days") ?? 30);
      const w = byDays[days];
      route.fulfill({
        json: {
          since: SINCE,
          days,
          bucketSeconds: w.bucketSeconds,
          workflows: [
            row({
              workflowId: "wf",
              workflowName: "release-pipeline",
              total: 2,
              succeeded: 2,
              successRate: 1,
              buckets: strip(w.count, { 0: [1, 0, 0], [w.count - 1]: [1, 0, 0] }),
            }),
          ],
        },
      });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  // The screen opens on the flat run list; this table is the other view.
  await page.getByRole("button", { name: "By workflow" }).click();
}

test("the strip's marks follow the window selector", async ({ page }) => {
  await openRunsPerWindow(page, {
    1: { bucketSeconds: 3600, count: 24 },
    7: { bucketSeconds: 21600, count: 28 },
    30: { bucketSeconds: 86400, count: 30 },
  });

  const marks = page.locator(".wf-health-row .wf-strip-mark");
  await expect(marks).toHaveCount(30);
  await page.locator(".exec-window button", { hasText: "24h" }).click();
  await expect(marks).toHaveCount(24);
  await page.locator(".exec-window button", { hasText: "7d" }).click();
  await expect(marks).toHaveCount(28);
  await page.locator(".exec-window button", { hasText: "30d" }).click();
  await expect(marks).toHaveCount(30);
});

test("the strip has a text equivalent and never puts an outcome in colour alone", async ({
  page,
}) => {
  await openRuns(page, [
    row({
      workflowId: "bad",
      workflowName: "payments-reconciliation",
      total: 9,
      succeeded: 6,
      failed: 3,
      running: 1,
      successRate: 6 / 9,
      buckets: strip(30, { 4: [2, 0, 0], 11: [3, 3, 0], 20: [3, 0, 0], 29: [1, 0, 1] }),
    }),
  ]);

  // The words, for a reader who gets no marks at all.
  await expect(page.locator(".wf-health-row .wf-strip-chart")).toHaveAttribute("role", "img");
  await expect(page.locator(".wf-health-row .wf-strip-chart")).toHaveAttribute(
    "aria-label",
    "9 runs across 4 of 30 days, and 1 had a failed run. 1 run still in flight.",
  );
  await expect(page.locator(".wf-health-row .wf-strip")).toHaveAttribute(
    "title",
    "9 runs across 4 of 30 days, and 1 had a failed run. 1 run still in flight. Each mark is a day with at least one run.",
  );

  // The shapes, for a reader who cannot pick the danger colour out.
  const marks = page.locator(".wf-health-row .wf-strip-mark");
  await expect(marks.nth(11)).toHaveClass(/failed/);
  await expect(marks.nth(11)).toHaveAttribute("height", "12");
  await expect(marks.nth(4)).toHaveClass(/ok/);
  await expect(marks.nth(4)).toHaveAttribute("height", "4");
  await expect(marks.nth(4)).toHaveAttribute("y", "8");
  await expect(marks.nth(29)).toHaveClass(/running/);
  await expect(marks.nth(29)).toHaveAttribute("y", "0");
  await expect(marks.nth(0)).toHaveClass(/none/);
  await expect(marks.nth(0)).toHaveAttribute("height", "1");
});

test("a strip drawn from three runs is three marks and not a shape", async ({ page }) => {
  await openRuns(page, [
    row({
      workflowId: "few",
      workflowName: "customer-data-export",
      total: 3,
      succeeded: 3,
      successRate: 1,
      runtimeSamples: 3,
      recentTerminal: 2,
      priorTerminal: 1,
      buckets: strip(30, { 2: [1, 0, 0], 3: [1, 0, 0], 28: [1, 0, 0] }),
    }),
  ]);

  // The row still withholds the trend, and the strip does not supply one.
  await expect(cells(page, "customer-data-export").trend).toHaveText("—");
  await expect(page.locator(".wf-strip-mark.ok")).toHaveCount(3);
  await expect(page.locator(".wf-strip-mark.none")).toHaveCount(27);
  await expect(page.locator(".wf-strip-mark.failed")).toHaveCount(0);

  // Every mark standing for runs is the same height, so no mark reads as a level.
  const heights = await page
    .locator(".wf-strip-mark.ok")
    .evaluateAll((els) => [...new Set(els.map((e) => e.getAttribute("height")))]);
  expect(heights).toEqual(["4"]);

  await expect(page.locator(".wf-health-row .wf-strip")).toHaveAttribute(
    "title",
    /^3 runs across 3 of 30 days, and none had a failed run\. Each mark is a day/,
  );
});

test("a workflow that has not run gets an empty strip rather than a missing one", async ({
  page,
}) => {
  await openRuns(page, [
    row({ workflowId: "idle", workflowName: "quarterly-close", buckets: strip(30, {}) }),
  ]);
  await expect(page.locator(".wf-strip-mark")).toHaveCount(30);
  await expect(page.locator(".wf-strip-mark.none")).toHaveCount(30);
  await expect(page.locator(".wf-health-row .wf-strip")).toHaveAttribute(
    "title",
    "No runs in any of the 30 days this window covers.",
  );
});
