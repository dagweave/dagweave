import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import { addMember, apiFetch, asNewOwner, call, freshEmail, openTeamPane, signIn, signUp, switchTeam, withMail } from "./authed";

test.afterEach(({ page }) => page.unrouteAll({ behavior: "ignoreErrors" }));

const group = (page: Page, teamId: string, name: string) =>
  call<{ id: string }>(page.context().request, "post", `/api/teams/${teamId}/groups`, { name });

test("an open group says what it gives access to, and deleting it leaves no id behind", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Group Access");
  const { id } = await group(page, teamId, "data-eng");
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  const [cluster] = await call<{ id: string }[]>(context.request, "get", "/api/connectors");

  let pane = await openTeamPane(page, "Groups");
  await pane.getByRole("button", { name: /^data-eng/ }).click();
  await expect(pane).toContainText("Gives access to nothing yet.");

  await call(context.request, "post", "/api/dispatch-scopes/grants", {
    connectorId: cluster.id,
    argoInstanceId: "",
    namespace: "",
    groupId: id,
  });
  await page.reload();
  pane = await openTeamPane(page, "Groups");
  await pane.getByRole("button", { name: /^data-eng/ }).click();
  await expect(pane.locator(".confirm-details li")).toContainText("Permission to run");

  expect((await apiFetch(context.request, "delete", `/api/teams/${teamId}/groups/${id}`)).status()).toBe(204);
  await page.reload();
  pane = await openTeamPane(page, "Dispatch scoping");
  await expect(pane.locator(".team-card").first()).toBeVisible();
  await expect(pane).not.toContainText(id);
});

test("a share for a group that is gone is named, and Can run does not ask for Can view", async ({ context, page }) => {
  await asNewOwner(context, page, "Share Words");
  await call(context.request, "post", "/api/workflows", { name: "shared-one", nodes: [], edges: [] });
  await page.route("**/grants", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [{ groupId: "0f0f0f0f", relation: "runner" }] }) : route.fallback(),
  );
  await page.goto("/workflows");
  await page.getByRole("button", { name: /^Actions for / }).first().click();
  await page.getByRole("menuitem", { name: /Share/ }).click();
  const dialog = page.locator(".modal", { has: page.getByRole("heading", { name: /^Share/ }) });
  await expect(dialog.locator(".team-member-email")).toHaveText("Deleted group");
  await dialog.locator(".team-add select").nth(1).selectOption("runner");
  await expect(dialog).toContainText("Can run: start runs, but not change it.");
  await expect(dialog).not.toContainText("Give Can view");
});

test("token reads show the hour they were counted in as a span", async ({ context, page }) => {
  await asNewOwner(context, page, "Hour Spans");
  await page.route("**/api/tokens/usage/history*", (route) =>
    route.fulfill({
      json: { buckets: [{ tokenId: "t1", start: "2027-01-02T07:00:00Z", endpoint: "GET /api/v1/runs", outcome: "ok", requests: 3 }] },
    }),
  );
  await page.route("**/api/tokens", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [{ id: "t1", name: "ci", scopes: [], createdAt: "2027-01-01T00:00:00Z" }] })
      : route.fallback(),
  );
  await openHeaderItem(page, "Team settings");
  await page.locator(".settings-item", { hasText: "API tokens" }).click();
  await expect(page.locator(".token-read-list .data-row")).toContainText("2 Jan, 07:00 to 08:00");
});

test("on a phone a long address is read whole, with the role and Remove under it", async ({ context, page }) => {
  const { teamId, email: owner } = await asNewOwner(context, page, "Phone People");
  const long = freshEmail("a-very-long-first-name.and-a-longer-family-name");
  await signUp(context.request, long);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, long, "editor");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings/people");
  const row = page.locator(".team-person", { hasText: long });
  const email = row.locator(".team-person-email");
  await expect(email).toBeVisible();
  const cut = await email.evaluate((el) => el.scrollWidth - el.clientWidth);
  expect(cut, "the address is cut off").toBeLessThanOrEqual(0);
  const text = (await email.boundingBox())!;
  for (const control of [row.getByRole("combobox"), row.getByRole("button", { name: "Remove" })]) {
    const box = (await control.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(text.y + text.height);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
  }
});

test("alerts nobody can receive are named, with no opt-out to offer", async ({ context, page }) => {
  await withMail(page);
  const { teamId, email: owner } = await asNewOwner(context, page, "Nobody Hears");
  const editor = freshEmail("editor");
  await signUp(context.request, editor);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, editor, "editor");
  await signIn(context.request, editor);
  await switchTeam(context.request, teamId);
  let slack = false;
  await page.route(/\/notifications\/summary$/, (route) =>
    route.fulfill({
      json: { notifyOnFailure: false, notifyOnApproval: true, notifyOnConnectorOffline: true, email: false, slack },
    }),
  );
  await page.goto("/settings/notifications");
  await expect(page.getByTestId("notif-status")).toHaveText(
    "Alerts are on for runs waiting for approval and clusters going offline, but no one can receive them: this team has no email or Slack set up. Ask an admin.",
  );
  await expect(page.getByText("Do not email me these alerts")).toHaveCount(0);

  slack = true;
  await page.reload();
  await expect(page.getByTestId("notif-status")).toHaveText("On for runs waiting for approval and clusters going offline, by Slack.");
  await expect(page.getByText("Do not email me these alerts")).toHaveCount(0);
});
