import { test, expect } from "@playwright/test";
import { CLOSED_API_ORIGIN } from "./closed";

// Signup is closed, so there is no live signup tab. The screen a stranger reaches
// has to say where to go instead, and the route behind the old tab has to be gone
// and not just hidden.
test("the login screen offers no signup and points at an admin", async ({ page, request }) => {
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card.getByRole("button", { name: "Next" })).toBeVisible({ timeout: 30_000 });

  await expect(page.getByRole("tablist")).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "Sign up" })).toHaveCount(0);
  await expect(card).not.toContainText(/sign up|create account/i);

  const pointer = card.locator(".auth-waitlist");
  await expect(pointer).toBeVisible();
  await expect(pointer).toContainText("Ask an admin of this dagweave for an invite.");
  await expect(pointer.getByRole("link")).toHaveCount(0);

  const signup = await request.post(`${CLOSED_API_ORIGIN}/api/auth/signup`, {
    headers: { "X-Requested-With": "XMLHttpRequest" },
    data: { email: "stranger@dagweave.test", password: "correct-horse-battery" },
  });
  expect(signup.status(), "the signup route still answers").toBe(404);
});
