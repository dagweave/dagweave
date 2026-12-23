import { test, expect, type Page } from "@playwright/test";
import { VIEWPORTS, contrastOf, noHorizontalScroll, setTheme } from "./states-helpers";

// F04: Run and Test stay on the bar and stay focusable while they are unavailable, and
// the reason is on screen for a mouse, a keyboard and a finger.

test.beforeEach(() => test.setTimeout(30_000));

const REASON = "Add a step to run this";

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

const run = (page: Page) => page.getByRole("button", { name: "Run", exact: true });
const test_ = (page: Page) => page.getByRole("button", { name: "Test", exact: true });
const popover = (page: Page) => page.locator("#run-gate-reason");

// The hidden popover is clipped to a pixel and still in the DOM, so "shown" is its size.
async function shown(page: Page): Promise<boolean> {
  if ((await popover(page).count()) === 0) return false;
  const box = await popover(page).boundingBox();
  return !!box && box.width > 40 && box.height > 10;
}

test.describe("blocked Run and Test", () => {
  test("stay enabled in the DOM, aria-disabled, with no title", async ({ page }) => {
    await openBlank(page);
    for (const b of [run(page), test_(page)]) {
      await expect(b).toBeVisible();
      await expect(b).toHaveAttribute("aria-disabled", "true");
      await expect(b).toHaveJSProperty("disabled", false);
      await expect(b).not.toHaveAttribute("title", /.+/);
    }
    // The caret is not part of the gate.
    await expect(page.getByRole("button", { name: "More actions" })).not.toHaveAttribute("aria-disabled", "true");
  });

  test("the keyboard reaches them and the reason is their description", async ({ page }) => {
    await openBlank(page);
    // Described before anything is focused, so a screen reader finds it on arrival.
    await expect(run(page)).toHaveAccessibleDescription(REASON);
    await expect(test_(page)).toHaveAccessibleDescription(REASON);
    expect(await shown(page)).toBe(false);

    await page.locator(".name-input").focus();
    const order: string[] = [];
    for (let i = 0; i < 12 && order.length < 3; i++) {
      await page.keyboard.press("Tab");
      const label = await page.evaluate(() => document.activeElement?.textContent?.trim() ?? "");
      if (["Runs", "Test", "Run"].includes(label)) order.push(label);
    }
    expect(order).toEqual(["Runs", "Test", "Run"]);
    await expect(run(page)).toBeFocused();
    await expect.poll(() => shown(page)).toBe(true);
    await expect(popover(page)).toHaveText(REASON);

    // Escape dismisses without moving focus.
    await page.keyboard.press("Escape");
    await expect.poll(() => shown(page)).toBe(false);
    await expect(run(page)).toBeFocused();

    // Test shows it the same way.
    await test_(page).focus();
    await expect.poll(() => shown(page)).toBe(true);
  });

  test("hover shows it, and the pointer can move onto it", async ({ page }) => {
    await openBlank(page);
    await run(page).hover({ force: true });
    await expect.poll(() => shown(page)).toBe(true);
    const box = (await popover(page).boundingBox())!;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2, { steps: 6 });
    await page.waitForTimeout(400);
    expect(await shown(page)).toBe(true);
    await page.mouse.move(5, 400, { steps: 4 });
    await expect.poll(() => shown(page)).toBe(false);
  });

  test("click, Enter and Space only show the reason", async ({ page }) => {
    await openBlank(page);
    const sent: string[] = [];
    page.on("request", (r) => {
      if (/\/api\/.*\/(run|test)\b|\/api\/runs/.test(r.url()) && r.method() !== "GET") sent.push(r.url());
    });
    const live = page.locator("#run-gate-live");

    await run(page).click({ force: true });
    await expect.poll(() => shown(page)).toBe(true);
    await expect(live).toHaveText(REASON);

    for (const key of ["Enter", "Space"]) {
      await page.keyboard.press("Escape");
      await run(page).focus();
      await page.keyboard.press(key);
      await expect(live).toHaveText(REASON);
      await expect.poll(() => shown(page)).toBe(true);
      await expect(run(page)).toBeFocused();
    }
    await test_(page).click({ force: true });
    await expect(live).toHaveText(REASON);
    await expect(page.locator(".modal")).toHaveCount(0);
    expect(sent).toEqual([]);
  });

  test("look: opaque, dashed, readable in both themes, no hover repaint", async ({ page }) => {
    await openBlank(page);
    for (const theme of ["light", "dark"] as const) {
      await setTheme(page, theme);
      for (const b of [run(page), test_(page)]) {
        await expect(b).toHaveCSS("opacity", "1");
        await expect(b).toHaveCSS("border-top-style", "dashed");
        // Colours transition after a theme switch, so poll until they settle.
        await expect.poll(() => contrastOf(b), { message: `${theme} contrast` }).toBeGreaterThanOrEqual(4.5);
      }
      await expect(page.getByRole("button", { name: "Runs" })).toHaveCSS("border-top-style", "solid");
      // The contrast poll can pass while the theme transition is still running, so let every
      // transition finish before the faces are sampled.
      for (const b of [run(page), test_(page)]) await b.evaluate((n) => Promise.all(n.getAnimations().map((a) => a.finished)));
      const before = await run(page).evaluate((n) => getComputedStyle(n).backgroundColor);
      await run(page).hover({ force: true });
      await page.waitForTimeout(250);
      expect(await run(page).evaluate((n) => getComputedStyle(n).backgroundColor)).toBe(before);
      const tBefore = await test_(page).evaluate((n) => getComputedStyle(n).backgroundColor);
      await test_(page).hover({ force: true });
      await page.waitForTimeout(250);
      expect(await test_(page).evaluate((n) => getComputedStyle(n).backgroundColor)).toBe(tBefore);
      await page.mouse.move(5, 400);
    }
  });

  for (const vp of VIEWPORTS) {
    test(`popover fits the window at ${vp.width}x${vp.height} and gives way to a menu`, async ({ page }) => {
      await page.setViewportSize(vp);
      await openBlank(page);
      await run(page).focus();
      await expect.poll(() => shown(page)).toBe(true);
      const box = (await popover(page).boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(vp.width - 16);
      await noHorizontalScroll(page);

      await page.locator(".tb-where").click();
      await expect.poll(() => shown(page)).toBe(false);
    });
  }

  test("a menu opened by keyboard closes it too", async ({ page }) => {
    await openBlank(page);
    await run(page).click({ force: true });
    await expect.poll(() => shown(page)).toBe(true);
    await page.getByRole("button", { name: "More actions" }).click();
    await expect.poll(() => shown(page)).toBe(false);
  });

  test("a step and its save clear the gate", async ({ page }) => {
    await openBlank(page);
    await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
    await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
    await expect(page.locator(".react-flow__node")).toHaveCount(1);
    await expect(run(page)).not.toHaveAttribute("aria-disabled", "true");
    await expect(test_(page)).not.toHaveAttribute("aria-disabled", "true");
    await expect.poll(() => shown(page)).toBe(false);
    const fill = await run(page).evaluate((n) => getComputedStyle(n).backgroundColor);
    const accent = await page.evaluate(() => {
      const p = document.createElement("span");
      p.style.backgroundColor = "var(--accent)";
      document.body.appendChild(p);
      const c = getComputedStyle(p).backgroundColor;
      p.remove();
      return c;
    });
    expect(fill).toBe(accent);
  });
});

test.describe("touch", () => {
  test.use({ hasTouch: true });
  test("a tap shows the reason and a tap on the canvas hides it", async ({ page }) => {
    await openBlank(page);
    await run(page).tap({ force: true });
    await expect.poll(() => shown(page)).toBe(true);
    await page.locator(".react-flow__pane").tap({ position: { x: 200, y: 200 } });
    await expect.poll(() => shown(page)).toBe(false);
  });
});
