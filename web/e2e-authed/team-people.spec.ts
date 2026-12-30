import { test, expect } from "@playwright/test";
import {
  addMember,
  asNewOwner,
  freshEmail,
  apiFetch,
  listMembers,
  openTeamPane,
  signUp,
} from "./authed";

// "A team needs at least one owner, so you can't change this role." That
// sentence is a promise the People pane makes. This checks both halves: the select
// that hides the other roles, and the server, which has to refuse anyway, because
// a select is decoration to anybody holding an API token.

const LAST_OWNER = "A team needs at least one owner, so you can't change this role.";

test("the last owner's row has nowhere else to go, and says why", async ({
  context,
  page,
}) => {
  const { email } = await asNewOwner(context, page, "One owner");
  const pane = await openTeamPane(page, "People");

  const role = pane.getByLabel(`Role for ${email}`);
  await expect(role).toHaveValue("owner");
  await expect(role.locator("option")).toHaveText(["Owner"]);
  await expect(role).toHaveAttribute("title", LAST_OWNER);
});

test("the server refuses the demotion too, not just the select", async ({
  context,
  page,
}) => {
  const { teamId } = await asNewOwner(context, page, "Refused at the door");
  const members = await listMembers(context.request, teamId);
  const owner = members.find((m) => m.role === "owner");
  expect(owner, "the team this test just made has no owner").toBeTruthy();

  const res = await apiFetch(
    context.request,
    "patch",
    `/api/teams/${teamId}/members/${owner!.userId}`,
    { role: "editor" },
  );
  expect(res.status()).toBe(409);
  expect(await res.text()).toContain("last owner");
});

test("a second owner lifts the rule from both of them", async ({ context, page }) => {
  const second = freshEmail("co-owner");
  const { email, teamId } = await asNewOwner(context, page, "Two owners");
  await signUp(context.request, second);
  await addMember(context.request, teamId, second, "owner");

  const pane = await openTeamPane(page, "People");
  for (const who of [email, second]) {
    const role = pane.getByLabel(`Role for ${who}`);
    await expect(role).not.toHaveAttribute("title", LAST_OWNER);
    await expect(role.locator("option")).toHaveText(["Owner", "Admin", "Editor", "Viewer"]);
  }
});

test("the viewer role says how much a viewer can read", async ({ context, page }) => {
  await asNewOwner(context, page, "Readers");
  const pane = await openTeamPane(page, "People");
  await expect(
    pane.getByText("Reads every workflow, run and log in this team, including artifacts. Can't change or run anything."),
  ).toBeVisible();
});
