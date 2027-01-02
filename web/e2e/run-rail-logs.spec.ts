import { test, expect, type Locator, type Page } from "@playwright/test";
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
  await expect(row.locator(".params-name")).toBeFocused();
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


// Reads every rail button in one go: how many rows they are on, and which are clipped, spill out
// of the rail or are drawn over another one.
async function railButtons(rail: Locator) {
  return rail.evaluate((el) => {
    const box = el.getBoundingClientRect();
    const buttons = Array.from(el.querySelectorAll("button"), (b) => ({
      name: b.textContent?.trim() ?? "",
      scroll: b.scrollWidth,
      r: b.getBoundingClientRect(),
    }));
    const problems: string[] = [];
    buttons.forEach(({ name, scroll, r }, i) => {
      if (scroll > Math.ceil(r.width)) problems.push(`${name} is clipped`);
      if (r.left < box.left - 0.5 || r.right > box.right + 0.5 || r.top < box.top - 0.5 || r.bottom > box.bottom + 0.5) {
        problems.push(`${name} spills out of the rail`);
      }
      for (const o of buttons.slice(0, i)) {
        const x = Math.min(r.right, o.r.right) - Math.max(r.left, o.r.left);
        const y = Math.min(r.bottom, o.r.bottom) - Math.max(r.top, o.r.top);
        if (x > 0.5 && y > 0.5) problems.push(`${name} overlaps ${o.name}`);
      }
    });
    const rows = new Set(buttons.map(({ r }) => Math.round(r.top + r.height / 2))).size;
    return { rows, problems };
  });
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

// With Edit sample, Stop run and Logs all showing, each button has to keep its own room, on one
// row or two: Logs is the only way from the canvas to a run's step logs, and a button drawn under
// its neighbour cannot be read or hit.
test("the live rail keeps Logs clear of the other rail buttons and opens the step logs", async ({ page }) => {
  const { rail } = await startRailRun(page);

  const logsButton = rail.getByRole("button", { name: "Logs" });
  await expect(logsButton).toBeVisible();
  expect((await railButtons(rail)).problems).toEqual([]);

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

test("the rail's buttons stay clear of each other when they wrap onto a second row", async ({ page }) => {
  const { rail } = await startRailRun(page);
  await expect(rail.getByRole("button", { name: "Stop run" })).toBeVisible();

  // Wider than the rail's own 600px limit: here the buttons split over two rows whichever progress
  // label is showing, while at 600px one of the labels moves all of them to the second row.
  await rail.evaluate((el) => (el.style.maxWidth = "680px"));
  expect(await railButtons(rail)).toEqual({ rows: 2, problems: [] });

  // Each problem, forced in turn, is reported. Which buttons share a row depends on the progress
  // label, but Logs and the close button after it always do.
  await rail.getByRole("button", { name: "Close run view" }).evaluate((el) => (el.style.marginLeft = "-40px"));
  expect((await railButtons(rail)).problems).toContain("✕ overlaps Logs");
  await rail.getByRole("button", { name: "Logs" }).evaluate((el) => (el.style.transform = "translateX(-2000px)"));
  expect((await railButtons(rail)).problems).toContain("Logs spills out of the rail");
  const stop = rail.getByRole("button", { name: "Stop run" });
  await stop.evaluate((el) => (el.style.width = "20px"));
  expect((await railButtons(rail)).problems).toContain("Stop run is clipped");
});
