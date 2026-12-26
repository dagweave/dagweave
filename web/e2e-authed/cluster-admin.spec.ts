import { test, expect, type BrowserContext, type Page, type Route } from "@playwright/test";
import { addMember, apiFetch, asNewOwner, call, freshEmail, signIn, signOut, signUp, switchTeam } from "./authed";

// Adding, sharing and removing a cluster is the owners' and admins' (authz.ActionConnectorCreate
// follows can_delete). An editor keeps the read side. These run on the RBAC server; the same
// parity on the FGA backend is in authz/connector_create_test.go, which an e2e server cannot reach.

const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };

async function world(context: BrowserContext, page: Page) {
  const who = { editor: freshEmail("editor"), admin: freshEmail("admin") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const owner = await asNewOwner(context, page, `clusters-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, owner.teamId, email, role);
  return { ...who, teamId: owner.teamId };
}

async function actAs(context: BrowserContext, teamId: string, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  await switchTeam(context.request, teamId);
}

async function openClusters(page: Page): Promise<void> {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/settings/clusters");
  await expect(page.getByRole("region", { name: "Clusters" })).toBeVisible();
}

test("an editor cannot create a cluster or share one, can still read them, and an admin can", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  const made = await apiFetch(context.request, "post", "/api/connectors", { name: "prod" });
  expect(made.status(), "an admin could not add a cluster").toBe(200);
  const { id } = (await made.json()) as { id: string };

  await actAs(context, w.teamId, w.editor);
  // Asserted on the RBAC-on server only: with RBAC off the role table does not gate this route.
  const denied = await apiFetch(context.request, "post", "/api/connectors", { name: "mine" });
  expect(denied.status(), "an editor added a cluster").toBe(403);
  const grant = await apiFetch(context.request, "post", `/api/connector/${id}/grants`, { userId: "someone", relation: "viewer" });
  expect(grant.status(), "an editor shared a cluster").toBe(403);
  expect((await apiFetch(context.request, "get", "/api/connectors")).status()).toBe(200);
  expect((await apiFetch(context.request, "get", "/api/machines")).status()).toBe(200);
});

test("an editor sees no cluster controls and is told why; an admin sees them", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  // A cluster that has not connected offers New token and Remove.
  await openClusters(page);
  const pane = page.getByRole("region", { name: "Clusters" });
  for (const name of ["Add cluster", "Remove", "New token"]) {
    await expect(pane.getByRole("button", { name }).first(), name).toBeVisible();
  }
  await expect(pane.locator(".view-only-note")).toHaveCount(0);
  // Share and Logs only show on one that has.
  const online = async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const list = (await res.json()) as Record<string, unknown>[];
    await route.fulfill({ response: res, json: list.map((c) => ({ ...c, status: "online", lastSeenAt: new Date().toISOString() })) });
  };
  await page.route("**/api/connectors", online);
  await page.reload();
  for (const name of ["Share", "Logs"]) {
    await expect(pane.getByRole("button", { name }).first(), name).toBeVisible();
  }

  // Leave the page before the session changes and wait out any fetch the route has in flight: a polling page
  // met 401 in the gap between sign-out and sign-in, and unrouting mid-fetch failed with "Route is already handled".
  await page.goto("about:blank");
  await page.unroute("**/api/connectors", online);
  await actAs(context, w.teamId, w.editor);
  await openClusters(page);
  // The cluster is still pending for the editor (it was not routed online), and a pending row offered New token before this was gated.
  await expect(pane.locator(".view-only-note[role=status]")).toBeVisible();
  for (const name of ["Add cluster", "Share", "Remove", "New token", "Logs"]) {
    await expect(pane.getByRole("button", { name }), name).toHaveCount(0);
  }
});

test("a second cluster with the same name is refused by the server, and by the form before it asks", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  const first = await apiFetch(context.request, "post", "/api/connectors", { name: "staging" });
  expect(first.status()).toBe(200);
  const { id } = (await first.json()) as { id: string };
  const dup = await apiFetch(context.request, "post", "/api/connectors", { name: "Staging " });
  expect(dup.status(), "a name that differs by case and a space was accepted").toBe(409);
  const again = await apiFetch(context.request, "post", "/api/connectors", { name: "staging", replaces: id });
  expect(again.status(), "replacing a cluster's token under its own name was refused").toBe(200);

  await openClusters(page);
  await page.getByRole("button", { name: "Add cluster" }).first().click();
  const input = page.getByLabel("Name the new cluster");
  await input.fill("STAGING ");
  const submit = page.locator("form.connector-add").getByRole("button", { name: "Add cluster" });
  await expect(submit).toHaveAttribute("aria-disabled", "true");
  const id2 = await input.getAttribute("aria-describedby");
  expect(id2).toBeTruthy();
  await expect(page.locator(`#${id2}`)).not.toBeEmpty();
  const added: string[] = [];
  page.on("request", (r) => r.method() === "POST" && r.url().endsWith("/api/connectors") && added.push(r.url()));
  await submit.click({ force: true });
  expect(added, "the form sent a name it knew was taken").toEqual([]);
});

test("New token on a cluster that has not connected sends replaces with the cluster id, and the same name without it is a duplicate", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  const made = await call<{ id: string }>(context.request, "post", "/api/connectors", { name: "prod" });

  await openClusters(page);
  const sent: Record<string, unknown>[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().endsWith("/api/connectors")) sent.push(r.postDataJSON());
  });
  const reply = page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith("/api/connectors"));
  await page.getByRole("region", { name: "Clusters" }).getByRole("button", { name: "New token" }).click();
  expect((await reply).status(), "a new token under the cluster's own name was refused").toBe(200);
  expect(sent).toHaveLength(1);
  expect(sent[0].replaces, "the form did not say which cluster it replaces").toBe(made.id);

  // The other way: the same name with no replaces is a duplicate, so the 200 above came from the replaces.
  const dup = await apiFetch(context.request, "post", "/api/connectors", { name: "prod" });
  expect(dup.status()).toBe(409);
});

for (const size of [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
]) {
  test(`a refused remove says so in an alert above Data sources, in view, at ${size.width}x${size.height}`, async ({ context, page }) => {
    const w = await world(context, page);
    await page.setViewportSize(size);
    await actAs(context, w.teamId, w.admin);
    const made = await call<{ id: string }>(context.request, "post", "/api/connectors", { name: "prod-east" });
    await page.route(`**/api/connectors/${made.id}`, (route) =>
      route.request().method() === "DELETE" ? route.fulfill({ status: 403, json: { error: "Refused for the test." } }) : route.fallback(),
    );
    await openClusters(page);
    await page.getByRole("button", { name: "Remove" }).first().click();
    await page.getByRole("button", { name: "Remove", exact: true }).last().click();
    const alert = page.getByRole("alert").filter({ hasText: "prod-east" });
    await expect(alert).toBeVisible();
    await expect(alert).toBeInViewport();
    const before = await alert.evaluate((el) => {
      const next = document.querySelector('[aria-label="Data sources"]');
      return !next || !!(el.compareDocumentPosition(next) & Node.DOCUMENT_POSITION_FOLLOWING);
    });
    expect(before, "the alert is below Data sources").toBe(true);
  });
}

test("the Share dialog on a cluster names Dispatch scoping and the one on a workflow does not", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  const wf = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: `wf-${Date.now()}`,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const list = (await res.json()) as Record<string, unknown>[];
    await route.fulfill({ response: res, json: list.map((c) => ({ ...c, status: "online", lastSeenAt: new Date().toISOString() })) });
  });
  await openClusters(page);
  await page.getByRole("button", { name: "Share" }).first().click();
  const dialog = page.locator(".modal", { has: page.getByRole("heading", { name: /^Share/ }) });
  await expect(dialog.getByTestId("share-dispatch-line")).toContainText("Dispatch scoping");
  // An admin gets it as a link to the pane that sets it.
  await expect(dialog.getByTestId("share-dispatch-line").getByRole("link")).toHaveCount(1);

  await page.goto("/workflows");
  await page.getByRole("button", { name: /^Actions for / }).first().click();
  await page.getByRole("menuitem", { name: /Share/ }).click();
  await expect(page.getByRole("heading", { name: /^Share/ })).toBeVisible();
  await expect(page.getByTestId("share-dispatch-line")).toHaveCount(0);
  void wf;
});

test("the Dispatch scoping Who select points at its helper line", async ({ context, page }) => {
  await asNewOwner(context, page, `scoping-${Date.now()}`);
  await call(context.request, "post", "/api/connectors", { name: "prod" });
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/settings/scoping");
  const who = page.getByLabel("Who", { exact: true });
  await expect(who).toBeVisible();
  const id = await who.getAttribute("aria-describedby");
  expect(id).toBeTruthy();
  await expect(page.locator(`#${id}`)).not.toBeEmpty();
});
