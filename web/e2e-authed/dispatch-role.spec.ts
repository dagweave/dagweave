import { test, expect } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import {
  addMember,
  asNewOwner,
  call,
  freshEmail,
  signIn,
  signUp,
  switchTeam,
  toEditor,
} from "./authed";

// A dispatch grant can name a team role, which covers that role and every role above it.
test("an owner grants a role dispatch on a namespace and revokes it", async ({ context, page }) => {
  await asNewOwner(context, page, `roles-${Date.now()}`);
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  // A pending connector has reported nothing, so the served list is laid over the real one.
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const list = (await res.json()) as Record<string, unknown>[];
    await route.fulfill({
      response: res,
      json: list.map((c) => ({
        ...c,
        servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
      })),
    });
  });
  // The editor read the cluster list before the route was there.
  await page.reload();
  await toEditor(page);

  // Not openTeamPane: its stand-in cluster list would take the place of the one above.
  await openHeaderItem(page, "Team settings");
  await page.locator(".settings-item", { hasText: "Dispatch scoping" }).click();
  const pane = page.locator(".team-pane");
  await pane.getByLabel("Cluster").selectOption({ label: "prod" });
  await pane.getByLabel("Namespace").selectOption({ label: "argo" });
  const who = pane.getByLabel("Who", { exact: true });
  await expect(who.locator('optgroup[label="Roles"] option')).toHaveText([
    "Owners only",
    "Admins and above",
    "Editors and above",
  ]);
  await expect(who.locator('option[value="role:viewer"]')).toHaveCount(0);
  await who.selectOption({ label: "Editors and above" });
  const posted = page.waitForRequest(
    (r) => r.method() === "POST" && r.url().endsWith("/api/dispatch-scopes/grants"),
  );
  await pane.getByRole("button", { name: "Allow" }).click();
  const body = (await posted).postDataJSON() as Record<string, unknown>;
  expect(body.role).toBe("editor");
  expect(body).not.toHaveProperty("userId");
  expect(body).not.toHaveProperty("groupId");

  const place = "prod / argo";
  const card = () => pane.locator(".team-card", { hasText: place });
  await expect(card().locator(".team-grant")).toContainText("Editors and above");

  await page.reload();
  await expect(card().locator(".team-grant")).toContainText("Editors and above");

  await card().getByRole("button", { name: `Revoke Editors and above from ${place}` }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
  // The last grant takes its row with it.
  await expect(card()).toHaveCount(0);

  await page.reload();
  await expect(pane.getByRole("button", { name: "Allow" })).toBeVisible();
  await expect(card()).toHaveCount(0);

  // The audit rows name the role, where a person's row names an address.
  await openHeaderItem(page, "Audit log");
  const log = page.getByRole("region", { name: "Audit log" });
  for (const action of ["scope.grant", "scope.revoke"]) {
    await expect(log.locator(".audit-row", { hasText: action }).locator(".audit-object")).toContainText(
      /prod \/ argo \(Argo instance default\) (to|from) Editors and above/,
    );
  }
});

test("Allow says what is missing, and a viewer's grant says what it is good for", async ({ context, page }) => {
  const viewer = freshEmail("viewer");
  const { email: owner, teamId } = await asNewOwner(context, page, `viewers-${Date.now()}`);
  await signUp(context.request, viewer);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, viewer, "viewer");
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  await page.reload();

  // Not openTeamPane: its stand-in cluster list would take the place of this team's one.
  await openHeaderItem(page, "Team settings");
  await page.locator(".settings-item", { hasText: "Dispatch scoping" }).click();
  const pane = page.locator(".team-pane");
  await expect(pane.getByLabel("Cluster").locator("option:checked")).toHaveText("prod");
  const allow = pane.getByRole("button", { name: "Allow" });
  await expect(pane.getByText("Choose who first.")).toBeVisible();
  await expect(allow).toHaveAccessibleDescription("Choose who first.");

  await pane.getByPlaceholder("Argo instance (optional)").fill("default");
  const who = pane.getByLabel("Who", { exact: true });
  await who.selectOption({ label: viewer });
  await expect(pane.getByText("Type a namespace, or clear the Argo instance.")).toBeVisible();
  await pane.getByPlaceholder("Argo instance (optional)").fill("");

  const note = "Viewer: can only start workflows shared with them as Can run.";
  await expect(who).toHaveAccessibleDescription(new RegExp(note));
  await allow.click();
  await expect(pane.locator(".team-grant")).toContainText(note);
});
