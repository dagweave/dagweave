import { test, expect } from "@playwright/test";
import { PASSWORD, call, createTeam, freshEmail, signIn, signUp } from "./authed";

// The seam between "an owner sent an invite" and "a colleague is on the team".
//
// api/invites_test.go exercises creating and redeeming a token, and
// TeamSettingsModal lists pending invites, but this opens the link an invited
// person receives. web/app/invite/page.tsx is the page that link lands on.
test("an invited colleague can open the link and is really on the team", async ({
  browser,
}) => {
  test.setTimeout(180_000);

  // The owner, who makes a team and invites somebody who does not exist yet.
  const ownerCtx = await browser.newContext();
  const owner = freshEmail("inviteowner");
  await signUp(ownerCtx.request, owner);
  await signIn(ownerCtx.request, owner);
  const teamId = await createTeam(ownerCtx.request, "Invite Seam Co");

  const colleague = freshEmail("invitee");
  const invite = await call<{ link: string }>(
    ownerCtx.request,
    "post",
    `/api/teams/${teamId}/invites`,
    { email: colleague, role: "editor" },
  );
  expect(invite.link, "the invite carried no link, so nothing could be sent").toContain("token=");
  const token = new URL(invite.link).searchParams.get("token") ?? "";
  expect(token, "the link has a token= with nothing after it").not.toBe("");

  // The colleague, in their own browser, as a different person entirely.
  const mateCtx = await browser.newContext();
  await signUp(mateCtx.request, colleague);
  await signIn(mateCtx.request, colleague);
  const page = await mateCtx.newPage();
  await page.goto(`/invite?token=${encodeURIComponent(token)}`);

  // Landing on the workspace is a claim the page can make on its own, so it is only half.
  await page.waitForURL((u) => u.pathname === "/", { timeout: 20_000 });

  // The half that proves it: ask the server whose teams these are. A page that
  // always said "joined" would pass everything above and leave the colleague outside.
  const { teams } = await call<{ teams: { id: string; name: string }[] }>(
    mateCtx.request,
    "get",
    "/api/teams",
  );
  expect(
    teams.map((t) => t.id),
    "the page said joined and the roster disagrees",
  ).toContain(teamId);

  await ownerCtx.close();
  await mateCtx.close();
});

// Signed out with an account: the page asks for that sign-in and accepts once the session exists.
test("an invited colleague who is signed out signs in on the invite page and lands in the team", async ({
  browser,
}) => {
  test.setTimeout(180_000);
  const ownerCtx = await browser.newContext();
  const owner = freshEmail("signinowner");
  await signUp(ownerCtx.request, owner);
  await signIn(ownerCtx.request, owner);
  const teamId = await createTeam(ownerCtx.request, "Signed Out Co");
  const colleague = freshEmail("signedout");
  const mateCtx = await browser.newContext();
  await signUp(mateCtx.request, colleague);
  const invite = await call<{ link: string }>(ownerCtx.request, "post", `/api/teams/${teamId}/invites`, {
    email: colleague,
    role: "viewer",
  });

  const page = await mateCtx.newPage();
  await page.goto(`/invite?token=${encodeURIComponent(new URL(invite.link).searchParams.get("token") ?? "")}`);
  const card = page.locator(".auth-card");
  await expect(card).toContainText(`Sign in as ${colleague} to join Signed Out Co.`, { timeout: 20_000 });
  await expect(card.getByRole("tab", { name: "Sign up" })).toHaveCount(0);
  await expect(card.getByLabel("Email")).toHaveValue(colleague);
  await card.getByRole("button", { name: "Next" }).click();
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Sign in" }).click();
  await page.waitForURL((u) => u.pathname === "/", { timeout: 20_000 });

  const { teams, activeTeamId } = await call<{ teams: { id: string }[]; activeTeamId: string }>(
    mateCtx.request,
    "get",
    "/api/teams",
  );
  expect(teams.map((t) => t.id), "signed in and landed, and the roster disagrees").toContain(teamId);
  expect(activeTeamId, "they joined a team and were left on another").toBe(teamId);
  await ownerCtx.close();
  await mateCtx.close();
});
