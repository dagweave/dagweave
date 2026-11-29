import { test, expect } from "@playwright/test";

// The global Runs screen re-polls health every five seconds, and the server
// recomputes the window's start from now for every request. If that value keyed
// the drill-down run list, each poll would rebuild the loader and refetch page
// one, throwing away whatever the reader had asked for with Load more. This holds
// the pages open across a poll.

function row(over: Record<string, unknown>): Record<string, unknown> {
  return {
    workflowId: "etl",
    workflowName: "nightly-etl",
    total: 30,
    succeeded: 30,
    failed: 0,
    errored: 0,
    running: 0,
    queued: 0,
    successRate: 1,
    runtimeP50Sec: 4,
    runtimeP95Sec: 4,
    runtimeSamples: 30,
    failedRuntimeP50Sec: 0,
    failedRuntimeSamples: 0,
    recentTerminal: 15,
    recentFailed: 0,
    priorTerminal: 15,
    priorFailed: 0,
    ...over,
  };
}

function runs(from: number, n: number) {
  return Array.from({ length: n }, (_, i) => ({
    id: `run-${from + i}`,
    workflowId: "etl",
    workflowName: "nightly-etl",
    connectorId: "c",
    phase: "SUCCEEDED",
    startedAt: new Date(Date.now() - (from + i) * 60000).toISOString(),
    finishedAt: new Date(Date.now() - (from + i) * 60000 + 4000).toISOString(),
  }));
}

test("a page loaded in the drill-down survives the screen's next poll", async ({ page }) => {
  // A fresh since on every response is exactly what the server does.
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({
        json: {
          since: new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString(),
          days: 30,
          bucketSeconds: 86400,
          workflows: [row({})],
        },
      }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/etl/runs",
    (route) => {
      const offset = Number(new URL(route.request().url()).searchParams.get("offset") ?? 0);
      route.fulfill({ json: offset === 0 ? runs(0, 25) : runs(25, 5) });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();
  // The screen opens on the flat run list; the drill-down lives in the other view.
  await page.getByRole("button", { name: "By workflow" }).click();
  await page.locator(".wf-health-row", { hasText: "nightly-etl" }).click();

  const rows = page.locator(".wf-runs .exec-list li");
  await expect(rows).toHaveCount(25);
  await page.locator(".wf-runs .exec-more").click();
  await expect(rows).toHaveCount(30);

  // Two polls' worth. The list must not fall back to 25 within this.
  await page.waitForTimeout(11000);
  await expect(rows).toHaveCount(30);
});
