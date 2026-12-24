import { expect, test, type Page } from "@playwright/test";
import { expectStacked, openLinked, startRun } from "./support/canvas-banners";
import { openHeaderItem } from "./support/header";
import {
  VIEWPORTS,
  box,
  clickFit,
  expectFitted,
  intersects,
  nodeBoxes,
  openGrid,
  paneInfo,
  settled,
  viewportState,
} from "./support/canvas-draft";

// Fit View is the only recovery on a big graph. It has to leave every card inside the part of the
// pane the overlays leave free, at both window sizes, and it must not undo a user's own pan or zoom.

const close = (a: number, b: number, tol: number) => expect(Math.abs(a - b)).toBeLessThanOrEqual(tol);

async function sameViewport(page: Page, want: { x: number; y: number; scale: number }) {
  const got = await viewportState(page);
  close(got.x, want.x, 1);
  close(got.y, want.y, 1);
  close(got.scale, want.scale, 0.001);
}

async function panAndZoom(page: Page) {
  const pane = await box(page, ".react-flow__pane");
  await page.mouse.move(pane.x + pane.width / 2, pane.y + pane.height / 2);
  await page.mouse.down();
  await page.mouse.move(pane.x + pane.width / 2 + 300, pane.y + pane.height / 2 + 40, { steps: 6 });
  await page.mouse.up();
  await page.getByRole("button", { name: "Zoom In" }).click();
  await page.getByRole("button", { name: "Zoom In" }).click();
  await settled(page);
}

for (const size of VIEWPORTS) {
  const tag = `${size.width}x${size.height}`;

  test(`48 nodes fit inside the padded pane at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, 48);
    await expectFitted(page);
    await expect(page.getByRole("button", { name: "Zoom Out" })).toBeEnabled();
    const { scale } = await viewportState(page);
    expect(scale).toBeGreaterThanOrEqual(0.1);
    expect(scale).toBeLessThanOrEqual(1);
  });

  test(`one node is centred and not enlarged at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, 1);
    const { scale } = await viewportState(page);
    expect(scale).toBeLessThanOrEqual(1.0001);
    const info = await paneInfo(page);
    const [n] = await nodeBoxes(page);
    const cx = info.box.x + 56 + (info.box.width - 56 - 24) / 2;
    const cy = info.box.y + info.inset + 24 + (info.box.height - info.inset - 24 - 24 - info.insetBottom) / 2;
    close(n.x + n.width / 2, cx, 2);
    close(n.y + n.height / 2, cy, 2);
  });

  test(`five nodes are not enlarged at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, 5);
    expect((await viewportState(page)).scale).toBeLessThanOrEqual(1.0001);
  });

  test(`Fit View after a pan and zoom returns the load result at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, 48);
    const loaded = await viewportState(page);
    await panAndZoom(page);
    expect((await viewportState(page)).scale).not.toBeCloseTo(loaded.scale, 3);
    await clickFit(page);
    await settled(page);
    await sameViewport(page, loaded);
  });
}

test("Fit View by keyboard returns the load result", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[0]);
  await openGrid(page, 48);
  const loaded = await viewportState(page);
  await panAndZoom(page);
  const fit = page.getByRole("button", { name: "Fit View" });
  await fit.focus();
  await page.keyboard.press("Enter");
  await settled(page);
  await sameViewport(page, loaded);
});

for (const n of [48, 1]) {
  test(`the fit of ${n} nodes is the same in both themes`, async ({ page }) => {
    await page.setViewportSize(VIEWPORTS[1]);
    await openGrid(page, n);
    const light = await viewportState(page);
    await page.evaluate(() => document.documentElement.setAttribute("data-theme", "dark"));
    await clickFit(page);
    await settled(page);
    await sameViewport(page, light);
  });
}

test("with reduced motion the fit lands within one frame", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.setViewportSize(VIEWPORTS[0]);
  await openGrid(page, 48);
  const loaded = await viewportState(page);
  await panAndZoom(page);
  await clickFit(page);
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  await sameViewport(page, loaded);
});

test("the notice stack height is 0 with no banner and the column's bottom with one", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[1]);
  await openGrid(page, 0);
  expect(await page.locator(".canvas-banners").evaluate((e) => e.childElementCount)).toBe(0);
  expect((await box(page, ".canvas-banners")).height).toBeGreaterThan(0);
  const none = await paneInfo(page);
  expect(none.notice).toBe(0);
  expect(none.inset).toBe(0);

  const name = `fit-notice-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  await openLinked(page, { image: "alpine:3.20" }, {}, { id, name });
  // The Git chip lives in the header, so it adds nothing to the stack over the canvas.
  expect((await paneInfo(page)).notice).toBe(0);
  await startRun(page, id, "SUCCEEDED");
  const col = await box(page, ".canvas-banners");
  const info = await paneInfo(page);
  close(info.notice, col.y + col.height - info.box.y, 1);
  expect(info.inset).toBeGreaterThanOrEqual(info.notice);
});

// A real 48-step workflow on the server, so a Git link and a run can sit over it.
async function bigWorkflow(page: Page, config: Record<string, unknown>) {
  const name = `fit-big-${Date.now()}`;
  const nodes = Array.from({ length: 48 }, (_, i) => ({
    id: `n${i + 1}`,
    typeId: "run-container",
    config,
    position: { x: (i % 6) * 320, y: Math.floor(i / 6) * 200 },
  }));
  const res = await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes, edges: [] } });
  expect(res.ok()).toBe(true);
  return { id: ((await res.json()) as { id: string }).id, name };
}

test("a finished run rail pushes the fit down, and closing it refits", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[1]);
  const wf = await bigWorkflow(page, { image: "alpine:3.20" });
  await openLinked(page, { image: "alpine:3.20" }, {}, wf);
  await startRun(page, wf.id, "SUCCEEDED");
  await expectStacked(page, [".canvas-run-rail"]);
  await settled(page);
  const col = await box(page, ".canvas-banners");
  const info = await paneInfo(page);
  expect(info.inset).toBeGreaterThanOrEqual(col.y + col.height - info.box.y - 1);
  for (const n of await nodeBoxes(page)) expect(intersects(n, col)).toBe(false);
  await expectFitted(page);
  const before = await viewportState(page);
  await page.getByRole("button", { name: "Close run view" }).click();
  await expect(page.locator(".canvas-run-rail")).toHaveCount(0);
  // A height-limited fit keeps y at the top padding and changes the scale instead.
  await expect.poll(async () => { const v = await viewportState(page); return `${v.x}/${v.y}/${v.scale}`; }).not.toBe(`${before.x}/${before.y}/${before.scale}`);
  await settled(page);
  await expectFitted(page);
});

for (const kind of ["pan", "button", "wheel"] as const) {
  test(`a user's ${kind} turns auto-fit off, so a new banner leaves the viewport alone`, async ({ page }) => {
    await page.setViewportSize(VIEWPORTS[1]);
    const wf = await bigWorkflow(page, {});
    await openLinked(page, {}, {}, wf);
    await expect(page.locator(".canvas-validity")).toBeVisible();
    await settled(page);
    const pane = await box(page, ".react-flow__pane");
    if (kind === "pan") {
      // A drag that starts on a node moves the node, so start where only the pane is.
      const start = await page.evaluate(() => {
        for (let y = 200; y < 560; y += 20) {
          for (let x = 200; x < 700; x += 20) {
            if (document.elementFromPoint(x, y)?.classList.contains("react-flow__pane")) return { x, y };
          }
        }
        return null;
      });
      expect(start, "a free spot on the pane").not.toBeNull();
      await page.mouse.move(start!.x, start!.y);
      await page.mouse.down();
      await page.mouse.move(start!.x + 60, start!.y + 20, { steps: 4 });
      await page.mouse.up();
    } else if (kind === "button") {
      await page.getByRole("button", { name: "Zoom In" }).click();
    } else {
      await page.mouse.move(pane.x + 300, pane.y + 400);
      await page.mouse.wheel(0, -200);
    }
    await settled(page);
    const before = await viewportState(page);
    // The validity marker opens the run error: one more banner in the column.
    await page.locator(".canvas-validity").click();
    await expect(page.locator(".run-error-banner")).toBeVisible();
    await page.waitForTimeout(400);
    await sameViewport(page, before);
  });
}

test("three banners at the 60% clamp keep every centred node inside the padded box, and dismissing refits", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[1]);
  await page.addInitScript(() => {
    if (sessionStorage.getItem("seeded")) return;
    sessionStorage.setItem("seeded", "1");
    localStorage.setItem("dagweave:draft:v1", '{"name":"half a workflow","nodes":[{"id":"n1"');
  });
  const wf = await bigWorkflow(page, {});
  await openLinked(page, {}, {}, wf);
  await expect(page.locator(".draft-error-banner")).toBeVisible();
  await page.locator(".canvas-validity").click();
  await expect(page.locator(".run-error-banner")).toBeVisible();
  await settled(page);
  const info = await paneInfo(page);
  expect(info.inset).toBeLessThanOrEqual(info.box.height * 0.6 + 1);
  expect((await viewportState(page)).scale).toBeGreaterThanOrEqual(0.1);
  const top = info.box.y + info.inset + 24;
  for (const n of await nodeBoxes(page)) {
    const cx = n.x + n.width / 2;
    const cy = n.y + n.height / 2;
    const inside = cx > info.box.x + 56 && cx < info.box.x + info.box.width - 24 && cy > top && cy < info.box.y + info.box.height - 24;
    if (inside) expect(n.y).toBeGreaterThanOrEqual(top - 1);
  }
  // The column is clamped at 60%, so one dismissal may not shrink it; clear them all.
  for (let i = 0; i < 3 && (await page.getByRole("button", { name: /dismiss/i }).count()) > 0; i++) {
    await page.getByRole("button", { name: /dismiss/i }).first().click();
    await settled(page);
  }
  expect((await paneInfo(page)).inset).toBeLessThan(info.inset);
});

for (const size of VIEWPORTS) {
  test(`the tour card never covers a node on a five-node graph at ${size.width}x${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, 5);
    await openHeaderItem(page, "How Dagweave works");
    const tour = page.locator(".modal.onboarding");
    await expect(tour).toBeVisible();
    await settled(page);
    const t = await box(page, ".modal.onboarding");
    for (const n of await nodeBoxes(page)) expect(intersects(n, t), JSON.stringify({ n, t })).toBe(false);
  });
}

// The map covers the pane's bottom-right corner, so Fit View keeps every card out of it, at the
// width that first shows it and past the cull threshold at the narrow one, where it always shows.
for (const [n, size] of [[48, VIEWPORTS[0]], [151, VIEWPORTS[1]]] as const) {
  test(`no card sits under the minimap after a fit of ${n} nodes at ${size.width}x${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, n);
    const map = await box(page, ".react-flow__minimap");
    const nodes = await nodeBoxes(page);
    expect(nodes.length).toBeGreaterThan(0);
    for (const b of nodes) expect(intersects(b, map), JSON.stringify({ b, map })).toBe(false);
    await clickFit(page);
    await settled(page);
    for (const b of await nodeBoxes(page)) expect(intersects(b, map), JSON.stringify({ b, map })).toBe(false);
  });
}

test("a graph past the cull threshold fits within the zoom floor", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[1]);
  await openGrid(page, 151);
  const { scale } = await viewportState(page);
  expect(scale).toBeGreaterThanOrEqual(0.1 - 1e-6);
});
