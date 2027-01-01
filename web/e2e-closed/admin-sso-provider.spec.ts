// The admin team screen names the provider of a team's and its organisation's sign-on.
// The team is mocked: what is under test is the wording, and api/admin_teams_test.go holds the fields.
import { test, expect } from "@playwright/test";
import { call, linkSince, mailMark, SEEDED, SEEDED_PASSWORD, SSO_SUPERADMINS } from "./closed";

// Sign-in calls are throttled per source IP, and this server trusts loopback's X-Forwarded-For.
const OWN_BUCKET = { extraHTTPHeaders: { "x-forwarded-for": "10.30.0.1" } };

test("the admin team screen names the sign-on provider", async ({ browser }, testInfo) => {
  test.setTimeout(180_000);
  // The superadmin's account comes in through the seeded owner's invite, as signup is closed.
  const owner = await browser.newContext(OWN_BUCKET);
  await call(owner.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
  const name = `SSO Admin Host ${testInfo.retry}`;
  await call(owner.request, "post", "/api/teams", { name });
  const { teams } = await call<{ teams: { id: string; name: string }[] }>(owner.request, "get", "/api/teams");
  const email = SSO_SUPERADMINS[testInfo.retry];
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

  let provider = { provider: "google", providerName: "Google" };
  await page.route("**/api/admin/teams?*", (route) => {
    const sso = { domain: "acme-org", enforced: true, ...provider };
    return route.fulfill({
      json: {
        cap: 20,
        teams: [
          { id: "team-acme", name: "Acme", personal: false, members: [], sso, organisation: { id: "org-acme", name: "Acme Group", sso: { ...sso, enforced: false } } },
        ],
      },
    });
  });

  await page.goto("/settings/admin");
  for (const p of [
    { provider: "google", providerName: "Google" },
    { provider: "github", providerName: "GitHub organisation" },
  ]) {
    provider = p;
    await page.getByLabel("Find a team").fill("acme");
    await page.getByRole("button", { name: "Find", exact: true }).click();
    const team = page.getByRole("group", { name: "Team Acme" });
    await expect(team).toContainText(`Signs in with ${p.providerName} for acme-org, and nothing else works.`);
    await expect(team).toContainText(`Its organisation Acme Group has ${p.providerName} single sign-on for acme-org, not required.`);
    const dialog = page.getByRole("alertdialog");
    await team.getByRole("button", { name: "Remove SSO" }).click();
    await expect(dialog).toContainText(`Remove ${p.providerName} sign-in from Acme?`);
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await team.getByRole("button", { name: "Remove organisation SSO" }).click();
    await expect(dialog).toContainText(`Remove ${p.providerName} single sign-on from the organisation Acme Group?`);
    await dialog.getByRole("button", { name: "Cancel" }).click();
  }
});
