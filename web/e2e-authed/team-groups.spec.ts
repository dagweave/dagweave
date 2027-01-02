import { test, expect } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  freshEmail,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
} from "./authed";

// A group is how one grant covers several people, so who may build one is a
// security boundary. api/groups.go gates every write on manageableTeam, and this
// checks that from outside.

test("an owner can build a group, which is what the pane promises", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Carries a grant");
  const pane = await openTeamPane(page, "Groups");
  await expect(pane).toContainText("No groups yet.");

  await pane.getByPlaceholder("New group name").fill("operators");
  await pane.getByRole("button", { name: "Create group" }).click();

  await expect(pane.getByText("operators")).toBeVisible();
  await expect(pane).not.toContainText("No groups yet.");
  // The count is its own claim, and a list that renders while the count sticks at
  // zero is exactly the shape a stale piece of state gives you.
  await expect(pane.locator(".team-pane-count")).toHaveText("1 group");

  // renameGroup had no caller, so a typo in a group's name was there for good.
  await pane.locator(".team-group", { hasText: "operators" }).getByRole("button", { name: "Rename" }).click();
  await pane.getByLabel("New name for operators").fill("platform operators");
  await pane.getByRole("button", { name: "Save" }).click();
  await expect(pane.locator(".team-group-name")).toHaveText(/platform operators/);
  await expect(pane.getByLabel("New name for operators")).toHaveCount(0);
});

test("an editor cannot build one, and the server is what says so", async ({
  context,
  page,
}) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Not the editor's to build");
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  // Signup leaves everybody on a personal team where they are the owner, so
  // without this the request is made as an owner and passes for the wrong reason.
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "post", `/api/teams/${teamId}/groups`, {
    name: "mine now",
  });
  expect(res.status(), "an editor built a group that grants can hang off").toBe(403);
});

test("deleting a group names what it gives access to", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Group with access");
  const post = async (url: string, data: Record<string, unknown>) => {
    const res = await apiFetch(context.request, "post", url, data);
    expect(res.ok(), await res.text()).toBe(true);
    return res.json().catch(() => null);
  };
  const group = await post(`/api/teams/${teamId}/groups`, { name: "deployers" });
  await post(`/api/teams/${teamId}/groups`, { name: "nobodies" });
  const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
  const made = await post("/api/workflows", { name: "shared-to-group", kind: "WorkflowTemplate", nodes: [node], edges: [] });
  await post(`/api/workflow/${made.id}/grants`, { groupId: group.id, relation: "editor" });

  const pane = await openTeamPane(page, "Groups");
  const ask = async (name: string) => {
    await pane.locator(".team-group", { hasText: name }).getByRole("button", { name: "Delete" }).click();
    return page.getByRole("alertdialog", { name: `Delete ${name}?` });
  };
  let dialog = await ask("deployers");
  await expect(dialog).toContainText("This group gives access to:");
  await expect(dialog.getByRole("listitem")).toHaveText(["shared-to-group · Workflow · Can edit"]);
  await dialog.getByRole("button", { name: "Cancel" }).click();
  dialog = await ask("nobodies");
  await expect(dialog).toContainText("Nothing is shared with this group.");
});
