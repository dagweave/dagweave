import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, apiFetch, asNewOwner, call, freshEmail, listMembers, signIn, signOut, signUp, switchTeam } from "./authed";

// What a viewer and an editor are shown and refused, against the RBAC server. The role
// table is the server's (api/can.go), so these check that the screens follow it and that
// the API refuses what the screens hide. Roles, aria and DOM order only, no prose.

const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
const SIZES = [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
];
const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";

type World = { teamId: string; workflowId: string; workflowName: string; viewer: string; editor: string; admin: string };

// A team with an owner, an admin, an editor and a viewer, and one workflow. The browser
// is left signed in as the owner.
async function world(context: BrowserContext, page: Page): Promise<World> {
  const who = { viewer: freshEmail("viewer"), editor: freshEmail("editor"), admin: freshEmail("admin") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const { teamId } = await asNewOwner(context, page, `view-only-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, teamId, email, role);
  const workflowName = `wf-${Date.now()}`;
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: workflowName,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  return { teamId, workflowId: made.id, workflowName, ...who };
}

async function actAs(context: BrowserContext, w: World, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  // Signup leaves everybody on a personal team where they own everything.
  await switchTeam(context.request, w.teamId);
}

async function visit(page: Page, path: string): Promise<void> {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(path);
}

function failedRun(over: Record<string, unknown>) {
  return {
    id: RUN_ID,
    workflowId: "wf1",
    workflowName: "release-pipeline",
    connectorId: "c1",
    connectorName: "prod-cluster",
    phase: "FAILED",
    source: "manual",
    params: {},
    nodes: [],
    ...over,
  };
}

test("the API refuses a viewer every write, and an editor a delete but not a rename", async ({ context, page }) => {
  const w = await world(context, page);
  const body = { name: "renamed", kind: "WorkflowTemplate", nodes: [node], edges: [] };
  const members = await listMembers(context.request, w.teamId);
  const editorId = members.find((m) => m.email === w.editor)!.userId;

  await actAs(context, w, w.viewer);
  const put = await apiFetch(context.request, "put", `/api/workflows/${w.workflowId}`, body);
  expect(put.status(), "a viewer renamed a workflow").toBe(403);
  const dup = await apiFetch(context.request, "post", `/api/workflows/${w.workflowId}/duplicate`, {});
  expect(dup.status(), "a viewer duplicated a workflow").toBe(403);
  const grant = await apiFetch(context.request, "post", `/api/workflow/${w.workflowId}/grants`, {
    userId: editorId,
    relation: "editor",
  });
  expect(grant.status(), "a viewer shared a workflow").toBe(403);
  const del = await apiFetch(context.request, "delete", `/api/workflows/${w.workflowId}`);
  expect(del.status(), "a viewer deleted a workflow").toBe(403);

  await actAs(context, w, w.editor);
  const editorDel = await apiFetch(context.request, "delete", `/api/workflows/${w.workflowId}`);
  expect(editorDel.status(), "an editor deleted a workflow").toBe(403);
  const rename = await apiFetch(context.request, "put", `/api/workflows/${w.workflowId}`, body);
  expect(rename.status(), "an editor could not rename").toBe(200);

  await actAs(context, w, w.admin);
  const adminDel = await apiFetch(context.request, "delete", `/api/workflows/${w.workflowId}`);
  expect(adminDel.status(), "an admin could not delete").toBe(204);
});

test("workflow rows carry can, and a Can run grant lifts only that workflow", async ({ context, page }) => {
  const w = await world(context, page);
  const other = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: `other-${Date.now()}`,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  const viewerId = (await listMembers(context.request, w.teamId)).find((m) => m.email === w.viewer)!.userId;
  const res = await apiFetch(context.request, "post", `/api/workflow/${w.workflowId}/grants`, {
    userId: viewerId,
    relation: "runner",
  });
  expect(res.status(), await res.text()).toBeLessThan(300);

  await actAs(context, w, w.viewer);
  const rows = await call<{ id: string; can?: { write: boolean; run: boolean; delete: boolean } }[]>(
    context.request,
    "get",
    "/api/workflows",
  );
  const granted = rows.find((r) => r.id === w.workflowId)!;
  const rest = rows.find((r) => r.id === other.id)!;
  expect(granted.can, "the granted workflow").toEqual({ write: false, run: true, delete: false });
  expect(rest.can, "the one with no grant").toEqual({ write: false, run: false, delete: false });
});

test("a viewer's workflow menu has the read items only, an editor's Delete is off", async ({ context, page }) => {
  const w = await world(context, page);
  const open = async () => {
    await visit(page, "/workflows");
    await page.getByRole("button", { name: `Actions for ${w.workflowName}` }).click();
  };

  await actAs(context, w, w.viewer);
  await open();
  await expect(page.getByRole("menuitem").first()).toBeVisible();
  for (const name of ["Rename", "Duplicate", "Move to folder", "Share", "Delete"]) {
    await expect(page.getByRole("menuitem", { name: new RegExp(name) })).toHaveCount(0);
  }
  await expect(page.getByRole("status").filter({ hasText: /./ }).first()).toBeVisible();

  await actAs(context, w, w.editor);
  await open();
  await expect(page.getByRole("menuitem", { name: /Rename/ })).toHaveCount(1);
  await expect(page.getByRole("menuitem", { name: /Delete/ })).toHaveAttribute("aria-disabled", "true");

  await actAs(context, w, w.admin);
  await open();
  await expect(page.getByRole("menuitem", { name: /Delete/ })).not.toHaveAttribute("aria-disabled", "true");
});

for (const size of SIZES) {
  test(`a viewer's failed run row has no Retry at ${size.width}x${size.height}`, async ({ context, page }) => {
    const w = await world(context, page);
    await page.setViewportSize(size);
    await page.route("**/api/runs?*", (route) => route.fulfill({ json: [failedRun({ canRun: false })] }));
    await actAs(context, w, w.viewer);
    await visit(page, "/runs");
    await expect(page.getByRole("row").filter({ hasText: "release-pipeline" })).toBeVisible();
    await expect(page.getByRole("button", { name: /Retry/ })).toHaveCount(0);
  });
}

test("a run the caller can run keeps its Retry button, so its absence above means something", async ({ context, page }) => {
  const w = await world(context, page);
  await page.route("**/api/runs?*", (route) => route.fulfill({ json: [failedRun({ canRun: true })] }));
  await actAs(context, w, w.editor);
  await visit(page, "/runs");
  await expect(page.getByRole("button", { name: /Retry/ })).toHaveCount(1);
});

test("on a viewer's run page Retry and Re-run are aria-disabled, say why, and send nothing", async ({ context, page }, info) => {
  const w = await world(context, page);
  const sent: string[] = [];
  page.on("request", (r) => {
    if (r.method() !== "GET" && r.url().includes("/api/runs/")) sent.push(r.method() + " " + r.url());
  });
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: failedRun({
        canRun: false,
        nodes: [{ id: "n0", name: "build", phase: "FAILED", type: "Pod", message: "boom" }],
      }),
    }),
  );
  await actAs(context, w, w.viewer);
  await page.setViewportSize(SIZES[1]);
  await visit(page, `/runs/${RUN_ID}`);
  await expect(page.locator(".rp .phase-badge")).toBeVisible({ timeout: 30_000 });
  for (const name of [/Retry/, /Re-run/]) {
    const b = page.getByRole("button", { name }).first();
    await expect(b).toHaveAttribute("aria-disabled", "true");
    const id = await b.getAttribute("aria-describedby");
    expect(id, "no reason is attached").toBeTruthy();
    await expect(page.locator(`#${id}`)).not.toBeEmpty();
    // Playwright waits forever on a disabled button; this one is aria-disabled, so it is clicked as a person would.
    await b.click({ force: true });
  }
  expect(sent, "a disabled button sent a request").toEqual([]);
  await page.locator(".rp-strip").screenshot({ path: info.outputPath("run-strip-390.png") });
});

// One sentence for every refusal: the server's and the web fallback for a refusal with no
// text of its own are compared with each other, not with prose.
test("a refused retry shows the server's refusal sentence, and the page's fallback is the same sentence", async ({ context, page }) => {
  const w = await world(context, page);
  const refusal = async (res: Awaited<ReturnType<typeof apiFetch>>) => ((await res.json()) as { error: string }).error;

  await actAs(context, w, w.viewer);
  // A run cannot be seeded here, so the server's sentence is taken from a real denial on a workflow
  // (every refusal shares it) and handed back as the retry's 403 body.
  const del = await apiFetch(context.request, "delete", `/api/workflows/${w.workflowId}`);
  expect(del.status(), "a viewer's delete was not refused").toBe(403);
  const sentence = await refusal(del);
  expect(sentence).toBeTruthy();

  await actAs(context, w, w.editor);
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: failedRun({ canRun: true, nodes: [{ id: "n0", name: "build", phase: "FAILED", type: "Pod", message: "boom" }] }),
    }),
  );
  let answer: { status: number; json: Record<string, unknown> } = { status: 403, json: { error: sentence } };
  await page.route(`**/api/runs/${RUN_ID}/retry`, (route) => route.fulfill(answer));
  await visit(page, `/runs/${RUN_ID}`);
  await expect(page.locator(".rp .phase-badge")).toBeVisible({ timeout: 30_000 });
  const retry = page.getByRole("button", { name: /Retry failed step/ }).first();
  await retry.click();
  await expect(page.locator(".modal-error").filter({ hasText: sentence }), "the server's refusal was not shown").toBeVisible();

  // A 403 that carries no text falls back to the web's own sentence, which must be the same one.
  // On a fresh load, so the sentence above is not still on screen.
  answer = { status: 403, json: {} };
  await page.reload();
  await expect(page.locator(".rp .phase-badge")).toBeVisible({ timeout: 30_000 });
  await expect(page.locator(".modal-error")).toHaveCount(0);
  await retry.click();
  await expect(page.locator(".modal-error").filter({ hasText: sentence }), "the page's fallback differs from the server's sentence").toBeVisible();
});

test("a viewer's New trigger is aria-disabled and opens nothing", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w, w.viewer);
  await visit(page, "/triggers");
  const b = page.getByRole("button", { name: /New trigger/ }).first();
  await expect(b).toHaveAttribute("aria-disabled", "true");
  const id = await b.getAttribute("aria-describedby");
  await expect(page.locator(`#${id}`)).not.toBeEmpty();
  await b.click({ force: true });
  await expect(page.locator('[aria-label="New trigger"]')).toHaveCount(0);

  await actAs(context, w, w.editor);
  await visit(page, "/triggers");
  await expect(page.getByRole("button", { name: /New trigger/ }).first()).not.toHaveAttribute("aria-disabled", "true");
});

test("the view-only note shows on Workflows, Runs and Triggers for a viewer and not for an editor", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w, w.viewer);
  for (const path of ["/workflows", "/runs", "/triggers"]) {
    await visit(page, path);
    await expect(page.locator(".view-only-note[role=status]").first()).toBeVisible();
  }
  await actAs(context, w, w.editor);
  for (const path of ["/workflows", "/runs", "/triggers"]) {
    // The note waits for the capability read, so wait for its answer before saying it is absent.
    const answered = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/teams" && r.request().method() === "GET");
    await visit(page, path);
    await answered;
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    await expect(page.locator(".view-only-note")).toHaveCount(0);
  }
});
