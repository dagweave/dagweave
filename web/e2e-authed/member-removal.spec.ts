import { randomBytes } from "node:crypto";
import { test, expect, type APIRequestContext, type BrowserContext, type Locator, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import {
  addMember,
  apiFetch,
  asNewOwner,
  AUTHED_API_ORIGIN,
  call,
  freshEmail,
  listMembers,
  signIn,
  signUp,
  switchTeam,
} from "./authed";

// Removing somebody asks who takes over what only they hold, and deletes the rest.

type World = {
  teamId: string;
  owner: string;
  leaver: string;
  leaverId: string;
  heir: string;
  heirId: string;
  connectorId: string;
  workflowId: string;
};

// A team of three. The leaver has a workflow, a cluster, a run permission their enabled
// schedule depends on, and an API token.
async function world(context: BrowserContext, page: Page, name: string): Promise<World> {
  const request = context.request;
  const [leaver, heir] = [freshEmail("leaver"), freshEmail("heir")];
  await signUp(request, leaver);
  await signUp(request, heir);
  const { email: owner, teamId } = await asNewOwner(context, page, `${name}-${Date.now()}`);
  await addMember(request, teamId, leaver, "editor");
  await addMember(request, teamId, heir, "editor");
  const ids = Object.fromEntries((await listMembers(request, teamId)).map((m) => [m.email, m.userId]));

  const { id: connectorId, enrollmentToken } = await call<{ id: string; enrollmentToken: string }>(
    request, "post", "/api/connectors", { name: "prod" },
  );
  const enrolled = await request.post(`${AUTHED_API_ORIGIN}/dagweave.connector.v1.EnrollmentService/Enroll`, {
    data: { enrollmentToken, connectorPublicKey: randomBytes(32).toString("base64") },
  });
  expect(enrolled.status(), await enrolled.text()).toBe(200);
  const { id: workflowId } = await call<{ id: string }>(request, "post", "/api/workflows", {
    name: "nightly-report",
    kind: "WorkflowTemplate",
    nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } }],
    edges: [],
  });
  await call(request, "post", `/api/workflow/${workflowId}/grants`, { userId: ids[leaver], relation: "editor" });
  await call(request, "post", `/api/connector/${connectorId}/grants`, { userId: ids[leaver], relation: "viewer" });
  await call(request, "post", "/api/dispatch-scopes/grants", { connectorId, argoInstanceId: "", namespace: "argo", userId: ids[leaver] });
  const enforced = await apiFetch(request, "put", "/api/dispatch-scoping", { mode: "enforce" });
  expect(enforced.ok(), await enforced.text()).toBe(true);

  await signIn(request, leaver);
  await switchTeam(request, teamId);
  await schedule(request, workflowId, connectorId);
  await call(request, "post", "/api/tokens", { name: "laptop-script", scopes: ["workflows:read"] });
  await signIn(request, owner);
  await switchTeam(request, teamId);
  return { teamId, owner, leaver, leaverId: ids[leaver], heir, heirId: ids[heir], connectorId, workflowId };
}

function schedule(request: APIRequestContext, workflowId: string, connectorId: string) {
  return call(request, "post", "/api/triggers", {
    workflowId, connectorId, namespace: "argo", argoInstanceId: "", type: "cron", cronSpec: "0 3 * * *", enabled: true,
  });
}

async function openPane(page: Page, pane: string) {
  await page.reload();
  await page.waitForLoadState("domcontentloaded");
  if (!new URL(page.url()).pathname.startsWith("/settings")) await openHeaderItem(page, "Team settings");
  await page.locator(".settings-item", { hasText: pane }).first().click();
  return page.locator(".team-pane");
}

async function openRemoval(page: Page, email: string) {
  const pane = await openPane(page, "People");
  await pane.locator(".team-person", { hasText: email }).getByRole("button", { name: "Remove" }).click();
  return page.getByRole("alertdialog", { name: `Remove ${email}?` });
}

// Nothing is drawn over it. The top bar once covered the title of a dialog this tall.
async function expectOnTop(of: Locator) {
  expect(await of.evaluate((el) => {
    const b = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(b.x + b.width / 2, b.y + 2));
  })).toBe(true);
}

const RUN_PICKER = "Hand over permission to run in prod / argo to";

test("an admin hands over what a member's schedule needs, then removes them", async ({ context, page }) => {
  const w = await world(context, page, "walkthrough");
  const ask = await openRemoval(page, w.leaver);

  await expect(ask).toContainText("They lose access to this team's workflows right away. They also leave this team's groups.");
  await expect(ask.locator(".removal-required")).toContainText("prod / argo");
  await expect(ask.locator(".removal-required").getByRole("link", { name: "Schedule for nightly-report" })).toBeVisible();
  const others = ask.locator(".removal-others");
  await expect(others.locator(".removal-row", { hasText: "nightly-report" })).toContainText("Workflow · Can edit");
  await expect(others.locator(".removal-row", { hasText: "prod" })).toContainText("Cluster · Can view");
  await expect(others.locator(".removal-row")).toHaveCount(2);
  await expect(ask.locator(".removal-tokens")).toContainText("laptop-script");
  await expect(ask).toContainText("Everything you don't hand over is deleted for good. Adding this person back does not restore it.");

  await expectOnTop(ask.getByRole("heading", { name: `Remove ${w.leaver}?` }));

  // The leaver is not offered as the one who takes over.
  const picker = ask.getByLabel(RUN_PICKER);
  await expect(picker.locator("option", { hasText: w.heir })).toHaveCount(1);
  await expect(picker.locator("option", { hasText: w.leaver })).toHaveCount(0);

  // Nothing is sent until it has a new holder: Remove leads to the choice that is missing.
  let deletes = 0;
  page.on("request", (r) => void (r.method() === "DELETE" && deletes++));
  const remove = ask.getByRole("button", { name: "Remove", exact: true });
  await expect(remove).toBeDisabled();
  await expect(remove).toHaveAccessibleDescription("To remove them, choose who takes over 1 more permission.");
  await remove.focus();
  await page.keyboard.press("Enter");
  await expect(picker).toBeFocused();
  expect(deletes).toBe(0);

  await picker.selectOption({ label: w.heir });
  await expect(remove).toBeEnabled();
  await remove.click();
  await expect(ask).toHaveCount(0);
  await expect(page.getByText(`${w.leaver} was removed.`)).toBeFocused();
  await expect(page.locator(".team-person", { hasText: w.leaver })).toHaveCount(0);
  expect((await listMembers(context.request, w.teamId)).map((m) => m.email)).not.toContain(w.leaver);

  // Without a reload, Dispatch scoping has the new holder and not the old one.
  await page.locator(".settings-item", { hasText: "Dispatch scoping" }).click();
  const grants = page.locator(".team-card", { hasText: "argo" }).locator(".team-grant");
  await expect(grants).toHaveCount(1);
  await expect(grants).toContainText(w.heir);

  // The trail says who it came from.
  await openHeaderItem(page, "Audit log");
  const log = page.getByRole("region", { name: "Audit log" });
  await expect(log.locator(".audit-object", { hasText: "handed over from" })).toHaveText(
    `Let ${w.heir} dispatch to prod / argo, handed over from ${w.leaver}`,
  );
  await expect(log.locator(".audit-object", { hasText: "Stopped sharing nightly-report" })).toHaveText(
    `Stopped sharing nightly-report with ${w.leaver}, because they were removed from the team`,
  );
});

test("a member with nothing shared gets the short question", async ({ context, page }) => {
  const plain = freshEmail("plain");
  await signUp(context.request, plain);
  const { teamId } = await asNewOwner(context, page, `short-${Date.now()}`);
  await addMember(context.request, teamId, plain, "viewer");
  const ask = await openRemoval(page, plain);
  const remove = ask.getByRole("button", { name: "Remove", exact: true });
  await expect(remove).toBeEnabled();
  await expect(ask.getByRole("combobox")).toHaveCount(0);
  await expect(ask).not.toContainText("deleted for good");
  await remove.click();
  await expect(ask).toHaveCount(0);
  await expect(page.locator(".team-person", { hasText: plain })).toHaveCount(0);
});

test("something shared while the dialog is open is shown, and the choices stay", async ({ context, page }) => {
  const w = await world(context, page, "conflict");
  const ask = await openRemoval(page, w.leaver);
  await ask.getByLabel(RUN_PICKER).selectOption({ label: w.heir });
  await ask.getByLabel("Hand over workflow nightly-report (Can edit) to").selectOption({ label: w.heir });

  // A second place with its own schedule, as another admin would add it meanwhile.
  await call(context.request, "post", "/api/dispatch-scopes/grants", { connectorId: w.connectorId, argoInstanceId: "", namespace: "batch", userId: w.leaverId });
  // A context of its own, because the page's session is the owner's.
  const theirs = await context.browser()!.newContext();
  await signIn(theirs.request, w.leaver);
  await switchTeam(theirs.request, w.teamId);
  await call(theirs.request, "post", "/api/triggers", {
    workflowId: w.workflowId, connectorId: w.connectorId, namespace: "batch", argoInstanceId: "", type: "cron", cronSpec: "0 4 * * *", enabled: true,
  });
  await theirs.close();

  const remove = ask.getByRole("button", { name: "Remove", exact: true });
  await remove.click();
  await expect(ask.getByRole("alert")).toContainText(`${w.leaver} was not removed`);
  await expect(ask.locator(".removal-required .removal-row")).toHaveCount(2);
  await expect(ask.getByLabel(RUN_PICKER)).toHaveValue(`user:${w.heirId}`);
  await expect(ask.getByLabel("Hand over workflow nightly-report (Can edit) to")).toHaveValue(`user:${w.heirId}`);
  await expect(remove).toBeDisabled();
  await ask.getByLabel("Hand over permission to run in prod / batch to").selectOption({ label: w.heir });
  await remove.click();
  await expect(ask).toHaveCount(0);
  await expect(page.locator(".team-person", { hasText: w.leaver })).toHaveCount(0);
});

test("run permissions on two Argo instances can be told apart", async ({ context, page }) => {
  const w = await world(context, page, "instances");
  for (const argoInstanceId of ["blue", "green"]) {
    await call(context.request, "post", "/api/dispatch-scopes/grants", { connectorId: w.connectorId, argoInstanceId, namespace: "batch", userId: w.leaverId });
  }
  const ask = await openRemoval(page, w.leaver);
  const names = ask.locator(".removal-others .removal-name", { hasText: "batch" });
  await expect(names).toHaveText(["prod / batch (Argo instance blue)", "prod / batch (Argo instance green)"]);
  for (const place of ["prod / batch (Argo instance blue)", "prod / batch (Argo instance green)"]) {
    await expect(ask.getByLabel(`Hand over permission to run in ${place} to`)).toHaveCount(1);
  }
});

test("on a phone the dialog scrolls down only, and its controls can be reached", async ({ context, page }) => {
  const w = await world(context, page, "phone");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings/people");
  await page.locator(".team-person", { hasText: w.leaver }).getByRole("button", { name: "Remove" }).click();
  const ask = page.getByRole("alertdialog", { name: `Remove ${w.leaver}?` });
  await expect(ask.getByLabel(RUN_PICKER)).toBeVisible();
  await expectOnTop(ask.getByRole("heading", { name: `Remove ${w.leaver}?` }));
  for (const box of [ask, ask.locator(".confirm-details")]) {
    expect(await box.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  const controls = [...(await ask.getByRole("combobox").all()), ...(await ask.getByRole("button").all())];
  expect(controls.length).toBe(5);
  for (const c of controls) {
    await c.scrollIntoViewIfNeeded();
    const b = (await c.boundingBox())!;
    expect(b.x).toBeGreaterThanOrEqual(0);
    expect(b.x + b.width).toBeLessThanOrEqual(390);
    expect(b.y + b.height).toBeLessThanOrEqual(844);
    expect(b.height).toBeGreaterThanOrEqual(44);
    await c.click({ trial: true, force: await c.isDisabled() });
  }
});

test("a permission left behind waits on People until an admin hands it over", async ({ context, page }) => {
  const w = await world(context, page, "waiting");
  // Only a group sync leaves one behind, and nothing here runs a sync. The list and its answer are supplied.
  let waiting = [{
    scopeId: "s-gone", userId: "u-gone", email: "gone@example.com", clusterName: "prod", namespace: "argo",
    triggers: [{ id: "t1", type: "cron", workflowId: w.workflowId, workflowName: "nightly-report" }],
  }];
  const sent: unknown[] = [];
  await page.route("**/api/teams/*/waiting-permissions", (r) => r.fulfill({ json: waiting }));
  await page.route("**/api/teams/*/waiting-permissions/hand-over", (r) => {
    sent.push(r.request().postDataJSON());
    waiting = [];
    return r.fulfill({ status: 204, body: "" });
  });
  await openPane(page, "People");
  const notice = page.getByRole("region", { name: "Permissions waiting for a new holder" });
  await expect(notice).toContainText("prod / argo");
  await expect(notice).toContainText("gone@example.com left the team");
  await expect(notice.getByRole("link", { name: "Schedule for nightly-report" })).toBeVisible();
  const handOver = notice.getByRole("button", { name: "Hand over" });
  await expect(handOver).toBeDisabled();
  await notice.getByRole("combobox").selectOption({ label: w.heir });
  await handOver.click();
  await expect(notice.getByText(`prod / argo is handed over to ${w.heir}.`)).toBeFocused();
  await expect(notice.getByRole("combobox")).toHaveCount(0);
  expect(sent).toEqual([{ scopeId: "s-gone", fromUserId: "u-gone", userId: w.heirId }]);
  await openPane(page, "People");
  await expect(page.locator(".team-roster").first()).toBeVisible();
  await expect(notice).toHaveCount(0);
});

test("waiting permissions on two Argo instances can be told apart", async ({ context, page }) => {
  const w = await world(context, page, "instances");
  const entry = { userId: "u-gone", email: "gone@example.com", clusterName: "prod", namespace: "argo" };
  const waiting = [
    { ...entry, scopeId: "s-one", argoInstanceId: "inst-1",
      triggers: [{ id: "t1", type: "cron", workflowId: w.workflowId, workflowName: "nightly-report" }] },
    { ...entry, scopeId: "s-two", argoInstanceId: "inst-2", triggers: [] },
  ];
  await page.route("**/api/teams/*/waiting-permissions", (r) => r.fulfill({ json: waiting }));
  await openPane(page, "People");
  const notice = page.getByRole("region", { name: "Permissions waiting for a new holder" });
  await expect(notice.locator(".removal-name")).toHaveText(["prod / argo (Argo instance inst-1)", "prod / argo (Argo instance inst-2)"]);
  for (const instance of ["inst-1", "inst-2"]) {
    await expect(notice.getByLabel(`Hand over permission to run in prod / argo (Argo instance ${instance}) from gone@example.com to`))
      .toHaveCount(1);
  }
  await expect(notice.getByRole("listitem").filter({ hasText: "inst-2" })).toContainText("No trigger needs it any more.");
});

test("Dispatch scoping says when a holder has left", async ({ context, page }) => {
  const w = await world(context, page, "left");
  const scopes = await call<{ id: string }[]>(context.request, "get", "/api/dispatch-scopes");
  const members = (await listMembers(context.request, w.teamId)).filter((m) => m.userId !== w.leaverId);
  await page.route("**/api/teams/*/members", (r) => r.fulfill({ json: members }));
  await page.route("**/api/teams/*/waiting-permissions", (r) =>
    r.fulfill({ json: [{
      scopeId: scopes[0].id, userId: w.leaverId, email: w.leaver, clusterName: "prod", namespace: "argo",
      triggers: [{ id: "t1", type: "cron", workflowId: w.workflowId, workflowName: "nightly-report" }],
    }] }),
  );
  await openPane(page, "Dispatch scoping");
  const grant = page.locator(".team-grant");
  await expect(grant).toHaveText(`${w.leaver} (left the team)`);
  // Revoking it would stop the schedule, so the way out is the hand-over above.
  await expect(grant.getByRole("button")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Permissions waiting for a new holder" })).toBeVisible();
  await expect(page.locator(".team-pane")).not.toContainText(w.leaverId);
});

test("the trail says why a permission was kept, handed over or deleted", async ({ context, page }) => {
  await asNewOwner(context, page, `trail-${Date.now()}`);
  const at = { clusterName: "prod", namespace: "argo", relation: "dispatcher" };
  const share = { objectName: "nightly-report", relation: "editor" };
  const rows = [
    ["scope.keep", { ...at, granteeEmail: "gone@example.com", reason: "needed_by_trigger" },
      "Kept dispatch to prod / argo for gone@example.com after they left, because a trigger needs it"],
    ["scope.grant", { ...at, granteeGroupName: "ops", fromUserId: "u1", fromEmail: "", reason: "waiting_permission_handed_over" },
      "Let ops dispatch to prod / argo, handed over from someone who left"],
    ["scope.revoke", { ...at, namespace: undefined, granteeEmail: "gone@example.com", reason: "waiting_permission_handed_over" },
      "Stopped gone@example.com dispatching to prod / the whole cluster, because it was handed over to someone else"],
    ["grant.create", { ...share, granteeEmail: "heir@example.com", fromUserId: "u1", fromEmail: "gone@example.com", reason: "member_removed" },
      "Shared nightly-report with heir@example.com as Can edit, handed over from gone@example.com"],
    ["grant.revoke", { ...share, granteeEmail: "gone@example.com", reason: "not_a_member" },
      "Stopped sharing nightly-report with gone@example.com, because they had already left the team"],
    // One an admin made by hand reads as it did.
    ["grant.revoke", { ...share, granteeEmail: "ada@example.com" }, "Stopped sharing nightly-report with ada@example.com"],
  ] as const;
  await page.route((url) => url.pathname === "/api/audit", (r) =>
    r.fulfill({ json: rows.map(([action, details], i) => ({
      id: `e${i}`, occurredAt: new Date(Date.now() - i * 1000).toISOString(), action, outcome: "success", details,
    })) }),
  );
  await openHeaderItem(page, "Audit log");
  await expect(page.getByRole("region", { name: "Audit log" }).locator(".audit-row .audit-object")).toHaveText([
    "Object",
    ...rows.map((r) => r[2]),
  ]);
});

test("the trail names the Argo instance of a run permission", async ({ context, page }) => {
  await asNewOwner(context, page, `instance-${Date.now()}`);
  const at = { clusterName: "prod", namespace: "argo", relation: "dispatcher" };
  const on = { ...at, argoInstanceId: "blue" };
  const rows = [
    ["scope.grant", { ...on, granteeGroupName: "ops" }, "Let ops dispatch to prod / argo (Argo instance blue)"],
    ["scope.revoke", { ...on, namespace: undefined, granteeEmail: "gone@example.com" },
      "Stopped gone@example.com dispatching to prod / the whole cluster (Argo instance blue)"],
    ["scope.grant", { ...on, granteeRole: "admin" }, /^Granted dispatch to prod \/ argo \(Argo instance blue\) to /],
    ["scope.keep", { ...on, granteeEmail: "gone@example.com", reason: "needed_by_trigger" },
      /^Kept dispatch to prod \/ argo \(Argo instance blue\) for gone@example\.com after they left/],
    // Rows from before the instance was recorded read as they did.
    ["scope.grant", { ...at, granteeGroupName: "ops" }, "Let ops dispatch to prod / argo"],
    ["scope.revoke", { ...at, granteeEmail: "gone@example.com" }, "Stopped gone@example.com dispatching to prod / argo"],
  ] as const;
  await page.route((url) => url.pathname === "/api/audit", (r) =>
    r.fulfill({ json: rows.map(([action, details], i) => ({
      id: `e${i}`, occurredAt: new Date(Date.now() - i * 1000).toISOString(), action, outcome: "success", details,
    })) }),
  );
  await openHeaderItem(page, "Audit log");
  await expect(page.getByRole("region", { name: "Audit log" }).locator(".audit-row .audit-object")).toHaveText([
    "Object",
    ...rows.map((r) => r[2]),
  ]);
});
