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

// Auto-approve decides whether the person who builds a run identity may approve
// it themselves, so it is the switch that removes the second reader from a grant
// of cluster permissions. api/sa_specs.go saApprovalAdmin gates it on
// authz.ActionMemberManage.
//
// The read-back in the first test matters. setSAApproval replies with the
// autoApprove it was sent and not the one it stored, so a write that never
// persisted answers 200 with the value you asked for and the toggle draws itself
// on. Only the GET, which reads t.SAAutoApprove, can tell the difference.

test("an owner flips self-approval and the server kept it", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Who decides here");
  const pane = await openTeamPane(page, "Run identity");
  // The auto-approve label is the one thing the ready branch renders whether or
  // not a connector offered any permission templates, so it separates a loaded
  // seam from the "not set up on this deployment" notice that replaces the whole
  // pane. It is also the control the API calls below drive.
  await expect(pane).toContainText(
    "Let the person who builds an identity approve it themselves",
  );

  const on = await apiFetch(context.request, "put", "/api/sa-approval", {
    autoApprove: true,
  });
  expect(on.status(), "an owner is refused their own team's approval mode").toBe(200);

  const read = await apiFetch(context.request, "get", "/api/sa-approval");
  expect(read.status()).toBe(200);
  expect(
    (await read.json()).autoApprove,
    "the PUT answered 200 and stored nothing",
  ).toBe(true);

  // Off again, because a switch that only ever reads true is also a switch that
  // is stuck on, and the 200 above cannot tell those apart either.
  await apiFetch(context.request, "put", "/api/sa-approval", { autoApprove: false });
  const back = await apiFetch(context.request, "get", "/api/sa-approval");
  expect((await back.json()).autoApprove, "self-approval could not be turned off").toBe(
    false,
  );
});

test("an editor is refused by the server, not merely by the screen", async ({
  context,
  page,
}) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Not the editor's to flip");
  // signUp before addMember: the invite resolves an existing dagweave user by
  // address and 404s on one who has never signed up.
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  // Signup leaves everybody on a personal team where they are the owner, so
  // without this the request is made as an owner and passes for the wrong reason.
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "put", "/api/sa-approval", {
    autoApprove: true,
  });
  expect(
    res.status(),
    "an editor removed the second reader from their own cluster grants",
  ).toBe(403);
});

// A draft could only be copied, never changed, and a decided card never said who
// decided or why. Everything the pane reads is laid over here, because no
// connector on this pair offers a permission menu to build from.
test("a draft opens in the Build form and saves in place, and a card shows its decision", async ({
  context,
  page,
}) => {
  const { email, teamId } = await asNewOwner(context, page, "Edits its identities");
  const owner = (await listMembers(context.request, teamId)).find((m) => m.email === email)!;
  const draft = {
    id: "sa-draft", name: "reader", version: 1, state: "draft", templateId: "read-cm",
    params: { configMapName: "app-config" }, subjectType: "team", subjectId: teamId,
    scopeIds: ["sc-1"], createdAt: new Date().toISOString(),
  };
  const approved = {
    ...draft, id: "sa-ok", name: "deployer", state: "approved", decidedBy: owner.userId,
    decidedAt: new Date().toISOString(), decisionNote: "Needed for the nightly job",
  };
  let specs: Record<string, unknown>[] = [draft, approved];
  let put: Record<string, unknown> | null = null;
  await page.route("**/api/run-identity-templates", (route) =>
    route.fulfill({
      json: [{ connectorId: "e2e-cluster", templates: [{ id: "read-cm", label: "Read one ConfigMap", params: [{ name: "configMapName", label: "ConfigMap name", required: true }] }] }],
    }),
  );
  await page.route("**/api/dispatch-scopes", (route) =>
    route.fulfill({ json: [{ id: "sc-1", connectorId: "e2e-cluster", argoInstanceId: "", namespace: "team-a", grants: [], ephemeral: false }] }),
  );
  await page.route("**/api/sa-specs", (route) => route.fulfill({ json: specs }));
  await page.route("**/api/sa-specs/sa-draft", (route) => {
    put = route.request().postDataJSON();
    specs = [{ ...draft, ...put, params: (put as { params: unknown }).params }, approved];
    return route.fulfill({ json: specs[0] });
  });
  await page.route("**/api/sa-specs/sa-ok/fork", (route) => {
    const forked = { ...approved, id: "sa-v2", version: 2, state: "draft", decidedBy: undefined, decisionNote: undefined };
    specs = [forked, draft, approved];
    return route.fulfill({ json: forked });
  });

  const pane = await openTeamPane(page, "Run identity");
  const approvedCard = pane.locator(".team-card", { hasText: "deployer v1" });
  await expect(approvedCard.getByTestId("spec-decision")).toContainText(`Approved by ${email}`);
  await expect(approvedCard.getByTestId("spec-decision")).toContainText("Needed for the nightly job");
  const draftCard = pane.locator(".team-card", { hasText: "reader v1" });
  await expect(draftCard.getByTestId("spec-params")).toHaveText("configMapName = app-config");

  await draftCard.getByRole("button", { name: "Edit" }).click();
  await expect(pane.getByTestId("spec-editing")).toContainText("reader v1");
  await expect(pane.getByPlaceholder("Name", { exact: true })).toHaveValue("reader");
  await pane.getByPlaceholder("ConfigMap name").fill("other-config");
  await pane.getByRole("button", { name: "Save draft" }).click();
  await expect.poll(() => put).not.toBeNull();
  expect(put).toMatchObject({ name: "reader", templateId: "read-cm", params: { configMapName: "other-config" }, scopeIds: ["sc-1"], team: true });
  await expect(pane.getByTestId("spec-editing")).toHaveCount(0);
  await expect(draftCard.getByTestId("spec-params")).toHaveText("configMapName = other-config");

  await approvedCard.getByRole("button", { name: "New version" }).click();
  await expect(pane.getByTestId("spec-editing")).toContainText("deployer v2");
});
