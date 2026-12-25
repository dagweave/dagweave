import { test, expect, type Page } from "@playwright/test";
import { asNewOwner } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

// Settings is a page at /settings/<pane>, so a refresh keeps the pane and Back leaves it.

const path = (page: Page) => new URL(page.url()).pathname;
const list = (page: Page) => page.getByRole("navigation", { name: "Settings" });

test("Settings keeps its pane through a refresh, and Back leaves it", async ({ context, page }) => {
  await asNewOwner(context, page, "Settings path");
  await openHeaderItem(page, "Team settings");
  await expect(page.locator(".team-panel")).toBeVisible();
  expect(path(page)).toBe("/settings/people");

  await list(page).getByRole("link", { name: "Groups", exact: true }).click();
  expect(path(page)).toBe("/settings/groups");

  await page.reload();
  await expect(list(page).getByRole("link", { name: "Groups", exact: true })).toHaveAttribute("aria-current", "page");

  // Switching panes replaced the entry, so one Back leaves settings altogether.
  await page.goBack();
  await expect(list(page)).toHaveCount(0);
  expect(path(page)).toBe("/");
});
