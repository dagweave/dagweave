import { test, expect } from "@playwright/test";

// The per-workflow runs header against its own live rows. Rows stream in over SSE,
// so a header fetched once per {workflowId, days} would miss a failure that
// arrived while you watched: the Failed tab would still read nothing and the
// Success tile still read 100%. The global view's header cannot disagree with
// its rows; this is the same promise on the screen next door.

const AT = new Date(Date.now() - 60 * 1000).toISOString();

const METRICS = {
  since: new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString(),
  total: 1,
  succeeded: 1,
  failed: 0,
  errored: 0,
  queued: 0,
  successRate: 1,
  runtimeAvgSec: 0,
  runtimeP50Sec: 0,
  runtimeP95Sec: 0,
  runtimeSamples: 0,
  failedRuntimeP50Sec: 0,
  failedRuntimeSamples: 0,
  daily: [],
  sources: [],
};

function sseBody(frames: Record<string, unknown>[]): string {
  return frames.map((f) => `event: run\ndata: ${JSON.stringify(f)}\n\n`).join("");
}

test("a failure arriving live reaches the header, not only the list", async ({ page }) => {
  let metricsCalls = 0;
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) => route.fulfill({ json: [{ id: "wf", name: "nightly-load" }] }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/metrics",
    (route) => {
      metricsCalls++;
      return route.fulfill({
        json:
          metricsCalls === 1
            ? METRICS
            : { ...METRICS, total: 2, succeeded: 1, failed: 1, successRate: 0.5 },
      });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs",
    (route) =>
      route.fulfill({
        json: [
          {
            id: "aaaa1111",
            workflowId: "wf",
            connectorId: "",
            phase: "SUCCEEDED",
            source: "cron",
            createdAt: AT,
          },
        ],
      }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs/events",
    (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: sseBody([
          { id: "bbbb2222", workflowId: "wf", phase: "FAILED", startedAt: AT, finishedAt: AT },
        ]),
      }),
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
  const success = modal.locator(".exec-stat", { hasText: "Success" }).locator(".exec-stat-value");
  const failedTab = modal.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Failed/ });

  // The row lands first, which is the half that already worked.
  await expect(modal.locator(".exec-row")).toHaveCount(2);

  await expect(failedTab).toContainText("1");
  await expect(success).toHaveText("50%");

  // The refetch must not move the window under the list: the live row is still there.
  await expect(modal.locator(".exec-row")).toHaveCount(2);
});
