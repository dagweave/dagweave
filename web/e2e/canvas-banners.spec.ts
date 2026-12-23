import { expect, test, type Page } from "@playwright/test";

// Everything that floats over the top middle of the canvas shares one slot, so a
// Git-linked workflow with a run showing must stack the two, not paint one over the
// other. the Git banner and the live run rail. The GitHub side and the run
// are mocked; the workflow is a real one on the test server.

const HASH = "hash-at-c1";

function linkFor(id: string, extra: Record<string, unknown> = {}) {
  return {
    workflowId: id,
    repo: "acme/flows",
    ref: "main",
    path: "wft/notify.yaml",
    sha: "c1f00dbabe0000000000000000000000000000",
    contentHash: HASH,
    name: "notify",
    kind: "WorkflowTemplate",
    state: "ok",
    syncedAt: new Date().toISOString(),
    ...extra,
  };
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
            servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
          },
        ],
      });
    } else {
      await route.fallback();
    }
  });
}

// extra is read on every answer, so a test changes the link by changing it.
async function openLinked(
  page: Page,
  config: Record<string, unknown> = { image: "alpine:3.20" },
  extra: Record<string, unknown> = {},
  existing?: { id: string; name: string },
) {
  let { id, name } = existing ?? { id: "", name: `banners-${Date.now()}` };
  if (!existing) {
    const res = await page.request.post("/api/workflows", {
      data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config }], edges: [] },
    });
    expect(res.ok()).toBe(true);
    id = ((await res.json()) as { id: string }).id;
  }
  await mockOnlineConnector(page);
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: linkFor(id, extra) }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: linkFor(id, extra) }));
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.getByTestId("git-link")).toBeVisible();
  return { id, name };
}

async function startRun(page: Page, id: string, phase: "RUNNING" | "SUCCEEDED" | "FAILED") {
  const runId = `run-banners-${phase}`;
  const started = new Date(Date.now() - 41_000).toISOString();
  const failed = phase === "FAILED";
  const frame = {
    id: runId,
    workflowId: "",
    connectorId: "",
    phase,
    progress: phase === "RUNNING" ? "0/1" : "1/1",
    startedAt: started,
    ...(phase === "RUNNING" ? {} : { finishedAt: new Date().toISOString() }),
    ...(failed ? { rootCauseNode: "n1", rootCauseMessage: "exit code 1: the image could not be pulled" } : {}),
    nodes: [{ id: "n1", name: "n1", phase: phase === "RUNNING" ? "RUNNING" : phase, startedAt: started }],
  };
  await page.route(`**/api/workflows/${id}/run`, (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify(frame)}\n\n`,
    }),
  );
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: frame }));
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
}

// Every banner over the canvas, as boxes: none overlaps another, and each sits wholly inside the canvas.
async function expectStacked(page: Page, selectors: string[]) {
  const wrap = await page.locator(".canvas-wrap").boundingBox();
  expect(wrap).not.toBeNull();
  const boxes = [];
  for (const sel of selectors) {
    const loc = page.locator(sel).first();
    await expect(loc).toBeVisible();
    const box = await loc.boundingBox();
    expect(box, sel).not.toBeNull();
    const b = box!;
    expect(b.x, sel + " left").toBeGreaterThanOrEqual(wrap!.x - 0.5);
    expect(b.y, sel + " top").toBeGreaterThanOrEqual(wrap!.y - 0.5);
    expect(b.x + b.width, sel + " right").toBeLessThanOrEqual(wrap!.x + wrap!.width + 0.5);
    expect(b.y + b.height, sel + " bottom").toBeLessThanOrEqual(wrap!.y + wrap!.height + 0.5);
    boxes.push({ sel, b });
  }
  for (let i = 0; i < boxes.length; i++) {
    for (let j = i + 1; j < boxes.length; j++) {
      const a = boxes[i].b;
      const c = boxes[j].b;
      const overlap = a.x < c.x + c.width && c.x < a.x + a.width && a.y < c.y + c.height && c.y < a.y + a.height;
      expect(overlap, `${boxes[i].sel} overlaps ${boxes[j].sel}: ${JSON.stringify(boxes)}`).toBe(false);
    }
  }
}

const GIT = '[data-testid="git-link"]';
const RAIL = ".canvas-run-rail";

for (const size of [{ width: 1280, height: 800 }, { width: 1072, height: 670 }]) {
  for (const phase of ["RUNNING", "SUCCEEDED", "FAILED"] as const) {
    test(`the Git banner and a ${phase} run rail stack at ${size.width}x${size.height}`, async ({ page }) => {
      await page.setViewportSize(size);
      const { id } = await openLinked(page);
      await startRun(page, id, phase);
      await expectStacked(page, [GIT, RAIL]);
      await page.screenshot({ path: `../scratch-ui/canvas-banners-${phase.toLowerCase()}-${size.width}x${size.height}.png` });
    });
  }
}

test("the Git banner and the validity marker stack", async ({ page }) => {
  // A step with no image is invalid, so the marker shows beside the banner. A run is refused while it is, so there is no rail here.
  await openLinked(page, {});
  await expect(page.locator(".canvas-validity")).toBeVisible();
  await expectStacked(page, [GIT, ".canvas-validity"]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-git-validity.png" });
});

test("the Git banner and the run error stack", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await openLinked(page, {});
  await page.locator(".canvas-validity").click();
  await expectStacked(page, [GIT, ".run-error-banner"]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-git-run-error.png" });
});

// The three banners the run and Git ones above don't cover. Each is real app state, set the way a
// user reaches it: a draft that won't open, a save refused because the workflow changed
// elsewhere, and a subflow drilled into.
async function orderOf(page: Page, selectors: string[]) {
  const ys: number[] = [];
  for (const sel of selectors) {
    const box = await page.locator(sel).first().boundingBox();
    expect(box, sel).not.toBeNull();
    ys.push(box!.y);
  }
  expect([...ys].sort((a, b) => a - b)).toEqual(ys);
}

test("the draft error and the Git banner stack, the problem first", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await page.addInitScript(() => {
    if (sessionStorage.getItem("seeded")) return;
    sessionStorage.setItem("seeded", "1");
    localStorage.setItem("dagweave:draft:v1", '{"name":"half a workflow","nodes":[{"id":"n1"');
  });
  await openLinked(page);
  await expect(page.locator(".draft-error-banner")).toBeVisible();
  await expectStacked(page, [".draft-error-banner", GIT]);
  await orderOf(page, [".draft-error-banner", GIT]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-draft-error.png" });
});

// A workflow linked to Git never saves from the canvas, so a conflict only ever shows on one that isn't.
test("the save conflict and the run rail stack, the problem first", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  const name = `conflict-${Date.now()}`;
  const doc = { name, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] };
  const res = await page.request.post("/api/workflows", { data: doc });
  const { id } = (await res.json()) as { id: string };
  await mockOnlineConnector(page);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  const changed = await page.request.put(`/api/workflows/${id}`, { data: { ...doc, name: "changed over the api" } });
  expect(changed.ok()).toBe(true);
  await page.locator(".name-input").fill("changed in the canvas");
  await expect(page.getByTestId("save-conflict")).toBeVisible();
  await startRun(page, id, "RUNNING");
  await expectStacked(page, ['[data-testid="save-conflict"]', RAIL]);
  await orderOf(page, ['[data-testid="save-conflict"]', RAIL]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-save-conflict.png" });
});

test("the drill-in crumbs, the run rail and the Git banner stack in that order", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  const examples = (await (await page.request.get("/api/examples")).json()) as { name: string; yaml: string }[];
  const name = `crumbs-${Date.now()}`;
  // The example is named by generateName, which a saved workflow can't be.
  const yaml = examples.find((e) => e.name === "DAG Diamond of Steps")!.yaml.replace(/^(\s*)generateName:.*$/m, `$1name: ${name}`);
  const imp = await page.request.post("/api/import/bulk", { data: yaml, headers: { "Content-Type": "text/plain" } });
  expect(imp.ok()).toBe(true);
  const result = ((await imp.json()) as { results: { id: string; name: string }[] }).results[0];
  expect(result, JSON.stringify(result)).toMatchObject({ status: "imported" });
  const { id } = result;
  await openLinked(page, {}, {}, { id, name });
  await page.locator(".react-flow__node", { hasText: "echo-thrice" }).first().locator(".wf-node-sub-open").click();
  await expect(page.locator(".drill-crumbs")).toBeVisible();
  await startRun(page, id, "RUNNING");
  await expectStacked(page, [".drill-crumbs", RAIL, GIT]);
  await orderOf(page, [".drill-crumbs", RAIL, GIT]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-crumbs-run-git.png" });
});

test("the stacked cards share one width and the problem sits above the Git note", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  const { id } = await openLinked(page);
  await startRun(page, id, "FAILED");
  const git = (await page.locator(GIT).boundingBox())!;
  const rail = (await page.locator(RAIL).boundingBox())!;
  expect(Math.abs(git.width - rail.width)).toBeLessThanOrEqual(1);
  expect(Math.abs(git.x - rail.x)).toBeLessThanOrEqual(1);
  await orderOf(page, [RAIL, GIT]);
});

// Real states reach five at most (a Git-linked workflow never has a save conflict), so the sixth is a
// copy of a card. It is the column's cap that is under test, not the state.
test("six banners at 1072x670 stay inside a capped, scrollable column", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await page.addInitScript(() => {
    if (sessionStorage.getItem("seeded")) return;
    sessionStorage.setItem("seeded", "1");
    localStorage.setItem("dagweave:draft:v1", '{"name":"half a workflow","nodes":[{"id":"n1"');
  });
  const { id } = await openLinked(page, {});
  await page.locator(".canvas-validity").click();
  await expect(page.locator(".run-error-banner")).toBeVisible();
  await page.evaluate(() => {
    const column = document.querySelector(".canvas-banners")!;
    const draft = column.querySelector(".draft-error-banner")!;
    for (let i = 0; i < 3; i++) column.insertBefore(draft.cloneNode(true), column.querySelector(".git-link-banner"));
  });
  const wrap = (await page.locator(".canvas-wrap").boundingBox())!;
  const col = page.locator(".canvas-banners");
  const box = (await col.boundingBox())!;
  expect(box.height).toBeLessThanOrEqual(wrap.height * 0.6 + 1);
  const m = await col.evaluate((el) => ({ scroll: el.scrollHeight, client: el.clientHeight }));
  expect(m.scroll).toBeGreaterThan(m.client);
  // The Git banner is last, below the fold, and a wheel over a card reaches it.
  await page.mouse.move(box.x + box.width / 2, box.y + 20);
  await page.mouse.wheel(0, 2000);
  await expect.poll(() => col.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  await expect(page.locator(GIT)).toBeInViewport();
  await page.screenshot({ path: "../scratch-ui/canvas-banners-six-scrolled.png" });
  await col.evaluate((el) => (el.scrollTop = 0));
  await page.screenshot({ path: "../scratch-ui/canvas-banners-six.png" });
  expect(id).toBeTruthy();
});

// The banner can be put away, per workflow, until something it says changes.
test("dismissing the Git banner hides it across a reload until Git or the canvas changes", async ({ page }) => {
  const extra: Record<string, unknown> = {};
  const { id, name } = await openLinked(page, { image: "alpine:3.20" }, extra);
  const banner = page.getByTestId("git-link");
  const close = banner.getByRole("button", { name: "Dismiss" });
  const box = await close.boundingBox();
  expect(box!.width).toBeGreaterThanOrEqual(24);
  expect(box!.height).toBeGreaterThanOrEqual(24);
  // The reload below reopens the workflow from the saved draft.
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem("dagweave:draft:v1") ?? "{}").workflowId)).toBe(id);
  await page.keyboard.press("Tab");
  await close.focus();
  // A keyboard user can see where focus is.
  expect(await close.evaluate((el) => getComputedStyle(el).boxShadow)).not.toBe("none");
  await page.screenshot({ path: "../scratch-ui/canvas-banners-dismiss-focus.png", clip: { x: 0, y: 50, width: 940, height: 90 } });
  await page.keyboard.press("Enter");
  await expect(banner).toHaveCount(0);

  // What it leaves is a one-line chip, since Unlink is only in the banner. It brings the banner back.
  const chip = page.getByTestId("git-link-chip");
  await expect(chip).toBeVisible();
  await page.screenshot({ path: "../scratch-ui/canvas-banners-dismissed-chip.png" });
  await chip.click();
  await expect(banner).toBeVisible();
  await expect(chip).toHaveCount(0);
  await banner.getByRole("button", { name: "Dismiss" }).click();
  await expect(banner).toHaveCount(0);

  // A reload keeps it away.
  await page.reload();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.locator(".canvas-wrap")).toBeVisible();
  await page.waitForTimeout(500);
  await expect(banner).toHaveCount(0);
  await expect(chip).toBeVisible();

  // Edits Git hasn't got bring it back.
  await page.locator(".name-input").fill(`${name} edited`);
  await expect(banner).toContainText("Your changes aren't in Git yet");
  await page.locator(".name-input").fill(name);
  await expect(banner).toHaveCount(0);

  // A new commit read brings it back.
  extra.sha = "d2e00dbabe0000000000000000000000000000";
  extra.contentHash = "hash-at-d2";
  await page.reload();
  await expect(banner).toBeVisible();
  await banner.getByRole("button", { name: "Dismiss" }).click();
  await expect(banner).toHaveCount(0);

  // A file that went missing shows, and cannot be dismissed.
  extra.state = "missing";
  await page.reload();
  await expect(banner).toBeVisible();
  await expect(banner).toContainText("gone from main");
  await expect(banner.getByRole("button", { name: "Dismiss" })).toHaveCount(0);
  await expect(chip).toHaveCount(0);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-git-missing.png" });
});
