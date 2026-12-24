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

const nav = (page: Page) => page.getByRole("navigation", { name: "Main" });
const menu = (page: Page) => page.locator(".tb-dropdown");

test("the header carries three tabs, a cluster chip and the avatar, and no editor controls", async ({ page }) => {
  await openBlank(page);
  await expect(nav(page).getByRole("button", { name: "Workflows", exact: true })).toBeVisible();
  await expect(nav(page).getByRole("link", { name: "Runs", exact: true })).toHaveAttribute("href", "/runs");
  await expect(nav(page).getByRole("link", { name: "Triggers", exact: true })).toHaveAttribute("href", "/triggers");
  await expect(page.locator(".topbar .tb-where")).toBeVisible();
  await expect(page.getByRole("button", { name: "Account menu" })).toBeVisible();
  for (const gone of ["Workflow menu", "Settings"]) {
    await expect(page.getByRole("button", { name: gone, exact: true })).toHaveCount(0);
  }
  for (const editorOnly of [".name-input", ".tb-cta", ".tb-test"]) {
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

test("the Workflows tab opens the workflows list", async ({ page }) => {
  await openBlank(page);
  await nav(page).getByRole("button", { name: "Workflows", exact: true }).click();
  await expect(page.locator(".ws-overlay")).toBeVisible();
});

test("the New workflow menu holds Blank workflow, Import, WorkflowTemplates and Library", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "New workflow" }).click();
  const items = menu(page).getByRole("menuitem");
  await expect(items).toHaveText(["Blank workflow", "Import", "WorkflowTemplates", "Library"]);
  await menu(page).getByRole("menuitem", { name: "Import", exact: true }).click();
  await expect(page.locator(".modal.code")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "New workflow" }).click();
  await menu(page).getByRole("menuitem", { name: "Library", exact: true }).click();
  await expect(page.locator(".modal-gallery")).toBeVisible();
});

test("the avatar menu keeps what the gear held, and shows no account with auth off", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "Account menu" }).click();
  for (const item of ["Clusters", "Analysis", "Resources", "Git integration", "Help and tour", "Documentation"]) {
    await expect(menu(page).getByRole("menuitem", { name: item, exact: true })).toBeVisible();
  }
  await expect(menu(page).getByRole("menuitemradio")).toHaveCount(3);
  await expect(menu(page).getByRole("menuitem", { name: "Sign out" })).toHaveCount(0);
  await expect(menu(page).getByRole("menuitem", { name: "Audit log" })).toHaveCount(0);
  await menu(page).getByRole("menuitem", { name: "Help and tour", exact: true }).click();
  await expect(page.locator(".modal.onboarding")).toBeVisible();
});

test("the editor's Workflow actions menu holds workflow settings, runs and publish", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(menu(page).getByRole("menuitem")).toHaveText([
    "Workflow settings",
    "Runs for this workflow",
    "Publish as WorkflowTemplate",
  ]);
});

test("keyboard: Tab walks the tabs in order and each menu opens, moves and closes from the keys", async ({ page }) => {
  await openBlank(page);
  await page.locator(".brand").first().focus().catch(() => {});
  await nav(page).getByRole("button", { name: "Workflows", exact: true }).focus();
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
