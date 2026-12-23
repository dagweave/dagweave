import { test, expect } from "@playwright/test";
import { asNewOwner } from "./authed";

// F06: Team settings takes focus, closes on Escape and gives focus back to the menu
// that opened it, and Tab does not leave the panel.

test("Team settings closes on Escape and keeps Tab inside", async ({ context, page }) => {
  await asNewOwner(context, page, "Escape owner");
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Team settings", exact: true }).click();
  await expect(page.locator(".team-panel")).toBeVisible();
  const inside = () =>
    page.evaluate(() => document.querySelector(".team-panel")?.contains(document.activeElement) ?? false);
  expect(await inside()).toBe(true);
  for (let i = 0; i < 25; i++) {
    await page.keyboard.press("Tab");
    expect(await inside(), `Tab ${i + 1}`).toBe(true);
  }
  await page.keyboard.press("Escape");
  await expect(page.locator(".team-overlay")).toHaveCount(0);
});
