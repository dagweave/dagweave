// The instance admin sets up OpenID Connect from the app: paste the issuer and client, read
// the exact discovery error, test a sign-in that shows its groups and where they land, turn
// it on with no restart, and see the Checks tab name what else is missing. The identity
// provider is a small server in this process, so the whole round trip is real HTTP.
import { test, expect, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { resolve } from "node:path";
import { CLOSED_API_ORIGIN, SEEDED, SEEDED_PASSWORD, call, fakeIdP } from "./closed";
import { openHeaderItem } from "../e2e/support/header";

const CLIENT_ID = "dw-e2e-client";
const BUTTON = "Acme ID";

// Set SETUP_SHOTS_DIR to keep a light and a dark screenshot of each screen.
const shotsDir = process.env.SETUP_SHOTS_DIR;

async function shot(page: Page, name: string) {
  if (!shotsDir) return;
  mkdirSync(shotsDir, { recursive: true });
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect(page.locator("html")).toHaveAttribute("data-theme", scheme);
    await page.getByRole("region", { name: "Setup" }).screenshot({ path: resolve(shotsDir, `${name}-${scheme}.png`) });
  }
  await page.emulateMedia({ colorScheme: "light" });
}

test("an instance admin sets up OIDC in the app and turns it on without a restart", async ({ browser, request }, testInfo) => {
  test.setTimeout(240_000);
  const idp = await fakeIdP(CLIENT_ID);
  try {
    // Nobody signed in is told nothing exists.
    expect((await request.get(CLOSED_API_ORIGIN + "/api/admin/setup")).status()).toBe(404);

    const ctx = await browser.newContext();
    await call(ctx.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
    // One team group already mirrors the provider's Engineers group, so the test shows where it lands.
    const teamName = `Setup Co ${testInfo.retry}`;
    await call(ctx.request, "post", "/api/teams", { name: teamName });
    const teams = await call<{ teams: { id: string; name: string }[] }>(ctx.request, "get", "/api/teams");
    const teamId = teams.teams.find((t) => t.name === teamName)?.id ?? "";
    await call(ctx.request, "post", `/api/teams/${teamId}/groups`, { name: "engineering", idpGroupId: "Engineers", ssoRole: "editor" });

    const page = await ctx.newPage();
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/");
    await openHeaderItem(page, "Setup");
    const setup = page.getByRole("region", { name: "Setup" });
    await expect(setup.getByLabel("Issuer URL")).toBeVisible({ timeout: 30_000 });

    // A wrong issuer shows discovery's own words and saves nothing.
    await setup.getByLabel("Issuer URL").fill(idp.url + "/nowhere");
    await setup.getByRole("button", { name: "Read discovery" }).click();
    await expect(setup.getByTestId("setup-discovery-error")).toContainText("returned 404");

    await setup.getByLabel("Issuer URL").fill(idp.url);
    await setup.getByRole("button", { name: "Read discovery" }).click();
    await expect(setup.getByTestId("setup-discovery-ok")).toContainText(idp.url + "/auth");
    await setup.getByLabel("Client ID").fill(CLIENT_ID);
    await setup.getByLabel("Client secret").fill("e2e-secret");
    await setup.getByLabel("Button label").fill(BUTTON);
    await shot(page, "setup-signin-paste");
    await setup.getByRole("button", { name: "Save", exact: true }).click();
    await expect(setup.getByTestId("setup-test-status")).toContainText("Not tested against these settings yet");
    await expect(setup.getByRole("button", { name: "Turn on" })).toBeDisabled();

    // The test sign-in runs in a popup and closes itself.
    const popup = page.waitForEvent("popup");
    await setup.getByRole("button", { name: "Test sign-in" }).click();
    await (await popup).waitForEvent("close", { timeout: 30_000 });
    await page.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(setup.getByTestId("setup-test-status")).toContainText("carol@acme.example");
    const groups = setup.getByTestId("setup-groups");
    await expect(groups.getByRole("row", { name: /Engineers.*engineering.*editor/ })).toBeVisible();
    await expect(groups.getByRole("row", { name: /Sales.*Not mapped/ })).toBeVisible();
    await shot(page, "setup-signin-tested");

    // Off until turned on: the login screen has no button for it.
    const anon = await browser.newContext();
    const login = await anon.newPage();
    await login.goto("/");
    await expect(login.locator(".auth-card").getByRole("button", { name: "Next" })).toBeVisible({ timeout: 30_000 });
    await expect(login.locator(".auth-card")).not.toContainText(BUTTON);

    await setup.getByRole("button", { name: "Turn on" }).click();
    await expect(setup.getByTestId("setup-live-status")).toContainText("On.");
    await shot(page, "setup-signin-on");
    // The same running server sends people to the provider, and the login screen offers it.
    const start = await request.get(CLOSED_API_ORIGIN + "/api/auth/oidc", { maxRedirects: 0 });
    expect(start.status()).toBe(302);
    expect(start.headers()["location"]).toContain(idp.url + "/auth");
    await login.reload();
    await expect(login.locator(".auth-card")).toContainText(BUTTON, { timeout: 30_000 });
    await anon.close();

    // The checks name what is still missing: the provider is done, the rest is not set on this server.
    await setup.getByRole("tab", { name: "Checks" }).click();
    await expect(setup.getByTestId("setup-check-provider")).toHaveClass(/ok/);
    await expect(setup.getByTestId("setup-check-appUrl")).toHaveClass(/ok/);
    for (const id of ["artifactUrl", "connector", "loki"]) {
      await expect(setup.getByTestId(`setup-check-${id}`)).toHaveClass(/fail/);
    }
    await expect(setup.getByTestId("setup-check-loki")).toContainText("LOKI_URL is empty");
    await shot(page, "setup-checks");
  } finally {
    idp.server.close();
  }
});
