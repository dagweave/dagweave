import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, contrast, openEditor, prepare } from "./a11y-helpers";

// F18: the theme control is three named 28x24 icon buttons, in the order Light, Dark,
// System, and the one in force is unmistakable.

const group = (page: Page) => page.getByRole("group", { name: "Theme" });

for (const vp of VIEWPORTS) {
  test(`three named buttons of 28x24 at ${vp.width}`, async ({ page }) => {
    await prepare(page, "light", vp);
    await page.addInitScript(() => localStorage.removeItem("wf-theme"));
    await openEditor(page);
    const buttons = group(page).getByRole("button");
    await expect(buttons).toHaveCount(3);
    expect(await buttons.evaluateAll((els) => els.map((e) => e.getAttribute("aria-label")))).toEqual([
      "Light theme",
      "Dark theme",
      "System theme",
    ]);
    for (const b of await buttons.all()) {
      const r = (await b.boundingBox())!;
      expect(r.width).toBeCloseTo(28, 0);
      expect(r.height).toBeCloseTo(24, 0);
    }
    const bar = (await page.locator(".topbar").boundingBox())!;
    const g = (await group(page).boundingBox())!;
    expect(g.height).toBeLessThanOrEqual(bar.height - 2 * 6);
  });
}

test("icons only: one aria-hidden svg and no glyph characters", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await openEditor(page);
  for (const b of await group(page).getByRole("button").all()) {
    await expect(b.locator('svg[aria-hidden="true"]')).toHaveCount(1);
  }
  const text = await group(page).evaluate((el) => el.textContent ?? "");
  expect(text.trim()).toBe("");
});

test("the pressed one follows the choice, the page and storage", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await page.addInitScript(() => localStorage.removeItem("wf-theme"));
  await page.emulateMedia({ colorScheme: "light" });
  await openEditor(page);
  const pressed = () => group(page).locator('button[aria-pressed="true"]');
  await expect(pressed()).toHaveCount(1);
  await expect(pressed()).toHaveAttribute("aria-label", "System theme");
  await group(page).getByRole("button", { name: "Dark theme" }).click();
  await expect(pressed()).toHaveAttribute("aria-label", "Dark theme");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  expect(await page.evaluate(() => localStorage.getItem("wf-theme"))).toBe("dark");
  await group(page).getByRole("button", { name: "Light theme" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  expect(await page.evaluate(() => localStorage.getItem("wf-theme"))).toBe("light");
});

test("System follows the OS", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await page.addInitScript(() => localStorage.removeItem("wf-theme"));
  await page.emulateMedia({ colorScheme: "dark" });
  await openEditor(page);
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
});

for (const theme of THEMES) {
  test(`active and idle segments are told apart in ${theme}`, async ({ page }) => {
    await prepare(page, theme, VIEWPORTS[0]);
    await openEditor(page);
    const colours = await page.evaluate(() => {
      const a = (window as any).__a11y;
      const g = document.querySelector('[role="group"][aria-label="Theme"]') as HTMLElement;
      const rgb = (c: number[]) => `rgb(${Math.round(c[0])}, ${Math.round(c[1])}, ${Math.round(c[2])})`;
      const read = (el: Element) => ({ fg: rgb(a.effectiveFg(el)), bg: rgb(a.effectiveBg(el)) });
      return {
        active: read(g.querySelector('[aria-pressed="true"]')!),
        idle: read(g.querySelector('[aria-pressed="false"]')!),
        group: rgb(a.effectiveBg(g)),
      };
    });
    expect(colours.active.bg).not.toBe(colours.idle.bg);
    expect(contrast(colours.active.fg, colours.active.bg)).toBeGreaterThanOrEqual(4.5);
    expect(contrast(colours.idle.fg, colours.group)).toBeGreaterThanOrEqual(4.5);
    expect(contrast(colours.active.bg, colours.group)).toBeGreaterThanOrEqual(3);
  });
}

test("Tab reaches each segment in order and Space selects", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await openEditor(page);
  await group(page).getByRole("button").first().focus();
  await page.keyboard.press("Tab");
  await expect(group(page).getByRole("button", { name: "Dark theme" })).toBeFocused();
  await page.keyboard.press("Space");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.keyboard.press("Tab");
  await expect(group(page).getByRole("button", { name: "System theme" })).toBeFocused();
  const ring = await group(page).getByRole("button", { name: "System theme" }).evaluate((el) => {
    const cs = getComputedStyle(el);
    return { style: cs.outlineStyle, width: parseFloat(cs.outlineWidth) };
  });
  expect(ring.style).not.toBe("none");
  expect(ring.width).toBeGreaterThanOrEqual(2);
});
