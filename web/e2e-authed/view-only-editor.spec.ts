import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, asNewOwner, call, freshEmail, signIn, signOut, signUp, switchTeam } from "./authed";

const nodes = [
  { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } },
  { id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } },
];

type World = { teamId: string; workflowId: string; viewer: string; editor: string };

async function world(context: BrowserContext, page: Page): Promise<World> {
  const who = { viewer: freshEmail("viewer"), editor: freshEmail("editor") };
  for (const email of Object.values(who)) {
    await signUp(context.request, email);
    await signOut(context.request).catch(() => {});
  }
  const { teamId } = await asNewOwner(context, page, `editor-ro-${Date.now()}`);
  for (const [role, email] of Object.entries(who)) await addMember(context.request, teamId, email, role);
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: `wf-${Date.now()}`,
    kind: "WorkflowTemplate",
    nodes,
    edges: [{ id: "e1", kind: "control", from: { nodeId: "n0", port: "run-after" }, to: { nodeId: "n1", port: "run-after" } }],
  });
  return { teamId, workflowId: made.id, ...who };
}

async function openAs(context: BrowserContext, page: Page, w: World, email: string): Promise<void> {
  await signOut(context.request).catch(() => {});
  await signIn(context.request, email);
  await switchTeam(context.request, w.teamId);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(`/workflows/${w.workflowId}`);
  await expect(page.locator(".react-flow__node").first()).toBeVisible({ timeout: 30_000 });
}

// Only mutations of a saved workflow count: a viewer reads the canvas, so no write may leave the page.
function watchWrites(page: Page): string[] {
  const sent: string[] = [];
  page.on("request", (r) => {
    const m = r.method();
    if (m !== "GET" && m !== "HEAD" && new URL(r.url()).pathname.startsWith("/api/workflows")) sent.push(`${m} ${r.url()}`);
  });
  return sent;
}

const stillFor = (page: Page) => page.waitForTimeout(2500);

test("a viewer gets a read-only canvas, inspector and YAML, and nothing is saved", async ({ context, page }) => {
  const w = await world(context, page);
  const run = { id: "run-1", workflowId: w.workflowId, phase: "FAILED", createdAt: new Date().toISOString() };
  await page.route(`**/api/workflows/${w.workflowId}/runs?*`, (r) => r.fulfill({ json: [run] }));
  await page.route("**/api/runs/run-1", (r) =>
    r.fulfill({ json: { ...run, nodes: ["n0", "n1"].map((n) => ({ id: n, name: `wf.${n}`, phase: "FAILED", startedAt: run.createdAt })) } }),
  );
  const sent = (await openAs(context, page, w, w.viewer), watchWrites(page));

  await expect(page.locator(".view-only-note")).toBeVisible();
  await expect(page.getByLabel("Workflow name")).toHaveAttribute("readonly", "");

  // Canvas: cards neither drag nor connect, and carry no add or delete button.
  await expect(page.locator(".react-flow__node.draggable")).toHaveCount(0);
  await expect(page.locator(".react-flow__handle.connectable")).toHaveCount(0);
  await expect(page.locator(".wf-node-add")).toHaveCount(0);
  await expect(page.locator(".wf-node-delete")).toHaveCount(0);

  // A drag, the delete key and a rename attempt change nothing.
  const first = page.locator(".react-flow__node").first();
  const before = await first.boundingBox();
  // A card's own transform is its place on the canvas, so a pan of the view does not move it.
  const place = () => first.evaluate((el) => (el as HTMLElement).style.transform);
  const placed = await place();
  // The cards stack, so grab n0 by its top edge where nothing overlaps it.
  const grab = { x: before!.x + before!.width / 2, y: before!.y + 6 };
  await page.mouse.move(grab.x, grab.y);
  await page.mouse.down();
  await page.mouse.move(before!.x + 200, before!.y + 120, { steps: 5 });
  await page.mouse.up();
  expect(await place()).toBe(placed);
  const count = await page.locator(".react-flow__node").count();
  await page.keyboard.press("Delete");
  await page.keyboard.press("Control+z");
  await expect(page.locator(".react-flow__node")).toHaveCount(count);

  // The step can still be selected and read, and its fields are disabled.
  // The cards overlap and the failed drag panned the view, so select by keyboard and wait until the step is the selection.
  await first.focus();
  await page.keyboard.press("Enter");
  await expect(first).toHaveClass(/\bselected\b/);
  const fields = page.locator(".insp-readonly");
  await expect(fields).toBeVisible();
  await expect(fields).toHaveAttribute("disabled", "");
  await expect(fields.locator("input, textarea, select").first()).toBeDisabled();

  // Reading the step's last run is not an edit, so its link works.
  const lastRun = page.getByTestId("step-last-run").getByRole("link", { name: "Open run" });
  await lastRun.click();
  await expect(page).toHaveURL(/\/runs\/run-1\b/);
  await page.goBack();
  await expect(first).toBeVisible({ timeout: 30_000 });

  // The YAML drawer reads, and the full editor does not take edits.
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Workflow YAML" }).locator(".cm-content")).toContainText("apiVersion");
  await page.getByRole("button", { name: "Open full editor" }).click();
  const editor = page.locator(".code-modal .cm-content, .modal .cm-content").first();
  await expect(editor).toContainText("apiVersion");
  await expect(editor).toHaveAttribute("contenteditable", "false");
  await page.keyboard.press("Escape");

  // The workflow menu keeps what reads and drops what edits.
  await page.getByRole("button", { name: "Workflow actions" }).click();
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitem", { name: "Runs for this workflow" })).toBeVisible();
  for (const name of ["Publish as WorkflowTemplate", "Push to Git", "Share"]) {
    await expect(menu.getByRole("menuitem", { name })).toHaveCount(0);
  }

  await stillFor(page);
  expect(sent).toEqual([]);
});

test("an editor still edits: cards move, a rename autosaves", async ({ context, page }) => {
  const w = await world(context, page);
  await openAs(context, page, w, w.editor);

  await expect(page.locator(".view-only-note")).toHaveCount(0);
  await expect(page.getByLabel("Workflow name")).not.toHaveAttribute("readonly", "");
  await expect(page.locator(".react-flow__node.draggable").first()).toBeVisible();
  await expect(page.locator(".react-flow__handle.connectable").first()).toBeAttached();
  await expect(page.locator(".wf-node-add").first()).toBeAttached();

  const saved = page.waitForResponse((r) => r.request().method() === "PUT" && r.url().includes("/api/workflows/"));
  await page.getByLabel("Workflow name").fill("editor was here");
  expect((await saved).status()).toBe(200);
});
