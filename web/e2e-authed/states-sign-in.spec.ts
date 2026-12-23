import { test, expect, type Page } from "@playwright/test";
import { PASSWORD, call, freshEmail, signIn, signOut, signUp } from "./authed";
import { totp } from "./totp";

// F17: Next, Verify and the resend link are pressable while idle, and an empty or
// malformed press says what is wrong next to the field instead of sitting dead.

test.beforeEach(() => test.setTimeout(60_000));

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];

function watchPosts(page: Page): string[] {
  const sent: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/api/")) sent.push(r.url());
  });
  return sent;
}

for (const vp of VIEWPORTS) {
  test(`an empty or malformed address is told so, and nothing is sent (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    const sent = watchPosts(page);
    await page.goto("/");
    const card = page.locator(".auth-card");
    await expect(card).toBeVisible({ timeout: 20_000 });
    const email = card.getByLabel("Email");
    const next = card.getByRole("button", { name: "Next" });

    // Idle and empty: pressable, and styled as unavailable-looking only by the opaque skin.
    await expect(next).toBeEnabled();
    await expect(next).toHaveCSS("opacity", "1");
    await next.click();
    await expect(email).toBeFocused();
    await expect(email).toHaveAttribute("aria-invalid", "true");
    const err = card.locator("#auth-email-error");
    await expect(err).toHaveAttribute("role", "alert");
    await expect(email).toHaveAccessibleDescription(await err.innerText());
    await expect(email).toHaveCSS("border-top-color", /./);

    // A malformed one gets a different message, still no request.
    const first = await err.innerText();
    await email.fill("not-an-address");
    await expect(card.locator("#auth-email-error")).toHaveCount(0);
    await next.click();
    await expect(card.locator("#auth-email-error")).not.toHaveText(first);
    await expect(email).toBeFocused();
    expect(sent).toEqual([]);

    // Editing clears it.
    await email.fill("a@b.co");
    await expect(card.locator("#auth-email-error")).toHaveCount(0);
    await expect(email).not.toHaveAttribute("aria-invalid", "true");
    const over = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(over).toBeLessThanOrEqual(0);
  });
}

test("dark theme keeps the idle button legible", async ({ page }) => {
  await page.goto("/");
  await page.evaluate(() => document.documentElement.setAttribute("data-theme", "dark"));
  const next = page.locator(".auth-card").getByRole("button", { name: "Next" });
  await expect(next).toBeEnabled();
  await expect(next).toHaveCSS("opacity", "1");
});

test("an empty password is named, focus lands on it after Next, and no request leaves", async ({ browser }) => {
  const ctx = await browser.newContext();
  const email = freshEmail("states-pw");
  await signUp(ctx.request, email);
  const page = await ctx.newPage();
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  await card.getByLabel("Email").fill(email);
  await card.getByRole("button", { name: "Next" }).click();
  const pw = card.getByLabel("Password");
  await expect(pw).toBeVisible({ timeout: 20_000 });
  await expect(pw).toBeFocused();

  const sent = watchPosts(page);
  const signInBtn = card.getByRole("button", { name: "Sign in" });
  await expect(signInBtn).toBeEnabled();
  await signInBtn.click();
  await expect(pw).toBeFocused();
  await expect(pw).toHaveAttribute("aria-invalid", "true");
  await expect(card.locator("#auth-password-error")).toHaveAttribute("role", "alert");
  await expect(pw).toHaveAccessibleDescription(await card.locator("#auth-password-error").innerText());
  expect(sent).toEqual([]);
  await pw.fill("x");
  await expect(card.locator("#auth-password-error")).toHaveCount(0);
  await ctx.close();
});

test("an empty code on the MFA step is named, focused, and not sent", async ({ browser }) => {
  const ctx = await browser.newContext();
  const email = freshEmail("states-mfa");
  await signUp(ctx.request, email);
  await signIn(ctx.request, email);
  const { secret } = await call<{ secret: string }>(ctx.request, "post", "/api/auth/mfa/totp/enroll", {});
  await call(ctx.request, "post", "/api/auth/mfa/totp/confirm", { code: totp(secret) });
  await signOut(ctx.request);

  const page = await ctx.newPage();
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  await card.getByLabel("Email").fill(email);
  await card.getByRole("button", { name: "Next" }).click();
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Sign in" }).click();
  const code = card.getByLabel("Authentication code");
  await expect(code).toBeVisible({ timeout: 20_000 });

  const sent = watchPosts(page);
  const verify = card.getByRole("button", { name: "Verify" });
  await expect(verify).toBeEnabled();
  await code.focus();
  await verify.click();
  await expect(code).toBeFocused();
  await expect(code).toHaveAttribute("aria-invalid", "true");
  await expect(card.locator("#auth-code-error")).toHaveAttribute("role", "alert");
  expect(sent).toEqual([]);
  await ctx.close();
});
