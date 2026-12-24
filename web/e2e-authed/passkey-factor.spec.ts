import { test, expect, type Page } from "@playwright/test";
import {
  apiFetch,
  asNewOwner,
  bucketFor,
  freshEmail,
  PASSWORD,
  signOut,
  signUp,
} from "./authed";
import { totp } from "./totp";

// Password-only login, and whether the server stopped at the step-up.
async function loginGated(
  request: import("@playwright/test").APIRequestContext,
  email: string,
): Promise<{ gated: boolean; pendingToken?: string }> {
  const res = await apiFetch(
    request,
    "post",
    "/api/auth/login",
    { email, password: PASSWORD },
    bucketFor(email),
  );
  expect(res.status()).toBe(200);
  const body = (await res.json()) as { mfaRequired?: boolean; pendingToken?: string };
  return { gated: body.mfaRequired ?? false, pendingToken: body.pendingToken };
}

// Passkeys count as a second factor ("a laptop or phone unlock"). The panel
// rendering its rows does not show that the server treats them as a factor.
//
// The assertion that matters is the server one, the same shape mfa-recovery.spec.ts
// uses: once a factor is enrolled, password alone must stop at the step-up. A panel
// that lists a passkey while login waves the password through looks identical from
// the screen, and it is the difference between a second factor and a decoration.

// Chromium's virtual authenticator. Without one the browser has no credential to create and the enrol
// ceremony hangs and does not fail.
async function attachDevice(page: Page): Promise<void> {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
}

test("a passkey is a real second factor, not a row in a list", async ({
  context,
  page,
}) => {
  const { email } = await asNewOwner(context, page, "Holds a passkey");

  await attachDevice(page);
  await page.getByLabel("Account menu").click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Security" }).click();
  const panel = page.locator(".mfa-passkeys");
  await expect(panel).toBeVisible();

  const form = panel.locator(".workflow-rename");
  await form.locator("input").fill("This laptop");
  await form.getByRole("button", { name: "Add a passkey" }).click();

  // The server having the credential is the completion signal, and waiting for it
  // makes this deterministic. Waiting on .name-input does not work: it is the
  // editor's own field sitting behind the modal and is already visible, so the wait
  // returns instantly and the next assertion races the ceremony.
  await expect
    .poll(
      async () => {
        const res = await apiFetch(
          context.request,
          "get",
          "/api/auth/mfa/webauthn/credentials",
        );
        if (res.status() !== 200) return -1;
        const listed = (await res.json()) as unknown;
        const rows = Array.isArray(listed)
          ? listed
          : ((listed as { credentials?: unknown[] }).credentials ?? []);
        return rows.length;
      },
      { message: "the panel said it added a passkey and the server never got one" },
    )
    .toBeGreaterThan(0);

  await signOut(context.request);
  const subject = await loginGated(context.request, email);
  expect(
    subject.gated,
    "a passkey was enrolled and the password still signed in on its own",
  ).toBe(true);
  expect(subject.pendingToken, "the step-up handed back no token to finish with").toBeTruthy();

  // The control, on a second account that enrolled nothing. Without it a server
  // that gated every login would pass the assertion above while proving nothing
  // about the passkey.
  const bare = freshEmail("nofactor");
  await signUp(context.request, bare);
  await signOut(context.request);
  const control = await loginGated(context.request, bare);
  expect(control.gated, "the server gates a password even with no factor enrolled").toBe(false);
});

// Enrols a passkey through the panel and waits for the server to hold it.
async function addPasskeyThroughPanel(
  page: Page,
  request: import("@playwright/test").APIRequestContext,
): Promise<void> {
  await attachDevice(page);
  await openSecurity(page);
  const form = page.locator(".mfa-passkeys .workflow-rename");
  await form.locator("input").fill("This laptop");
  // The panel answers a saved passkey with window.location.reload() (App.tsx onChanged).
  // A page.reload() issued while that navigation is under way is cancelled with
  // net::ERR_ABORTED, which is the flake at four workers: the server holds the
  // credential a moment before the page reloads itself. The marker lives in the old
  // document only, so its absence says the reload happened, and load says it finished.
  await page.evaluate(() => ((window as unknown as { __beforeReload?: boolean }).__beforeReload = true));
  await form.getByRole("button", { name: "Add a passkey" }).click();
  await expect.poll(() => passkeyCount(request)).toBeGreaterThan(0);
  await page.waitForFunction(() => !(window as unknown as { __beforeReload?: boolean }).__beforeReload);
  await page.waitForLoadState("load");
}

async function openSecurity(page: Page) {
  await page.getByLabel("Account menu").click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Security" }).click();
  return page.getByRole("dialog", { name: "Security" });
}

async function passkeyCount(request: import("@playwright/test").APIRequestContext) {
  const res = await apiFetch(request, "get", "/api/auth/mfa/webauthn/credentials");
  if (res.status() !== 200) return -1;
  const listed = (await res.json()) as unknown;
  return (Array.isArray(listed) ? listed : ((listed as { credentials?: unknown[] }).credentials ?? [])).length;
}

// A passkey turns two-factor on with no authenticator app, so the panel must not
// ask for an app code and then call whatever was typed wrong.
test("a passkey-only account is offered an app, not asked for its code", async ({ context, page }) => {
  await asNewOwner(context, page, "Passkey only");
  await addPasskeyThroughPanel(page, context.request);

  await page.reload();
  const panel = await openSecurity(page);
  await expect(panel.getByPlaceholder("Current code to turn off")).toHaveCount(0);
  await expect(panel).toContainText("on, with your passkeys");

  await panel.getByRole("button", { name: "Add an authenticator app" }).click();
  const secret = (await panel.locator(".mfa-secret code").innerText()).trim();
  await panel.locator("input[autocomplete='one-time-code']").fill(totp(secret));
  await panel.getByRole("button", { name: "Confirm" }).click();
  await expect(panel.locator(".mfa-recovery-code").first()).toBeVisible({ timeout: 15_000 });
});

test("a passkey-only account can turn two-factor off", async ({ context, page }) => {
  const { email } = await asNewOwner(context, page, "Passkey off");
  await addPasskeyThroughPanel(page, context.request);

  await page.reload();
  const panel = await openSecurity(page);
  await panel.getByRole("button", { name: "Turn off two-factor" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Turn off" }).click();
  await expect.poll(() => passkeyCount(context.request)).toBe(0);

  await signOut(context.request);
  expect((await loginGated(context.request, email)).gated, "two-factor stayed on").toBe(false);
});
