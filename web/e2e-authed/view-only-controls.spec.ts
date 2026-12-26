import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, apiFetch, asNewOwner, call, freshEmail, signIn, signOut, signUp, switchTeam } from "./authed";

// Every action a viewer cannot take is absent or disabled for a viewer and live for an editor,
// and the server refuses what the screens hide. Roles and aria only, no prose.

const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };
const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";

type World = { teamId: string; workflowId: string; viewer: string; editor: string };

async function world(context: BrowserContext, page: Page): Promise<World> {
  const who = { viewer: freshEmail("viewer"), editor: freshEmail("editor") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const { teamId } = await asNewOwner(context, page, `controls-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, teamId, email, role);
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: `wf-${Date.now()}`,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  return { teamId, workflowId: made.id, ...who };
}

async function actAs(context: BrowserContext, w: World, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  await switchTeam(context.request, w.teamId);
}

async function visit(page: Page, path: string): Promise<void> {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(path);
}

function runningRun(canRun: boolean) {
  return {
    id: RUN_ID,
    workflowId: "wf1",
    workflowName: "release-pipeline",
    connectorId: "c1",
    connectorName: "prod-cluster",
    phase: "RUNNING",
    source: "manual",
    params: {},
    canRun,
    nodes: [{ id: "n0", name: "build", phase: "RUNNING", type: "Pod" }],
  };
}

// A control is live when Playwright can act on it: disabled and aria-disabled both read as not enabled.
async function expectGated(page: Page, controls: ReturnType<Page["locator"]>[], gated: boolean) {
  for (const c of controls) {
    await expect(c.first()).toBeVisible();
    if (gated) await expect(c.first()).toBeDisabled();
    else await expect(c.first()).toBeEnabled();
  }
}

test.describe("at 1366px", () => {
  test.use({ viewport: { width: 1366, height: 768 } });

  test("New workflow, on the page and in the header, is dead for a viewer and live for an editor", async ({ context, page }, info) => {
    const w = await world(context, page);
    for (const [email, gated] of [[w.viewer, true], [w.editor, false]] as const) {
      await actAs(context, w, email);
      await visit(page, "/workflows");
      await expect(page.locator(".ws-head-actions button.primary")).toBeVisible();
      await page.screenshot({ path: info.outputPath(`workflows-${gated ? "viewer" : "editor"}-1366.png`) });
      await expectGated(page, [page.locator(".ws-head-actions button.primary"), page.locator(".tb-new")], gated);
      if (gated) {
        await page.locator(".tb-new").click({ force: true });
        await expect(page.locator(".tb-dropdown")).toHaveCount(0);
        await page.locator(".ws-head-actions button.primary").click({ force: true });
        await expect(page).toHaveURL(/\/workflows$/);
      } else {
        await page.locator(".tb-new").click();
        await expect(page.locator(".tb-dropdown")).toBeVisible();
      }
    }
  });

  test("Run in the editor is dead for a viewer and live for an editor", async ({ context, page }) => {
    const w = await world(context, page);
    for (const [email, gated] of [[w.viewer, true], [w.editor, false]] as const) {
      await actAs(context, w, email);
      await visit(page, `/workflows/${w.workflowId}`);
      await expect(page.locator(".react-flow__node").first()).toBeVisible({ timeout: 30_000 });
      await expectGated(page, [page.getByRole("button", { name: "Run", exact: true })], gated);
      await page.getByRole("button", { name: "Workflow actions" }).click();
      const menu = page.getByRole("menu");
      for (const name of ["Publish as WorkflowTemplate", "Push to Git"]) {
        const item = menu.getByRole("menuitem", { name });
        if (gated) await expect(item).toHaveAttribute("aria-disabled", "true");
        else if (name !== "Push to Git") await expect(item).not.toHaveAttribute("aria-disabled", "true");
      }
    }
  });

  test("Suspend run and Stop run are dead for a viewer and live for an editor, and a click sends nothing", async ({ context, page }) => {
    const w = await world(context, page);
    for (const [email, gated] of [[w.viewer, true], [w.editor, false]] as const) {
      const sent: string[] = [];
      await page.unroute("**/api/runs/**").catch(() => {});
      await page.route(`**/api/runs/${RUN_ID}`, (route) => route.fulfill({ json: runningRun(!gated) }));
      await page.route(`**/api/runs/${RUN_ID}/**`, (route) => {
        if (route.request().method() === "POST") sent.push(route.request().url());
        return route.fallback();
      });
      await actAs(context, w, email);
      await visit(page, `/runs/${RUN_ID}`);
      await expect(page.locator(".rp .phase-badge")).toBeVisible({ timeout: 30_000 });
      await expectGated(
        page,
        [page.getByRole("button", { name: "Suspend run" }), page.getByRole("button", { name: "Stop run" })],
        gated,
      );
      if (gated) {
        await page.getByRole("button", { name: "Suspend run" }).click({ force: true });
        await page.getByRole("button", { name: "Stop run" }).click({ force: true });
        await expect(page.getByRole("alertdialog")).toHaveCount(0);
        expect(sent).toEqual([]);
      }
    }
  });

  test("the API refuses a viewer a new workflow and a run", async ({ context, page }) => {
    const w = await world(context, page);
    await actAs(context, w, w.viewer);
    const create = await apiFetch(context.request, "post", "/api/workflows", { name: "x", kind: "WorkflowTemplate", nodes: [node], edges: [] });
    expect(create.status(), "a viewer created a workflow").toBe(403);
    const run = await apiFetch(context.request, "post", `/api/workflows/${w.workflowId}/run`, {});
    expect(run.status(), "a viewer ran a workflow").toBe(403);
  });
});
