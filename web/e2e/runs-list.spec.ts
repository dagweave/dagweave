import { test, expect, type Page } from "@playwright/test";

// E2E for the flat run list on the global Runs screen: "what ran recently across
// everything, newest first" without expanding workflows one at a time. These pin
// the list, the health table still being one click away, and that the list does
// not publish a failure count of its own beside the tiles.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();

type Row = Record<string, unknown>;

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

function run(over: Row): Row {
  return {
    id: "r",
    workflowId: "etl",
    workflowName: "nightly-etl",
    connectorId: "c",
    phase: "SUCCEEDED",
    source: "cron",
    startedAt: new Date(Date.now() - 60000).toISOString(),
    finishedAt: new Date(Date.now() - 56000).toISOString(),
    ...over,
  };
}

async function openRuns(page: Page, workflows: Row[], runs: Row[]) {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows } }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => route.fulfill({ json: runs }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
}

// Nothing is expanded and a run is on screen anyway.
test("a run is on screen without expanding a workflow", async ({ page }) => {
  await openRuns(
    page,
    [
      row({ workflowId: "etl", workflowName: "nightly-etl", total: 2, succeeded: 2 }),
      row({ workflowId: "export", workflowName: "customer-export", total: 1, succeeded: 1 }),
    ],
    [
      run({ id: "aaaa1111", workflowId: "etl", workflowName: "nightly-etl" }),
      run({
        id: "bbbb2222",
        workflowId: "export",
        workflowName: "customer-export",
        source: "manual",
      }),
    ],
  );

  const rows = page.locator(".exec-list .exec-row-global");
  await expect(rows).toHaveCount(2);
  // Newest first, and the workflow is a column rather than a row you open.
  await expect(rows.nth(0).locator(".exec-wf")).toHaveText("nightly-etl");
  await expect(rows.nth(0).locator(".exec-id")).toHaveText("#aaaa1111");
  await expect(rows.nth(1).locator(".exec-wf")).toHaveText("customer-export");

  // Nothing was expanded to get here, because there was nothing to expand.
  await expect(page.locator(".wf-health-row")).toHaveCount(0);
});

// The health table answers a different question and keeps its place, one click on.
test("the per-workflow health table is one click away and still drills in", async ({
  page,
}) => {
  await openRuns(
    page,
    [
      row({
        workflowId: "etl",
        workflowName: "nightly-etl",
        total: 30,
        succeeded: 30,
        successRate: 1,
        runtimeP50Sec: 4,
        runtimeP95Sec: 4,
        runtimeSamples: 30,
        recentTerminal: 15,
        priorTerminal: 15,
      }),
    ],
    [run({ id: "aaaa1111" })],
  );

  await page.route(
    (url) => url.pathname === "/api/workflows/etl/runs",
    (route) => route.fulfill({ json: [run({ id: "cccc3333" })] }),
  );

  await page.getByRole("button", { name: "By workflow" }).click();
  const health = page.locator(".wf-health-row", { hasText: "nightly-etl" });
  await expect(health).toBeVisible();
  await expect(health.locator(".wf-num").nth(1)).toHaveText("100%");

  await health.click();
  await expect(page.locator(".wf-runs .exec-list li")).toHaveCount(1);
});

// The badge, the tile and this list, side by side, with one arithmetic between them.
test("the flat list does not restate the failure count", async ({ page }) => {
  await openRuns(
    page,
    [
      row({
        workflowId: "etl",
        workflowName: "nightly-etl",
        total: 9,
        succeeded: 6,
        failed: 3,
      }),
      row({
        workflowId: "export",
        workflowName: "customer-export",
        total: 4,
        succeeded: 2,
        failed: 1,
        errored: 1,
      }),
    ],
    // One failure on the page against five in the window: the numbers to tell apart.
    [
      run({ id: "aaaa1111", phase: "FAILED", rootCauseNode: "extract" }),
      run({ id: "bbbb2222" }),
    ],
  );

  await expect(page.locator(".tb-runs-badge")).toHaveText("5");
  const failed = page.locator(".exec-stat", { hasText: "Failed" });
  await expect(failed.locator(".exec-stat-value")).toHaveText("5");
  await expect(page.locator(".exec-list .exec-row-global")).toHaveCount(2);

  // Neither view tab carries a count, because neither list has one to publish.
  await expect(page.locator(".exec-views .exec-tab-count")).toHaveCount(0);
});

// Each tile opens the runs it counted, and the list is cut at the window the tiles
// were taken over, with the test runs the tiles never counted one toggle away.
test("the tiles filter the list, the list keeps to the window, and test runs are one toggle away", async ({
  page,
}) => {
  const asked: URLSearchParams[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname === "/api/runs") asked.push(u.searchParams);
  });
  await openRuns(
    page,
    [row({ workflowId: "etl", workflowName: "nightly-etl", total: 5, succeeded: 3, failed: 2, running: 1 })],
    [run({ id: "aaaa1111" })],
  );
  await expect.poll(() => asked.some((q) => q.get("since") === SINCE)).toBe(true);
  await expect(page.locator(".exec-fullscreen")).toContainText("Every run in the last 30d, newest first.");

  await page.locator(".exec-stat", { hasText: "Failed" }).click();
  expect(new URL(page.url()).search).toBe("?phase=failed");
  await expect.poll(() => asked.at(-1)?.get("phase")).toBe("failed");
  await expect(page.locator(".exec-stat", { hasText: "Failed" })).toHaveAttribute("aria-pressed", "true");

  await page.locator(".exec-stat", { hasText: "Running" }).click();
  await expect.poll(() => asked.at(-1)?.get("phase")).toBe("running");

  await page.getByRole("button", { name: /^Filters/ }).click();
  await page.getByLabel("Show test runs").check();
  await expect.poll(() => asked.at(-1)?.get("includeTest")).toBe("true");

  // A reload keeps the filter, because the filter is the address.
  await page.reload();
  await expect(
    page.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Running/ }),
  ).toHaveAttribute("aria-pressed", "true");
});

// A Failed row in the health table opens on its failures, and on the way to its
// workflow and its own runs screen.
test("a health row opens on the runs its filter counted, and on its workflow", async ({ page }) => {
  await openRuns(
    page,
    [row({ workflowId: "etl", workflowName: "nightly-etl", total: 3, succeeded: 2, failed: 1 })],
    [run({ id: "aaaa1111" })],
  );
  let drillPhase: string | null = null;
  await page.route(
    (url) => url.pathname === "/api/workflows/etl/runs",
    (route) => {
      drillPhase = new URL(route.request().url()).searchParams.get("phase");
      return route.fulfill({ json: [run({ id: "cccc3333", phase: "FAILED" })] });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/etl/metrics",
    (route) => route.fulfill({ status: 500, json: { error: "metrics unavailable" } }),
  );

  await page.getByRole("button", { name: "By workflow" }).click();
  await page.getByRole("group", { name: "Filter workflows" }).getByRole("button", { name: /^Failed/ }).click();
  await page.locator(".wf-health-row", { hasText: "nightly-etl" }).click();
  await expect.poll(() => drillPhase).toBe("failed");

  await page.locator(".wf-health-acts").getByRole("button", { name: "Runs for this workflow" }).click();
  // It is the runs list filtered to that workflow, not a second dialog.
  await expect(page).toHaveURL(/\/runs\?workflow=etl/);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.locator(".exec-filter-chip")).toContainText("nightly-etl");
});

// A machine's row in Clusters links here, and the list says whose runs these are.
test("runs filtered to one machine say so, and can go back to every cluster", async ({ page }) => {
  const asked: URLSearchParams[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname === "/api/runs" || u.pathname === "/api/runs/adopted") asked.push(u.searchParams);
  });
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) => route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows: [] } }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => route.fulfill({ json: [run({ id: "aaaa1111", connectorId: "m1" })] }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs?connector=m1");
  await expect(page.locator(".exec-filter-chip")).toContainText("Runs on");
  await expect.poll(() => asked.filter((q) => q.get("connectorId") === "m1").length).toBeGreaterThan(1);

  await page.locator(".exec-filter-chip").getByRole("button", { name: "Show every cluster" }).click();
  await expect(page.locator(".exec-filter-chip")).toHaveCount(0);
  expect(new URL(page.url()).search).toBe("");
});

// The server narrows to the workflow, so its older runs are not lost behind a page of newer ones.
test("a workflow's list asks the server for that workflow's runs", async ({ page }) => {
  const newer = Array.from({ length: 25 }, (_, i) => run({ id: "n" + i, workflowId: "export", workflowName: "customer-export" }));
  const mine = Array.from({ length: 7 }, (_, i) => run({ id: "m" + i }));
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => {
      const wf = new URL(route.request().url()).searchParams.get("workflowId");
      return route.fulfill({ json: wf === "etl" ? mine : newer });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) => route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows: [] } }),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/runs?workflow=etl");
  await expect(page.locator(".exec-list .exec-row-global")).toHaveCount(7);
  await page.goto("/runs");
  await expect(page.locator(".exec-list .exec-row-global")).toHaveCount(25);
  await page.getByRole("searchbox", { name: "Search runs" }).fill("export");
  await expect(page.getByText("Searched the newest 25 runs.")).toBeVisible();
});
