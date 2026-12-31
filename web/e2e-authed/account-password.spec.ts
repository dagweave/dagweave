import { test, expect, request as playwrightRequest } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import {
  AUTHED_API_ORIGIN,
  PASSWORD,
  apiFetch,
  bucketFor,
  freshEmail,
  openEditor,
  signIn,
  signUp,
} from "./authed";

// Changing a password while signed in needs the old one, and signs out every
// other session the account has.
test("a signed-in person changes their password, and their other sessions end", async ({
  context,
  page,
}) => {
  const email = freshEmail("pwchange");
  await signUp(context.request, email);
  await signIn(context.request, email);

  // A second device, signed in before the change.
  const other = await playwrightRequest.newContext();
  await signIn(other, email);
  expect((await other.get(`${AUTHED_API_ORIGIN}/api/auth/me`)).status()).toBe(200);

  await openEditor(page);
  await openHeaderItem(page, "Security");
  const panel = page.getByRole("region", { name: "Security" });
  const newPassword = `${PASSWORD}-new`;

  // The rule is on screen before anything is typed, and read out with the field.
  await expect(panel.getByText("At least 8 characters.")).toBeVisible();
  await expect(panel.getByLabel("New password")).toHaveAccessibleDescription("At least 8 characters.");

  await panel.getByLabel("Current password").fill("not-my-password");
  await panel.getByLabel("New password").fill(newPassword);
  await panel.getByRole("button", { name: "Change password" }).click();
  await expect(panel).toContainText("That isn't your current password.");

  await panel.getByLabel("Current password").fill(PASSWORD);
  await panel.getByRole("button", { name: "Change password" }).click();
  await expect(panel.getByRole("status")).toContainText("Password changed.");

  // This browser stays signed in; the other device does not.
  expect((await apiFetch(context.request, "get", "/api/auth/me")).status()).toBe(200);
  expect((await other.get(`${AUTHED_API_ORIGIN}/api/auth/me`)).status()).toBe(401);
  await other.dispose();

  const oldLogin = await apiFetch(context.request, "post", "/api/auth/login", { email, password: PASSWORD }, bucketFor(email));
  expect(oldLogin.status(), "the old password still signs in").toBe(401);
  const newLogin = await apiFetch(context.request, "post", "/api/auth/login", { email, password: newPassword }, bucketFor(email));
  expect(newLogin.status(), await newLogin.text()).toBe(200);
});
