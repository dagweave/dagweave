import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, apiFetch, asNewOwner, call, freshEmail, listMembers, signIn, signOut, signUp, switchTeam } from "./authed";

// The audit log is the team managers'. Owners and admins read it; an editor or a viewer is
// refused by the server and shown the denied pane. The rows name what they are about, and
// the reads people trigger by opening token and usage pages stay out of the default view.

type AuditRow = { action: string; read?: boolean; outcome: string; details?: Record<string, string>; objectId?: string };

async function world(context: BrowserContext, page: Page) {
  const who = { editor: freshEmail("editor"), viewer: freshEmail("viewer"), admin: freshEmail("admin") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const owner = await asNewOwner(context, page, `audit-gate-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, owner.teamId, email, role);
  return { ...who, teamId: owner.teamId, owner: owner.email };
}

async function actAs(context: BrowserContext, teamId: string, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  await switchTeam(context.request, teamId);
}

async function audit(context: BrowserContext, query: string): Promise<AuditRow[]> {
  return await call<AuditRow[]>(context.request, "get", `/api/audit?${query}`);
}

test("the audit API: admin 200, editor and viewer 403, on the list and on the action names", async ({ context, page }) => {
  const w = await world(context, page);
  await actAs(context, w.teamId, w.admin);
  for (const path of ["/api/audit", "/api/audit/actions"]) {
    expect((await apiFetch(context.request, "get", path)).status(), `admin ${path}`).toBe(200);
  }
  for (const email of [w.editor, w.viewer]) {
    await actAs(context, w.teamId, email);
    for (const path of ["/api/audit", "/api/audit/actions"]) {
      expect((await apiFetch(context.request, "get", path)).status(), `${email} ${path}`).toBe(403);
    }
  }
});

test("an editor has no Audit log in Settings and is shown the denied pane at its URL; an admin is shown the log", async ({ context, page }) => {
  const w = await world(context, page);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));

  await actAs(context, w.teamId, w.editor);
  await page.goto("/settings/audit");
  const denied = page.locator(".settings-denied");
  await expect(denied).toBeVisible();
  await expect(denied).toHaveAttribute("role", "status");
  await expect(denied.getByRole("heading", { level: 2, name: "Audit log" })).toBeVisible();
  const link = denied.getByRole("link");
  await expect(link).toHaveCount(1);
  await expect(page.locator(".settings-item", { hasText: "Audit log" })).toHaveCount(0);
  await link.click();
  await expect(page).toHaveURL(/\/settings\/people/);

  await actAs(context, w.teamId, w.admin);
  await page.goto("/settings/audit");
  await expect(page.getByRole("region", { name: "Audit log" })).toBeVisible();
  await expect(page.locator(".settings-denied")).toHaveCount(0);
  await expect(page.locator(".settings-item", { hasText: "Audit log" })).toHaveCount(1);
});

test("a role change names the person and both roles, and a share names the workflow and the grantee after both are gone", async ({ context, page }) => {
  const w = await world(context, page);
  const members = await listMembers(context.request, w.teamId);
  const viewerId = members.find((m) => m.email === w.viewer)!.userId;
  const editorId = members.find((m) => m.email === w.editor)!.userId;
  const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
  const name = `shared-${Date.now()}`;
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", { name, kind: "WorkflowTemplate", nodes: [node], edges: [] });

  const patch = await apiFetch(context.request, "patch", `/api/teams/${w.teamId}/members/${viewerId}`, { role: "editor" });
  expect(patch.status(), await patch.text()).toBeLessThan(300);
  const share = await apiFetch(context.request, "post", `/api/workflow/${made.id}/grants`, { userId: editorId, relation: "viewer" });
  expect(share.status(), await share.text()).toBeLessThan(300);
  expect((await apiFetch(context.request, "delete", `/api/workflows/${made.id}`)).status()).toBe(204);

  const role = (await audit(context, "action=team.member.role")).find((r) => r.details?.email === w.viewer);
  expect(role?.details, "the role row").toMatchObject({ email: w.viewer, from: "viewer", to: "editor" });
  const grant = (await audit(context, "action=grant.create")).find((r) => r.objectId === made.id);
  expect(grant?.details, "the grant row, after the workflow was deleted").toMatchObject({
    objectName: name,
    granteeEmail: w.editor,
  });

  // The page reads those names into the row's accessible name.
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/settings/audit");
  const log = page.getByRole("region", { name: "Audit log" });
  await log.getByLabel("Action").selectOption("grant.create");
  const expand = log.getByRole("button", { name: new RegExp(name) });
  await expect(expand).toHaveCount(1);
  await expect(expand).toHaveAccessibleName(new RegExp(w.editor));
  await expect(expand).toHaveAccessibleName(/Can view/);
});

test("token and usage views are reads: out of the default view, in with reads on, and marked as reads", async ({ context, page }) => {
  const w = await world(context, page);
  await call(context.request, "get", "/api/tokens");
  await call(context.request, "get", "/api/tokens/usage");
  // usage.view is covered in Go: /api/usage answers 404 here, where no hosted log usage is recorded.
  const noisy = new Set(["apitoken.list", "apitoken.usage"]);

  const changes = await audit(context, "reads=hide&limit=200");
  expect(changes.filter((r) => noisy.has(r.action)), "reads leaked into the default view").toEqual([]);
  const reads = await audit(context, "reads=only&limit=200");
  const seen = new Set(reads.map((r) => r.action));
  for (const a of noisy) expect(seen.has(a), `${a} is not a read row`).toBe(true);
  expect(reads.every((r) => r.read)).toBe(true);

  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/settings/audit");
  const log = page.getByRole("region", { name: "Audit log" });
  await log.getByLabel("Reads").selectOption({ label: "Changes and reads" });
  const row = log.locator(".audit-row", { hasText: "apitoken.list" }).first();
  await expect(row.locator(".audit-read-mark")).toBeVisible();
  void w;
});

test("opening a workflow asks for its clusters only for somebody who may run it", async ({ context, page }) => {
  const w = await world(context, page);
  const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
  const body = { name: `open-${Date.now()}`, kind: "WorkflowTemplate", nodes: [node], edges: [] };
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", body);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  const asked: string[] = [];
  page.on("request", (r) => {
    if (new URL(r.url()).pathname === `/api/workflows/${made.id}/clusters`) asked.push(r.url());
  });
  const open = async () => {
    await page.goto(`/workflows/${made.id}`);
    await expect(page.locator(".name-input")).toHaveValue(body.name);
    await page.waitForLoadState("networkidle");
    await page.getByRole("button", { name: "Connect a cluster" }).click();
    await expect(page).toHaveURL(/\/settings\/clusters/);
    await page.waitForLoadState("networkidle");
  };
  const denials = async () => (await audit(context, "action=workflow.run&outcome=denied")).length;

  await actAs(context, w.teamId, w.viewer);
  await open();
  expect(asked, "the viewer's page asked").toEqual([]);
  await actAs(context, w.teamId, w.admin);
  expect(await denials()).toBe(0);
  // A run the viewer really attempts is still refused and written down.
  await actAs(context, w.teamId, w.viewer);
  expect((await apiFetch(context.request, "post", `/api/workflows/${made.id}/run`, {})).status()).toBe(403);
  await actAs(context, w.teamId, w.admin);
  expect(await denials()).toBe(1);

  await actAs(context, w.teamId, w.editor);
  await open();
  expect(asked.length, "the editor's page asked").toBeGreaterThan(0);
});
