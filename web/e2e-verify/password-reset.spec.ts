import { test, expect } from "@playwright/test";
import { apiFetch, freshEmail, waitForLink, PASSWORD, signUp, tokenFrom } from "./verify";

// A user who forgot their password, all the way through the screen they use.
//
// Go tests cover the endpoints: the flow, both rate limits, a mixed-case
// address, a host we never claimed. None of them opens /reset, because without
// MAIL_LOG_FILE the token only reaches the server's log.
//
// Being locked out is the whole failure. If the link is wrong, the page posts the
// wrong thing, or the new password does not take, the user has no way back
// and nothing tells them why.
const NEW_PASSWORD = "e2e-verify-password-2";

test("a forgotten password can be reset from the emailed link, and the new one works", async ({
  context,
  page,
}) => {
  test.setTimeout(180_000);
  const email = freshEmail("resetme");
  await signUp(context.request, email);

  const asked = await apiFetch(context.request, "post", "/api/auth/password/reset-request", { email });
  expect(asked.status(), "the reset route is not mounted on this server").toBeLessThan(300);

  // Read the link the user would have received and do not build one, so a
  // change to how the server writes it fails here instead of being mirrored.
  const link = await waitForLink(email);
  expect(link, "no reset link reached the mailer, so nothing was sent to open").toContain("token=");
  const token = tokenFrom(link);
  expect(token, "the link carries token= with nothing after it").not.toBe("");

  await page.goto(`/reset?token=${encodeURIComponent(token)}`);
  // One field, and a submit that stays disabled under eight characters. Read off
  // app/reset/page.tsx: filling every password input it can find and clicking a
  // button matched by a loose regex submits nothing and fails two steps later
  // looking like a server bug.
  const field = page.locator('input[type="password"]');
  await expect(field).toBeVisible({ timeout: 20_000 });
  await field.fill(NEW_PASSWORD);
  const submit = page.getByRole("button", { name: "Reset password" });
  await expect(submit).toBeEnabled();
  await submit.click();

  // The page says so before anything else is worth checking.
  await expect(page.locator(".auth-hint")).toContainText("Your password has been reset", {
    timeout: 20_000,
  });

  // What is on screen is a claim the page can make alone. The proof is the new
  // password opening the account, which is the only part the user cares about.
  const withNew = await apiFetch(context.request, "post", "/api/auth/login", {
    email,
    password: NEW_PASSWORD,
  });
  expect(
    withNew.status(),
    `the page took the reset and the new password does not work: ${await withNew.text()}`,
  ).toBe(200);

  // And the old one has to stop working, or nothing moved.
  const withOld = await apiFetch(context.request, "post", "/api/auth/login", {
    email,
    password: PASSWORD,
  });
  expect(withOld.status(), "the old password still opens the account after a reset").not.toBe(200);
});

// Reset links are short-lived and often opened late, so a spent one has to lead somewhere.
test("a spent reset link sends the reader back to ask for a new one", async ({ page }) => {
  await page.goto("/reset?token=notarealtoken");
  await page.locator('input[type="password"]').fill(NEW_PASSWORD);
  await page.getByRole("button", { name: "Reset password" }).click();
  await expect(page.locator(".modal-error")).toContainText("expired or was already used", {
    timeout: 20_000,
  });
  await page.getByRole("link", { name: "Request a new one" }).click();
  // These servers only log their mail, so asking says nothing can be sent.
  await expect(page.locator(".auth-card")).toContainText("This server can't send email");
  await expect(page.getByRole("button", { name: "Send reset link" })).toHaveCount(0);
});
