import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import { addMember, apiFetch, asNewOwner, createTeam, freshEmail, openTeamPane, signUp, switchTeam } from "./authed";

async function send(request: APIRequestContext, method: "post" | "delete", url: string, data?: unknown) {
  const res = await apiFetch(request, method, url, data);
  expect(res.ok(), await res.text()).toBe(true);
  return res.json().catch(() => null);
}

const newGroup = (request: APIRequestContext, teamId: string, name: string): Promise<{ id: string }> =>
  send(request, "post", `/api/teams/${teamId}/groups`, { name });

async function newWorkflow(request: APIRequestContext, name: string): Promise<string> {
  const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
  return (await send(request, "post", "/api/workflows", { name, kind: "WorkflowTemplate", nodes: [node], edges: [] })).id;
}

// A live group and a deleted one, each to be given something.
async function twoGroups(request: APIRequestContext, teamId: string) {
  const live = await newGroup(request, teamId, "Platform");
  const gone = await newGroup(request, teamId, "Leavers");
  return { live: live.id, gone: gone.id };
}

// Deleting a group takes its grants too, and one is left only when that clean-up fails. So the grant stays and the
// group is left out of the list.
const hideGroup = (page: Page, groupId: string) =>
  page.route(/\/api\/teams\/[^/]+\/groups$/, async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const response = await route.fetch();
    const groups: { id: string }[] = await response.json();
    await route.fulfill({ response, json: groups.filter((g) => g.id !== groupId) });
  });

async function openShare(page: Page, workflow: string) {
  await page.goto("/");
  await page.locator(".ws-panel").getByRole("button", { name: `Actions for ${workflow}` }).click();
  await page.getByRole("menuitem", { name: "Share" }).click();
  return page.getByRole("dialog", { name: `Share · ${workflow}` });
}

// No cluster here offers a permission menu, so the identity given to a group is laid over.
const withGroupIdentities = (page: Page, groupIds: string[]) =>
  page.route("**/api/sa-specs", (route) =>
    route.fulfill({
      json: groupIds.map((subjectId, i) => ({
        id: `sa-${i}`, name: `reader-${i}`, version: 1, state: "draft", templateId: "read-cm", params: {},
        subjectType: "group", subjectId, scopeIds: [], createdAt: new Date().toISOString(),
      })),
    }),
  );

const failGroupsRead = (page: Page) =>
  page.route(/\/api\/teams\/[^/]+\/groups$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ status: 500, json: { error: "no" } }) : route.fallback(),
  );

test("the audit log names who joined and left a group", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Group audit");
  const request = context.request;
  const member = freshEmail("member");
  const invited = freshEmail("invited");
  await signUp(request, member);
  await addMember(request, teamId, member, "editor");
  const { userId } = (await (await apiFetch(request, "get", `/api/teams/${teamId}/members`)).json()).find(
    (m: { email: string }) => m.email === member,
  );
  await send(request, "post", `/api/teams/${teamId}/invites`, { email: invited, role: "editor" });
  const inviteId = (await (await apiFetch(request, "get", `/api/teams/${teamId}/invites`)).json()).find(
    (i: { email: string }) => i.email === invited,
  ).id;
  const { id } = await newGroup(request, teamId, "Platform");
  const members = `/api/teams/${teamId}/groups/${id}/members`;
  await send(request, "post", members, { userId });
  await send(request, "delete", `${members}/${userId}`);
  await send(request, "post", members, { inviteId });
  await send(request, "delete", `/api/teams/${teamId}/groups/${id}/invites/${inviteId}`);

  await page.reload();
  await openHeaderItem(page, "Audit log");
  const log = page.getByRole("region", { name: "Audit log" });
  for (const sentence of [
    `Added ${member} to the group Platform`,
    `Removed ${member} from the group Platform`,
    `Added ${invited} (invited) to the group Platform`,
    `Removed ${invited} (invited) from the group Platform`,
  ]) {
    await expect(log.getByRole("button", { name: sentence })).toHaveCount(1);
    await expect(log).toContainText(sentence);
  }
});

test("the Share dialog says a group was deleted, and its grant can be revoked", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Shared with groups");
  const request = context.request;
  const { live, gone } = await twoGroups(request, teamId);
  const workflow = await newWorkflow(request, "shared-to-groups");
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: live, relation: "editor" });
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: gone, relation: "viewer" });
  await hideGroup(page, gone);

  const dialog = await openShare(page, "shared-to-groups");
  const labels = dialog.locator(".team-member-email");
  await expect(labels.filter({ hasText: "Deleted group" })).toHaveCount(1);
  await expect(labels.filter({ hasText: "Platform" })).toHaveCount(1);
  await expect(dialog).not.toContainText(gone);

  // A group made while the dialog is open is read again, not called deleted.
  const late = await newGroup(request, teamId, "Latecomers");
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: late.id, relation: "viewer" });
  const deleted = dialog.locator(".team-member-row", { hasText: "Deleted group" });
  await deleted.getByRole("button", { name: "Revoke" }).click();
  await dialog.getByRole("button", { name: "Remove access" }).click();
  await expect(labels.filter({ hasText: "Latecomers" })).toHaveCount(1);
  await expect(dialog).not.toContainText("Deleted group");

  // The same after sharing with somebody, which reloads the list too.
  const later = await newGroup(request, teamId, "Afternoon shift");
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: later.id, relation: "viewer" });
  await dialog.getByRole("combobox").first().selectOption(`group:${live}`);
  await dialog.getByRole("button", { name: "Share", exact: true }).click();
  await expect(labels.filter({ hasText: "Afternoon shift" })).toHaveCount(1);

  // Once reading them again fails, the list in hand can no longer show that a group is gone.
  await failGroupsRead(page);
  const unread = await newGroup(request, teamId, "Night shift");
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: unread.id, relation: "viewer" });
  await labels.filter({ hasText: "Afternoon shift" }).locator("..").getByRole("button", { name: "Revoke" }).click();
  await dialog.getByRole("button", { name: "Remove access" }).click();
  await expect(labels.filter({ hasText: unread.id })).toHaveCount(1);
  await expect(dialog).not.toContainText("Deleted group");
});

test("Dispatch scoping and Run identity say a group was deleted", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Scoped to groups");
  const request = context.request;
  const { live, gone } = await twoGroups(request, teamId);
  const { id: connectorId } = await send(request, "post", "/api/connectors", { name: "prod" });
  const grant = (groupId: string, namespace: string) =>
    send(request, "post", "/api/dispatch-scopes/grants", { connectorId, namespace, groupId });
  await grant(live, "team-ns");
  await grant(gone, "team-ns");
  await hideGroup(page, gone);
  await withGroupIdentities(page, [live, gone]);

  await page.reload();
  const pane = await openTeamPane(page, "Dispatch scoping");
  const revoke = (who: string) => pane.getByRole("button", { name: `Revoke ${who} from prod / team-ns`, exact: true });
  await expect(revoke("Deleted group")).toBeVisible();
  await expect(revoke("Platform (group)")).toBeVisible();
  await expect(pane).not.toContainText(gone);

  const late = await newGroup(request, teamId, "Latecomers");
  await grant(late.id, "other-ns");
  await revoke("Deleted group").click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
  await expect(pane.getByRole("button", { name: /^Revoke Latecomers \(group\) from/ })).toBeVisible();
  await expect(pane).not.toContainText("Deleted group");

  const identities = (await openTeamPane(page, "Run identity")).locator(".team-card-meta");
  await expect(identities).toContainText(["Platform", "Deleted group"]);

  await openTeamPane(page, "Dispatch scoping");
  await failGroupsRead(page);
  const unread = await newGroup(request, teamId, "Night shift");
  await grant(unread.id, "night-ns");
  await revoke("Platform (group)").click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
  await expect(pane.getByRole("button", { name: `Revoke ${unread.id} (group) from prod / night-ns` })).toBeVisible();
  await expect(pane).not.toContainText("Deleted group");
});

test("another team's groups, still held after a switch, call none of this team's deleted", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Switched back to");
  const request = context.request;
  const { live } = await twoGroups(request, teamId);
  const { id: connectorId } = await send(request, "post", "/api/connectors", { name: "prod" });
  await send(request, "post", "/api/dispatch-scopes/grants", { connectorId, namespace: "team-ns", groupId: live });

  // A second team to look at, with this one still the active team.
  await createTeam(request, "Elsewhere");
  await switchTeam(request, teamId);

  await page.reload();
  const pane = await openTeamPane(page, "Dispatch scoping");
  await expect(pane.getByRole("button", { name: "Revoke Platform (group) from prod / team-ns" })).toBeVisible();

  // Look at the other team, then come back while this team's groups are still on their way.
  await openTeamPane(page, "Team");
  const teams = page.locator(".team-rail");
  const otherRead = page.waitForResponse((r) => /\/groups$/.test(r.url()) && !r.url().includes(teamId));
  await teams.locator(".team-nav-item", { hasText: "Elsewhere" }).click();
  await otherRead;
  await page.route(`**/api/teams/${teamId}/groups`, () => {});
  await teams.locator(".team-nav-item", { hasText: "Switched back to" }).click();
  await openTeamPane(page, "Dispatch scoping");
  await expect(pane.getByRole("button", { name: `Revoke ${live} (group) from prod / team-ns` })).toBeVisible();
  await expect(pane).not.toContainText("Deleted group");
});

test("a permission saved after a switch leaves the other team its own groups", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Left behind");
  const request = context.request;
  const { live } = await twoGroups(request, teamId);
  await send(request, "post", "/api/connectors", { name: "prod" });
  const elsewhere = await createTeam(request, "Elsewhere");
  await newGroup(request, elsewhere, "Outsiders");
  await switchTeam(request, teamId);

  await page.reload();
  const pane = await openTeamPane(page, "Dispatch scoping");
  await pane.getByLabel("Cluster").selectOption({ label: "prod" });
  await pane.getByLabel("Namespace").fill("team-ns");
  await pane.getByLabel("Who").selectOption(`group:${live}`);

  // The list read after the save is held until the other team is on screen.
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  await page.route("**/api/dispatch-scopes", async (route) => {
    if (route.request().method() === "GET") await held;
    await route.fallback();
  });
  const reread = page.waitForRequest((r) => r.url().endsWith("/api/dispatch-scopes") && r.method() === "GET");
  await pane.getByRole("button", { name: "Allow", exact: true }).click();
  await reread;
  await openTeamPane(page, "Team");
  await page.locator(".team-rail .team-nav-item", { hasText: "Elsewhere" }).click();
  await openTeamPane(page, "Groups");
  await expect(pane.locator(".team-group-name")).toHaveText(/Outsiders/);

  const late = page.waitForResponse((r) => r.url().endsWith(`/api/teams/${teamId}/groups`));
  release();
  await (await late).finished();
  // Long enough for the answer to be drawn, were it going to be.
  await page.waitForTimeout(500);
  await expect(pane.locator(".team-group-name")).toHaveText(/Outsiders/);
});

test("a failed groups read calls no group deleted", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Groups unread");
  const request = context.request;
  const { live } = await twoGroups(request, teamId);
  const { id: connectorId } = await send(request, "post", "/api/connectors", { name: "prod" });
  await send(request, "post", "/api/dispatch-scopes/grants", { connectorId, namespace: "team-ns", groupId: live });
  const workflow = await newWorkflow(request, "shared-unread");
  await send(request, "post", `/api/workflow/${workflow}/grants`, { groupId: live, relation: "editor" });
  await withGroupIdentities(page, [live]);

  await failGroupsRead(page);
  const dialog = await openShare(page, "shared-unread");
  await expect(dialog.locator(".team-member-email").filter({ hasText: live })).toHaveCount(1);
  await expect(dialog).not.toContainText("Deleted group");

  await page.goto("/");
  await page.locator(".ws-head").getByRole("button", { name: "New workflow" }).click();
  const pane = await openTeamPane(page, "Dispatch scoping");
  await expect(pane.getByRole("button", { name: `Revoke ${live} (group) from prod / team-ns` })).toBeVisible();
  await expect(pane).not.toContainText("Deleted group");

  const identity = await openTeamPane(page, "Run identity");
  await expect(identity.locator(".team-card-meta")).toContainText(live);
  await expect(identity).not.toContainText("Deleted group");
});
