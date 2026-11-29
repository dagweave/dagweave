import { test, expect } from "@playwright/test";
import { PASSWORD, freshEmail, signUp } from "./authed";

// The login screen asks for an address, then either a password or nothing at all
// because the answer is Google. Every other suite signs in through POST
// /api/auth/login and never touches the form, so without this the two-step screen
// could break completely and the other specs would still pass. It is a user's
// first contact with the product.

test("an ordinary address is asked for a password on the second step", async ({ browser }) => {
  const ctx = await browser.newContext();
  const email = freshEmail("twostep");
  await signUp(ctx.request, email);

  const page = await ctx.newPage();
  await page.goto("/");

  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });

  // Step one asks for the address and nothing else.
  await expect(card.getByLabel("Password")).toHaveCount(0);
  await card.getByLabel("Email").fill(email);
  await expect(card.getByRole("button", { name: "Next" })).toBeVisible();
  await card.getByRole("button", { name: "Next" }).click();

  // Step two is the password box, and the button says what it does.
  await expect(card.getByLabel("Password")).toBeVisible({ timeout: 20_000 });
  await expect(card.getByRole("button", { name: "Sign in" })).toBeVisible();

  // After the second step the password still signs you in.
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Sign in" }).click();
  await expect(page.locator(".auth-card")).toHaveCount(0, { timeout: 20_000 });
  await ctx.close();
});

test("editing the address takes the password box away again", async ({ browser }) => {
  const ctx = await browser.newContext();
  const email = freshEmail("twostepedit");
  await signUp(ctx.request, email);

  const page = await ctx.newPage();
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });

  await card.getByLabel("Email").fill(email);
  await card.getByRole("button", { name: "Next" }).click();
  await expect(card.getByLabel("Password")).toBeVisible({ timeout: 20_000 });

  // A second address may use a different way in, so the answer to the first cannot stand.
  await card.getByLabel("Email").fill("someone-else@example.com");
  await expect(card.getByLabel("Password")).toHaveCount(0);
  await expect(card.getByRole("button", { name: "Next" })).toBeVisible();
  await ctx.close();
});

test("a box with a Google client offers Continue with Google on the first step", async ({ browser }) => {
  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  await page.goto("/");

  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  const google = card.getByRole("link", { name: "Continue with Google" });
  await expect(google).toBeVisible();
  await expect(google).toHaveAttribute("href", /\/api\/auth\/google$/);
  await ctx.close();
});
