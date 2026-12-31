import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// Runs, one run and Triggers each own a path, so a refresh keeps the page up and
// Back closes it.

const RUN_ID = "url-run-1";

const path = (page: Page) => new URL(page.url()).pathname;

async function stubRuns(page: Page) {
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) =>
      route.fulfill({
        json: [
          {
            id: RUN_ID,
            workflowId: "etl",
            workflowName: "nightly-etl",
            connectorId: "c",
            phase: "FAILED",
            source: "cron",
            startedAt: new Date(Date.now() - 60000).toISOString(),
            finishedAt: new Date(Date.now() - 56000).toISOString(),
          },
        ],
      }),
  );
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "", connectorId: "", phase: "FAILED", message: "boom", nodes: [] },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
}

test("Runs keeps its page through a refresh, and Back returns to the editor", async ({ page }) => {
  await stubRuns(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();

  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  expect(path(page)).toBe("/runs");

  await page.reload();
  await expect(page.locator(".exec-fullscreen").getByRole("heading", { name: "Runs", exact: true })).toBeVisible();
  expect(path(page)).toBe("/runs");

  await page.goBack();
  await expect(page.locator(".exec-fullscreen")).toHaveCount(0);
  await expect(page.locator(".name-input")).toBeVisible();
  expect(path(page)).toBe("/");

  await page.goForward();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
});

test("a run has its own path, and Back or Close lands on the page under it", async ({ page }) => {
  await stubRuns(page);
  const modal = page.locator(".rp");
  const runs = page.locator(".exec-fullscreen");

  // A failure email's link: nothing in the app came before it, so Close stays in the app.
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  await expect(modal.getByRole("heading", { name: /^Run / })).toBeAttached();
  await modal.getByRole("link", { name: "Runs", exact: true }).click();
  await expect(modal).toHaveCount(0);
  expect(path(page)).toBe("/");

  await page.goto("/runs");
  await runs.locator(".exec-row").first().click();
  await expect(modal.getByRole("heading", { name: /^Run / })).toBeAttached();
  expect(path(page)).toBe(`/runs/${RUN_ID}`);

  await page.reload();
  await expect(modal.getByRole("heading", { name: /^Run / })).toBeAttached();
  await modal.getByRole("link", { name: "Runs", exact: true }).click();
  await expect(modal).toHaveCount(0);
  await expect(runs).toBeVisible();
  expect(path(page)).toBe("/runs");

  await runs.locator(".exec-row").first().click();
  await expect(modal.getByRole("heading", { name: /^Run / })).toBeAttached();
  await page.goBack();
  await expect(modal).toHaveCount(0);
  await expect(runs).toBeVisible();
  expect(path(page)).toBe("/runs");
});

test("Triggers keeps its page through a refresh, and Back closes it", async ({ page }) => {
  await stubRuns(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Triggers");
  const heading = page.getByRole("heading", { level: 1, name: "Triggers" });
  await expect(heading).toBeVisible();
  expect(path(page)).toBe("/triggers");

  await page.reload();
  await expect(heading).toBeVisible();

  await page.goBack();
  await expect(heading).toHaveCount(0);
  expect(path(page)).toBe("/");
});

// A run said nothing about which workflow it was, where it ran or with what, and
// a link that lands on a run had no way on to its workflow. /workflows/<id> is
// that way: it opens the workflow in the editor and hands the editor its path back.
test("a run names its workflow, cluster, trigger and parameters, and opens the workflow", async ({ page }) => {
  await stubRuns(page);
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf-urls",
        workflowName: "nightly-etl",
        connectorId: "c",
        connectorName: "prod-east",
        argoNamespace: "jobs",
        argoName: "nightly-etl-x7k2p",
        triggerId: "trig-1234567890",
        trigger: { id: "trig-1234567890", workflowId: "wf-urls", connectorId: "c", namespace: "jobs", type: "cron", enabled: true, cronSpec: "0 3 * * *" },
        source: "cron",
        params: { region: "eu-west-1" },
        phase: "FAILED",
        message: "boom",
        nodes: [],
      },
    }),
  );
  await page.route("**/api/workflows/wf-urls", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: { workflowId: "wf-urls", name: "nightly-etl", nodes: [], edges: [] } })
      : route.fallback(),
  );
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  await expect(page.locator(".run-started-by")).toHaveText("Started by schedule trig-123 (0 3 * * *)");
  await page.goto(`/runs/${RUN_ID}?tab=parameters`);
  const details = page.getByTestId("run-details");
  await expect(details).toContainText("nightly-etl");
  await expect(details).toContainText("prod-east · namespace jobs · Argo workflow nightly-etl-x7k2p");
  await expect(details).toContainText("region = eu-west-1");

  await details.getByRole("button", { name: "Open workflow" }).click();
  await expect(page.locator(".rp")).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue("nightly-etl");
  expect(path(page)).toBe("/workflows/wf-urls");
});

// The connector-offline email and every "go and check the cluster" hint link here.
test("/settings/clusters opens Clusters, not Team settings, and with nothing open Back goes to Workflows", async ({ page }) => {
  await stubRuns(page);
  await page.goto("/settings/clusters");
  const pane = page.getByRole("region", { name: "Clusters" });
  await expect(pane.getByRole("heading", { name: "Clusters", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Back to Workflows" }).click();
  await expect(pane).toHaveCount(0);
  expect(path(page)).toBe("/workflows");

  await openHeaderItem(page, "Clusters");
  expect(path(page)).toBe("/settings/clusters");
});

async function makeWorkflow(page: Page, name: string) {
  const res = await page.request.post("/api/workflows", {
    data: { name, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

test("an opened workflow keeps its own address, from the list, by address and by reload", async ({ page }) => {
  await stubRuns(page);
  const name = `address-${Date.now()}`;
  const id = await makeWorkflow(page, name);
  const field = page.locator(".name-input");
  await page.goto("/workflows");
  await page.getByText(name, { exact: true }).click();
  await expect(field).toHaveValue(name);
  await expect.poll(() => path(page)).toBe(`/workflows/${id}`);

  await page.goBack();
  await expect.poll(() => path(page)).toBe("/workflows");
  await page.goForward();
  await expect.poll(() => path(page)).toBe(`/workflows/${id}`);

  await page.reload();
  await expect(field).toHaveValue(name);
  await expect.poll(() => path(page)).toBe(`/workflows/${id}`);

  await openHeaderItem(page, "Triggers");
  await expect.poll(() => path(page)).toBe("/triggers");
  await page.goBack();
  await expect(field).toHaveValue(name);
  await expect.poll(() => path(page)).toBe(`/workflows/${id}`);
});

test("an id that does not open does not stay in the address bar", async ({ page }) => {
  await stubRuns(page);
  await page.goto("/workflows/no-such-workflow");
  await expect.poll(() => path(page)).toBe("/");
});
