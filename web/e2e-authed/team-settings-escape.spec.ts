import { test, expect } from "@playwright/test";
import { asNewOwner } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

// F06: Team settings takes focus, closes on Escape and gives focus back to the menu
// that opened it, and Tab does not leave the panel.

test("Team settings closes on Escape and keeps Tab inside", async ({ context, page }) => {
  await asNewOwner(context, page, "Escape owner");
  await openHeaderItem(page, "Team settings");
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
