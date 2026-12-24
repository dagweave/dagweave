import { test, expect } from "@playwright/test";
import { PASSWORD, freshEmail } from "./authed";

// With no mail to wait for, Create account signs the new person in with what
// they just typed.
test("creating an account with mail off lands in the app", async ({ browser }) => {
  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  await page.goto("/");

  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  await card.getByRole("tab", { name: "Sign up" }).click();
  await card.getByLabel("Email").fill(freshEmail("uisignup"));
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Create account" }).click();

  await expect(page.locator(".auth-card")).toHaveCount(0, { timeout: 20_000 });
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
  await ctx.close();
});
