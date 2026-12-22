import { test, expect, type Page } from "@playwright/test";

// Run on the canvas asks about every workflow parameter, prefilled with its default, and
// sends what the form holds. A workflow with no parameters starts without a form.

async function openBlank(page: Page) {
  page.on("dialog", (d) => {
    if (d.type() !== "prompt") void d.accept();
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

// A manual trigger and a container step, so the workflow is valid and Run gets
// past the validity gate to the attach dialog.
async function addRunContainer(page: Page) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Manually").click();
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);

  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

async function mockOnlineConnector(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        ...["a:prod-cluster", "b:dr-cluster"].map((s) => ({
          id: `conn-${s.split(":")[0]}`,
          name: s.split(":")[1],
          status: "online",
          servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
        })),
      ],
    });
  });
}

// The app's own autosaved IR, so the graph served back is one it thinks is valid.
async function autosavedIR(page: Page) {
  const draft = await page.evaluate(async () => {
    for (let i = 0; i < 50; i++) {
      const raw = localStorage.getItem("dagweave:draft:v1");
      if (raw) return raw;
      await new Promise((r) => setTimeout(r, 100));
    }
    return null;
  });
  expect(draft).not.toBeNull();
  return JSON.parse(draft as string) as Record<string, unknown>;
}

type RunBody = { connectorId?: string; params?: Record<string, string>; test?: boolean };

// Opens a saved workflow built from the app's own autosaved graph plus the params given, and
// records the body of the run request it sends.
async function openWorkflow(page: Page, params?: unknown[]) {
  await mockOnlineConnector(page);
  await openBlank(page);
  await addRunContainer(page);
  const ir = { ...(await autosavedIR(page)), workflowId: "wf-par", name: "has-params", params };
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) =>
      route.request().method() === "GET"
        ? route.fulfill({ json: [{ id: "wf-par", name: "has-params" }] })
        : route.fulfill({ json: { id: "wf-par" } }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-par",
    (route) => route.fulfill({ json: ir }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-par/clusters",
    (route) =>
      route.fulfill({
        json: {
          clusters: ["a:prod-cluster:1", "b:dr-cluster:2"].map((s) => {
            const [id, connectorName, rank] = s.split(":");
            return {
              connectorId: `conn-${id}`, connectorName, argoInstanceId: "default", namespace: "argo",
              available: true, rank: Number(rank), unschedulable: 0, podWaitSeconds: null, podWaitSamples: 0,
            };
          }),
        },
      }),
  );
  const sent: { runs: number; body: RunBody } = { runs: 0, body: {} };
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-par/run",
    (route) => {
      sent.runs++;
      sent.body = route.request().postDataJSON();
      return route.fulfill({ json: { runId: "run-par" } });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/runs/run-par/events",
    (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: `event: run\ndata: ${JSON.stringify({ id: "run-par", phase: "SUCCEEDED", progress: "1/1", nodes: [] })}\n\n`,
      }),
  );
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: "has-params" }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue("has-params");
  return sent;
}

test("Run lists every parameter at its default and sends the edited value", async ({ page }) => {
  const sent = await openWorkflow(page, [
    { name: "region", value: "us-east-1", description: "Where the job runs" },
    { name: "mode", value: "fast", enum: ["fast", "slow"] },
  ]);
  await page.getByRole("button", { name: "Run", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Run parameters" });
  await expect(dialog).toBeVisible();
  expect(sent.runs).toBe(0);
  const region = dialog.locator("label.launch-field").filter({ hasText: "region" }).locator("input");
  await expect(region).toHaveValue("us-east-1");
  await expect(dialog).toContainText("Where the job runs");
  await expect(dialog.locator("label.launch-field").filter({ hasText: "mode" }).locator("select")).toHaveValue("fast");
  await region.fill("eu-west-1");
  await dialog.getByRole("button", { name: "Run", exact: true }).click();
  await expect.poll(() => sent.runs).toBe(1);
  expect(sent.body.params).toEqual({ region: "eu-west-1", mode: "fast" });
  expect(sent.body.test).toBeFalsy();
});

test("a workflow with no parameters runs without the form", async ({ page }) => {
  const sent = await openWorkflow(page);
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect.poll(() => sent.runs).toBe(1);
  await expect(page.getByRole("dialog", { name: "Run parameters" })).toHaveCount(0);
  expect(sent.body.params).toBeUndefined();
});

test("the cluster shows beside Run, and the form changes it", async ({ page }) => {
  const sent = await openWorkflow(page, [{ name: "region", value: "us-east-1" }]);
  const where = page.locator(".tb-where");
  await expect(where).toHaveText("prod-cluster");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Run parameters" });
  await expect(dialog).toContainText("Runs on prod-cluster");
  await dialog.getByRole("button", { name: "Change" }).click();
  const picker = page.getByRole("dialog", { name: "Where this runs" });
  await picker.getByRole("button", { name: "Move prod-cluster · default · argo down" }).click();
  await picker.getByRole("button", { name: "Use for my next run" }).click();
  await expect(dialog).toContainText("Runs on dr-cluster");
  await expect(where).toHaveText("dr-cluster");
  await dialog.getByRole("button", { name: "Run", exact: true }).click();
  await expect.poll(() => sent.runs).toBe(1);
  expect(sent.body.connectorId).toBe("conn-b");
  expect(sent.body.params).toEqual({ region: "us-east-1" });
});
