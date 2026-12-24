// An invited user clicks the emailed link while signup is closed. The emailed
// link makes the account in one step, and the owner's copy of the link cannot.
import { test, expect } from "@playwright/test";
import { SEEDED, SEEDED_PASSWORD, call, freshEmail, linkSince, mailMark } from "./closed";

type Teams = { teams: { id: string; name: string }[]; activeTeamId: string };

test("the emailed invite link, opened signed out, makes the account and lands in the team", async ({ browser }, testInfo) => {
  test.setTimeout(180_000);
  const owner = await browser.newContext();
  await call(owner.request, "post", "/api/auth/login", { email: SEEDED, password: SEEDED_PASSWORD });
  const name = `Invite Page Co ${testInfo.retry}`;
  await call(owner.request, "post", "/api/teams", { name });
  const teamId = (await call<Teams>(owner.request, "get", "/api/teams")).teams.find((t) => t.name === name)?.id ?? "";
  await call(owner.request, "post", "/api/teams/" + teamId + "/groups", { name: "reviewers" });
  const colleague = freshEmail("colleague");
  const before = mailMark();
  const invite = await call<{ id: string; link: string }>(owner.request, "post", `/api/teams/${teamId}/invites`, {
    email: colleague,
    role: "editor",
  });
  const groups = await call<{ id: string; name: string }[]>(owner.request, "get", `/api/teams/${teamId}/groups`);
  await call(owner.request, "post", `/api/teams/${teamId}/groups/${groups[0].id}/members`, { inviteId: invite.id });
  const mailed = await linkSince(colleague, before);
  expect(mailed, "the email carries the owner's own link").not.toBe(invite.link);

  // The owner's copy proves no mailbox, so it offers a sign-in link and not a password.
  const other = await browser.newContext();
  const otherPage = await other.newPage();
  await otherPage.goto(invite.link);
  await expect(otherPage.locator(".auth-card")).toContainText("This is not the link from the invitation email", {
    timeout: 20_000,
  });
  await expect(otherPage.getByLabel("Password")).toHaveCount(0);
  await other.close();

  const mate = await browser.newContext();
  const page = await mate.newPage();
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(mailed);
  const card = page.locator(".auth-card");
  await expect(card).toContainText(`Create your account to join ${name}`, { timeout: 20_000 });
  await expect(card.getByLabel("Email")).toHaveValue(colleague);
  await card.getByLabel("Password").fill("a-partner-password-1");
  await card.getByRole("button", { name: "Create account and join" }).click();
  await page.waitForURL((u) => u.pathname === "/", { timeout: 20_000 });
  // Signed in at "/", the app opens on the workflows list.
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible({ timeout: 30_000 });

  const mine = await call<Teams>(mate.request, "get", "/api/teams");
  expect(mine.teams.map((t) => t.id), "landed, and the roster disagrees").toContain(teamId);
  expect(mine.activeTeamId, "joined a team and was left on another").toBe(teamId);
  const members = await call<{ email: string; pending?: boolean }[]>(
    owner.request,
    "get",
    `/api/teams/${teamId}/groups/${groups[0].id}/members`,
  );
  expect(members, "the group the owner put them in before they had an account").toEqual([
    expect.objectContaining({ email: colleague }),
  ]);
  expect(members[0].pending).toBeFalsy();
  await owner.close();
  await mate.close();
});
