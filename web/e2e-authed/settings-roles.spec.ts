import { test, expect } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  freshEmail,
  listMembers,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
} from "./authed";

test("a server without email does not promise alert email", async ({ context, page }) => {
  await asNewOwner(context, page, "No mail Co");
  const pane = await openTeamPane(page, "Notifications");
  await expect(pane.getByTestId("notif-recipients")).toHaveText(
    "Email is not set up on this server and there is no Slack webhook, so nobody gets these alerts.",
  );
  await expect(pane.getByLabel("Send alert email to")).toHaveAttribute("readonly", "");
  await pane.getByLabel("Slack webhook").fill("https://hooks.slack.test/x");
  await expect(pane.getByTestId("notif-recipients")).toHaveText(
    "Email is not set up on this server, so alerts go by Slack only.",
  );
});

test("dispatch scoping says when it refuses nothing", async ({ context, page }) => {
  await asNewOwner(context, page, "Scoping Co");
  const pane = await openTeamPane(page, "Dispatch scoping");
  const box = pane.getByRole("checkbox", { name: "Refuse dispatches nobody has been granted" });
  const note = pane.getByText("Not enforced: runs and triggers without a grant still start.");
  await expect(box).toBeVisible();
  if (await box.isChecked()) await box.uncheck();
  await expect(note).toBeVisible();
  await box.click();
  await page.getByRole("button", { name: "Turn on" }).click();
  await expect(box).toBeChecked();
  await expect(note).toHaveCount(0);
});

test("a new token comes with a call that works, and the audit scope says what it shows", async ({ context, page }) => {
  await asNewOwner(context, page, "Token Co");
  await page.goto("/settings/tokens");
  const pane = page.getByRole("region", { name: "API tokens" });
  await expect(pane.getByRole("checkbox", { name: "Read the audit log" })).toHaveAccessibleDescription(
    "Shows who did what across the team, including email addresses.",
  );
  await pane.getByLabel("Token name").fill("ci");
  await pane.getByRole("button", { name: "Create token" }).click();
  const secret = await pane.locator("code.token-plaintext").innerText();
  const curl = await pane.getByLabel("Example call", { exact: true }).innerText();
  expect(curl).toContain("Bearer $DAGWEAVE_TOKEN");
  expect(curl).not.toContain(secret);
  const url = new URL(curl.split(" ").pop()!);
  const res = await page.request.get(url.pathname, { headers: { Authorization: `Bearer ${secret}` } });
  expect(res.status()).toBe(200);
});

test("a viewer is offered only what a viewer can use, and a removed one is told", async ({ context, page }) => {
  const viewer = freshEmail("viewer");
  const { email: owner, teamId } = await asNewOwner(context, page, "Leaving Co");
  await signOut(context.request);
  await signUp(context.request, viewer);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, viewer, "viewer");
  await signOut(context.request);
  await signIn(context.request, viewer);
  await switchTeam(context.request, teamId);

  await page.goto("/settings/tokens");
  const pane = page.getByRole("region", { name: "API tokens" });
  await expect(pane.getByText("Your role limits what this token can do.")).toBeVisible();
  await expect(pane.getByRole("checkbox", { name: "Read runs" })).toBeVisible();
  for (const name of ["Start and stop runs", "Save workflows", "Read the audit log", "Remove connectors, machines and data sources"]) {
    await expect(pane.getByRole("checkbox", { name })).toHaveCount(0);
  }

  await signOut(context.request);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  const gone = (await listMembers(context.request, teamId)).find((m) => m.email === viewer)!;
  const removed = await apiFetch(context.request, "delete", `/api/teams/${teamId}/members/${gone.userId}`);
  expect(removed.status()).toBe(204);
  await signOut(context.request);
  await signIn(context.request, viewer);

  await page.goto("/workflows");
  const notice = page.getByRole("status").filter({ hasText: "You are no longer in Leaving Co." });
  await expect(notice).toBeVisible();
  await page.reload();
  await expect(page.locator("#main-content")).toBeAttached();
  await expect(notice).toHaveCount(0);

  // Two teams gone between visits are both named.
  await page.addInitScript((key) => {
    localStorage.setItem(key, JSON.stringify([{ id: "gone-1", name: "One Co" }, { id: "gone-2", name: "Two Co" }]));
  }, `dagweave.teams.${gone.userId}`);
  await page.reload();
  await expect(page.getByRole("status").filter({ hasText: "You are no longer in One Co or Two Co." })).toBeVisible();
});
