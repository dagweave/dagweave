// The owner invites a design partner and the partner gets the email. These specs
// hold what the People pane says after Invite, that a pending invitee can wait in
// a group, and that a team can be renamed away from its owner's address.
import { test, expect } from "@playwright/test";
import { asNewOwner, call, freshEmail, openTeamPane, signIn, signUp } from "./authed";

test("a sent invite says it was emailed, and the link is only a Copy link in the list", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Emailed Invite Co");
  // No mail provider here, so the answer is rewritten; api/invites_test.go covers the server deciding it.
  let answered = 0;
  await page.route("**/api/teams/*/invites", async (route) => {
    if (route.request().method() !== "POST") return route.continue();
    const res = await route.fetch();
    const body = await res.json();
    expect(body.mail, "the server said something other than off with no mailer").toBe("off");
    answered++;
    await route.fulfill({ response: res, json: { ...body, mail: "sent" } });
  });
  const pane = await openTeamPane(page, "People");
  const colleague = freshEmail("emailed");
  await pane.getByPlaceholder("Email address").fill(colleague);
  await pane.getByRole("button", { name: "Invite", exact: true }).click();

  await expect(pane.getByRole("status")).toHaveText(
    `Invitation emailed to ${colleague}. They join the team when they accept it.`,
  );
  expect(answered, "the invite answer was never rewritten, so this proved nothing").toBe(1);
  await expect(pane.getByLabel("Invite link")).toHaveCount(0);
  const row = pane.locator(".team-person.pending", { hasText: colleague });
  await expect(row.getByRole("button", { name: "Copy link" })).toBeVisible();
});

test("with nothing to send mail, the screen says so and hands over the link", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Unmailed Invite Co");
  const pane = await openTeamPane(page, "People");
  const colleague = freshEmail("unmailed");
  await pane.getByPlaceholder("Email address").fill(colleague);
  await pane.getByRole("button", { name: "Invite", exact: true }).click();

  await expect(pane.getByRole("status")).toContainText(
    `Email isn't set up on this server, so nothing went to ${colleague}. Copy this link and send it to them yourself.`,
  );
  await expect(pane.getByLabel("Invite link")).toHaveValue(/\/invite\?token=./);
  await expect(pane).not.toContainText("emailed");
});

test("an invitee put in a group before they have an account is in it once they accept", async ({
  browser,
  context,
  page,
}) => {
  test.setTimeout(180_000);
  const { teamId } = await asNewOwner(context, page, "Waiting Group Co");
  await call(context.request, "post", `/api/teams/${teamId}/groups`, { name: "reviewers" });
  const colleague = freshEmail("grouped");
  const invite = await call<{ link: string }>(context.request, "post", `/api/teams/${teamId}/invites`, {
    email: colleague,
    role: "editor",
  });

  const pane = await openTeamPane(page, "Groups");
  await pane.getByRole("button", { name: "reviewers" }).click();
  await pane.getByLabel("Add a teammate").selectOption({ label: `${colleague} (invited)` });
  await pane.getByRole("button", { name: "Add", exact: true }).click();
  const waiting = pane.locator(".team-person.pending", { hasText: colleague });
  await expect(waiting).toContainText("pending");

  const mate = await browser.newContext();
  await signUp(mate.request, colleague);
  await signIn(mate.request, colleague);
  await call(mate.request, "post", "/api/invites/accept", {
    token: new URL(invite.link).searchParams.get("token"),
  });
  await mate.close();

  // Closed and opened again, so the list is read after the accept.
  await pane.getByRole("button", { name: "reviewers" }).click();
  await pane.getByRole("button", { name: "reviewers" }).click();
  const joined = pane.locator(".team-person", { hasText: colleague });
  await expect(joined).toBeVisible();
  await expect(joined).not.toHaveClass(/pending/);
  const groups = await call<{ id: string; name: string }[]>(context.request, "get", `/api/teams/${teamId}/groups`);
  const reviewers = groups.find((g) => g.name === "reviewers");
  const members = await call<{ userId: string; email: string; pending?: boolean }[]>(
    context.request,
    "get",
    `/api/teams/${teamId}/groups/${reviewers?.id}/members`,
  );
  expect(members, "the group the owner put them in").toEqual([
    expect.objectContaining({ email: colleague, userId: expect.stringMatching(/./) }),
  ]);
  expect(members[0].pending, "still pending after the accept").toBeFalsy();
});

test("an owner renames the team and the switcher shows the new name", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Called By An Address");
  await openTeamPane(page, "People");
  await page.locator(".team-identity").getByRole("button", { name: "Rename" }).click();
  await page.getByLabel("Team name").fill("Acme");
  await page.locator(".team-identity").getByRole("button", { name: "Save" }).click();

  await expect(page.locator(".team-identity-name")).toHaveText("Acme");
  await page.locator(".settings-item", { hasText: /^Team$/ }).click();
  await expect(page.locator(".team-rail .team-nav-label", { hasText: /^Acme$/ })).toBeVisible();
  const { teams } = await call<{ teams: { id: string; name: string }[] }>(context.request, "get", "/api/teams");
  expect(teams.find((t) => t.id === teamId)?.name).toBe("Acme");
});

// After a reload the row must still have a link, or a way to send one, and
// inviting the address again must not take a second seat.
test("a pending invite can be sent again, and a second invite to that address is refused", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Resend Co");
  let pane = await openTeamPane(page, "People");
  const colleague = freshEmail("resend");
  await pane.getByPlaceholder("Email address").fill(colleague);
  await pane.getByRole("button", { name: "Invite", exact: true }).click();
  const first = await pane.getByLabel("Invite link").inputValue();

  await page.reload();
  pane = await openTeamPane(page, "People");
  const row = pane.locator(".team-person.pending", { hasText: colleague });
  await expect(row.getByRole("button", { name: "Copy link" })).toHaveCount(0);
  await row.getByRole("button", { name: "New link" }).click();
  await expect(pane.getByLabel("Invite link")).toHaveValue(/\/invite\?token=./);
  expect(await pane.getByLabel("Invite link").inputValue(), "New link handed back the old link").not.toBe(first);
  await expect(row.getByRole("button", { name: "Copy link" })).toBeVisible();

  await pane.getByPlaceholder("Email address").fill(colleague);
  await pane.getByRole("button", { name: "Invite", exact: true }).click();
  await expect(pane.locator(".modal-error")).toContainText("already has a pending invite");
  await expect(pane.locator(".team-person.pending", { hasText: colleague })).toHaveCount(1);
});
