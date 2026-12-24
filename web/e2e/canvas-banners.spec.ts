import { expect, test, type Page } from "@playwright/test";
import { RAIL, expectStacked, expectStackedUnderChip, mockOnlineConnector, openLinked, startRun } from "./support/canvas-banners";

// Everything that floats over the top middle of the canvas shares one slot, so these must stack,
// not paint over one another. The Git chip is in the header, so it must also stay clear of the
// stack under it. The GitHub side and the run are mocked; the workflow is a real one on the
// test server.


for (const size of [{ width: 1280, height: 800 }, { width: 1072, height: 670 }]) {
  for (const phase of ["RUNNING", "SUCCEEDED", "FAILED"] as const) {
    test(`the Git chip and a ${phase} run rail stack at ${size.width}x${size.height}`, async ({ page }) => {
      await page.setViewportSize(size);
      const { id } = await openLinked(page);
      await startRun(page, id, phase);
      await expectStackedUnderChip(page, [RAIL]);
      await page.screenshot({ path: `../scratch-ui/canvas-banners-${phase.toLowerCase()}-${size.width}x${size.height}.png` });
    });
  }
}

test("the Git chip and the validity marker stack", async ({ page }) => {
  // A step with no image is invalid, so the marker shows beside the banner. A run is refused while it is, so there is no rail here.
  await openLinked(page, {});
  await expect(page.locator(".canvas-validity")).toBeVisible();
  await expectStackedUnderChip(page, [".canvas-validity"]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-git-validity.png" });
});

test("the Git chip and the run error stack", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await openLinked(page, {});
  await page.locator(".canvas-validity").click();
  await expectStackedUnderChip(page, [".run-error-banner"]);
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

test("the draft error and the Git chip stack", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  await page.addInitScript(() => {
    if (sessionStorage.getItem("seeded")) return;
    sessionStorage.setItem("seeded", "1");
    localStorage.setItem("dagweave:draft:v1", '{"name":"half a workflow","nodes":[{"id":"n1"');
  });
  await openLinked(page);
  await expect(page.locator(".draft-error-banner")).toBeVisible();
  await expectStackedUnderChip(page, [".draft-error-banner"]);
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

test("the drill-in crumbs, the run rail and the Git chip stack in that order", async ({ page }) => {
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
  await expectStackedUnderChip(page, [".drill-crumbs", RAIL]);
  await orderOf(page, [".drill-crumbs", RAIL]);
  await page.screenshot({ path: "../scratch-ui/canvas-banners-crumbs-run-git.png" });
});

test("the Git chip is capped at 240px and sits above the run rail", async ({ page }) => {
  await page.setViewportSize({ width: 1072, height: 670 });
  const { id } = await openLinked(page);
  await startRun(page, id, "FAILED");
  const chip = (await page.getByTestId("git-link-chip").boundingBox())!;
  const rail = (await page.locator(RAIL).boundingBox())!;
  expect(chip.width).toBeLessThanOrEqual(240);
  expect(chip.y + chip.height).toBeLessThanOrEqual(rail.y);
});

// Real states reach four at most (a Git-linked workflow never has a save conflict), so the sixth is a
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
    for (let i = 0; i < 3; i++) column.appendChild(draft.cloneNode(true));
  });
  const wrap = (await page.locator(".canvas-wrap").boundingBox())!;
  const col = page.locator(".canvas-banners");
  const box = (await col.boundingBox())!;
  expect(box.height).toBeLessThanOrEqual(wrap.height * 0.6 + 1);
  const m = await col.evaluate((el) => ({ scroll: el.scrollHeight, client: el.clientHeight }));
  expect(m.scroll).toBeGreaterThan(m.client);
  // The last card is below the fold, and a wheel over a card reaches it.
  await page.mouse.move(box.x + box.width / 2, box.y + 20);
  await page.mouse.wheel(0, 2000);
  await expect.poll(() => col.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  await expect(page.locator(".canvas-banners > .draft-error-banner").last()).toBeInViewport();
  await page.screenshot({ path: "../scratch-ui/canvas-banners-six-scrolled.png" });
  await col.evaluate((el) => (el.scrollTop = 0));
  await page.screenshot({ path: "../scratch-ui/canvas-banners-six.png" });
  expect(id).toBeTruthy();
});
