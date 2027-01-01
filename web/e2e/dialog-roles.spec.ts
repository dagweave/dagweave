import { test, expect, type Locator, type Page } from "@playwright/test";
import { VIEWPORTS, openEditor, prepare } from "./a11y-helpers";
import { openGitPopover, openLinked } from "./support/canvas-banners";
import { openHeaderItem } from "./support/header";

// Every modal panel is announced as a modal dialog with a name.

async function expectDialog(panel: Locator, name: string | RegExp) {
  await expect(panel).toHaveRole("dialog");
  await expect(panel).toHaveAttribute("aria-modal", "true");
  await expect(panel).toHaveAccessibleName(name);
}

async function open(page: Page) {
  await prepare(page, "light", VIEWPORTS[0]);
  await openEditor(page);
}

async function mockGit(page: Page) {
  await page.route("**/api/git/repos", (route) =>
    route.fulfill({ json: { repos: [{ owner: "acme", name: "flows", fullName: "acme/flows", defaultBranch: "main" }], unreachable: [] } }),
  );
  await page.route("**/api/git/status", (route) => route.fulfill({ json: { configured: true } }));
}

for (const [state, status, body, says] of [
  ["loaded", 200, "[]", "a@example.com"],
  ["with sharing off", 404, "404 page not found", "Sharing needs teams"],
  ["for a deleted cluster", 404, JSON.stringify({ error: "connector not found" }), "no longer exists"],
] as const) {
  test(`dialog role: Share ${state}`, async ({ page }) => {
    await page.route("**/api/connector/conn-1/grants", (route) => route.fulfill({ status, body }));
    await page.route("**/api/connectors", (route) =>
      route.fulfill({ json: [{ id: "conn-1", name: "prod", status: "online", lastSeenAt: new Date().toISOString() }] }),
    );
    await page.route("**/api/teams", (route) => route.fulfill({ json: { teams: [{ id: "t1", name: "Team" }], activeTeamId: "t1" } }));
    await page.route("**/api/teams/t1/members", (route) => route.fulfill({ json: [{ userId: "u1", email: "a@example.com", role: "member" }] }));
    await page.route("**/api/teams/t1/groups", (route) => route.fulfill({ json: [] }));
    await open(page);
    await openHeaderItem(page, "Clusters");
    await page.locator(".connector-item").getByRole("button", { name: "Share", exact: true }).click();
    const modal = page.locator(".modal.code").filter({ hasText: "Share ·" });
    await expect(modal).toContainText(says);
    await expectDialog(modal, "Share · prod");
  });
}

test("dialog role: Import and Subflow", async ({ page }) => {
  await open(page);
  // The bundled "recursive for loop" example has a raw steps node that opens as a canvas.
  const examples = (await (await page.request.get("/api/examples")).json()) as { name: string; yaml: string }[];
  const yaml = examples.find((e) => e.name.toLowerCase().includes("recursive for loop"))!.yaml;
  await openHeaderItem(page, "Import");
  await expectDialog(page.locator(".import-modal"), "Import Argo YAML");
  await page.locator(".import-input").fill(yaml);
  await page.locator(".import-modal").getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.locator(".import-modal")).toHaveCount(0);
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  await page.locator("#sec-raw-children").getByRole("button", { name: /Open as canvas/ }).click();
  await expectDialog(page.locator(".subflow-modal"), /^Steps inside \S/);
});

test("dialog role: WorkflowTemplates", async ({ page }) => {
  await open(page);
  await openHeaderItem(page, "WorkflowTemplates");
  await expectDialog(page.locator(".modal.workspace"), "WorkflowTemplates");
});

test("dialog role: Library", async ({ page }) => {
  await open(page);
  await openHeaderItem(page, "Library");
  await expectDialog(page.locator(".modal-gallery"), "Library");
});

test("dialog role: step picker and node config", async ({ page }) => {
  await open(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  const picker = page.locator(".node-picker");
  await expectDialog(picker, "Add a step");
  // aria-modal promises the keyboard stays inside.
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Shift+Tab");
  expect(await picker.evaluate((el) => el.contains(document.activeElement)), "focus stays in the picker").toBe(true);
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  await expectDialog(page.locator(".node-config"), /^Configure \S/);
});

test("dialog role: Push to Git unlinked", async ({ page }) => {
  await mockGit(page);
  // Push to Git is off on an empty canvas, so open a saved workflow that has a step.
  const name = `roles-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  await open(page);
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Push to Git", exact: true }).click();
  await expectDialog(page.locator(".modal"), "Push to Git");
});

test("dialog role: Push to Git linked", async ({ page }) => {
  await mockGit(page);
  await prepare(page, "light", VIEWPORTS[0]);
  await openLinked(page, undefined, { state: "unreadable", error: "bad yaml" });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  await expect(page.locator(".modal").getByRole("button", { name: "Open pull request" })).toBeVisible();
  await expectDialog(page.locator(".modal"), "Push to Git");
});

test("dialog role: Workflow YAML", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await openLinked(page);
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  await page.locator(".yaml-drawer-editor").click();
  await expectDialog(page.locator(".modal.code"), "Workflow YAML");
});

test("dialog role: Changes from Git", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  const { id } = await openLinked(page);
  await page.route(`**/api/workflows/${id}/git/file`, (route) => route.fulfill({ status: 500, json: { error: "no" } }));
  await (await openGitPopover(page)).getByRole("button", { name: "See changes" }).click();
  await expectDialog(page.locator(".git-changes"), "Changes from Git");
});

test("dialog role: WorkflowTemplate view", async ({ page }) => {
  await open(page);
  const res = await page.request.post("/api/templates/publish", {
    data: {
      name: `roles-wft-${Date.now()}`,
      ir: { name: "roles", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
    },
  });
  expect(res.ok()).toBe(true);
  const { name } = (await res.json()) as { name: string };
  await openHeaderItem(page, "WorkflowTemplates");
  await page
    .locator(".workspace-row")
    .filter({ hasText: name.replace(/-v\d+$/, "") })
    .getByRole("button", { name: "Open", exact: true })
    .click();
  await expectDialog(page.locator(".subflow-modal"), `WorkflowTemplate ${name}`);
});
