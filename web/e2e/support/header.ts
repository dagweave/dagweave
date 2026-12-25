import type { Page } from "@playwright/test";

// Where each entry of the retired Workflow menu and settings gear lives now. A spec names the item it
// wants and these open the right menu: the New workflow menu, the editor's Workflow actions menu,
// the Account menu, or the tab itself.
const NEW_MENU = new Set(["New", "Import", "WorkflowTemplates", "Library"]);
// Where each retired menu entry lives on the Settings page: the pane's name in its left list.
const SETTINGS_PANES: Record<string, string> = {
  Clusters: "Clusters",
  Resources: "Live objects",
  "Git integration": "Git",
  "Team settings": "People",
  Security: "Security",
  "API tokens": "API tokens",
  "Audit log": "Audit log",
  "Admin stats": "Admin stats",
  Setup: "Setup",
};
const ACTIONS_MENU = new Set(["Workflow settings", "Runs for this workflow", "Publish as WorkflowTemplate"]);

export async function openHeaderItem(page: Page, label: string, opts?: { timeout?: number }): Promise<void> {
  if (label === "Workflows") {
    await page.getByRole("link", { name: "Workflows", exact: true }).click(opts);
    return;
  }
  if (label === "Triggers") {
    await page.getByRole("link", { name: "Triggers", exact: true }).click(opts);
    return;
  }
  const pane = SETTINGS_PANES[label];
  if (pane) {
    await page.getByRole("button", { name: "Account menu" }).click(opts);
    await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Settings", exact: true }).click(opts);
    // The pane Settings opens on is already current, and its own content may sit over the list.
    const link = page.getByRole("navigation", { name: "Settings" }).getByRole("link", { name: pane, exact: true });
    if ((await link.getAttribute("aria-current")) === "page") await link.dispatchEvent("click");
    else await link.click(opts);
    return;
  }
  const [button, item] = NEW_MENU.has(label)
    ? ["New workflow", label === "New" ? "Blank workflow" : label]
    : ACTIONS_MENU.has(label)
      ? ["Workflow actions", label]
      : ["Account menu", label === "How Dagweave works" ? "Help and tour" : label];
  // The Workflows page has its own New workflow button, so that one is the header's only.
  const scope = button === "New workflow" ? page.locator(".topbar") : page;
  await scope.getByRole("button", { name: button }).click(opts);
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: item, exact: true }).click(opts);
}
