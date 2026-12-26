// The settings panes on a server with no two-factor, for an instance admin and for somebody who is not one.
import { test, expect, type Browser, type Locator, type Page } from "@playwright/test";
import { call, freshEmail, linkSince, mailMark, PANE_SUPERADMINS, SEEDED, SEEDED_PASSWORD } from "./closed";

// Signup is closed, so the account comes in through the seeded owner's invite.
// Sign-in calls are throttled per source IP, and this server trusts loopback's X-Forwarded-For.
// A bucket of this file's own leaves loopback's burst to the specs that run after it.
const OWN_BUCKET = { extraHTTPHeaders: { "x-forwarded-for": "10.28.0.1" } };

async function invited(browser: Browser, email: string): Promise<Page> {
  const owner = await browser.newContext(OWN_BUCKET);
  await call(owner.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
  const name = `Panes Co ${email}`;
  await call(owner.request, "post", "/api/teams", { name });
  const { teams } = await call<{ teams: { id: string; name: string }[] }>(owner.request, "get", "/api/teams");
  const teamId = teams.find((t) => t.name === name)?.id ?? "";
  const invite = await call<{ link: string }>(owner.request, "post", `/api/teams/${teamId}/invites`, { email, role: "editor" });
  await owner.close();

  const ctx = await browser.newContext(OWN_BUCKET);
  const page = await ctx.newPage();
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  const mark = mailMark();
  await call(ctx.request, "post", "/api/invites/signup", { token: new URL(invite.link).searchParams.get("token") });
  await page.goto(await linkSince(email, mark));
  await expect(page.locator("body")).toContainText("you're signed in", { timeout: 20_000 });
  return page;
}

async function focusedAlert(pane: Locator) {
  const alert = pane.getByRole("alert");
  await expect(alert).toBeFocused();
  return alert;
}

test("somebody who is not an instance admin gets no way into Setup", async ({ browser }) => {
  test.setTimeout(180_000);
  const page = await invited(browser, freshEmail("panes-member"));
  await page.goto("/settings/security");
  const pane = page.getByRole("region", { name: "Security" });
  await expect(pane.getByRole("heading", { name: "Two-factor" })).toBeVisible();
  await expect(pane.getByRole("link", { name: "Open Setup" })).toHaveCount(0);
});

test("an instance admin gets Open Setup, open server steps and errors under the heading", async ({ browser }, testInfo) => {
  test.setTimeout(240_000);
  const page = await invited(browser, PANE_SUPERADMINS[testInfo.retry]);

  await page.goto("/settings/security");
  const security = page.getByRole("region", { name: "Security" });
  await expect(security.getByRole("heading", { name: "Two-factor" })).toBeVisible();
  const link = security.getByRole("link", { name: "Open Setup" });
  await expect(link).toHaveAttribute("href", "/settings/setup");
  // Unsaved input still gets the leave question.
  await security.getByLabel("Current password").fill("half-typed");
  await link.click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Stay" }).click();
  await expect(page).toHaveURL(/\/settings\/security$/);
  await security.getByLabel("Current password").fill("");
  await link.click();
  await expect(page).toHaveURL(/\/settings\/setup$/);
  await expect(page.getByRole("region", { name: "Setup" })).toBeVisible();

  await page.route("**/api/git/status", (route) => route.fulfill({ json: { configured: false } }));
  await page.goto("/settings/git");
  await expect(page.getByTestId("git-not-configured").locator("details")).toHaveAttribute("open");

  await page.route("**/api/teams/*/sso", (route) =>
    route.fulfill({ json: { domain: "", adminSubject: "", verified: false, enforced: false, providers: [] } }),
  );
  await page.goto("/settings/signin");
  await expect(page.locator(".team-pane details")).toHaveAttribute("open");

  await page.route("**/api/admin/stats", (route) => route.fulfill({ status: 500, json: { error: "refused" } }));
  await page.goto("/settings/admin");
  const stats = await focusedAlert(page.getByRole("region", { name: "Admin" }));
  expect(await stats.evaluate((el) => el.previousElementSibling?.querySelector("h2") !== null)).toBe(true);

  await page.route("**/api/admin/setup/oidc/discover", (route) => route.fulfill({ status: 500, json: { error: "refused" } }));
  await page.goto("/settings/setup");
  const setup = page.getByRole("region", { name: "Setup" });
  await setup.getByLabel("Issuer URL").fill("https://id.example.com");
  await setup.getByRole("button", { name: "Read discovery" }).click();
  const failed = await focusedAlert(setup);
  // First in the tab, above all three steps.
  expect(await failed.evaluate((el) => el === el.parentElement?.firstElementChild)).toBe(true);
});
