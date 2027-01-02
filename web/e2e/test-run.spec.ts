import { test, expect, type Page } from "@playwright/test";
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

test("the test panel pre-fills declared params from a pasted sample and launches a labelled test run", async ({
  page,
}) => {
  const runId = "run-test-sample";
  await mockOnlineConnector(page);
  await openBlank(page);

  await addRunContainer(page);
  await addWorkflowParam(page, "region", "us-east");
  await page.locator(".name-input").fill(`testpanel-${Date.now()}`);
  await waitSaved(page);

  // Capture the dispatch so we can assert the panel sent source=test + the sample
  // param, and stub the run + its event stream (terminal, so the rail settles).
  let runBody: { test?: boolean; params?: Record<string, string> } = {};
  await page.route("**/api/workflows/*/run", (route) => {
    runBody = route.request().postDataJSON();
    return route.fulfill({ json: { runId } });
  });
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: sseBody([{ id: runId, phase: "SUCCEEDED", progress: "1/1", nodes: [] }]),
    }),
  );

  // Open the Test panel: it is runnable immediately, with the param pre-filled from
  // its declared default (no pasting required).
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toBeVisible();
  await expect(panel.locator(".trp-row-value")).toHaveValue("us-east");
  await expect(panel.locator(".trp-row-src")).toContainText("default");
  await expect(panel.getByRole("button", { name: "Run test" })).toBeEnabled();
  // A test goes where Run goes, and says so before it fires.
  await expect(panel.locator(".trp-target")).toContainText("Runs on prod-cluster (namespace argo)");

  // Reveal the optional sample paste and override the param by name-match.
  await panel.getByRole("button", { name: "Advanced: use a sample record" }).click();
  await panel.locator(".trp-sample").fill('{"region":"eu-west","email":"a@b.com"}');
  await expect(panel.locator(".trp-json-status")).toContainText("Valid JSON");

  // The region row pre-fills from the sample; the unmatched key is flagged.
  await expect(panel.locator(".trp-row-value")).toHaveValue("eu-west");
  await expect(panel.locator(".trp-row-src")).toContainText("from sample");
  await expect(panel.locator(".trp-unused")).toContainText("email");

  await panel.getByRole("button", { name: "Run test" }).click();

  // The live rail opens labelled TEST, and the dispatch carried the sample param.
  const rail = page.locator(".canvas-run-rail");
  await expect(rail).toBeVisible();
  await expect(rail.locator(".crr-test-badge")).toContainText("TEST");
  expect(runBody.test).toBe(true);
  expect(runBody.params?.region).toBe("eu-west");
});

test("a source that will not read shows why, and never claims to be empty", async ({
  page,
}) => {
  await mockOnlineConnector(page);
  await page.route("**/api/sources", (route) =>
    route.fulfill({
      json: [{ id: "src-1", connectorId: "conn-d", name: "orders", type: "postgres" }],
    }),
  );
  // The connector flattens every source read failure into one message, so this text is the reader's only signal.
  const reason = "source orders: preview_columns omits id_column";
  await page.route("**/api/sources/*/items*", (route) =>
    route.fulfill({ status: 500, json: { error: reason } }),
  );
  await openBlank(page);

  await addRunContainer(page);
  // A paramless workflow renders the empty state instead of the sample disclosure, so the picker is unreachable without one.
  await addWorkflowParam(page, "region", "us-east");
  await page.locator(".name-input").fill(`testpanel-${Date.now()}`);
  await waitSaved(page);

  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toBeVisible();
  await panel.getByRole("button", { name: "Advanced: use a sample record" }).click();
  await panel.getByRole("tab", { name: "From a connected source" }).click();

  await expect(panel.locator(".trp-source-error")).toContainText(reason);
  await expect(panel.getByText("No items found in this source.")).toHaveCount(0);
});

// The sibling of the test above, one call earlier.
async function openSourceTab(page: Page) {
  await addRunContainer(page);
  await addWorkflowParam(page, "region", "us-east");
  await page.locator(".name-input").fill(`sourcelist-${Date.now()}`);
  await waitSaved(page);
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toBeVisible();
  await panel.getByRole("button", { name: "Advanced: use a sample record" }).click();
  await panel.getByRole("tab", { name: "From a connected source" }).click();
  return panel;
}

const NO_SOURCES = "No data sources on a connected cluster yet.";

test("a source list that will not load never reads as an account with none", async ({
  page,
}) => {
  await mockOnlineConnector(page);
  await page.route("**/api/sources", (route) =>
    route.fulfill({ status: 500, json: { error: "boom" } }),
  );
  await openBlank(page);
  const panel = await openSourceTab(page);

  await expect(panel.getByTestId("source-unread")).toContainText(
    "not an account with none registered",
  );
  await expect(panel.getByText(NO_SOURCES)).toHaveCount(0);
});

// The direction a widened catch breaks: a real empty has to keep saying so.
test("an account with no sources still hears that it has none", async ({ page }) => {
  await mockOnlineConnector(page);
  await page.route("**/api/sources", (route) => route.fulfill({ json: [] }));
  await openBlank(page);
  const panel = await openSourceTab(page);

  await expect(panel.getByText(NO_SOURCES)).toBeVisible();
  await expect(panel.getByTestId("source-unread")).toHaveCount(0);

  // And the empty state is a way to add one, not a sentence about it.
  await panel.getByRole("button", { name: "Add a data source" }).click();
  const sources = page.getByRole("region", { name: "Clusters" }).getByRole("region", { name: "Data sources" });
  await expect(sources.getByLabel("Name")).toBeVisible();
  await expect(sources.getByLabel("Cluster")).toHaveValue("conn-d");
});

test("a rejected test-run dispatch surfaces the server's reason inline", async ({
  page,
}) => {
  await mockOnlineConnector(page);
  await openBlank(page);

  await addRunContainer(page);
  await page.locator(".name-input").fill(`testfail-${Date.now()}`);
  await waitSaved(page);

  // The run dispatch is rejected (a run-validation 400). The panel must not sit
  // silent: it awaits the dispatch and renders why the run didn't start.
  await page.route("**/api/workflows/*/run", (route) =>
    route.fulfill({
      status: 400,
      json: { error: "step needs a source connected before it can run" },
    }),
  );

  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toBeVisible();

  await panel.getByRole("button", { name: "Run test" }).click();

  // The inline error appears with the server's message; no run rail opens.
  const err = panel.locator(".trp-run-error");
  await expect(err).toBeVisible();
  await expect(err).toContainText("step needs a source connected");
  await expect(page.locator(".canvas-run-rail")).toHaveCount(0);

  // The panel stayed open (the run never started) so the user can fix and retry.
  await expect(panel).toBeVisible();
});

test("a paramless workflow is one-click testable with nothing to paste", async ({
  page,
}) => {
  const runId = "run-test-noparams";
  await mockOnlineConnector(page);
  await openBlank(page);

  await addRunContainer(page);
  await page.locator(".name-input").fill(`noparams-${Date.now()}`);
  await waitSaved(page);

  // Capture the dispatch and stub the run + its terminal event stream.
  let runBody: { test?: boolean; params?: Record<string, string> } = {};
  await page.route("**/api/workflows/*/run", (route) => {
    runBody = route.request().postDataJSON();
    return route.fulfill({ json: { runId } });
  });
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: sseBody([{ id: runId, phase: "SUCCEEDED", progress: "1/1", nodes: [] }]),
    }),
  );

  // The panel opens with guidance but is runnable as-is: click Run test directly.
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toBeVisible();
  await expect(panel.locator(".trp-empty")).toContainText("has no parameters");
  const runBtn = panel.getByRole("button", { name: "Run test" });
  await expect(runBtn).toBeEnabled();
  await runBtn.click();

  // The live rail opens labelled TEST; the dispatch was a test run with no params.
  const rail = page.locator(".canvas-run-rail");
  await expect(rail).toBeVisible();
  await expect(rail.locator(".crr-test-badge")).toContainText("TEST");
  expect(runBody.test).toBe(true);
  expect(runBody.params ?? {}).toEqual({});
});

test("a run refused on a workflow that is gone says it is no longer open to you", async ({ page }) => {
  await mockOnlineConnector(page);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`gone-${Date.now()}`);
  await waitSaved(page);

  let gone = false;
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ status: 404, json: { error: "not found" } }));
  await page.route(/\/api\/workflows\/[^/?]+$/, (route) =>
    gone && route.request().method() === "GET"
      ? route.fulfill({ status: 404, json: { error: "not found" } })
      : route.fallback(),
  );
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  const runTest = panel.getByRole("button", { name: "Run test" });
  const err = panel.locator(".trp-run-error");

  // Something else was not found, a cluster say, while the workflow still reads.
  await runTest.click();
  await expect(err).toContainText("isn't available");

  gone = true;
  await runTest.click();
  await expect(err).toContainText("This workflow is no longer open to you.");
});

test("with no cluster the test panel points at none, and each value says where it came from", async ({ page }) => {
  await openBlank(page);
  await addRunContainer(page);
  await addWorkflowParam(page, "region", "us-east");
  await page.locator(".name-input").fill(`testpanel-${Date.now()}`);
  await waitSaved(page);
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel).toContainText("A test run is a real run on your cluster, so it can change real data.");
  await expect(panel).not.toContainText("the cluster below");

  const value = panel.getByRole("textbox", { name: "region" });
  await expect(value).toHaveAccessibleDescription("default");
  await value.fill("");
  await expect(value).toHaveAccessibleDescription("empty");
  await value.fill("eu-west");
  await expect(value).toHaveAccessibleDescription("typed");
});
