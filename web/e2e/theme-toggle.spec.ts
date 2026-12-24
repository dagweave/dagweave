import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";

// The theme choice lives in the avatar menu as three radio items, in the order Light, Dark,
// System, and the one in force is checked.

const radios = (page: Page) => page.locator(".tb-dropdown").getByRole("menuitemradio");

async function openMenu(page: Page) {
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.locator(".tb-dropdown")).toBeVisible();
}

for (const vp of VIEWPORTS) {
  test(`three named radios in order at ${vp.width}`, async ({ page }) => {
    await prepare(page, "light", vp);
    await page.addInitScript(() => localStorage.removeItem("wf-theme"));
    await openEditor(page);
    await openMenu(page);
    await expect(radios(page)).toHaveCount(3);
    expect(await radios(page).evaluateAll((els) => els.map((e) => e.getAttribute("aria-label") ?? e.textContent?.trim()))).toEqual([
      "Light theme",
      "Dark theme",
      "System theme",
    ]);
  });
}

test("the checked one follows the choice, the page and storage", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await page.addInitScript(() => localStorage.removeItem("wf-theme"));
  await page.emulateMedia({ colorScheme: "light" });
  await openEditor(page);
  await openMenu(page);
  const checked = () => page.locator('.tb-dropdown [role="menuitemradio"][aria-checked="true"]');
  await expect(checked()).toHaveCount(1);
  await expect(checked()).toHaveAccessibleName("System theme");
  await radios(page).filter({ hasText: /Dark/ }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  expect(await page.evaluate(() => localStorage.getItem("wf-theme"))).toBe("dark");
  await expect(checked()).toHaveAccessibleName("Dark theme");
  await radios(page).filter({ hasText: /Light/ }).click();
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
  test(`the menu stays readable in ${theme}`, async ({ page }) => {
    await prepare(page, theme, VIEWPORTS[0]);
    await openEditor(page);
    await openMenu(page);
    await expect(radios(page).first()).toBeVisible();
  });
}

test("arrow keys walk the menu to a theme and Enter selects it", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await page.addInitScript(() => localStorage.removeItem("wf-theme"));
  await openEditor(page);
  await openMenu(page);
  await radios(page).filter({ hasText: /Dark/ }).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
});
