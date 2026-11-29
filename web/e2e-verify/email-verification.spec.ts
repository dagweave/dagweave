import { test, expect } from "@playwright/test";
import { apiFetch, freshEmail, waitForLink, PASSWORD, signUp, tokenFrom } from "./verify";

// The first page a new user ever lands on.
//
// password-reset.spec.ts drives its emailed link this way. Verification's
// link needs the same: security-headers.spec.ts fetches /verify for its headers
// and never looks at what it renders, so neither the success nor the failure
// wording would otherwise be covered by anything that runs a browser.
test("a new account is verified by the link it was sent, and can then log in", async ({
  context,
  page,
}) => {
  test.setTimeout(180_000);
  const email = freshEmail("verifyme");
  await signUp(context.request, email);

  // Unverified, login is refused. Proves the account really starts locked, so a
  // pass later means the link did the work and not that the account was open.
  const early = await apiFetch(context.request, "post", "/api/auth/login", {
    email,
    password: PASSWORD,
  });
  expect(early.status(), "an unverified account logged in").toBe(401);

  // Read the link the user got and do not build one, so a change in how
  // the server writes it fails here instead of being mirrored into the test.
  const link = await waitForLink(email);
  expect(link, "no verification link reached the mailer").toContain("token=");
  expect(link, "the link does not point at the verify landing").toContain("/verify");
  const token = tokenFrom(link);
  expect(token, "the link carries token= with nothing after it").not.toBe("");

  await page.goto(`/verify?token=${encodeURIComponent(token)}`);

  // What the page says is the whole product here: a user who cannot tell
  // whether it worked will just try again.
  await expect(page.locator("body")).not.toContainText(/expired or was already used/i, {
    timeout: 20_000,
  });

  // And the account is actually usable afterwards.
  const after = await apiFetch(context.request, "post", "/api/auth/login", {
    email,
    password: PASSWORD,
  });
  expect(after.status(), "verified, but login still refused").toBeLessThan(300);
});

// The other half, and the one a user hits more often, because links expire and
// get clicked twice.
test("a stale verification link says so instead of failing silently", async ({ page }) => {
  await page.goto("/verify?token=notarealtoken");
  await expect(page.locator("body")).toContainText(/expired or was already used/i, {
    timeout: 20_000,
  });
  // And it offers the way out and not a dead end.
  await page.getByLabel("Email").fill(freshEmail("stale"));
  await page.getByRole("button", { name: "Send a new link" }).click();
  await expect(page.locator(".auth-hint")).toContainText("a new link is on its way");
});
