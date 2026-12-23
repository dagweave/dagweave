import { expect, test, type Page } from "@playwright/test";
import { GIT, openLinked } from "./support/canvas-banners";
import { VIEWPORTS, box, clickFit, expectFitted, intersects, nodeBoxes, openGrid, paneInfo, settled, viewportState } from "./support/canvas-draft";

// First run: the tour (a prompt over the top of the pane) and then the getting-started checklist
// (beside the zoom controls). Neither may sit over the cards or the buttons they describe.

const TOUR = ".modal.onboarding";
const LIST = ".onboarding-checklist";

async function firstRun(page: Page, size: { width: number; height: number }, nodes = 0) {
  await page.setViewportSize(size);
  await openGrid(page, nodes, { onboarded: false });
  if (nodes === 0) await expect(page.locator(TOUR)).toBeVisible();
}

async function skip(page: Page) {
  await page.locator(TOUR).getByRole("button", { name: "Skip" }).click();
  await expect(page.locator(TOUR)).toHaveCount(0);
}

async function inside(page: Page, sel: string) {
  const b = await box(page, sel);
  const p = await box(page, ".canvas-wrap");
  expect(b.x).toBeGreaterThanOrEqual(p.x - 0.5);
  expect(b.y).toBeGreaterThanOrEqual(p.y - 0.5);
  expect(b.x + b.width).toBeLessThanOrEqual(p.x + p.width + 0.5);
  expect(b.y + b.height).toBeLessThanOrEqual(p.y + p.height + 0.5);
}

async function clearOf(page: Page, selectors: string[]) {
  const l = await box(page, LIST);
  for (const sel of selectors) {
    if ((await page.locator(sel).count()) === 0) continue;
    expect(intersects(l, await box(page, sel)), `${LIST} over ${sel}`).toBe(false);
  }
}

const NEIGHBOURS = [".inspector", ".react-flow__controls", ".canvas-empty-card", ".react-flow__minimap"];

for (const size of VIEWPORTS) {
  const tag = `${size.width}x${size.height}`;

  test(`the tour sits inside the pane, clear of the empty card and the inspector at ${tag}`, async ({ page }) => {
    await firstRun(page, size);
    const t = await box(page, TOUR);
    await inside(page, TOUR);
    const info = await paneInfo(page);
    expect(t.y).toBeGreaterThanOrEqual(info.box.y + info.notice + 16 - 1);
    await page.waitForTimeout(200);
    expect(intersects(t, await box(page, ".canvas-empty-card"))).toBe(false);
    expect(intersects(t, await box(page, ".inspector"))).toBe(false);
    await page.screenshot({ path: `../scratch-ui/f03-tour-${tag}.png` });
  });

  test(`the tour sits under the Git banner at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    // Opens the Git-linked workflow; the tour is then reopened from the Help item.
    await openLinked(page);
    await page.getByRole("button", { name: "Settings" }).click();
    await page.getByRole("menuitem", { name: "How Dagweave works" }).click();
    await expect(page.locator(TOUR)).toBeVisible();
    await expect(page.locator(GIT)).toBeVisible();
    expect(intersects(await box(page, TOUR), await box(page, ".canvas-banners"))).toBe(false);
  });

  test(`the four buttons stay clickable under the open tour at ${tag}`, async ({ page }) => {
    await firstRun(page, size);
    await page.waitForTimeout(200);
    for (const name of ["Add a trigger", "Add a step", "Import YAML", "Start from an example"]) {
      const btn = page.locator(".canvas-empty-card").getByRole("button", { name });
      const b = (await btn.boundingBox())!;
      const hit = await page.evaluate(
        ([x, y]) => document.elementFromPoint(x, y)?.closest("button")?.textContent?.trim(),
        [b.x + b.width / 2, b.y + b.height / 2],
      );
      expect(hit, name).toBe(name);
    }
  });

  test(`after Skip the checklist is clear of the neighbours, 24px to dismiss, at ${tag}`, async ({ page }) => {
    await firstRun(page, size);
    await skip(page);
    await expect(page.locator(LIST)).toBeVisible();
    await inside(page, LIST);
    await clearOf(page, NEIGHBOURS);
    if (size.width < 1200) {
      const pill = page.locator(`${LIST} button[aria-expanded]`);
      expect((await pill.boundingBox())!.height).toBe(32);
      await expect(pill).toHaveAttribute("aria-expanded", "false");
      await pill.click();
      await expect(pill).toHaveCount(0);
      await inside(page, LIST);
      // The user asked for it: it may sit over the empty card here.
      await clearOf(page, NEIGHBOURS.filter((s) => s !== ".canvas-empty-card"));
    } else {
      expect((await box(page, LIST)).width).toBe(280);
    }
    const dismiss = page.locator(LIST).getByRole("button", { name: "Dismiss getting started" });
    const d = (await dismiss.boundingBox())!;
    expect(d.width).toBeGreaterThanOrEqual(24);
    expect(d.height).toBeGreaterThanOrEqual(24);
    await page.screenshot({ path: `../scratch-ui/f03-checklist-${tag}.png` });
    await dismiss.click();
    await expect(page.locator(LIST)).toHaveCount(0);
    expect(await page.evaluate(() => localStorage.getItem("dagweave:onboarded:v1"))).toBe("1");
  });
}

test("Tab reaches the pill, Enter expands it, Escape collapses with focus back on the pill", async ({ page }) => {
  await firstRun(page, VIEWPORTS[1]);
  await skip(page);
  const pill = page.locator(`${LIST}`).getByRole("button", { name: /Get started, 0 of 4 done/ });
  await pill.focus();
  await expect(pill).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator(LIST).getByRole("complementary", { name: "Getting started" }).or(page.locator('[role="complementary"][aria-label="Getting started"]'))).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(pill).toBeVisible();
  await expect(pill).toBeFocused();
  await expect(pill).toHaveAttribute("aria-expanded", "false");
});

test("the tour points at Add a step on step 2 and the Run caret on step 4, and nowhere else", async ({ page }) => {
  await firstRun(page, VIEWPORTS[0]);
  const target = page.locator('[data-tour-target="true"]');
  await expect(target).toHaveCount(0);
  await page.locator(TOUR).getByRole("button", { name: "Next" }).click();
  await expect(target).toHaveCount(1);
  await expect(target).toHaveText("Add a step");
  const body = await page.locator(TOUR).textContent();
  expect(body).toContain("Add a step");
  expect(body).toContain("Add a trigger");
  const ring = await target.evaluate((e) => ({ c: getComputedStyle(e).outlineColor, w: getComputedStyle(e).outlineWidth }));
  const accent = await page.evaluate(() => {
    const p = document.createElement("span");
    p.style.color = "var(--accent)";
    document.body.append(p);
    const c = getComputedStyle(p).color;
    p.remove();
    return c;
  });
  expect(ring.c).toBe(accent);
  expect(ring.w).toBe("2px");
  await page.locator(TOUR).getByRole("button", { name: "Next" }).click();
  await page.locator(TOUR).getByRole("button", { name: "Next" }).click();
  await expect(target).toHaveCount(1);
  await expect(target).toHaveAttribute("aria-label", "More actions");
  await page.locator(TOUR).getByRole("button", { name: "Start from scratch" }).click();
  await expect(target).toHaveCount(0);
});

test("the tour is a labelled dialog that announces each step", async ({ page }) => {
  await firstRun(page, VIEWPORTS[0]);
  const tour = page.locator(TOUR);
  await expect(tour).toHaveAttribute("role", "dialog");
  await expect(tour).toHaveAttribute("aria-modal", "false");
  await expect(page.getByRole("dialog", { name: "Welcome to Dagweave" })).toBeVisible();
  await expect(tour.locator('[role="status"]')).toContainText("step 1 of 4");
  await tour.getByRole("button", { name: "Next" }).click();
  await expect(tour.locator('[role="status"]')).toContainText("step 2 of 4");
  await expect(page.getByRole("dialog", { name: "Add a step" })).toBeVisible();
});

test("the checklist opens as a card only on a wide, tall, empty canvas, and collapses when the first node comes", async ({ page }) => {
  await firstRun(page, VIEWPORTS[0]);
  await skip(page);
  expect((await box(page, LIST)).width).toBe(280);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page.locator(".node-picker-item").first().click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await expect(page.locator(`${LIST} button[aria-expanded="false"]`)).toBeVisible();
});

test("an expanded card the user opened stays expanded when a node is added", async ({ page }) => {
  await firstRun(page, { width: 1200, height: 700 });
  await skip(page);
  await page.locator(`${LIST} button[aria-expanded="false"]`).click();
  await expect(page.locator('[role="complementary"][aria-label="Getting started"]')).toBeVisible();
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page.locator(".node-picker-item").first().click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await expect(page.locator('[role="complementary"][aria-label="Getting started"]')).toBeVisible();
});

test("1200x700 on an empty canvas opens the pill; 1440x900 with nodes opens the pill", async ({ page }) => {
  await firstRun(page, { width: 1200, height: 700 });
  await skip(page);
  await expect(page.locator(`${LIST} button[aria-expanded="false"]`)).toBeVisible();
  const p2 = await page.context().newPage();
  await p2.setViewportSize(VIEWPORTS[0]);
  await openGrid(p2, 5, { onboarded: false });
  await expect(p2.locator(`${LIST} button[aria-expanded="false"]`)).toBeVisible();
});

test("Escape in a step picker closes the picker and leaves the checklist card open", async ({ page }) => {
  await firstRun(page, VIEWPORTS[0]);
  await skip(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".node-picker")).toHaveCount(0);
  await expect(page.locator('[role="complementary"][aria-label="Getting started"]')).toBeVisible();
});

test("Fit reserves the checklist row, and dismissing it refits", async ({ page }) => {
  await page.setViewportSize(VIEWPORTS[1]);
  await openGrid(page, 48, { onboarded: false });
  await expect(page.locator(LIST)).toBeVisible();
  await settled(page);
  const info = await paneInfo(page);
  expect(info.insetBottom).toBe(40);
  await expectFitted(page);
  const l = await box(page, LIST);
  for (const n of await nodeBoxes(page)) expect(intersects(n, l)).toBe(false);
  const before = await viewportState(page);
  // Under 1200px wide the list is a pill; dismissing is a button on the card it opens.
  await page.locator(`${LIST} button[aria-expanded="false"]`).click();
  await page.locator(LIST).getByRole("button", { name: "Dismiss getting started" }).click();
  // A height-limited fit keeps y at the top padding and changes the scale instead.
  await expect.poll(async () => { const v = await viewportState(page); return `${v.x}/${v.y}/${v.scale}`; }).not.toBe(`${before.x}/${before.y}/${before.scale}`);
  await settled(page);
  expect((await paneInfo(page)).insetBottom).toBe(0);
  await clickFit(page);
  await settled(page);
  await expectFitted(page);
});

for (const theme of ["light", "dark"]) {
  test(`the checklist and its dismiss button hold in the ${theme} theme`, async ({ page }) => {
    await firstRun(page, VIEWPORTS[1]);
    await page.evaluate((t) => document.documentElement.setAttribute("data-theme", t), theme);
    await skip(page);
    await inside(page, LIST);
    await clearOf(page, NEIGHBOURS);
    await page.locator(`${LIST} button[aria-expanded="false"]`).click();
    const d = (await page.locator(LIST).getByRole("button", { name: "Dismiss getting started" }).boundingBox())!;
    expect(d.height).toBeGreaterThanOrEqual(24);
  });
}

test("the ring is the accent in the dark theme", async ({ page }) => {
  await firstRun(page, VIEWPORTS[0]);
  await page.evaluate(() => document.documentElement.setAttribute("data-theme", "dark"));
  await page.locator(TOUR).getByRole("button", { name: "Next" }).click();
  // The ring appears on the render after the click, so wait for it before reading it.
  await expect(page.locator('[data-tour-target="true"]')).toHaveCount(1);
  const r = await page.evaluate(() => {
    const t = document.querySelector('[data-tour-target="true"]')!;
    const p = document.createElement("span");
    p.style.color = "var(--accent)";
    document.body.append(p);
    const out = { ring: getComputedStyle(t).outlineColor, accent: getComputedStyle(p).color };
    p.remove();
    return out;
  });
  expect(r.ring).toBe(r.accent);
});
