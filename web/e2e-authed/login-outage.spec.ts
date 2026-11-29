import { test, expect, type Page } from "@playwright/test";
import { PASSWORD, freshEmail } from "./authed";

// A sign-in the server couldn't check is not a wrong password. The failures are
// faked in the browser because the memory store this API runs on can't fail a
// read; api/mounted_identity_outage_test.go is where the server is held to them.

// The start of COULD_NOT_CHECK in web/src/AuthScreen.tsx.
const COULD_NOT_CHECK = "Something went wrong on our side, not with what you typed.";
const WRONG_PASSWORD = "Incorrect email or password.";

const outageBody = JSON.stringify({
  error: "sign-in isn't working on our side right now, Try again in a minute",
});

// Every sign-in call here is answered in the browser. Loopback shares one login budget with every spec after this file.
async function atPasswordStep(page: Page, email: string) {
  await page.route("**/api/auth/discover", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: '{"method":"password"}' }),
  );
  await page.goto("/");
  const card = page.locator(".auth-card");
  await expect(card).toBeVisible({ timeout: 20_000 });
  await card.getByLabel("Email").fill(email);
  await card.getByRole("button", { name: "Next" }).click();
  await expect(card.getByLabel("Password")).toBeVisible({ timeout: 20_000 });
  await card.getByLabel("Password").fill(PASSWORD);
  return card;
}

// A password that checked out and now wants a second factor, without enrolling one.
async function atCodeStep(page: Page, email: string) {
  await page.route("**/api/auth/login", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: '{"mfaRequired":true,"pendingToken":"pending-e2e"}',
    }),
  );
  const card = await atPasswordStep(page, email);
  await card.getByRole("button", { name: "Sign in" }).click();
  await expect(page.locator(".auth-card").getByLabel("Authentication code")).toBeVisible({ timeout: 20_000 });
  return page.locator(".auth-card");
}

test("a login the server couldn't check doesn't call the password wrong", async ({ page }) => {
  await page.route("**/api/auth/login", (route) =>
    route.fulfill({ status: 503, contentType: "application/json", body: outageBody }),
  );
  const card = await atPasswordStep(page, freshEmail("outage"));
  await card.getByRole("button", { name: "Sign in" }).click();

  const error = card.locator(".modal-error");
  await expect(error).toContainText(COULD_NOT_CHECK, { timeout: 20_000 });
  await expect(error).not.toContainText(WRONG_PASSWORD);
});

test("a proxy's error page reads the same way, not as its status line", async ({ page }) => {
  await page.route("**/api/auth/login", (route) =>
    route.fulfill({ status: 502, contentType: "text/html", body: "<html><body><h1>502 Bad Gateway</h1></body></html>" }),
  );
  const card = await atPasswordStep(page, freshEmail("gateway"));
  await card.getByRole("button", { name: "Sign in" }).click();

  const error = card.locator(".modal-error");
  await expect(error).toContainText(COULD_NOT_CHECK, { timeout: 20_000 });
  await expect(error).not.toContainText("502");
});

test("a code the server couldn't check doesn't call the code wrong", async ({ page }) => {
  await page.route("**/api/auth/login/mfa", (route) =>
    route.fulfill({ status: 503, contentType: "application/json", body: outageBody }),
  );
  const card = await atCodeStep(page, freshEmail("codeoutage"));
  await card.getByLabel("Authentication code").fill("123456");
  await card.getByRole("button", { name: "Verify" }).click();

  const error = card.locator(".modal-error");
  await expect(error).toContainText(COULD_NOT_CHECK, { timeout: 20_000 });
  await expect(error).not.toContainText("didn't match");
});

test("a passkey the server couldn't check doesn't call the passkey wrong", async ({ page }) => {
  await page.route("**/api/auth/login/mfa/webauthn/begin", (route) =>
    route.fulfill({ status: 503, contentType: "application/json", body: outageBody }),
  );
  const card = await atCodeStep(page, freshEmail("passkeyoutage"));
  await card.getByRole("button", { name: "Use a passkey" }).click();

  const error = card.locator(".modal-error");
  await expect(error).toContainText(COULD_NOT_CHECK, { timeout: 20_000 });
  await expect(error).not.toContainText("couldn't be verified");
});

test("a wrong password still says the password was wrong", async ({ page }) => {
  await page.route("**/api/auth/login", (route) =>
    route.fulfill({ status: 401, contentType: "application/json", body: '{"error":"unauthorized"}' }),
  );
  const card = await atPasswordStep(page, freshEmail("wrongpassword"));
  await card.getByRole("button", { name: "Sign in" }).click();

  await expect(card.locator(".modal-error")).toContainText(WRONG_PASSWORD, { timeout: 20_000 });
});
