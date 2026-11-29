import { test, expect, type Page } from "@playwright/test";
import { asNewOwner } from "./authed";

// Team settings owns /settings/<pane>, so a refresh keeps the pane and Back closes it.

const path = (page: Page) => new URL(page.url()).pathname;

test("Team settings keeps its pane through a refresh, and Back closes it", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings path");
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Team settings", exact: true }).click();
  const panel = page.locator(".team-panel");
  await expect(panel).toBeVisible();
  expect(path(page)).toBe("/settings");

  await panel.locator(".team-nav-item", { hasText: "Groups" }).click();
  expect(path(page)).toBe("/settings/groups");

  await page.reload();
  await expect(panel.locator('.team-nav-item[aria-current="true"]', { hasText: "Groups" })).toBeVisible();

  // Switching panes replaced the entry, so one Back leaves settings altogether.
  await page.goBack();
  await expect(panel).toHaveCount(0);
  expect(path(page)).toBe("/");
});
