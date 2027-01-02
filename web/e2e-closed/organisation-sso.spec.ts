// An organisation's admin sets, tests and requires one sign-on from the organisation's
// settings, its teams' Sign-in panes say so, and the server's superadmin can remove it.
// The identity provider is the small server in this process, set up as the server's own.
import { test, expect, type Browser, type Page } from "@playwright/test";
import { ORG_SUPERADMINS, SEEDED, SEEDED_PASSWORD, call, fakeIdP, linkSince, mailMark } from "./closed";

const CLIENT_ID = "dw-e2e-client";
// Sign-in calls are throttled per source IP, and this server trusts loopback's X-Forwarded-For.
const OWN_BUCKET = { extraHTTPHeaders: { "x-forwarded-for": "10.29.0.1" } };

async function open(browser: Browser): Promise<Page> {
  const ctx = await browser.newContext(OWN_BUCKET);
  const page = await ctx.newPage();
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  return page;
}

async function newTeam(page: Page, name: string): Promise<string> {
  await call(page.request, "post", "/api/teams", { name });
  const { teams } = await call<{ teams: { id: string; name: string }[] }>(page.request, "get", "/api/teams");
  return teams.find((t) => t.name === name)?.id ?? "";
}

test("an organisation requires one sign-on for its teams", async ({ browser }, testInfo) => {
  test.setTimeout(240_000);
  const idp = await fakeIdP(CLIENT_ID);
  const admin = await open(browser);
  let teamId = "";
  try {
    await call(admin.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });

    // The superadmin's account comes in through the seeded owner's invite, as signup is closed.
    const superEmail = ORG_SUPERADMINS[testInfo.retry];
    const hostId = await newTeam(admin, `Host Co ${testInfo.retry}`);
    const invite = await call<{ link: string }>(admin.request, "post", `/api/teams/${hostId}/invites`, { email: superEmail, role: "editor" });
    const superadmin = await open(browser);
    const mark = mailMark();
    await call(superadmin.request, "post", "/api/invites/signup", { token: new URL(invite.link).searchParams.get("token") });
    await superadmin.goto(await linkSince(superEmail, mark));
    await expect(superadmin.locator("body")).toContainText("you're signed in", { timeout: 20_000 });

    // The server gets its provider: saved, tested, turned on.
    await call(admin.request, "put", "/api/admin/setup/oidc", { issuer: idp.url, clientId: CLIENT_ID, clientSecret: "e2e-secret", name: "Acme ID" });
    await admin.goto("/api/admin/setup/oidc/test");
    await call(admin.request, "put", "/api/admin/setup/oidc/enforced", { enforced: true });

    const otherId = await newTeam(admin, `Second Co ${testInfo.retry}`);
    const teamName = `First Co ${testInfo.retry}`;
    teamId = await newTeam(admin, teamName);
    await call(admin.request, "post", "/api/teams/switch", { teamId });
    // The team's own connection and a mapping made under it.
    await call(admin.request, "put", `/api/teams/${teamId}/sso`, { provider: "oidc", domain: `first-${testInfo.retry}.example` });
    await call(admin.request, "post", `/api/teams/${teamId}/groups`, { name: "sales", idpGroupId: "Sales", ssoRole: "viewer" });

    const orgName = `Acme Group ${testInfo.retry}`;
    await admin.goto("/settings/organisation");
    const pane = admin.getByTestId("organisation-pane");
    await pane.getByLabel("New organisation name").fill(orgName);
    await pane.getByRole("button", { name: "Create organisation" }).click();
    const sso = pane.getByTestId("organisation-sso");
    const required = sso.getByRole("checkbox", { name: /Require Acme ID sign-in for every team/ });
    await expect(required).toBeDisabled();

    // Typed and not saved: leaving the pane asks first.
    await sso.getByLabel("Email domain").fill("acme.example");
    await admin.getByRole("link", { name: "Team", exact: true }).click();
    await admin.getByRole("alertdialog").getByRole("button", { name: "Stay" }).click();

    // A refetch that answers after the person typed keeps what they typed.
    let release = () => {};
    const held = new Promise<void>((r) => (release = r));
    let asked = () => {};
    const arrived = new Promise<void>((r) => (asked = r));
    await admin.route("**/api/organisation/sso", async (route) => {
      asked();
      await held;
      await route.continue();
    });
    await admin.evaluate(() => window.dispatchEvent(new Event("focus")));
    await arrived;
    await sso.getByLabel("Email domain").fill("typed.example");
    const answered = admin.waitForResponse("**/api/organisation/sso");
    release();
    await (await answered).finished();
    await admin.waitForTimeout(500);
    await expect(sso.getByLabel("Email domain")).toHaveValue("typed.example");
    await admin.unroute("**/api/organisation/sso");

    await sso.getByLabel("Email domain").fill("acme.example");
    await sso.getByRole("button", { name: "Save domain" }).click();
    await expect(sso).toContainText("Not verified yet.");
    const popup = admin.waitForEvent("popup");
    await sso.getByRole("button", { name: "Test with Acme ID" }).click();
    await (await popup).waitForEvent("close", { timeout: 30_000 });
    await admin.evaluate(() => window.dispatchEvent(new Event("focus")));
    await expect(sso).toContainText("Verified as acme.example.");
    await expect(sso).toContainText("Engineers, Sales");

    // A member on the domain, signed in before the rule.
    const memberEmail = `member-${testInfo.retry}@acme.example`;
    const memberInvite = await call<{ link: string }>(admin.request, "post", `/api/teams/${teamId}/invites`, { email: memberEmail, role: "editor" });
    const member = await open(browser);
    const memberMark = mailMark();
    const memberToken = new URL(memberInvite.link).searchParams.get("token");
    await call(member.request, "post", "/api/invites/signup", { token: memberToken });
    await member.goto(await linkSince(memberEmail, memberMark));
    await expect(member.locator("body")).toContainText("you're signed in", { timeout: 20_000 });
    await call(member.request, "post", "/api/invites/accept", { token: memberToken });

    // Requiring can be answered with a failure after it took hold: the box then shows what the server holds.
    await admin.route("**/api/organisation/sso/enforced", async (route) => {
      await route.fetch();
      await route.fulfill({ status: 503, json: { error: "we couldn't sign everyone else out" } });
    });
    await required.click();
    await admin.getByRole("alertdialog").getByRole("button", { name: "Require and sign out" }).click();
    await expect(sso).toContainText("we couldn't sign everyone else out");
    await expect(required).toBeChecked();
    await admin.unroute("**/api/organisation/sso/enforced");
    await member.goto("/");
    await expect(member.locator(".auth-card")).toContainText("You were signed out when your organisation started requiring Acme ID sign-in.");
    await member.context().close();

    // A read that was asked for before a change and answers after it does not undo the change on screen.
    let answer = () => {};
    const stale = new Promise<void>((r) => (answer = r));
    let read = () => {};
    const readDone = new Promise<void>((r) => (read = r));
    await admin.route("**/api/organisation/sso", async (route) => {
      const res = await route.fetch();
      read();
      await stale;
      await route.fulfill({ response: res });
    });
    await admin.evaluate(() => window.dispatchEvent(new Event("focus")));
    await readDone;
    await sso.getByLabel("Disconnect machines after").selectOption("3");
    await expect(sso.getByLabel("Disconnect machines after")).toHaveValue("3");
    const late = admin.waitForResponse("**/api/organisation/sso");
    answer();
    await (await late).finished();
    await admin.waitForTimeout(500);
    await expect(sso.getByLabel("Disconnect machines after")).toHaveValue("3");
    await expect(sso).not.toContainText("we couldn't sign everyone else out");
    await admin.unroute("**/api/organisation/sso");
    await admin.reload();
    await expect(required).toBeChecked();
    await expect(sso.getByLabel("Disconnect machines after")).toHaveValue("3");

    // A member who is not an admin of the organisation sees only whether it requires one.
    await admin.route("**/api/organisation", async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      body.organisation.admin = false;
      await route.fulfill({ response: res, json: body });
    });
    await admin.reload();
    await expect(pane).toContainText(`${orgName} requires single sign-on.`);
    await expect(sso).toHaveCount(0);
    await admin.unroute("**/api/organisation");

    // A server with no provider has no routes for it.
    await admin.route("**/api/organisation/sso", (route) => route.fulfill({ status: 404, body: "404 page not found" }));
    await admin.reload();
    await expect(sso).toContainText("Single sign-on isn't set up on this server.");
    await admin.unroute("**/api/organisation/sso");

    // The team's own Sign-in pane says who manages it, and still maps groups.
    await admin.goto("/settings/signin");
    const signin = admin.locator(".team-pane");
    await expect(signin.getByTestId("sso-managed")).toContainText(`${orgName} manages single sign-on for this team.`);
    await expect(signin.getByLabel("Email domain")).toHaveCount(0);
    await expect(signin.getByRole("checkbox")).toHaveCount(0);
    await expect(signin.getByLabel("Disconnect machines after")).toHaveCount(0);
    await signin.getByLabel("Identity provider group").fill("Engineers");
    await signin.getByLabel("Fills the Dagweave group").fill("engineering");
    await signin.getByRole("button", { name: "Map group" }).click();
    const mapping = (idp: string) => signin.locator(".team-person").filter({ hasText: idp });
    await expect(mapping("engineers")).toContainText("engineering");
    await expect(mapping("engineers")).not.toContainText("Not used");
    await expect(mapping("sales")).toContainText("Not used with the organisation's sign-on.");
    await expect(signin.getByRole("button", { name: /^Remove .* sign-in$/ })).toHaveCount(0);

    // The invitation says what joining means before the team's owner accepts it.
    await call(admin.request, "post", "/api/organisation/invites", { teamId: otherId });
    await call(admin.request, "post", "/api/teams/switch", { teamId: otherId });
    await admin.goto("/settings/organisation");
    await expect(pane.locator(".org-invitations")).toContainText(
      `Once it joins, admins of ${orgName} can set how people on the team sign in. ${orgName} already requires single sign-on.`,
    );

    // The superadmin removes the organisation's connection from an opened team.
    await call(admin.request, "post", "/api/teams/switch", { teamId });
    const teamPage = await admin.context().newPage();
    await teamPage.goto("/settings/signin");
    await expect(teamPage.getByTestId("sso-managed")).toBeVisible();
    await superadmin.goto("/settings/admin");
    await superadmin.getByLabel("Find a team").fill(teamId);
    await superadmin.getByRole("button", { name: "Find", exact: true }).click();
    const card = superadmin.getByRole("group", { name: `Team ${teamName}` });
    await expect(card).toContainText(`is set aside while ${orgName} requires its own.`);
    // Removing the team's own would put nobody back on passwords, and the question says so.
    await card.getByRole("button", { name: "Remove SSO", exact: true }).click();
    await expect(superadmin.getByRole("alertdialog")).toContainText(`${orgName}'s sign-on stays required.`);
    await superadmin.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();
    await card.getByRole("button", { name: "Remove organisation SSO" }).click();
    await superadmin.getByRole("alertdialog").getByRole("button", { name: "Remove SSO" }).click();
    await expect(card).toContainText(`${orgName} has no single sign-on of its own now.`);
    await expect(card.getByRole("button", { name: "Remove organisation SSO" })).toHaveCount(0);

    // A pane left open learns of it on focus: the team's own steps are back, and the mappings follow.
    await teamPage.evaluate(() => window.dispatchEvent(new Event("focus")));
    const own = teamPage.locator(".team-pane");
    await expect(own.getByLabel("Email domain")).toHaveValue(`first-${testInfo.retry}.example`);
    // Its test sign-in leaves the groups the provider sent, which the pane previews: only mappings that count join anybody.
    await call(teamPage.request, "put", `/api/teams/${teamId}/sso`, { provider: "oidc", domain: "acme.example" });
    await teamPage.goto(`/api/teams/${teamId}/sso/verify`);
    await teamPage.goto("/settings/signin");
    const preview = own.getByTestId("sso-mapping-preview").locator(".team-person");
    await expect(preview.filter({ hasText: "Engineers" })).toContainText("not mapped");
    await expect(preview.filter({ hasText: "Sales" })).toContainText("joins sales as viewer");
    await expect(own.locator('.team-roster:not([data-testid="sso-mapping-preview"]) .team-person').filter({ hasText: "engineers" })).toContainText("Not used: it was made for the organisation's sign-on.");
    await expect(own.locator('.team-roster:not([data-testid="sso-mapping-preview"]) .team-person').filter({ hasText: "sales" })).not.toContainText("Not used");
    await teamPage.close();

    // The organisation's admin can remove one too.
    await admin.goto("/settings/organisation");
    await sso.getByLabel("Email domain").fill("acme.example");
    await sso.getByRole("button", { name: "Save domain" }).click();
    await sso.getByRole("button", { name: "Remove Acme ID sign-in" }).click();
    await admin.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
    await expect(sso.getByRole("button", { name: "Remove Acme ID sign-in" })).toHaveCount(0);
    await expect(sso.getByLabel("Email domain")).toHaveValue("");
  } finally {
    // The other specs share this server: no organisation connection, mapped group or provider of this one left.
    // setup-oidc.spec.ts reads every team's mappings.
    if (teamId) await call(admin.request, "post", "/api/teams/switch", { teamId });
    await admin.request.delete("/api/organisation/sso", { headers: { "X-Requested-With": "XMLHttpRequest" } }).catch(() => {});
    if (teamId) {
      // Its connection too, so that a retry's team can take the domain.
      await call(admin.request, "delete", `/api/teams/${teamId}/sso`);
      const groups = await call<{ id: string }[]>(admin.request, "get", `/api/teams/${teamId}/groups`);
      for (const g of groups) await call(admin.request, "delete", `/api/teams/${teamId}/groups/${g.id}`);
    }
    await call(admin.request, "put", "/api/admin/setup/oidc/enforced", { enforced: false });
    idp.server.close();
  }
});
