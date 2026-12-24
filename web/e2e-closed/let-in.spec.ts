import { test, expect } from "@playwright/test";
import { call, freshEmail, linkSince, mailMark, SEEDED, SEEDED_PASSWORD, SUPERADMINS } from "./closed";

type Teams = { teams: { id: string; name: string; personal?: boolean }[] };

// Both ways in while signup is closed, end to end in the order they happen:
// somebody already inside invites a colleague, whose invite token makes the
// account through POST /api/invites/signup; that colleague is a superadmin and lets
// a partner in from the admin screen; the partner's link signs them in.
test("an invite and a superadmin can each let somebody in", async ({ browser }, testInfo) => {
  test.setTimeout(240_000);
  const SUPERADMIN = SUPERADMINS[testInfo.retry];

  const owner = await browser.newContext();
  await call(owner.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
  await call(owner.request, "post", "/api/teams", { name: `Closed Door Co ${testInfo.retry}` });
  const ownerTeams = await call<Teams>(owner.request, "get", "/api/teams");
  const teamId = ownerTeams.teams.find((t) => t.name === `Closed Door Co ${testInfo.retry}`)?.id ?? "";
  const invite = await call<{ link: string }>(owner.request, "post", `/api/teams/${teamId}/invites`, {
    email: SUPERADMIN,
    role: "editor",
  });
  const inviteToken = new URL(invite.link).searchParams.get("token") ?? "";

  // The invited address has no account, and there is no signup to make one with.
  const admin = await browser.newContext();
  const adminPage = await admin.newPage();
  const beforeInvite = mailMark();
  await call(admin.request, "post", "/api/invites/signup", { token: inviteToken });

  const adminLink = await linkSince(SUPERADMIN, beforeInvite);
  expect(adminLink, "the invite's sign-in link does not lead back to the invite").toContain("invite=");
  await adminPage.goto(adminLink);
  await expect(adminPage.locator("body")).toContainText("you're signed in", { timeout: 20_000 });
  await adminPage.getByRole("link", { name: "Back to your invite" }).click();
  await adminPage.waitForURL((u) => u.pathname === "/", { timeout: 20_000 });
  const adminTeams = await call<Teams>(admin.request, "get", "/api/teams");
  expect(adminTeams.teams.map((t) => t.id), "joined, says the page, and the roster disagrees").toContain(teamId);

  // The superadmin lets a partner in from the admin screen.
  const partner = freshEmail("partner");
  await adminPage.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await adminPage.goto("/");
  await adminPage.getByRole("button", { name: "Account menu" }).click();
  await adminPage.locator(".tb-dropdown").getByRole("menuitem", { name: "Admin stats" }).click();
  await adminPage.getByLabel("Email address to let in").fill(partner);
  const beforeLetIn = mailMark();
  await adminPage.getByRole("button", { name: "Let in", exact: true }).click();
  await expect(adminPage.locator(".admin-let-in-done")).toContainText(`${partner}, in the team Dagweave`, {
    timeout: 20_000,
  });

  const partnerCtx = await browser.newContext();
  const partnerPage = await partnerCtx.newPage();
  await partnerPage.goto(await linkSince(partner, beforeLetIn));
  await expect(partnerPage.locator("body")).toContainText("you're signed in", { timeout: 20_000 });
  await expect(partnerPage.getByRole("button", { name: "email me a link to set a password" })).toBeVisible();

  const partnerTeams = await call<Teams>(partnerCtx.request, "get", "/api/teams");
  const first = partnerTeams.teams.find((t) => t.personal);
  expect(first?.name, "a team named for an address reads as nobody's").toBe("Dagweave");

  await owner.close();
  await admin.close();
  await partnerCtx.close();
});
