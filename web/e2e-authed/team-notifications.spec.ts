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
} from "./authed";

// Run-failure alerts are how a user finds out their workflow stopped working
// while they were asleep, so the pane that configures them gets driven here.
//
// The connector-offline box is stored inverted: the screen shows
// checked={!muteConnectorOffline}. A round trip through the screen alone would
// pass even if both the write and the read had the inversion backwards, so this
// test reads the seam and the screen and demands they agree.

const NOTIFY_TO = "alerts@dagweave.test";

test("what the notifications pane shows is what the server was told", async ({
  context,
  page,
}) => {
  const { teamId } = await asNewOwner(context, page, "Klaxon");
  const pane = await openTeamPane(page, "Notifications");

  await pane.getByLabel("Alert when a run fails").check();
  await pane.getByLabel("Alert when a cluster goes offline").uncheck();
  await pane.getByLabel("Send alert email to").fill(NOTIFY_TO);
  await expect(pane.getByTestId("notif-recipients")).toHaveText(`Alert email goes to ${NOTIFY_TO}.`);
  await pane.getByRole("button", { name: "Save" }).click();
  await expect(pane.getByRole("button", { name: "Saved" })).toBeVisible();

  // Unticking "alert when a cluster goes offline" has to arrive as mute=true.
  const saved = await call<{
    notifyOnFailure: boolean;
    notifyEmail: string;
    muteConnectorOffline: boolean;
  }>(context.request, "get", `/api/teams/${teamId}/notifications`);
  expect(saved.notifyOnFailure, "the run-failure alert did not reach the server").toBe(true);
  expect(saved.notifyEmail).toBe(NOTIFY_TO);
  expect(
    saved.muteConnectorOffline,
    "unticking connector-offline alerts left them switched on",
  ).toBe(true);

  // And the screen has to read it back the same way round.
  await page.reload();
  const again = await openTeamPane(page, "Notifications");
  await expect(again.getByLabel("Alert when a run fails")).toBeChecked();
  await expect(again.getByLabel("Alert when a cluster goes offline")).not.toBeChecked();
});

test("an editor cannot redirect a team's alerts", async ({ context, page }) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Klaxon two");
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "put", `/api/teams/${teamId}/notifications`, {
    notifyOnFailure: true,
    notifyEmail: "elsewhere@dagweave.test",
    slackWebhookUrl: "",
    muteConnectorOffline: false,
  });
  expect(res.status(), "an editor pointed this team's alerts at their own address").toBe(403);
});

// A team made with "Create a team" has an id no user shares, so a blank address
// box would send every alert to nobody. The pane names who gets it.
test("a blank alert address names the team's owners", async ({ context, page }) => {
  const second = freshEmail("co-owner");
  const { email, teamId } = await asNewOwner(context, page, "Klaxon three");
  await signUp(context.request, second);
  await signIn(context.request, email);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, second, "owner");

  const pane = await openTeamPane(page, "Notifications");
  const who = pane.getByTestId("notif-recipients");
  await expect(who).toContainText("Alert email goes to the team's owners:");
  await expect(who).toContainText(email);
  await expect(who).toContainText(second);
});
