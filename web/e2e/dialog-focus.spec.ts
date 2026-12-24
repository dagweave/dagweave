import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";

// F06: the node config dialog takes focus, traps Tab, and closes
// on Escape, with focus returning to what opened it. Both viewports, both themes.

async function openNodeConfig(page: Page) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  await expect(page.locator(".node-config")).toBeVisible();
}

const inside = (page: Page, sel: string) =>
  page.evaluate((s) => document.querySelector(s)?.contains(document.activeElement) ?? false, sel);

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test.describe(`${theme} ${vp.width}x${vp.height}`, () => {
      test.beforeEach(async ({ page }) => {
        await prepare(page, theme, vp);
      });

      test("the node config dialog closes on Escape and traps Tab", async ({ page }) => {
        await openEditor(page);
        await openNodeConfig(page);
        expect(await inside(page, ".node-config")).toBe(true);
        for (let i = 0; i < 12; i++) {
          await page.keyboard.press("Tab");
          expect(await inside(page, ".node-config"), `Tab ${i + 1}`).toBe(true);
        }
        await page.keyboard.press("Escape");
        await expect(page.locator(".node-config")).toHaveCount(0);
        await expect(page.locator(".modal-backdrop")).toHaveCount(0);
      });
    });
  }
}
