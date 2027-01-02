import { test, expect } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  call,
  freshEmail,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
  withMail,
} from "./authed";

const MUTE = "Do not email me these alerts";

// The mute is the one thing in Notifications that belongs to the member and not to the
// team, so the role that can change nothing else is the one that has to be able to set it.
test("a viewer mutes alert emails for themselves, and it is still ticked after a reload", async ({ context, page }) => {
  const viewer = freshEmail("quiet");
  const { email: owner, teamId } = await asNewOwner(context, page, "Hush");
  await signUp(context.request, viewer);
  await signIn(context.request, owner);
  await addMember(context.request, teamId, viewer, "viewer");
  await signOut(context.request);
  await signIn(context.request, viewer);
  await switchTeam(context.request, teamId);

  // This server sends no email, and the opt-out is only there when the team has email.
  await page.route(/\/notifications\/summary$/, async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), email: true } });
  });

  // The team's settings hold the Slack webhook, so this page must not ask for them.
  const asked: string[] = [];
  page.on("request", (r) => {
    if (new URL(r.url()).pathname === `/api/teams/${teamId}/notifications`) asked.push(r.method());
  });
  await page.goto("/settings/notifications");
  const pane = await openTeamPane(page, "Notifications");
  const box = pane.getByRole("checkbox", { name: MUTE });
  await expect(pane.getByRole("heading", { name: "Notifications" })).toBeVisible();
  await expect(box).toBeEnabled();
  await expect(box).not.toBeChecked();
  await expect(box).toHaveAccessibleDescription("The rest of the team still gets them.");
  await expect(pane.locator("form")).toHaveCount(0);

  const saved = page.waitForResponse((r) => r.url().endsWith("/notifications/mute") && r.request().method() === "PUT");
  await box.check();
  expect((await saved).status()).toBe(200);

  await page.reload();
  const again = await openTeamPane(page, "Notifications");
  await expect(again.getByRole("checkbox", { name: MUTE })).toBeChecked();
  expect(asked, "a viewer's page asked for the settings only a manager may read").toEqual([]);

  // Nobody else's changed with it.
  await signOut(context.request);
  await signIn(context.request, owner);
  expect(await call(context.request, "get", `/api/teams/${teamId}/notifications/mute`)).toEqual({ muted: false });
});

test("an owner's mute takes them off the list of who is emailed and keeps their unsaved edits", async ({ context, page }) => {
  await withMail(page);
  const { email } = await asNewOwner(context, page, "Hush two");
  const pane = await openTeamPane(page, "Notifications");
  const who = pane.getByTestId("notif-recipients");
  await expect(who).toContainText(email);
  await expect(pane.getByTestId("notif-status")).toHaveText("On for failed runs and clusters going offline.");

  await pane.getByRole("checkbox", { name: MUTE }).check();
  await expect(who).toHaveText("No owner gets alert email and there is no Slack webhook, so nobody gets these alerts.");
  await pane.getByLabel("Slack webhook").fill("https://hooks.slack.test/not-saved");
  await expect(who).toHaveText("No owner gets alert email, so alerts go by Slack only.");
  await expect(pane.getByLabel("Slack webhook")).toHaveValue("https://hooks.slack.test/not-saved");
  await expect(pane.getByTestId("notif-status")).toContainText("On for failed runs and clusters going offline.");

  await pane.getByRole("checkbox", { name: MUTE }).uncheck();
  await expect(who).toContainText(email);
  await expect(pane.getByLabel("Slack webhook")).toHaveValue("https://hooks.slack.test/not-saved");
});

test("a mute that was not saved says so and does not stay ticked", async ({ context, page }) => {
  await withMail(page);
  const { teamId } = await asNewOwner(context, page, "Hush three");
  await page.route("**/notifications/mute", (route) =>
    route.request().method() === "PUT"
      ? route.fulfill({ status: 500, contentType: "application/json", body: '{"error":"the mute was not saved"}' })
      : route.fallback(),
  );
  const pane = await openTeamPane(page, "Notifications");
  const box = pane.getByRole("checkbox", { name: MUTE });
  await expect(box).toBeEnabled();
  await box.click();
  await expect(pane.locator(".modal-error")).toContainText("the mute was not saved");
  await expect(box).not.toBeChecked();
  const res = await apiFetch(context.request, "get", `/api/teams/${teamId}/notifications/mute`);
  expect(await res.json()).toEqual({ muted: false });
});
