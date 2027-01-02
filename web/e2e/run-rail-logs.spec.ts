import { test, expect, type Page } from "@playwright/test";
import { rangeBody } from "./run-log-mock";
import { openHeaderItem } from "./support/header";

// E2E for the "test with sample data" panel: the panel opens
// ready to run (params pre-filled from their declared defaults, paramless workflows
// runnable as-is), and pasting a sample is an optional override behind a disclosure
// that prefills matching params by name. Each launches a labelled test run that
// reuses the live canvas overlay. The run dispatch and events are mocked so the
// browser test never needs a real cluster.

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

async function waitSaved(page: Page) {
  await expect(page.locator(".tb-save")).toContainText("Saved");
}

async function gearMenu(page: Page, label: string) {
  await openHeaderItem(page, label);
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

async function startTrigger(page: Page, label: string) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, label).click();
}

async function addStep(page: Page, label: string) {
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, label).click();
}

// Add a manual trigger + a container step so the workflow is runnable and saves.
async function addRunContainer(page: Page) {
  if ((await page.locator(".wf-trigger-node").count()) === 0) {
    await startTrigger(page, "Manually");
    await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  }
  await addStep(page, "Container");
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

// Declare one workflow-level parameter via the Inspector's workflow-settings
// Parameters section, so the test panel has an input to pre-fill.
async function addWorkflowParam(page: Page, name: string, value: string) {
  await gearMenu(page, "Workflow settings");
  // Scope to the Parameters section: many sections share the .insp-add-param class,
  // but only this one's button reads "Add parameter".
  const section = page
    .locator(".insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();
  const row = section.locator(".params-row").last();
  await row.locator(".params-name").fill(name);
  await row.locator(".params-value").fill(value);
}

async function mockOnlineConnector(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: [
          {
            id: "conn-d",
            name: "prod-cluster",
            status: "online",
            servedInstances: [
              { argoInstanceId: "default", namespace: "argo", healthy: true },
            ],
          },
        ],
      });
    } else {
      await route.fallback();
    }
  });
}

function sseBody(frames: Record<string, unknown>[]): string {
  return frames.map((f) => `event: run\ndata: ${JSON.stringify(f)}\n\n`).join("");
}


// Starts a test run from the canvas; changing the returned run changes what the server says next.
async function startRailRun(page: Page) {
  const runId = "run-rail-logs";
  await mockOnlineConnector(page);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`rail-logs-${Date.now()}`);
  await waitSaved(page);

  const startedAt = new Date(Date.now() - 20_000).toISOString();
  const run = {
    id: runId,
    workflowId: "w",
    workflowName: "w",
    connectorId: "conn-d",
    phase: "RUNNING",
    source: "test",
    startedAt,
    nodes: [{ id: "pod-1", name: "build", phase: "RUNNING", startedAt }],
  };
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: run }));
  await page.route(`**/api/runs/${runId}/nodes/pod-1/log-range**`, (route) =>
    route.fulfill({ json: rangeBody("pod-1", "hello from build", {}) }),
  );
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: sseBody([{ id: runId, phase: "RUNNING", progress: "0/1", nodes: [{ id: "pod-1", name: "build", phase: "RUNNING" }] }]),
    }),
  );

  await page.locator(".tb-test").click();
  await page.locator(".test-run-panel").getByRole("button", { name: "Run test" }).click();
  const rail = page.locator(".canvas-run-rail");
  await expect(rail).toBeVisible();
  return { rail, run };
}

// The rail's buttons sit on one row. With Edit sample, Stop run and Logs all showing, each
// has to keep its own room: Logs is the only way from the canvas to a run's step logs, and a
// button drawn under its neighbour cannot be read or hit.
test("the live rail keeps Logs clear of the other rail buttons and opens the step logs", async ({ page }) => {
  const { rail } = await startRailRun(page);

  const logsButton = rail.getByRole("button", { name: "Logs" });
  await expect(logsButton).toBeVisible();
  const boxes = await rail.getByRole("button").evaluateAll((els) =>
    els.map((el) => {
      const r = el.getBoundingClientRect();
      return { name: el.textContent?.trim() ?? "", left: r.left, right: r.right, width: r.width, scroll: (el as HTMLElement).scrollWidth };
    }),
  );
  // Each button is wide enough for its own label, and no button starts before the one before it ends.
  for (const b of boxes) expect(b.scroll, `${b.name} is clipped`).toBeLessThanOrEqual(Math.ceil(b.width));
  for (let i = 1; i < boxes.length; i++) {
    expect(boxes[i].left, `${boxes[i].name} overlaps ${boxes[i - 1].name}`).toBeGreaterThanOrEqual(boxes[i - 1].right - 0.5);
  }
  const railBox = (await rail.boundingBox())!;
  const last = boxes[boxes.length - 1];
  expect(last.right, "the rail's buttons spill out of it").toBeLessThanOrEqual(railBox.x + railBox.width + 0.5);

  await logsButton.click();
  const modal = page.locator(".rp");
  await modal.locator(".rp-step").filter({ hasText: "build" }).click();
  await expect(modal.locator(".rp-line").first()).toContainText("hello from build");
});

test("the rail's Stop dialog closes when somebody else rejects the run", async ({ page }) => {
  const { rail, run } = await startRailRun(page);
  await rail.getByRole("button", { name: "Stop run" }).click();
  await expect(page.getByRole("alertdialog")).toBeVisible();
  Object.assign(run, { rejection: { by: "marco@example.com", at: new Date().toISOString(), steps: "build" } });
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(rail.getByRole("button", { name: "Stop run" })).toHaveCount(0);
});
