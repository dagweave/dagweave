import { test, expect } from "@playwright/test";
import { PASSWORD, freshEmail } from "./verify";

// With mail on, creating an account ends on the Check your email card. That card, like the
// password reset and invite cards, is not the place for the product sentence and the docs link.
test("the Check your email card has neither the sentence nor the docs link", async ({ page }) => {
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  await expect(card.locator(".auth-intro")).toBeVisible();
  await expect(card.getByRole("link", { name: "Read the docs" })).toHaveCount(1);
  await card.getByRole("tab", { name: "Sign up" }).click();
  await card.getByLabel("Email").fill(freshEmail("docs-card"));
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Create account" }).click();
  await expect(card.getByRole("heading", { name: "Check your email" })).toBeVisible({ timeout: 20_000 });
  await expect(card.locator(".auth-intro")).toHaveCount(0);
  await expect(card.getByRole("link", { name: "Read the docs" })).toHaveCount(0);
});
