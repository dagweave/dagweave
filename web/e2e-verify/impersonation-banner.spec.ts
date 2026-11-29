import { test, expect } from "@playwright/test";
import { apiFetch, call, freshEmail, waitForLink, PASSWORD, signUp, tokenFrom } from "./verify";
import { totp } from "../e2e-authed/totp";

// The banner is the only thing on screen that tells a support person they are not
// themselves. api/ has tests for what a superadmin may and may not do
// while acting as somebody else; rendering the banner needs a verified superadmin,
// and an ADMIN_EMAILS address is created unverified (api/auth.go). This pair can
// verify one, so it can.
//
// Without the banner somebody acts as a user with nothing saying so, and the
// only way back is clearing a cookie.
const SUPERADMIN = "superadmin@dagweave.test";

test("a superadmin acting as somebody else is told so, and can stop", async ({
  context,
  page,
}) => {
  test.setTimeout(240_000);

  // The person being acted upon, and their id, which is what impersonation takes.
  // There is no admin user-search route, so read it from their own session first.
  // Verify first, because on this pair login itself refuses an unverified address
  // (api/auth.go's login: `if s.verificationOn() && !u.EmailVerified`). That is
  // the walk a real user does on their first day, and it is the only way
  // to hold a session long enough to read an id.
  const target = freshEmail("actedupon");
  await signUp(context.request, target);
  await page.goto(`/verify?token=${encodeURIComponent(tokenFrom(await waitForLink(target)))}`);
  await expect(page.locator("body")).not.toContainText(/invalid|expired/i, { timeout: 20_000 });
  await call(context.request, "post", "/api/auth/login", { email: target, password: PASSWORD });
  const targetUserId = (await call<{ id: string }>(context.request, "get", "/api/auth/me")).id;
  expect(targetUserId, "the account to act as has no id").toBeTruthy();

  // The superadmin. A second signup for an address that already exists answers 200
  // and mails a reset link instead, so a retry is not an error worth reading.
  await apiFetch(context.request, "post", "/api/auth/signup", {
    email: SUPERADMIN,
    password: PASSWORD,
  });

  // The verification walk, which is the whole reason this suite exists. Until it
  // happens isSuperadmin refuses on !u.EmailVerified and every admin route answers
  // a bare 404 that looks exactly like a route that was never mounted.
  const verifyLink = await waitForLink(SUPERADMIN);
  expect(verifyLink, "no verification link reached the mailer for the admin").toContain("token=");
  await page.goto(`/verify?token=${encodeURIComponent(tokenFrom(verifyLink))}`);
  await expect(page.locator("body")).not.toContainText(/invalid|expired/i, { timeout: 20_000 });

  await call(context.request, "post", "/api/auth/login", { email: SUPERADMIN, password: PASSWORD });
  const admin = await call<{ emailVerified: boolean }>(context.request, "get", "/api/auth/me");
  expect(admin.emailVerified, "the admin is still unverified, so it holds no admin surface").toBe(true);

  // Impersonation needs a second factor and says so, with no fallback to
  // the password.
  const { secret } = await call<{ secret: string }>(
    context.request,
    "post",
    "/api/auth/mfa/totp/enroll",
    {},
  );
  await call(context.request, "post", "/api/auth/mfa/totp/confirm", { code: totp(secret) });

  await call(context.request, "post", "/api/admin/impersonate", {
    targetUserId,
    mfaCode: totp(secret),
  });

  await page.goto("/");

  // Both names, because either alone is ambiguous. "You are acting as somebody"
  // without saying who is not a safety rail, and a target address with no admin
  // beside it reads like the account you signed into.
  const banner = page.locator(".impersonation-banner");
  await expect(banner).toBeVisible({ timeout: 30_000 });
  await expect(banner).toContainText(target);
  await expect(banner).toContainText(SUPERADMIN);
  await expect(banner).toContainText(/\d+ min left/);

  // The way out has to work, or the rail is a label.
  await banner.getByRole("button", { name: /stop impersonating/i }).click();
  await expect(page.locator(".impersonation-banner")).toHaveCount(0, { timeout: 30_000 });

  // And the server has to agree. A banner that hid itself while the session kept
  // impersonating would be the worst of both.
  const back = await call<{ email: string }>(context.request, "get", "/api/auth/me");
  expect(back.email, "the banner went away and the session is still somebody else").toBe(SUPERADMIN);
});
