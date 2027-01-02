// Cluster setup, logs, the step palette, the live panel and two layouts, as a signed-in owner sees them.
import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import { mockRunLogs } from "../e2e/run-log-mock";
import { isArgoNoise } from "../src/logReader";
import { freshEmail, openEditor, signIn, signUp, toEditor } from "./authed";

async function signedIn(context: BrowserContext): Promise<void> {
  const email = freshEmail("installfixes");
  await signUp(context.request, email);
  await signIn(context.request, email);
}

async function onboarded(page: Page): Promise<void> {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
}

async function mockOnlineConnector(page: Page): Promise<void> {
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({
          json: [
            {
              id: "conn-d",
              name: "prod-cluster",
              status: "online",
              servedInstances: [{ instanceId: "", namespace: "argo" }],
              lastSeenAt: new Date().toISOString(),
            },
          ],
        })
      : route.continue(),
  );
}

const pickItem = (page: Page, label: string) =>
  page.locator(".node-picker-name").filter({ hasText: new RegExp(`^${label}$`) });

async function addManualTrigger(page: Page): Promise<void> {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await pickItem(page, "Manually").click();
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
}

async function openPicker(page: Page): Promise<void> {
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
}

async function addContainer(page: Page): Promise<void> {
  await openPicker(page);
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

test("a pointer resting on the step list does not take the highlight when the list filters", async ({ context, page }) => {
  await signedIn(context);
  await openEditor(page);
  await addManualTrigger(page);
  await openPicker(page);

  const rows = page.locator(".node-picker-item");
  const third = (await rows.nth(2).boundingBox())!;
  await page.mouse.move(third.x + 10, third.y + third.height / 2);
  await expect(rows.nth(2)).toHaveClass(/active/);

  // The pointer stays put while rows slide under it.
  await page.locator(".node-picker-search").pressSequentially("s");
  await expect(rows.nth(0)).toHaveClass(/active/);
  await page.locator(".node-picker-search").pressSequentially("cript");
  await expect(rows.nth(0).locator(".node-picker-name")).toHaveText("Script");
  await expect(rows.nth(0)).toHaveClass(/active/);
});

test("Blank workflow from the list opens an empty canvas and keeps the old draft", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await page.goto("/");
  await toEditor(page);
  await addManualTrigger(page);
  await addContainer(page);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  await page.goto("/workflows");
  await openHeaderItem(page, "New");
  await expect(page.locator(".name-input")).toHaveValue("Untitled workflow");
  await expect(page.locator(".react-flow__node")).toHaveCount(0);
  await expect(page.getByRole("dialog").or(page.getByRole("alertdialog"))).toHaveCount(0);

  await openHeaderItem(page, "Workflows");
  await expect(page.getByText("Untitled workflow").first()).toBeVisible();
});

test("Blank workflow from inside the editor still offers a name for the draft on screen", async ({ context, page }) => {
  await signedIn(context);
  await openEditor(page);
  await addManualTrigger(page);
  await addContainer(page);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  await openHeaderItem(page, "New");
  await expect(page.getByRole("dialog")).toContainText("Name this workflow");
});

test("the live panel counts steps still to come, suspends and skipped ones, and never runs past its total", async ({ context, page }) => {
  await signedIn(context);
  await mockOnlineConnector(page);
  await openEditor(page);
  await addManualTrigger(page);
  await addContainer(page);
  await addContainer(page);
  await openPicker(page);
  await pickItem(page, "Suspend").click();
  // A Suspend has nothing required, so it lands without a dialog.
  await expect(page.locator(".react-flow__node")).toHaveCount(4);
  await page.locator(".name-input").fill(`live-${Date.now()}`);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  const [a, b, gate] = await page
    .locator(".react-flow__node")
    .evaluateAll((els) => els.map((e) => e.getAttribute("data-id")!).filter((_, i) => i > 0));
  const pod = (id: string, phase: string) => ({ id, name: id, phase, type: "Pod" });
  const cases = [
    { name: "first step running", phase: "RUNNING", progress: "0/1", nodes: [pod(a, "RUNNING")], want: "0/3 steps" },
    { name: "second step running", phase: "RUNNING", progress: "1/2", nodes: [pod(a, "SUCCEEDED"), pod(b, "RUNNING")], want: "1/3 steps" },
    {
      name: "suspended, which Argo counts once it starts",
      phase: "RUNNING",
      progress: "2/3",
      nodes: [pod(a, "SUCCEEDED"), pod(b, "SUCCEEDED"), { id: gate, name: gate, phase: "RUNNING", type: "Suspend" }],
      want: "2/3 steps",
    },
    {
      name: "a step whose when was false",
      phase: "RUNNING",
      progress: "1/1",
      nodes: [pod(a, "SUCCEEDED"), { id: b, name: b, phase: "", type: "Skipped", message: "when 'false' evaluated false" }],
      want: "2/3 steps",
    },
    {
      name: "a loop adds its items",
      phase: "RUNNING",
      progress: "1/3",
      nodes: [
        { id: a, name: a, phase: "RUNNING", type: "TaskGroup", children: ["i0", "i1", "i2"] },
        ...["i0", "i1", "i2"].map((id) => pod(id, "RUNNING")),
      ],
      want: "1/5 steps",
    },
    {
      name: "a group with no child yet still counts",
      phase: "RUNNING",
      progress: "0/0",
      nodes: [{ id: a, name: a, phase: "RUNNING", type: "Retry", children: [] }],
      want: "0/3 steps",
    },
    {
      name: "a retried step counts once",
      phase: "RUNNING",
      progress: "0/2",
      nodes: [
        { id: a, name: a, phase: "RUNNING", type: "Retry", children: [`${a}(0)`, `${a}(1)`] },
        pod(`${a}(0)`, "FAILED"),
        pod(`${a}(1)`, "RUNNING"),
      ],
      want: "0/3 steps",
    },
    {
      name: "finished with a step left out",
      phase: "FAILED",
      progress: "0/1",
      nodes: [pod(a, "FAILED"), { id: b, name: b, phase: "", type: "Skipped", message: "omitted: depends condition not met" }],
      want: "0/2 steps",
    },
    {
      name: "finished",
      phase: "SUCCEEDED",
      progress: "3/3",
      nodes: [pod(a, "SUCCEEDED"), pod(b, "SUCCEEDED"), { id: gate, name: gate, phase: "SUCCEEDED", type: "Suspend" }],
      want: "3/3 steps",
    },
  ];

  for (const [i, c] of cases.entries()) {
    const runId = `run-live-${i}`;
    await page.unroute("**/api/workflows/*/run");
    await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
    const frame = { id: runId, phase: c.phase, progress: c.progress, nodes: c.nodes };
    await page.route(`**/api/runs/${runId}/events`, (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: `event: run\ndata: ${JSON.stringify(frame)}\n\n`,
      }),
    );
    await page.locator(".tb-test").click();
    await page.locator(".test-run-panel").getByRole("button", { name: "Run test" }).click();
    await expect(page.locator(".canvas-run-rail .crr-metric").first(), c.name).toHaveText(c.want);
    await page.locator(".crr-close").click();
  }
});

test("only Argo's own info and debug lines are taken for noise", () => {
  for (const line of [
    'level=INFO msg="capturing logs" argo=true',
    'time=2027-01-01T10:00:00.000Z level=INFO msg="capturing logs" argo=true',
    "level=debug msg=ok argo=true error=<nil>",
    '{"level":"info","msg":"m","argo":true}',
  ])
    expect(isArgoNoise(line), line).toBe(true);
  for (const line of [
    "hello argo=true",
    'level=INFO msg="the flag argo=true"',
    "level=ERROR msg=x argo=true",
    "level=warn msg=x argo=true",
    "level=info argo=true",
    "job=7 level=info msg=x argo=true",
    "level=info msg=x argo=true then words",
    'level=info msg=x argo="true"',
    '{"msg":"argo=true","level":"info"}',
    '{"level":"error","msg":"m","argo":true}',
    "{broken",
    "",
  ])
    expect(isArgoNoise(line), line).toBe(false);
});

const RUN = "cccccccccccccccccccccccccccccccc";

async function mockRun(page: Page): Promise<void> {
  await page.route(`**/api/runs/${RUN}`, (route) =>
    route.fulfill({
      json: {
        id: RUN,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [
          { id: "pod-1", name: "build", phase: "SUCCEEDED" },
          { id: "pod-2", name: "ship", phase: "SUCCEEDED" },
        ],
      },
    }),
  );
}

test("Argo's messages are folded away behind a counted toggle, and the script's own lines never are", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await mockRun(page);
  await mockRunLogs(page, RUN, () =>
    [
      'level=INFO msg="capturing logs" argo=true',
      "hello argo=true",
      "first of two",
      "  second of two argo=true",
      '{"level":"info","msg":"executor ready","argo":true}',
      '{"event":"mine","argo":"yes"}',
    ].join("\n"),
  );
  await page.goto(`/runs/${RUN}?step=pod-1`);

  const text = page.locator(".rp-text");
  await expect(text).toHaveCount(4);
  await expect(text.nth(0)).toContainText("hello argo=true");
  await expect(page.locator(".rp-log")).not.toContainText("capturing logs");
  await expect(page.locator(".rp-log")).not.toContainText("executor ready");
  const toggle = page.getByRole("button", { name: "Argo lines (2)" });
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(text).toHaveCount(6);
  await toggle.click();

  await page.locator(".rp-search").fill("capturing");
  await expect(page.locator(".rp-log")).toContainText("capturing logs");
  await expect(toggle).toBeDisabled();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
});

test("a link to a line shows the log whole", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await mockRun(page);
  await mockRunLogs(page, RUN, () => 'level=INFO msg="capturing logs" argo=true\nmine');
  await page.goto(`/runs/${RUN}?step=pod-1#L2`);

  await expect(page.locator(".rp-text")).toHaveCount(2);
  await expect(page.getByRole("button", { name: "Argo lines (1)" })).toBeDisabled();
});

test("a log that is all Argo messages says how to read them", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await mockRun(page);
  await mockRunLogs(page, RUN, () => "level=info msg=x argo=true");
  await page.goto(`/runs/${RUN}?step=pod-1`);

  await expect(page.locator(".rp-log")).toContainText("Only Argo's own lines here.");
});

test("a cluster that sends no logs says so for all steps and names the three values", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await mockRun(page);
  const message =
    "This cluster doesn't send step logs to your Dagweave server, so there are none to show here. " +
    "To see them here, set logForwarder.enabled=true, logs.sink.type=loki and logs.sink.loki.dagweaveHosted=true in the connector's Helm values.";
  await page.route(`**/api/runs/${RUN}/nodes/*/log*`, (route) =>
    route.fulfill({ json: { kind: "collecting", nodeId: "pod-1", message, notHosted: true } }),
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/runs/${RUN}`);

  const log = page.locator(".rp-log");
  for (const value of ["logForwarder.enabled=true", "logs.sink.type=loki", "logs.sink.loki.dagweaveHosted=true"])
    await expect(log).toContainText(value);
  await expect(log).not.toContainText("No step has printed anything");
  const empty = log.locator(".rp-empty").first();
  expect(await empty.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test("an online cluster with no Argo is told why, and only an old chart gets an upgrade command", async ({ context, page }) => {
  await signedIn(context);
  const row = (name: string, unservedReason: string) => ({
    id: name,
    name,
    status: "online",
    servedInstances: [],
    lastSeenAt: new Date().toISOString(),
    unservedReason,
    upgradeCommand: `helm upgrade ${name}`,
  });
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: [row("old", "old-chart"), row("own", "bundled"), row("off", "bundled-off"), row("bare", "no-argo")],
    }),
  );
  await openEditor(page);
  await openHeaderItem(page, "Clusters");

  const hints = page.locator(".connector-hint-unserved");
  await expect(hints).toHaveCount(4);
  await expect(hints.nth(0)).toContainText("older chart");
  await expect(hints.nth(1)).toContainText("connector.* values");
  await expect(hints.nth(2)).toContainText("installConnector: false");
  await expect(hints.nth(3)).toContainText("ArgoConnection still exists");
  await expect(hints.locator(".connector-helm")).toHaveText(["helm upgrade old"]);
});

test("Started by takes a share of a wide runs list", async ({ context, page }) => {
  await signedIn(context);
  await onboarded(page);
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) =>
      route.fulfill({
        json: [
          {
            id: "d".repeat(32),
            workflowId: "etl",
            workflowName: "nightly-etl",
            connectorId: "c",
            phase: "SUCCEEDED",
            source: "api",
            actorEmail: "a.rather.long.name@example.com",
            startedAt: new Date(Date.now() - 60000).toISOString(),
            finishedAt: new Date(Date.now() - 56000).toISOString(),
          },
        ],
      }),
  );
  await page.setViewportSize({ width: 1920, height: 1080 });
  await page.goto("/runs");

  const by = page.getByRole("columnheader", { name: "Started by" });
  await expect(by).toBeVisible();
  expect((await by.boundingBox())!.width).toBeGreaterThanOrEqual(144);
});

test("token scopes sit in even columns, each description under its own box", async ({ context, page }) => {
  await signedIn(context);
  await openEditor(page);
  await openHeaderItem(page, "API tokens");
  const grid = page.locator(".token-scopes").first();
  await expect(grid).toBeVisible();

  const lefts = await grid.locator("label").evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().left)));
  const columns = [...new Set(lefts)].sort((x, y) => x - y);
  const gaps = columns.slice(1).map((x, i) => x - columns[i]);
  expect(columns.length).toBeGreaterThan(1);
  expect(Math.max(...gaps) - Math.min(...gaps)).toBeLessThanOrEqual(1);

  const label = (await grid.locator("label[title='audit:read']").boundingBox())!;
  const hint = (await grid.locator(".token-scope-hint").boundingBox())!;
  expect(hint.y).toBeGreaterThanOrEqual(label.y + label.height - 1);
  const indent = await grid.locator(".token-scope-hint").evaluate((e) => parseFloat(getComputedStyle(e).paddingLeft));
  expect(Math.round(hint.x)).toBe(Math.round(label.x));
  expect(indent).toBeGreaterThan(13);
});
