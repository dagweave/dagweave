import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";

// F06: the Workflows modal and the node config dialog take focus, trap Tab, and close
// on Escape, with focus returning to what opened them. Both viewports, both themes.

async function openWorkflows(page: Page) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await expect(page.locator(".ws-overlay")).toBeVisible();
}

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

      test("Workflows takes focus, closes on Escape and hands focus back", async ({ page }) => {
        await openEditor(page);
        await openWorkflows(page);
        expect(await inside(page, ".ws-panel")).toBe(true);
        await page.keyboard.press("Escape");
        await expect(page.locator(".ws-overlay")).toHaveCount(0);
        await expect(page.getByRole("button", { name: "Workflow menu" })).toBeFocused();
      });

      test("Workflows closes on Escape when its list failed to load", async ({ page }) => {
        await page.route("**/api/workflows", (route) =>
          route.request().method() === "GET" ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fallback(),
        );
        await openEditor(page);
        await openWorkflows(page);
        await page.keyboard.press("Escape");
        await expect(page.locator(".ws-overlay")).toHaveCount(0);
      });

      test("Tab and Shift+Tab never leave the Workflows panel", async ({ page }) => {
        await openEditor(page);
        await openWorkflows(page);
        for (let i = 0; i < 25; i++) {
          await page.keyboard.press("Tab");
          expect(await inside(page, ".ws-panel"), `Tab ${i + 1}`).toBe(true);
        }
        for (let i = 0; i < 25; i++) {
          await page.keyboard.press("Shift+Tab");
          expect(await inside(page, ".ws-panel"), `Shift+Tab ${i + 1}`).toBe(true);
        }
      });

      test("a press that starts in the Workflows panel and ends on the overlay keeps it open", async ({ page }) => {
        await openEditor(page);
        await openWorkflows(page);
        const panel = (await page.locator(".ws-panel").boundingBox())!;
        await page.mouse.move(panel.x + panel.width / 2, panel.y + 20);
        await page.mouse.down();
        await page.mouse.move(2, 2, { steps: 4 });
        await page.mouse.up();
        await expect(page.locator(".ws-overlay")).toBeVisible();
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
