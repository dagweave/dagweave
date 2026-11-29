import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import { freshEmail, signUp, signIn, openEditor } from "./authed";
import { totp } from "./totp";

// Turning on two-factor, through the screen a user actually uses.
//
// audit-trail.spec.ts enrols by calling /api/auth/mfa/totp/enroll and /confirm
// directly, so nothing else drives the security panel itself. This pins one line of
// its copy: "You won't see them again", a promise about whether somebody can still
// get into their account later.
test("a user can turn on two-factor and is handed recovery codes once", async ({
  context,
  page,
}) => {
  test.setTimeout(120_000);
  const email = freshEmail("totpui");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await openEditor(page);

  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Security", exact: true }).click();
  await expect(page.getByRole("button", { name: "Turn on two-factor" })).toBeVisible();
  await page.getByRole("button", { name: "Turn on two-factor" }).click();

  // The manual key beside the QR, which is what somebody types when their phone
  // cannot scan. Reading it here is also the only way this test can produce a code
  // the server will accept.
  const secret = (await page.locator(".mfa-secret code").innerText()).trim();
  expect(secret, "no manual key was offered, so an authenticator app that cannot scan is stuck").not.toBe("");
  await expect(page.locator("img.mfa-qr")).toBeVisible();

  await page.locator("input[autocomplete='one-time-code']").fill(totp(secret));
  await page.getByRole("button", { name: "Confirm" }).click();

  // The codes have to arrive, and they have to be codes. An empty list renders as
  // a perfectly good empty list, and a user who saves nothing is locked out the day
  // they lose their phone.
  const codes = page.locator(".mfa-recovery-code");
  await expect(codes.first()).toBeVisible({ timeout: 15_000 });
  const count = await codes.count();
  expect(count, "two-factor came on with fewer than two recovery codes").toBeGreaterThan(1);
  for (const text of await codes.allInnerTexts()) {
    expect(text.trim(), "a recovery code rendered blank").not.toBe("");
  }

  // The promise itself, which auth/mfa_test.go proves the server keeps. This is the
  // half that checks the user is told.
  await expect(page.locator(".mfa-codes")).toContainText("You won't see them again");
  // Copy must not claim success when the browser refused the clipboard write.
  // These are shown once.
  await page.evaluate(() => {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: () => Promise.reject(new Error("refused")) },
    });
  });
  await page.getByRole("button", { name: "Copy", exact: true }).click();
  await expect(page.getByTestId("codes-copy-failed")).toBeVisible();
  // That notice sends people to Download, so Download has to produce a file. It
  // builds a blob, clicks an anchor that was never put in the document, and revokes
  // the URL on the next line, all of which are the kind of thing that works until
  // it does not.
  const [download] = await Promise.all([
    page.waitForEvent("download", { timeout: 15_000 }),
    page.getByRole("button", { name: "Download", exact: true }).click(),
  ]);
  const path = await download.path();
  expect(path, "Download produced no file").toBeTruthy();
  const written = readFileSync(path!, "utf8").trim().split("\n");
  expect(written.length, "the downloaded file holds fewer codes than the screen").toBe(
    count,
  );

  // Then they have to be able to leave. Done is disabled until the checkbox is
  // ticked, and it triggers the reload. A test that stops at "the codes appeared"
  // would pass with somebody stranded on this screen.
  const done = page.getByRole("button", { name: "Done" });
  await expect(done).toBeDisabled();
  // Nor can they slip out any other way before ticking it.
  await page.keyboard.press("Escape");
  await expect(page.locator(".mfa-recovery-code").first()).toBeVisible();
  await expect(page.getByText("Tick the box once you've saved your recovery codes")).toBeVisible();
  await page.locator(".mfa-codes input[type=checkbox]").check();
  await expect(done).toBeEnabled();
  await done.click();

  // Done reloads the page, so the panel closes with it, and a reload takes every
  // modal with it. So reopen it, as a user does to check. This is the round trip the
  // flow is for: enrol, read the codes, acknowledge them, and find two-factor on
  // afterwards.
  await expect(page.locator(".name-input")).toBeVisible({ timeout: 20_000 });
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Security", exact: true }).click();
  await expect(page.locator(".mfa-enabled")).toContainText("Two-factor authentication is", {
    timeout: 15_000,
  });
  // The line at SecuritySettingsModal.tsx promises "They will not be shown
  // again", and the reopen above only proves two-factor is on. Codes a user can
  // fetch back from a live session are not recovery codes, they are a second copy
  // of the password, so the promise is a security property and not just copy.
  await expect(page.locator(".mfa-codes")).toHaveCount(0);
});
