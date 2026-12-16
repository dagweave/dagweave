// The Setup sign-in pane's provider presets: one click fills the button label, scopes and groups claim
// and shows the provider's note, another preset replaces them, and a hand edit after a preset stays.
// This lives here and not in web/e2e because the pane needs an instance admin, and app/page.tsx
// resolves the session during SSR, which a browser route mock cannot reach.
import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { SEEDED, SEEDED_PASSWORD, call } from "./closed";

async function openSignIn(page: Page, request: APIRequestContext) {
  await call(request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Setup", exact: true }).click();
  const setup = page.getByRole("dialog", { name: "Setup" });
  await expect(setup.getByLabel("Issuer URL")).toBeVisible({ timeout: 30_000 });
  return setup;
}

test("a provider preset fills the label, scopes and groups claim and shows its note", async ({ browser }) => {
  const ctx = await browser.newContext();
  const setup = await openSignIn(await ctx.newPage(), ctx.request);
  const note = setup.getByTestId("setup-preset-note");
  await expect(note).toHaveCount(0);

  await setup.getByRole("button", { name: "Okta", exact: true }).click();
  await expect(setup.getByLabel("Button label")).toHaveValue("Okta");
  await expect(setup.getByLabel("Scopes")).toHaveValue("openid email profile groups offline_access");
  await expect(setup.getByLabel("Groups claim")).toHaveValue("groups");
  await expect(note).toContainText("oauth2/default");

  // The other preset replaces every value and the note.
  await setup.getByRole("button", { name: "Microsoft Entra ID" }).click();
  await expect(setup.getByLabel("Button label")).toHaveValue("Microsoft Entra ID");
  await expect(setup.getByLabel("Scopes")).toHaveValue("openid email profile offline_access");
  await expect(setup.getByLabel("Groups claim")).toHaveValue("groups");
  await expect(note).toContainText("Name your own tenant");
  await expect(note).not.toContainText("oauth2/default");
  await ctx.close();
});

test("a field edited after a preset keeps the edit", async ({ browser }) => {
  const ctx = await browser.newContext();
  const setup = await openSignIn(await ctx.newPage(), ctx.request);
  await setup.getByRole("button", { name: "Okta", exact: true }).click();
  await setup.getByLabel("Button label").fill("Acme SSO");
  await setup.getByLabel("Scopes").fill("openid email");
  await setup.getByLabel("Groups claim").fill("roles");
  // Typing in the issuer is not a preset click, so none of the three is reset.
  await setup.getByLabel("Issuer URL").fill("https://idp.acme.example");
  await expect(setup.getByLabel("Button label")).toHaveValue("Acme SSO");
  await expect(setup.getByLabel("Scopes")).toHaveValue("openid email");
  await expect(setup.getByLabel("Groups claim")).toHaveValue("roles");
  await expect(setup.getByTestId("setup-preset-note")).toContainText("oauth2/default");
  await ctx.close();
});
