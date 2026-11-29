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

// Dispatch scoping decides which namespaces a person may send a run to, so who
// may change it is a security boundary. api/dispatch_scopes.go scopeAdmin gates
// every write on authz.ActionMemberManage, and this checks that an editor is
// refused.
//
// The second test is the one that matters. A UI that hides the control and a
// server that accepts the write anyway looks identical to a correct one from the
// screen, and the API is reachable by anyone who opens devtools.

test("an owner can set the scoping mode, so a refusal below means something", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Holds the keys");
  const pane = await openTeamPane(page, "Dispatch scoping");
  await expect(pane).toContainText("Choose which namespaces each person or group can dispatch to");

  const res = await apiFetch(context.request, "put", "/api/dispatch-scoping", {
    mode: "enforce",
  });
  expect(res.status(), "an owner is refused their own team's scoping").toBe(200);
});

test("an editor is refused by the server, not merely by the screen", async ({
  context,
  page,
}) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Not the editor's to set");
  // signUp before addMember: the invite resolves an existing dagweave user by
  // address and 404s on one who has never signed up.
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  // Signup leaves everybody on a personal team where they are the owner, so
  // without this the request is made as an owner and passes for the wrong reason.
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "put", "/api/dispatch-scoping", {
    mode: "off",
  });
  expect(
    res.status(),
    "an editor changed where this team's runs may be dispatched",
  ).toBe(403);
});
