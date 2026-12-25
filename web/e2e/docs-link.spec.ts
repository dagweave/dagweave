import { test, expect } from "@playwright/test";

// The gear menu links to the reference documentation. It opens a new tab and
// carries the docs host. The host is the part worth pinning: a link that
// becomes internal or points at a staging origin is worse than a missing one,
// because it looks like it works.

test("the avatar menu offers Help, which is the documentation, and it leaves the app", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();

  await page.getByRole("button", { name: "Account menu" }).click();
  const docs = page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Help", exact: true });
  await expect(docs).toBeVisible();

  // target=_blank without rel=noreferrer hands the opened page a window.opener
  // it can navigate, so both halves are checked.
  await expect(docs).toHaveAttribute("target", "_blank");
  await expect(docs).toHaveAttribute("rel", "noreferrer");
  await expect(docs).toHaveAttribute("href", "https://docs.dagweave.com/");
});
