import { test, expect, type Page } from "@playwright/test";

// Test runs are hidden from the run history by default, and the Runs screen has
// to be able to ask for them. The MCP tool offers includeTest; the app has to
// send it too. Otherwise the run somebody most wants to look at again, the one
// they just started from "Test with sample data" and watched fail, is the one
// run they cannot reach.

const AT = new Date(Date.now() - 60 * 1000).toISOString();

const REAL = {
  id: "aaaa1111",
  workflowId: "wf",
  connectorId: "",
  phase: "SUCCEEDED",
  source: "cron",
  createdAt: AT,
};

const TEST = {
  id: "bbbb2222",
  workflowId: "wf",
  connectorId: "",
  phase: "FAILED",
  source: "test",
  createdAt: AT,
};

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

// The runs endpoint answers the question it was asked, the way the server does.
async function openWorkflowModal(page: Page) {
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) => route.fulfill({ json: [{ id: "wf", name: "nightly-load" }] }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/metrics",
    (route) => route.fulfill({ json: METRICS }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs",
    (route) => {
      const withTest =
        new URL(route.request().url()).searchParams.get("includeTest") === "true";
      return route.fulfill({ json: withTest ? [TEST, REAL] : [REAL] });
    },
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

test("a test run is reachable from the run history, and out of it until asked for", async ({
  page,
}) => {
  const modal = await openWorkflowModal(page);
  await expect(modal.locator(".exec-row")).toHaveCount(1);

  const toggle = modal.getByRole("button", { name: "Show test runs" });
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await toggle.click();

  await expect(modal.locator(".exec-row")).toHaveCount(2);
  await expect(modal.locator(".exec-row").first().locator(".exec-source-cell")).toHaveText(
    "Test run",
  );
  await expect(toggle).toHaveAttribute("aria-pressed", "true");

  // And it goes back, because excluding them stays the default.
  await toggle.click();
  await expect(modal.locator(".exec-row")).toHaveCount(1);
});

test("the tiles above do not silently gain the test run they never counted", async ({
  page,
}) => {
  const modal = await openWorkflowModal(page);
  await modal.getByRole("button", { name: "Show test runs" }).click();

  await expect(modal.locator(".exec-row")).toHaveCount(2);
  // A failed test run beside a 100% success rate needs the sentence that explains it.
  await expect(
    modal.locator(".exec-stat", { hasText: "Success" }).locator(".exec-stat-value"),
  ).toHaveText("100%");
  await expect(modal.locator(".exec-test-note")).toContainText("aren't in the counts above");
});

// The global Runs screen had no toggle at all, so a test run started from the
// sample panel could only be found by knowing which workflow it belonged to.
test("the global run list reaches test runs too, and hides them until asked", async ({ page }) => {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) => route.fulfill({ json: { since: METRICS.since, days: 30, bucketSeconds: 86400, workflows: [] } }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => {
      const withTest = new URL(route.request().url()).searchParams.get("includeTest") === "true";
      return route.fulfill({ json: withTest ? [TEST, REAL] : [REAL] });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs");
  const rows = page.locator(".exec-fullscreen .exec-list .exec-row");
  await expect(rows).toHaveCount(1);

  await page.locator(".exec-fullscreen").getByRole("button", { name: /^Filters/ }).click();
  await page.locator(".exec-fullscreen").getByLabel("Show test runs").check();
  await expect(rows).toHaveCount(2);
  await expect(rows.first().locator(".exec-source-cell")).toHaveText("Test run");
});
