import { test, expect, type Page } from "@playwright/test";
import {
  addMember,
  asNewOwner,
  freshEmail,
  openEditor,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
} from "./authed";

// The first tests in this repo that reach a screen behind auth.

test("a signed-in user is offered Team settings, which nothing could open before", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Reachable");
  await page.getByRole("button", { name: "Settings" }).click();
  await expect(
    page.locator(".tb-dropdown").getByRole("menuitem", { name: "Team settings", exact: true }),
  ).toBeVisible();
});

// .team-nav-item is worn by the team list as well as the pane list, so a bare
// match finds two of some names. The panes live in the last rail group.
function manageRail(page: Page) {
  return page.locator(".team-rail-group").last().locator(".team-nav-item");
}

// The panes behind canManage had no test, and the rail is the
// gate. Notifications is the plainest of them, so it is the one that says whether
// the gate works at all: an owner is offered it and an editor is not.
test("the panes an editor may not manage are not offered to one", async ({
  context,
  page,
}) => {
  const editor = freshEmail("notifpane");
  const { teamId } = await asNewOwner(context, page, "Notifications are the owner's");
  // The owner sees it, which proves the rail is not empty.
  await openTeamPane(page, "People");
  await expect(
    manageRail(page).filter({ hasText: "Notifications" }),
    "an owner is not offered the pane they are meant to manage",
  ).toHaveCount(1);
  await page.keyboard.press("Escape");

  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");
  await signOut(context.request);
  await signIn(context.request, editor);
  await switchTeam(context.request, teamId);
  await openEditor(page);

  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Team settings", exact: true })
    .click();
  await expect(page.locator(".team-panel")).toBeVisible();
  // People and Groups are everybody's, so their presence is what tells a missing
  // Notifications from a rail that never rendered.
  await expect(manageRail(page).filter({ hasText: "People" })).toHaveCount(1);
  await expect(
    manageRail(page).filter({ hasText: "Notifications" }),
    "an editor is offered a pane they cannot act on",
  ).toHaveCount(0);
});

test("a new account's own team is named after its owner, not their address", async ({ context, page }) => {
  const email = freshEmail("maud");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await openEditor(page);
  await openTeamPane(page, "People");
  await expect(page.locator(".team-identity-name")).toHaveText("Maud's team");
});

test("a fresh owner has no cluster, so the rail leaves the cluster panes out", async ({ context, page }) => {
  await asNewOwner(context, page, "No cluster yet");
  await openTeamPane(page, "People");
  await expect(manageRail(page).filter({ hasText: "Notifications" })).toHaveCount(1);
  for (const pane of ["Dispatch scoping", "Namespaces", "Run identity"]) {
    await expect(manageRail(page).filter({ hasText: pane }), `${pane} is offered with no cluster`).toHaveCount(0);
  }
});

