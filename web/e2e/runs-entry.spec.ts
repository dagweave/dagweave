import { test, expect, type Page } from "@playwright/test";

// Can you get at one workflow's runs from the editor? The topbar Runs button
// opens the global view, so the scoped view has to be reachable another way:
// these cases are about reaching the scoped view, not about what it draws once
// open.
//
// It lives in the workflow menu, beside Runs, because the bar does not fit a
// signed-in window at 1072px.

const NAME = "e2e scoped runs";

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function scopedRuns(page: Page) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  return page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Runs for this workflow" });
}

// A config-free Suspend node is the cheapest canvas the autosave will persist.
async function addAStep(page: Page) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page
    .locator(".node-picker-name")
    .filter({ hasText: /^Suspend$/ })
    .click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
}

test("the editor reaches its own workflow's runs without the workflows list", async ({
  page,
}) => {
  await openBlank(page);
  await page.locator(".name-input").fill(NAME);
  await addAStep(page);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  await (await scopedRuns(page)).click();

  // The per-workflow modal named for this canvas, not the global destination.
  const dialog = page.locator('.modal[role="dialog"][aria-label="Runs"]');
  await expect(dialog).toBeVisible();
  await expect(dialog.locator(".code-header h2")).toContainText(NAME);
  await expect(page.locator(".exec-fullscreen")).toHaveCount(0);
  // The editor is still underneath it, so nothing was navigated away from.
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // Runs still means every workflow.
  await dialog.getByRole("button", { name: "Close" }).click();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
});

test("an unsaved canvas offers the control and says why it is off", async ({ page }) => {
  await openBlank(page);
  const mine = await scopedRuns(page);
  await expect(mine).toBeVisible();
  await expect(mine).toBeDisabled();
  // The reason prints under the item, because Chromium eats a disabled button's own title.
  await expect(page.locator(".tb-dropdown-why")).toContainText("hasn't been saved yet");
});
