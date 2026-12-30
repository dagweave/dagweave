import { test, expect } from "@playwright/test";
import { PASSWORD, freshEmail, signOut, signUp } from "./authed";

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

// The same screen answers whether or not the address was taken, so it may not say an account was made.
test("signing up with an address that already has a password asks them to sign in", async ({ context, page }) => {
  const email = freshEmail("taken");
  await signUp(context.request, email);
  await signOut(context.request);
  await page.goto("/");
  const card = page.locator(".auth-card");
  await card.getByRole("tab", { name: "Sign up" }).click();
  await card.getByLabel("Email").fill(email);
  await card.getByLabel("Password").fill(`${PASSWORD}-other`);
  await card.getByRole("button", { name: "Create account" }).click();
  await expect(card.getByRole("heading", { name: "Now sign in" })).toBeVisible({ timeout: 20_000 });
  await expect(card).toContainText("If you already had an account, sign in with its password.");
  await expect(card).not.toContainText("Account created");
});
