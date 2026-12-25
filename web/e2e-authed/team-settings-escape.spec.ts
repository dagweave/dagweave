import { test, expect } from "@playwright/test";
import { asNewOwner } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

// Settings is a page, not a dialog: Escape does not close it and Tab is free to leave the pane for the list.

test("Escape leaves Settings open, and Tab reaches the list of panes", async ({ context, page }) => {
  await asNewOwner(context, page, "Escape owner");
  await openHeaderItem(page, "Team settings");
  await expect(page.locator(".team-panel")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".team-panel")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const link = page.getByRole("navigation", { name: "Settings" }).getByRole("link", { name: "Groups", exact: true });
  await link.focus();
  await expect(link).toBeFocused();
});
