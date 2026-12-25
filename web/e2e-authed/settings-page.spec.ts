import { test, expect, type Page } from "@playwright/test";
import { asNewOwner } from "./authed";

// L5: one Settings page with a list of panes on the left, replacing the gear menu's pile of dialogs.

const list = (page: Page) => page.getByRole("navigation", { name: "Settings" });
const path = (page: Page) => new URL(page.url()).pathname;

test("the avatar menu has one Settings item in place of the separate dialogs", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings menu");
  await page.getByRole("button", { name: "Account menu" }).click();
  const menu = page.locator(".tb-dropdown");
  await expect(menu.getByRole("menuitem", { name: "Settings", exact: true })).toBeVisible();
  for (const gone of ["Team settings", "Security", "API tokens", "Audit log", "Resources", "Git integration", "Clusters", "Setup"]) {
    await expect(menu.getByRole("menuitem", { name: gone, exact: true }), gone).toHaveCount(0);
  }
});

test("the list names every pane, with Notifications first-level, and opens on People", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings list");
  await page.getByRole("button", { name: "Account menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Settings", exact: true }).click();
  expect(path(page)).toBe("/settings");
  for (const name of ["People", "Notifications", "Groups", "Clusters", "Live objects", "Git", "Security", "API tokens", "Audit log"]) {
    await expect(list(page).getByRole("link", { name, exact: true }), name).toBeVisible();
  }
  await list(page).getByRole("link", { name: "Notifications", exact: true }).click();
  expect(path(page)).toBe("/settings/notifications");
  await list(page).getByRole("link", { name: "Live objects", exact: true }).click();
  expect(path(page)).toBe("/settings/clusters/live");
  await page.getByRole("button", { name: "Back to the editor" }).click();
  await expect(list(page)).toHaveCount(0);
});

test("a deep link to a pane the account may not open says what role it needs", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings denied");
  await page.goto("/settings/setup");
  const denied = page.locator(".settings-denied");
  await expect(denied).toBeVisible();
  await expect(denied.getByRole("link")).toBeVisible();
  await expect(list(page).getByRole("link", { name: "Setup", exact: true })).toHaveCount(0);
});

test("the old /resources path opens the live objects pane", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings resources");
  await page.goto("/resources");
  await expect(list(page).getByRole("link", { name: "Live objects", exact: true })).toHaveAttribute("aria-current", "page");
});
