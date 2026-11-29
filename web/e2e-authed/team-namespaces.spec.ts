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

// The last of the seven Team settings panes.
//
// The lead paragraph is the assertion. Deleting one of these namespaces destroys
// what is inside it, and this pane is the only place that says so before somebody
// clicks. The sentence is pinned here so it is not softened.

test("the namespaces pane warns what a delete takes with it", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Ephemera Ltd");
  const pane = await openTeamPane(page, "Namespaces");
  await expect(pane.locator(".team-pane-title")).toHaveText("Namespaces");
  await expect(pane).toContainText("Dagweave creates these namespaces and deletes them");
  await expect(pane).toContainText("with every pod, volume and secret inside");
});

test("an editor cannot claim a namespace dagweave would create and delete", async ({
  context,
  page,
}) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Ephemera two");
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  // Signup leaves everybody on a personal team where they are the owner, so
  // without this the request is made as an owner and passes for the wrong reason.
  await switchTeam(context.request, teamId);

  // This pins the refusal. Take the authorize call out of scopeAdmin and the
  // request carries on to the connector lookup, which answers
  // 404 {"error":"connector not found"} for the made-up id below, so the 403 here
  // comes from the gate and not from anything further in.
  //
  // It does not pin the order of scopeAdmin against the EphemeralNamespaces check:
  // moving the nil check above scopeAdmin leaves this green. EphemeralNamespaces is
  // not nil on the e2e pair, which is why the disabled-gate run reaches the
  // connector lookup at all.
  const res = await apiFetch(context.request, "post", "/api/dispatch-scopes/ephemeral", {
    connectorId: "nope",
    namespace: "editors-own",
    mode: "group",
  });
  expect(res.status(), "an editor claimed a namespace dagweave would create and delete").toBe(403);
});

// The namespace comes off what the cluster says it serves and is not free text,
// and a scope nobody holds a grant on can be removed.
test("a scope's namespace is picked from the cluster, and an empty scope can be removed", async ({
  context,
  page,
}) => {
  const { email } = await asNewOwner(context, page, "Scoped Co");
  const conn = await apiFetch(context.request, "post", "/api/connectors", { name: "prod" });
  expect(conn.status(), await conn.text()).toBe(200);
  // A pending connector has reported nothing, so the served list is laid over the real one.
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const list = (await res.json()) as Record<string, unknown>[];
    await route.fulfill({
      response: res,
      json: list.map((c) => ({
        ...c,
        servedInstances: [
          { argoInstanceId: "default", namespace: "argo", healthy: true },
          { argoInstanceId: "default", namespace: "team-a", healthy: false },
        ],
      })),
    });
  });
  // The editor read the cluster list before the route was there.
  await page.reload();
  await expect(page.locator(".name-input")).toBeVisible();

  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Clusters", exact: true }).click();
  const row = page.locator(".connector-item", { hasText: "prod" });
  await expect(row.getByTestId("conn-namespaces")).toHaveText("Runs in argo, team-a (not healthy)");
  await page.getByRole("dialog", { name: "Clusters" }).getByRole("button", { name: "Close" }).click();

  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Team settings", exact: true }).click();
  await page.locator(".team-nav-item", { hasText: "Dispatch scoping" }).click();
  const pane = page.locator(".team-pane");
  await pane.getByLabel("Cluster").selectOption({ label: "prod" });
  const where = pane.getByLabel("Namespace");
  await expect(where.locator("option")).toHaveText(["The whole cluster", "argo", "team-a (not healthy)"]);
  await where.selectOption({ label: "argo" });
  await pane.getByLabel("Who").selectOption({ label: email });
  await pane.getByRole("button", { name: "Allow" }).click();

  const card = pane.locator(".team-card", { hasText: "prod / default / argo" });
  await expect(card).toContainText(email);
  await expect(card.getByRole("button", { name: "Remove" })).toHaveCount(0);
  await card.getByTitle(`Revoke ${email}`).click();
  await card.getByRole("button", { name: "Remove" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(card).toHaveCount(0);

  const left = await apiFetch(context.request, "get", "/api/dispatch-scopes");
  expect(await left.json(), "the removed scope is still on the server").toEqual([]);
});
