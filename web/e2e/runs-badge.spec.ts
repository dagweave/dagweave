import { test, expect, type Page } from "@playwright/test";

// E2E for the failure count on the topbar Runs button. The badge is the Runs
// screen's own Failed figure, over a window that excludes old failures, said the
// same way in both labels. Both endpoints are stubbed so a badge reading either
// one is told apart by the number on screen.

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

function run(over: Record<string, unknown>): Record<string, unknown> {
  return {
    id: "r",
    workflowId: "wf",
    workflowName: "wf",
    connectorId: "c",
    phase: "FAILED",
    ...over,
  };
}

// Nothing is clicked here: the badge has to be right before the screen is opened.
async function loadEditor(page: Page, workflows: Row[], runs: Record<string, unknown>[]) {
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
}

test("the badge is the figure the Runs screen shows, not a count of one page", async ({
  page,
}) => {
  // Five failures in the window against a three-run page: the old badge read 3.
  await loadEditor(
    page,
    [
      row({
        workflowId: "etl",
        workflowName: "nightly-etl",
        total: 9,
        succeeded: 6,
        failed: 3,
        recentTerminal: 5,
        recentFailed: 2,
        priorTerminal: 4,
        priorFailed: 1,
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
    [
      run({ id: "a", finishedAt: new Date().toISOString() }),
      run({ id: "b", finishedAt: new Date().toISOString() }),
      run({ id: "c", finishedAt: new Date().toISOString() }),
    ],
  );

  await expect(page.locator(".tb-runs-badge")).toHaveText("5");

  // The badge opens the failed runs it counted, and the screen says the same number.
  const asked: string[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname === "/api/runs") asked.push(u.searchParams.get("phase") ?? "");
  });
  await page.locator(".tb-runs-badge").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  expect(new URL(page.url()).search).toBe("?phase=failed");
  const failed = page.locator(".exec-stat", { hasText: "Failed" });
  await expect(failed.locator(".exec-stat-value")).toHaveText("5");
  await expect(failed).toHaveAttribute("aria-pressed", "true");
  await expect(
    page.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Failed/ }),
  ).toHaveAttribute("aria-pressed", "true");
  await expect.poll(() => asked.includes("failed")).toBe(true);

  // The Runs tab beside it still opens the whole history, unfiltered.
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  await expect.poll(() => new URL(page.url()).search).toBe("");
});

test("a failed run carrying no timestamps does not sit in the badge forever", async ({
  page,
}) => {
  // A filter that ignores age would keep a FAILED run with neither timestamp forever.
  await loadEditor(
    page,
    [row({ workflowId: "etl", workflowName: "nightly-etl", total: 3, succeeded: 3 })],
    [run({ id: "ancient" })],
  );

  await expect(page.locator(".tb-runs")).toBeVisible();
  await expect(page.locator(".tb-runs-badge")).toHaveCount(0);
});

test("the tooltip and the accessible name make the same claim", async ({ page }) => {
  await loadEditor(
    page,
    [row({ workflowId: "etl", workflowName: "nightly-etl", total: 4, succeeded: 2, failed: 2 })],
    [],
  );

  const badge = page.locator(".tb-runs-badge");
  await expect(badge).toHaveText("2");
  await expect(badge).toHaveAttribute("aria-label", "2 failed runs in the last 30d");
  await expect(page.locator(".tb-runs")).toHaveAttribute(
    "title",
    "Run history and logs. 2 failed in the last 30d",
  );
});

test("the badge reads 99+ past ninety-nine and its label keeps the real count", async ({ page }) => {
  await loadEditor(
    page,
    [row({ workflowId: "etl", workflowName: "nightly-etl", total: 150, failed: 150, recentTerminal: 150, recentFailed: 150 })],
    [],
  );
  await expect(page.locator(".tb-runs-badge")).toHaveText("99+");
  await expect(page.locator(".tb-runs-badge")).toHaveAttribute("aria-label", "150 failed runs in the last 30d");
});
