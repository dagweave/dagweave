import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";
import { openGitPopover, openLinked } from "./support/canvas-banners";
import { openHeaderItem } from "./support/header";

// F06: the node config dialog takes focus, traps Tab, and closes
// on Escape, with focus returning to what opened it. Both viewports, both themes.

async function openNodeConfig(page: Page) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  await expect(page.locator(".node-config")).toBeVisible();
}

const inside = (page: Page, sel: string) =>
  page.evaluate((s) => document.querySelector(s)?.contains(document.activeElement) ?? false, sel);

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test.describe(`${theme} ${vp.width}x${vp.height}`, () => {
      test.beforeEach(async ({ page }) => {
        await prepare(page, theme, vp);
      });

      test("the node config dialog closes on Escape and traps Tab", async ({ page }) => {
        await openEditor(page);
        await openNodeConfig(page);
        expect(await inside(page, ".node-config")).toBe(true);
        for (let i = 0; i < 12; i++) {
          await page.keyboard.press("Tab");
          expect(await inside(page, ".node-config"), `Tab ${i + 1}`).toBe(true);
        }
        await page.keyboard.press("Escape");
        await expect(page.locator(".node-config")).toHaveCount(0);
        await expect(page.locator(".modal-backdrop")).toHaveCount(0);
      });
    });
  }
}

// Every other dialog takes focus on opening and keeps Tab and Shift+Tab inside it.
const STOPS = 'a[href], button, input, select, textarea, [tabindex], [contenteditable="true"]';

async function expectTrapped(page: Page, sel: string) {
  await expect(page.locator(sel)).toBeVisible();
  expect(await inside(page, sel), "on opening").toBe(true);
  // Two more presses than the dialog has stops, so each direction wraps.
  const presses = (await page.locator(sel).locator(STOPS).count()) + 2;
  for (const key of ["Tab", "Shift+Tab"]) {
    for (let i = 0; i < presses; i++) {
      await page.keyboard.press(key);
      expect(await inside(page, sel), `${key} ${i + 1}`).toBe(true);
    }
  }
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

async function openShare(page: Page, loaded = "a@example.com") {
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
  await expect(modal).toContainText(loaded);
  return modal;
}

test("dialog focus: Share", async ({ page }) => {
  await page.route("**/api/connector/conn-1/grants", (route) => route.fulfill({ json: [] }));
  await openShare(page);
  await expectTrapped(page, ".modal.code");
});

// Share draws a different panel when the grants route is missing or the object is gone.
for (const [state, body, says] of [
  ["with sharing off", "404 page not found", "Sharing needs teams"],
  ["for a deleted cluster", JSON.stringify({ error: "connector not found" }), "no longer exists"],
]) {
  test(`dialog focus: Share ${state}`, async ({ page }) => {
    await page.route("**/api/connector/conn-1/grants", (route) => route.fulfill({ status: 404, body }));
    await openShare(page, says);
    await expectTrapped(page, ".modal.code");
  });
}

test("dialog focus: a failed add keeps focus in Share", async ({ page }) => {
  let release = () => {};
  let held = Promise.resolve();
  await page.route("**/api/connector/conn-1/grants", async (route) => {
    if (route.request().method() !== "POST") return route.fulfill({ json: [] });
    await held;
    await route.fulfill({ status: 500, json: { error: "grant store is down" } });
  });
  const modal = await openShare(page);
  const subject = modal.locator(".team-add select").first();
  const relation = modal.locator(".team-add select").nth(1);
  const share = modal.getByRole("button", { name: "Share", exact: true });

  await subject.selectOption("user:u1");
  await share.press("Enter");
  await expect(modal.locator(".modal-error")).toContainText("grant store is down");
  await expect(subject).toBeFocused();

  // Focus moved elsewhere during the request stays there.
  held = new Promise<void>((done) => (release = done));
  await share.press("Enter");
  await expect(modal.getByRole("button", { name: "Sharing…" })).toBeDisabled();
  await relation.focus();
  release();
  await expect(share).toBeEnabled();
  await expect(modal.locator(".modal-error")).toContainText("grant store is down");
  await expect(relation).toBeFocused();
});

test("dialog focus: Import", async ({ page }) => {
  await open(page);
  await openHeaderItem(page, "Import");
  await expectTrapped(page, ".import-modal");
});

test("dialog focus: Tab reaches import results that have no buttons", async ({ page }) => {
  await page.route("**/api/import/bulk", (route) =>
    route.fulfill({
      json: { imported: 0, results: Array.from({ length: 30 }, (_, i) => ({ name: `bad-${i}`, status: "failed", error: "not a workflow" })) },
    }),
  );
  await open(page);
  await openHeaderItem(page, "Import");
  const modal = page.locator(".import-modal");
  await modal.getByRole("button", { name: "Save many as workflows" }).click();
  await modal.locator(".import-input").fill("kind: Nope");
  await modal.getByRole("button", { name: "Import all" }).click();
  await expect(modal.locator(".import-results-head")).toContainText("Imported 0 of 30");
  await modal.locator(".import-input").focus();
  await page.keyboard.press("Tab");
  await expect(modal.locator(".import-results")).toBeFocused();
});

test("dialog focus: Subflow", async ({ page }) => {
  await open(page);
  // The bundled "recursive for loop" example has a raw steps node that opens as a canvas.
  const examples = (await (await page.request.get("/api/examples")).json()) as { name: string; yaml: string }[];
  const yaml = examples.find((e) => e.name.toLowerCase().includes("recursive for loop"))!.yaml;
  await openHeaderItem(page, "Import");
  await page.locator(".import-input").fill(yaml);
  await page.locator(".import-modal").getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.locator(".import-modal")).toHaveCount(0);
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  await page.locator("#sec-raw-children").getByRole("button", { name: /Open as canvas/ }).click();
  await expect(page.locator(".subflow-modal .react-flow__node").first()).toBeVisible();
  await expectTrapped(page, ".subflow-modal");
});

test("dialog focus: WorkflowTemplates", async ({ page }) => {
  await open(page);
  const loaded = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/templates");
  await openHeaderItem(page, "WorkflowTemplates");
  await loaded;
  await expectTrapped(page, ".modal.workspace");
});

test("dialog focus: Push to Git unlinked", async ({ page }) => {
  await mockGit(page);
  // Push to Git is off on an empty canvas, so open a saved workflow that has a step.
  const name = `unlinked-${Date.now()}`;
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
  await expect(page.locator(".modal").getByRole("option", { name: "acme/flows" })).toBeAttached();
  await expectTrapped(page, ".modal");
});

test("dialog focus: Push to Git linked", async ({ page }) => {
  await mockGit(page);
  await prepare(page, "light", VIEWPORTS[0]);
  await openLinked(page, undefined, { state: "unreadable", error: "bad yaml" });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  await expect(page.locator(".modal").getByRole("button", { name: "Open pull request" })).toBeVisible();
  await expectTrapped(page, ".modal");
});

test("dialog focus: Workflow YAML", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await openLinked(page);
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  await page.locator(".yaml-drawer-editor").click();
  const content = page.locator(".modal.code .cm-content");
  await expect(content).toBeVisible();
  await expectTrapped(page, ".modal.code");
  let reached = false;
  for (let i = 0; i < 20 && !reached; i++) {
    await page.keyboard.press("Tab");
    reached = await content.evaluate((el) => el === document.activeElement);
  }
  expect(reached, "Tab reaches the YAML editor").toBe(true);
});

test("dialog focus: Library", async ({ page }) => {
  await open(page);
  await openHeaderItem(page, "Library");
  await expect(page.locator(".modal-search")).toBeFocused();
  await expectTrapped(page, ".modal-gallery");
});

test("dialog focus: Changes from Git", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  const { id, name } = await openLinked(page);
  await page.route(`**/api/workflows/${id}/git/file`, (route) =>
    route.fulfill({
      json: {
        repo: "acme/flows",
        ref: "main",
        path: "wft/notify.yaml",
        sha: "c1f00dbabe0000000000000000000000000000",
        content: `apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: ${name}\n`,
      },
    }),
  );
  await (await openGitPopover(page)).getByRole("button", { name: "See changes" }).click();
  await expect(page.locator(".git-changes")).toContainText("are in Git at");
  await expectTrapped(page, ".git-changes");
  // The diff scrolls, so Tab has to reach it.
  await page.locator(".git-changes").getByRole("button", { name: "Close" }).focus();
  await page.keyboard.press("Tab");
  await expect(page.locator(".git-changes").getByRole("region", { name: "Changes from Git" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(page.locator(".git-changes")).toHaveCount(0);
  await expect(page.getByTestId("git-link-chip")).toBeFocused();
});
