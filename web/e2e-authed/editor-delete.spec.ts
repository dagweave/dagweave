import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, apiFetch, asNewOwner, call, freshEmail, listMembers, signIn, signOut, signUp, switchTeam } from "./authed";

// What an editor or a runner is told before the click, rather than after a refusal.

const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };

type World = { teamId: string; workflowId: string; workflowName: string; owner: string; editor: string; viewer: string };

async function world(context: BrowserContext, page: Page, kind = "WorkflowTemplate"): Promise<World> {
  const who = { editor: freshEmail("editor"), viewer: freshEmail("viewer") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const { teamId, email: owner } = await asNewOwner(context, page, `editor-delete-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, teamId, email, role);
  const workflowName = `wf-${Date.now()}`;
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: workflowName,
    kind,
    nodes: [node],
    edges: [],
  });
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  return { teamId, workflowId: made.id, workflowName, owner, ...who };
}

async function actAs(context: BrowserContext, w: World, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  await switchTeam(context.request, w.teamId);
}

test("an editor's Delete in the workflow menu is disabled with a reason, and History is not offered as unrecorded", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w, w.editor);
  const renamed = await apiFetch(context.request, "put", `/api/workflows/${w.workflowId}`, {
    name: w.workflowName,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  expect(renamed.status()).toBe(200);
  await page.goto("/workflows");
  await page.getByRole("button", { name: `Actions for ${w.workflowName}` }).click();
  await expect(page.getByRole("columnheader", { name: "Edited by" }).or(page.getByText("Edited by", { exact: true }))).toHaveCount(0);
  const del = page.getByRole("menuitem", { name: "Delete" });
  await expect(del).toHaveAttribute("aria-disabled", "true");
  const why = await del.getAttribute("aria-describedby");
  await expect(page.locator(`#${why}`)).not.toBeEmpty();
  await expect(page.getByRole("menuitem", { name: "History" })).toHaveCount(0);
  await del.click({ force: true });
  await expect(page.getByRole("alertdialog").or(page.getByRole("dialog"))).toHaveCount(0);

  await actAs(context, w, w.owner);
  await page.goto("/workflows");
  await page.getByRole("button", { name: `Actions for ${w.workflowName}` }).click();
  await expect(page.getByRole("menuitem", { name: "Delete" })).not.toHaveAttribute("aria-disabled", "true");
});

test("an owner's own workflow reads as edited by you", async ({ context, page }) => {
  const w = await world(context, page);
  await page.goto("/workflows");
  await expect(page.locator(".ws-item-by").first()).toHaveText(/Edited by you/);
});

test("an editor cannot delete a trigger and is told so, and an undeployed schedule is named", async ({ context, page }) => {
  const w = await world(context, page, "CronWorkflow");
  await actAs(context, w, w.editor);
  await page.goto("/triggers");
  await expect(page.getByTestId("trig-undeployed")).toContainText(w.workflowName);

  await page.route(
    (url) => url.pathname === "/api/triggers",
    (route) =>
      route.fulfill({
        json: [{ id: "trig0001", workflowId: w.workflowId, type: "webhook", connectorId: "c1", namespace: "argo", enabled: true, signed: true, createdAt: new Date().toISOString() }],
      }),
  );
  await page.reload();
  await page.getByRole("button", { name: /^Edit trigger/ }).click();
  const del = page.getByRole("button", { name: "Delete", exact: true });
  await expect(del).toHaveAttribute("aria-disabled", "true");
  const why = await del.getAttribute("aria-describedby");
  await expect(page.locator(`#${why}`)).not.toBeEmpty();
});

test("a runner is offered no History and is told they can run", async ({ context, page }) => {
  const w = await world(context, page);
  const members = await listMembers(context.request, w.teamId);
  const userId = members.find((m) => m.email === w.viewer)!.userId;
  const grant = await apiFetch(context.request, "post", `/api/workflow/${w.workflowId}/grants`, { userId, relation: "runner" });
  expect(grant.status()).toBeLessThan(300);
  await actAs(context, w, w.viewer);
  await page.goto(`/workflows/${w.workflowId}`);
  await expect(page.locator(".view-only-note")).toContainText("can run");
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Runs for this workflow" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "History" })).toHaveCount(0);
});

test("sharing does not offer the caller themself", async ({ context, page }) => {
  const w = await world(context, page);
  await page.goto("/workflows");
  await page.getByRole("button", { name: `Actions for ${w.workflowName}` }).click();
  await page.getByRole("menuitem", { name: /Share/ }).click();
  const options = page.locator("select option");
  await expect(options.filter({ hasText: w.editor })).toHaveCount(1);
  await expect(options.filter({ hasText: w.owner })).toHaveCount(0);
});

test("an editor cannot remove a data source and is told so", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w, w.editor);
  await page.route(
    (url) => url.pathname === "/api/sources",
    (route) => route.fulfill({ json: [{ id: "s1", name: "warehouse", type: "postgres", connectorId: "c1" }] }),
  );
  await page.goto("/settings/clusters");
  const pane = page.locator('[aria-label="Data sources"]');
  const remove = pane.getByRole("button", { name: "Remove" });
  await expect(remove).toHaveAttribute("aria-disabled", "true");
  const why = await remove.getAttribute("aria-describedby");
  await expect(page.locator(`#${why}`)).not.toBeEmpty();
});

test("Delete on a live object is disabled when the caller may not delete", async ({ context, page }) => {
  await world(context, page);
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: [{ id: "conn-1", name: "prod-eu", status: "online", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] }],
    }),
  );
  await page.route("**/api/cluster/resources", (route) =>
    route.fulfill({
      json: { items: [{ kind: "WorkflowTemplate", name: "build" }], truncated: false, clusterTemplatesListed: true, canDelete: false },
    }),
  );
  await page.goto("/settings/clusters/live");
  const del = page.getByRole("region", { name: "Resources" }).getByRole("button", { name: "Delete" });
  await expect(del).toHaveAttribute("aria-disabled", "true");
  const why = await del.getAttribute("aria-describedby");
  await expect(page.locator(`#${why}`)).not.toBeEmpty();
});

// A viewer by role who was granted runner on the one workflow, with a cluster to run it on.
async function asRunner(context: BrowserContext, page: Page): Promise<World> {
  const w = await world(context, page);
  const members = await listMembers(context.request, w.teamId);
  const userId = members.find((m) => m.email === w.viewer)!.userId;
  const grant = await apiFetch(context.request, "post", `/api/workflow/${w.workflowId}/grants`, { userId, relation: "runner" });
  expect(grant.status()).toBeLessThan(300);
  await actAs(context, w, w.viewer);
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: [{ id: "conn-1", name: "prod-eu", status: "online", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] }],
    }),
  );
  return w;
}

test("a runner can stop the run they started from the canvas", async ({ context, page }) => {
  const w = await asRunner(context, page);
  const run = { id: "run0001", workflowId: w.workflowId, connectorId: "conn-1", phase: "RUNNING", canRun: true, startedAt: new Date().toISOString(), nodes: [] };
  await page.route(`**/api/workflows/${w.workflowId}/run`, (route) => route.fulfill({ json: { runId: run.id } }));
  await page.route(`**/api/runs/${run.id}**`, (route) =>
    route.request().url().endsWith(run.id) ? route.fulfill({ json: run }) : route.fulfill({ status: 404, json: { error: "none" } }),
  );
  await page.goto(`/workflows/${w.workflowId}`);
  await page.getByRole("button", { name: "Run", exact: true }).click();
  const stop = page.locator(".canvas-run-rail").getByRole("button", { name: "Stop run" });
  await expect(stop).toBeVisible();
  await expect(stop).not.toHaveAttribute("aria-disabled", "true");
});

test("a runner can fire their workflow's trigger", async ({ context, page }) => {
  const w = await asRunner(context, page);
  await page.route(
    (url) => url.pathname === "/api/triggers",
    (route) =>
      route.fulfill({
        json: [{ id: "trig0001", workflowId: w.workflowId, type: "manual", connectorId: "conn-1", namespace: "argo", enabled: true, createdAt: new Date().toISOString() }],
      }),
  );
  await page.goto("/triggers");
  const fire = page.getByRole("button", { name: "Run now" });
  await expect(fire).toBeVisible();
  await expect(fire).not.toHaveAttribute("aria-disabled", "true");
});
