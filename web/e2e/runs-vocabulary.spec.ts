import { test, expect, type Page } from "@playwright/test";

// One word for one surface. The topbar button, both screens and the workflows
// list must all say Runs. Each case walks the controls in the order a
// person meets them and refuses the other word outright, because a half-rename
// passes any test that only looks for the new one.

const METRICS = {
  since: new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString(),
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

async function openApp(page: Page) {
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) => route.fulfill({ json: [{ id: "wf", name: "nightly-load" }] }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

test("the button and the screen it opens agree on the word", async ({ page }) => {
  await openApp(page);
  await expect(page.locator(".tb-runs")).toContainText("Runs");

  await page.locator(".tb-runs").click();
  const screen = page.locator(".exec-fullscreen");
  await expect(screen.getByRole("heading", { name: "Runs", exact: true })).toBeVisible();
  await expect(screen.getByText(/execution/i)).toHaveCount(0);
});

test("the workflows list and the modal it opens agree with both of them", async ({ page }) => {
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/metrics",
    (route) => route.fulfill({ json: METRICS }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs",
    (route) => route.fulfill({ json: [] }),
  );
  await openApp(page);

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
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitem", { name: "Executions", exact: true })).toHaveCount(0);
  await menu.getByRole("menuitem", { name: "Runs", exact: true }).click();

  // The accessible name is what a screen reader announces on the way in.
  const modal = page.locator('.modal[role="dialog"][aria-label="Runs"]');
  await expect(modal).toBeVisible();
  await expect(modal.getByRole("heading", { name: /nightly-load .* Runs/ })).toBeVisible();
  await expect(modal.getByText("No runs yet")).toBeVisible();
  await expect(modal.getByText(/execution/i)).toHaveCount(0);

  // And the tab that lists none of them says so in the same word.
  await modal.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Failed/ }).click();
  await expect(modal.getByText("No failed runs.")).toBeVisible();
});
