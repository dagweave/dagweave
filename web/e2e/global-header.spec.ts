import { test, expect, type Page } from "@playwright/test";

// The global header: three tabs, a cluster chip and an avatar menu, with the editor's own controls
// kept out of it. Import, WorkflowTemplates and Library sit in the New workflow menu.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

const TWO_STEPS = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: hdr-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: t
    - name: t
      container:
        image: alpine:3.20
`;

async function importYaml(page: Page, yaml: string) {
  await page.getByRole("button", { name: "New workflow" }).click();
  await menu(page).getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

const nav = (page: Page) => page.getByRole("navigation", { name: "Main" });
const menu = (page: Page) => page.locator(".tb-dropdown");

test("the header carries three tabs, a cluster chip and the avatar, and no editor controls", async ({ page }) => {
  await openBlank(page);
  await expect(nav(page).getByRole("link", { name: "Workflows", exact: true })).toBeVisible();
  await expect(nav(page).getByRole("link", { name: "Runs", exact: true })).toHaveAttribute("href", "/runs");
  await expect(nav(page).getByRole("link", { name: "Triggers", exact: true })).toHaveAttribute("href", "/triggers");
  await expect(page.locator(".topbar .tb-where")).toBeVisible();
  await expect(page.getByRole("button", { name: "Account menu" })).toBeVisible();
  for (const gone of ["Workflow menu", "Settings"]) {
    await expect(page.getByRole("button", { name: gone, exact: true })).toHaveCount(0);
  }
  for (const editorOnly of [".name-input", ".tb-cta-main", ".tb-test"]) {
    await expect(page.locator(`.topbar ${editorOnly}`)).toHaveCount(0);
    await expect(page.locator(`.editorbar ${editorOnly}`).first()).toBeVisible();
  }
  await expect(page.locator(".topbar .tb-save")).toHaveCount(0);
});

test("the Runs and Triggers tabs mark the page you are on and the header sheds the editor bar", async ({ page }) => {
  await openBlank(page);
  await nav(page).getByRole("link", { name: "Runs", exact: true }).click();
  await expect(page).toHaveURL(/\/runs$/);
  await expect(nav(page).getByRole("link", { name: "Runs", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.locator(".editorbar")).toHaveCount(0);
  await nav(page).getByRole("link", { name: "Triggers", exact: true }).click();
  await expect(page).toHaveURL(/\/triggers$/);
  await expect(nav(page).getByRole("link", { name: "Triggers", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(nav(page).getByRole("link", { name: "Runs", exact: true })).not.toHaveAttribute("aria-current", /.*/);
  await expect(page.locator(".editorbar")).toHaveCount(0);
});

test("the Workflows tab opens the workflows page and marks it", async ({ page }) => {
  await openBlank(page);
  const tab = nav(page).getByRole("link", { name: "Workflows", exact: true });
  await expect(tab).toHaveAttribute("href", "/workflows");
  await tab.click();
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(tab).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
  await expect(page.locator(".editorbar")).toHaveCount(0);
});

test("the New workflow menu holds Blank workflow, Import, WorkflowTemplates and Start from an example", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "New workflow" }).click();
  const items = menu(page).getByRole("menuitem");
  await expect(items).toHaveText(["Blank workflow", "Import", "WorkflowTemplates", "Start from an example"]);
  await menu(page).getByRole("menuitem", { name: "Import", exact: true }).click();
  await expect(page.locator(".modal.code")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "New workflow" }).click();
  await menu(page).getByRole("menuitem", { name: "Start from an example", exact: true }).click();
  await expect(page.locator(".modal-gallery")).toBeVisible();
});

for (const path of ["/workflows", "/runs", "/triggers", "/settings"]) {
  test(`Blank workflow from ${path} opens an empty editor with no dialog`, async ({ page }) => {
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.removeItem("dagweave:draft:v1");
    });
    await page.goto(path);
    await expect(page.locator(".editorbar")).toHaveCount(0);
    await page.locator(".topbar").getByRole("button", { name: "New workflow" }).click();
    await menu(page).getByRole("menuitem", { name: "Blank workflow", exact: true }).click();
    await expect(page.locator(".editorbar")).toBeVisible();
    await expect(page.locator(".canvas-empty")).toBeVisible();
    await expect(page.locator(".confirm-dialog")).toHaveCount(0);
  });
}

test("Blank workflow on the Workflows page drops a saved named workflow's canvas without asking", async ({ page }) => {
  await openBlank(page);
  await importYaml(page, TWO_STEPS);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await nav(page).getByRole("link", { name: "Workflows", exact: true }).click();
  await expect(page.locator(".editorbar")).toHaveCount(0);
  await page.locator(".ws-head .primary").click();
  await expect(page.locator(".editorbar")).toBeVisible();
  await expect(page.locator(".canvas-empty")).toBeVisible();
  await expect(page.locator(".confirm-dialog")).toHaveCount(0);
});

test("Blank workflow over unsaved edits asks first, on the editor page", async ({ page }) => {
  // Saving fails, so the imported canvas stays unsaved.
  await page.route("**/api/workflows", (route) => (route.request().method() === "POST" ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fallback()));
  await openBlank(page);
  await importYaml(page, TWO_STEPS);
  await expect(page.locator(".wf-node")).not.toHaveCount(0);
  await nav(page).getByRole("link", { name: "Workflows", exact: true }).click();
  await page.locator(".topbar").getByRole("button", { name: "New workflow" }).click();
  await menu(page).getByRole("menuitem", { name: "Blank workflow", exact: true }).click();
  await expect(page.locator(".editorbar")).toBeVisible();
  await expect(page.getByRole("alertdialog", { name: "Start a new workflow?" })).toBeVisible();
});

test("the Workflows tab keeps the canvas and shows no dialog", async ({ page }) => {
  await openBlank(page);
  await importYaml(page, TWO_STEPS);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await nav(page).getByRole("link", { name: "Workflows", exact: true }).click();
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(page.locator("[role=dialog], [role=alertdialog]")).toHaveCount(0);
  await page.goBack();
  await expect(page.locator(".wf-node")).not.toHaveCount(0);
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("neither the header menu nor the Workflows page offers a way to start a blank workflow", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/workflows");
    await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
    await expect(page.locator(".ws-head .primary")).toHaveCount(0);
    // The menu is hidden by CSS at this width, and the page's own button is not drawn.
    await expect(page.locator(".topbar").getByRole("button", { name: "New workflow" })).toBeHidden();
  });
});

test("the avatar menu keeps what the gear held, and shows no account with auth off", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "Account menu" }).click();
  for (const item of ["Settings", "Help"]) {
    await expect(menu(page).getByRole("menuitem", { name: item, exact: true })).toBeVisible();
  }
  await expect(menu(page).getByRole("menuitemradio")).toHaveCount(3);
  await expect(menu(page).getByRole("menuitem", { name: "Sign out" })).toHaveCount(0);
  await expect(menu(page).getByRole("menuitem", { name: "Audit log" })).toHaveCount(0);
  await expect(menu(page).getByRole("menuitem", { name: "Help", exact: true })).toHaveAttribute("href", "https://docs.dagweave.com/");
});

test("the editor's Workflow actions menu holds workflow settings, runs and publish", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(menu(page).getByRole("menuitem")).toHaveText([
    "Workflow settings",
    "Runs for this workflow",
    "History",
    "Share",
    "Publish as WorkflowTemplate",
    "Push to Git",
  ]);
});

test("keyboard: Tab walks the tabs in order and each menu opens, moves and closes from the keys", async ({ page }) => {
  await openBlank(page);
  await page.locator(".brand").first().focus().catch(() => {});
  await nav(page).getByRole("link", { name: "Workflows", exact: true }).focus();
  await page.keyboard.press("Tab");
  await expect(nav(page).getByRole("link", { name: "Runs", exact: true })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(nav(page).getByRole("link", { name: "Triggers", exact: true })).toBeFocused();

  const avatar = page.getByRole("button", { name: "Account menu" });
  await avatar.focus();
  await page.keyboard.press("Enter");
  const items = menu(page).locator('[role^="menuitem"]');
  await expect(items.first()).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(items.nth(1)).toBeFocused();
  await page.keyboard.press("End");
  await expect(items.last()).toBeFocused();
  await page.keyboard.press("Home");
  await expect(items.first()).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(menu(page)).toHaveCount(0);
  await expect(avatar).toBeFocused();

  const fresh = page.getByRole("button", { name: "New workflow" });
  await fresh.focus();
  await page.keyboard.press("Enter");
  await expect(menu(page).getByRole("menuitem").first()).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(fresh).toBeFocused();
});

test("1280x720: both bars fit the window and nothing spills sideways", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 });
  await openBlank(page);
  for (const sel of [".topbar", ".editorbar"]) {
    const fit = await page.locator(sel).evaluate((bar) => {
      const r = bar.getBoundingClientRect();
      return {
        height: r.height,
        right: r.right,
        overflow: bar.scrollWidth - bar.clientWidth,
        outside: [...bar.querySelectorAll("button, a, input")]
          .filter((el) => el.getBoundingClientRect().right > window.innerWidth + 1)
          .map((el) => el.className),
      };
    });
    expect(fit.height, sel).toBeLessThanOrEqual(44.5);
    expect(fit.overflow, sel).toBeLessThanOrEqual(0);
    expect(fit.outside, sel).toEqual([]);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

async function mockClusters(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        { id: "conn-prod", name: "prod-cluster", status: "online", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] },
        { id: "conn-dr", name: "dr-cluster", status: "offline", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] },
      ],
    });
  });
}

test("the cluster chip shows health, opens a switch popover with Manage clusters, and drops to a dot on a narrow bar", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockClusters(page);
  await openBlank(page);
  const chip = page.locator(".topbar .tb-where");
  await expect(chip).toHaveAttribute("aria-label", "Where this runs: prod-cluster, online");
  await expect(chip.locator(".tb-dot")).toHaveAttribute("data-health", "online");
  await expect(chip.locator(".tb-where-name")).toBeVisible();

  await chip.click();
  await expect(chip).toHaveAttribute("aria-haspopup", "menu");
  await expect(page.getByRole("dialog", { name: "Where this runs" })).toHaveCount(0);
  const pop = menu(page);
  await expect(pop.getByRole("menuitemradio")).toHaveText(["prod-cluster", "dr-cluster offline"]);
  await expect(pop.getByRole("menuitemradio", { name: /prod-cluster/ })).toHaveAttribute("aria-checked", "true");
  await pop.getByRole("menuitemradio", { name: /dr-cluster/ }).click();
  await expect(chip).toHaveAttribute("aria-label", "Where this runs: Offline: dr-cluster");
  await expect(chip.locator(".tb-dot")).toHaveAttribute("data-health", "offline");

  await chip.click();
  await menu(page).getByRole("menuitem", { name: "Manage clusters", exact: true }).click();
  await expect(page).toHaveURL(/\/settings/);

  await page.setViewportSize({ width: 1280, height: 720 });
  await expect(chip.locator(".tb-where-name")).toHaveText("Offline: dr-cluster");
  await expect(chip.locator(".tb-where-name")).toBeVisible();
  await page.setViewportSize({ width: 1024, height: 720 });
  await expect(chip.locator(".tb-where-name")).toBeHidden();
  await expect(chip.locator(".tb-dot")).toBeVisible();
  await expect(chip).toHaveAttribute("aria-label", /dr-cluster/);
});

test("Skip to content is the first Tab stop on the editor, Runs and Triggers, and moves past the header", async ({ page }) => {
  await openBlank(page);
  for (const path of ["/", "/runs", "/triggers"]) {
    await page.goto(path);
    await expect(page.locator(".topbar")).toBeVisible();
    await page.keyboard.press("Tab");
    const skip = page.getByRole("link", { name: "Skip to content" });
    await expect(skip).toBeFocused();
    await page.keyboard.press("Enter");
    const inHeader = await page.evaluate(() => !!document.activeElement?.closest(".topbar"));
    expect(inHeader, path).toBe(false);
    expect(await page.evaluate(() => document.activeElement?.id), path).toBe("main-content");
  }
});

test("the avatar menu scrolls inside a short window so its last items stay reachable", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 320 });
  await openBlank(page);
  await page.getByRole("button", { name: "Account menu" }).click();
  const dd = menu(page);
  await expect(dd).toBeVisible();
  const box = (await dd.boundingBox())!;
  expect(box.y + box.height).toBeLessThanOrEqual(320);
  expect(await dd.evaluate((el) => getComputedStyle(el).overflowY)).toMatch(/auto|scroll/);
  const last = dd.getByRole("menuitemradio", { name: "System theme" });
  await last.scrollIntoViewIfNeeded();
  const lb = (await last.boundingBox())!;
  expect(lb.y + lb.height).toBeLessThanOrEqual(320);
});

test("Runs and Analysis offer no Back to editor, because they are peers of the editor", async ({ page }) => {
  await openBlank(page);
  for (const path of ["/runs", "/analysis"]) {
    await page.goto(path);
    await expect(page.locator(".exec-fullscreen")).toBeVisible();
    await expect(page.getByRole("button", { name: "Back to editor" })).toHaveCount(0);
  }
});
