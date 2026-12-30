import { test, expect, type Page } from "@playwright/test";

// Each card subscribes to its own slice of the live run, and a big graph draws only
// the cards in the viewport. Memoisation that drops a redraw is a bug that reads as
// a speedup, so this pins the four things a card is allowed to change for: a run
// frame moving its own step, its config, its selection, and the edges around it,
// including after the viewport has culled the card and brought it back.

async function openBlank(page: Page) {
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

async function addRunContainer(page: Page, image: string) {
  if ((await page.locator(".wf-trigger-node").count()) === 0) {
    await page
      .locator(".canvas-empty")
      .getByRole("button", { name: "Add a trigger" })
      .click();
    await expect(page.locator(".node-picker")).toBeVisible();
    await pickItem(page, "Manually").click();
    await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  }
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill(image);
  await dialog.getByRole("button", { name: "Add step" }).click();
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

// Two steps, saved and runnable, returning the canvas ids a status frame will name.
async function twoStepWorkflow(page: Page): Promise<string[]> {
  await mockOnlineConnector(page);
  await openBlank(page);
  await addRunContainer(page, "alpine:1");
  await addRunContainer(page, "alpine:2");
  await page.locator(".name-input").fill(`redraw-${Date.now()}`);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  return page.$$eval(".react-flow__node", (els) =>
    els
      .filter((e) => e.querySelector(".wf-node"))
      .map((e) => e.getAttribute("data-id") ?? ""),
  );
}

// A run that reports twice: the SSE frame and the first poll agree, then the second
// poll fails the running step. The stream ends non-terminal so EventSource
// sees EOF, CanvasRun takes over with its poll, and the two reports land seconds
// apart, which one fulfilled SSE body cannot do.
async function startRun(page: Page, a: string, b: string, end: object = {}) {
  const runId = "run-redraw";
  const startedAt = new Date(Date.now() - 30_000).toISOString();
  const midRun = {
    id: runId,
    workflowId: "",
    connectorId: "",
    phase: "RUNNING",
    progress: "1/2",
    startedAt,
    nodes: [
      { id: a, name: a, phase: "SUCCEEDED", startedAt, finishedAt: startedAt },
      { id: b, name: b, phase: "RUNNING", message: "pulling image", startedAt },
    ],
  };
  const failed = {
    ...midRun,
    phase: "FAILED",
    finishedAt: new Date().toISOString(),
    rootCauseNode: b,
    rootCauseMessage: "exit 137 (OOMKilled)",
    nodes: [
      { id: a, name: a, phase: "SUCCEEDED", startedAt, finishedAt: startedAt },
      { id: b, name: b, phase: "FAILED", message: "exit 137 (OOMKilled)", startedAt },
    ],
  };
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify(midRun)}\n\n`,
    }),
  );
  let polls = 0;
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({ json: polls++ === 0 ? midRun : { ...failed, ...end } }),
  );
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
}

const card = (page: Page, id: string) =>
  page.locator(`.react-flow__node[data-id="${id}"] .wf-node`);

test("a run frame redraws the step it moved and leaves the others as they were", async ({
  page,
}) => {
  const [a, b] = await twoStepWorkflow(page);
  await startRun(page, a, b);

  await expect(card(page, a)).toHaveAttribute("data-run-phase", "SUCCEEDED");
  await expect(card(page, b)).toHaveAttribute("data-run-phase", "RUNNING");
  await expect(card(page, b).locator(".wf-node-run-msg")).toHaveText("pulling image");

  // The second report, seconds later, moves b and nothing else.
  await expect(card(page, b)).toHaveAttribute("data-run-phase", "FAILED", {
    timeout: 20_000,
  });
  await expect(card(page, b).locator(".wf-node-run-msg")).toHaveText("exit 137 (OOMKilled)");
  await expect(card(page, b)).toHaveClass(/wf-node-focus/);
  await expect(card(page, a)).toHaveAttribute("data-run-phase", "SUCCEEDED");
  await expect(card(page, a)).not.toHaveClass(/wf-node-focus/);
});

test("a card redraws when its own config changes", async ({ page }) => {
  await openBlank(page);
  await addRunContainer(page, "alpine:1");
  const step = page.locator(".wf-node");
  await expect(step.locator(".wf-node-name")).toHaveText("Container");

  await step.click();
  await page.locator(".node-name-field input").fill("build the image");
  await expect(step.locator(".wf-node-name")).toHaveText("build the image");

  // A second edit on the same card, so the first is not a lucky first render.
  await page.locator(".node-name-field input").fill("build it twice");
  await expect(step.locator(".wf-node-name")).toHaveText("build it twice");
});

test("a card redraws when it is selected and when it is deselected", async ({ page }) => {
  await openBlank(page);
  await addRunContainer(page, "alpine:1");
  const step = page.locator(".wf-node");

  await step.click();
  await expect(step).toHaveClass(/selected/);
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  await expect(step).not.toHaveClass(/selected/);
  await step.click();
  await expect(step).toHaveClass(/selected/);
});

// Past 150 nodes the canvas draws only what is on screen, so the culling below is the
// configuration a big graph actually gets. The two steps the run names sit adjacent in
// the middle of the grid, where the failure pan brings them into view.
const BIG_NODES = 180;
const HUB = 95;

async function bigWorkflow(page: Page): Promise<string[]> {
  await mockOnlineConnector(page);
  await page.addInitScript((n: number) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    const nodes = [];
    const edges = [];
    for (let i = 0; i < n; i++) {
      nodes.push({
        id: `n${i}`,
        typeId: "run-container",
        config: { image: `alpine:${i}`, workingDir: "/work" },
        position: { x: (i % 10) * 320, y: Math.floor(i / 10) * 180 },
      });
      if (i > 0) {
        edges.push({
          id: `e${i}`,
          kind: "control",
          from: { nodeId: `n${i - 1}`, port: "run-after" },
          to: { nodeId: `n${i}`, port: "run-after" },
        });
      }
    }
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "",
        name: "culled",
        trigger: { kind: "manual", position: { x: 0, y: -180 } },
        params: [],
        nodes,
        edges,
      }),
    );
  }, BIG_NODES);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".tb-save")).toContainText("Saved", { timeout: 60_000 });
  return [`n${HUB}`, `n${HUB + 1}`];
}

// Somewhere on this screen that is bare canvas: grabbing a card would drag the card.
async function paneGrip(page: Page, wantRight: boolean) {
  const box = await page.locator(".react-flow__pane").boundingBox();
  if (!box) throw new Error("no canvas");
  const grip = await page.evaluate(
    ({ x, y, w, h, wantRight }) => {
      const lo = wantRight ? 60 : Math.round(w / 2);
      const hi = wantRight ? Math.round(w / 2) : w - 60;
      for (let dy = 60; dy < h - 60; dy += 9) {
        for (let dx = lo; dx < hi; dx += 9) {
          const el = document.elementFromPoint(x + dx, y + dy);
          if (el?.classList.contains("react-flow__pane")) return { x: x + dx, y: y + dy };
        }
      }
      return null;
    },
    { x: box.x, y: box.y, w: box.width, h: box.height, wantRight },
  );
  if (!grip) throw new Error("no bare canvas to grab");
  return grip;
}

// Pans the viewport by a fixed distance per drag, so the same count back undoes it.
const PAN_STEP = 400;

async function panBy(page: Page, drags: number) {
  const right = drags > 0;
  for (let i = 0; i < Math.abs(drags); i++) {
    const grip = await paneGrip(page, right);
    await page.mouse.move(grip.x, grip.y);
    await page.mouse.down();
    await page.mouse.move(grip.x + (right ? PAN_STEP : -PAN_STEP), grip.y, { steps: 8 });
    await page.mouse.up();
  }
}

test("cards and edges culled by a pan come back drawn, wired and still tinted", async ({
  page,
}) => {
  const [a, b] = await bigWorkflow(page);
  // A new graph opens fitted, which at this size puts every card on screen. Zoom in to a
  // working size first, the way a user would, so most of the grid is off screen.
  const zoomIn = page.getByRole("button", { name: "Zoom In" });
  for (let i = 0; i < 20 && (await page.locator(".wf-node").count()) > 60; i++) await zoomIn.click();
  await startRun(page, a, b);

  // The failure pulls the canvas onto b, and a sits beside it.
  await expect(card(page, b)).toHaveAttribute("data-run-phase", "FAILED", {
    timeout: 20_000,
  });
  await expect(card(page, a)).toHaveAttribute("data-run-phase", "SUCCEEDED");
  await page.waitForTimeout(800);

  // A graph this size is drawn a viewport at a time, not all at once.
  const drawn = await page.locator(".wf-node").count();
  expect(drawn).toBeGreaterThan(0);
  expect(drawn).toBeLessThan(BIG_NODES);
  expect(await page.locator(".react-flow__edge").count()).toBeGreaterThan(0);

  await panBy(page, 10);
  await expect(page.locator(".wf-node")).toHaveCount(0);
  await expect(page.locator(".react-flow__edge")).toHaveCount(0);

  // Back where it was: remounted cards, redrawn edges, and the run still painted on.
  await panBy(page, -10);
  await expect(page.locator(".wf-node")).not.toHaveCount(0);
  await expect(page.locator(".react-flow__edge")).not.toHaveCount(0);
  await expect(card(page, a)).toHaveAttribute("data-run-phase", "SUCCEEDED");
  await expect(card(page, b)).toHaveAttribute("data-run-phase", "FAILED");
  await expect(card(page, b)).toHaveClass(/wf-node-focus/);
});

// A tinted card opened its settings mid-run, when its logs are what anyone wants.
test("clicking a card the run has reached opens the run on that step, not its settings", async ({ page }) => {
  const [a, b] = await twoStepWorkflow(page);
  await startRun(page, a, b);
  await expect(card(page, a)).toHaveAttribute("data-run-phase", "SUCCEEDED");

  await card(page, a).click();
  await expect(page).toHaveURL(new RegExp(`/runs/run-redraw\\?step=${a}$`));
  const run = page.locator(".rp");
  await expect(run.getByRole("heading", { name: /^Run / })).toBeAttached();
  await expect(run.locator(".rp-step[aria-current='step']")).toContainText(a);
  // The Inspector underneath went back to the workflow and did not open the step's config.
  await expect(page.locator(".inspector .insp-head .tabs button.active")).toHaveText("Workflow");
});

// A run waiting in Dagweave's queue sat on the rail as a bare badge: no place in
// line and no way to take it back without opening the run view.
test("a queued run on the canvas says where it is in line and can be cancelled", async ({ page }) => {
  await twoStepWorkflow(page);
  const runId = "run-queued";
  const queued = {
    id: runId,
    workflowId: "",
    connectorId: "",
    phase: "QUEUED",
    nodes: [],
    queueWait: { position: 3, reason: "team-ceiling", queuedAt: new Date().toISOString() },
  };
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify(queued)}\n\n`,
    }),
  );
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: queued }));
  let cancelled = false;
  await page.route(`**/api/runs/${runId}/cancel`, (route) => {
    cancelled = true;
    return route.fulfill({ status: 204, body: "" });
  });
  await page.getByRole("button", { name: "Run", exact: true }).click();

  const rail = page.locator(".canvas-run-rail");
  await expect(rail.locator(".crr-queue")).toHaveText(
    "Waiting in Dagweave's queue. 2 of your team's runs are ahead of it.",
  );
  await rail.getByRole("button", { name: "Cancel run" }).click();
  await page.getByRole("alertdialog", { name: "Cancel this queued run?" }).getByRole("button", { name: "Cancel run" }).click();
  await expect.poll(() => cancelled).toBe(true);
  await expect(rail).toHaveCount(0);
  await expect(page.locator(".status")).toContainText("Run cancelled before it reached a cluster.");
});

test("a run rejected on the canvas is not shown as a failed step", async ({ page }) => {
  const [a, b] = await twoStepWorkflow(page);
  await startRun(page, a, b, { rejection: { kind: "rejected", by: "priya@example.com", at: new Date().toISOString(), steps: b } });
  const rail = page.locator(".canvas-run-rail");
  await expect(rail).toHaveAttribute("data-phase", "SUPERSEDED", { timeout: 10_000 });
  await expect(rail).not.toContainText("OOMKilled");
});
