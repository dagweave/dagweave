import { test, expect, type Page } from "@playwright/test";

// Opening Triggers before the first autosave must not fire
// GET /api/workflows//triggers, which the router reads as /api/workflows/triggers
// and answers 404. A .catch(() => null) would swallow it, so nothing would look
// broken and the app would ask for something it knew could not exist.
//
// Worse, the form would be offered, and creating from it would post
// workflowId "", which the server refuses with "workflowId is required"
// after somebody has filled it in. api/triggers.go is where that lands.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function openTriggers(page: Page) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Triggers", exact: true }).click();
  await expect(page.locator(".modal.wide")).toBeVisible();
}

test("an unsaved workflow asks the server for nothing", async ({ page }) => {
  await openBlank(page);
  const doomed: string[] = [];
  page.on("response", (r) => {
    if (r.url().includes("/api/workflows") && r.url().includes("triggers") && r.status() >= 400) {
      doomed.push(`${r.status()} ${r.url()}`);
    }
  });

  await openTriggers(page);
  await page.waitForTimeout(1200);
  expect(doomed, "the app asked for triggers on a workflow that has no id").toEqual([]);
});

test("and says why, instead of refusing after the form is filled in", async ({ page }) => {
  await openBlank(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page.locator(".node-picker-item").first().click();
  await openTriggers(page);
  await page.locator(".modal.wide").getByRole("button", { name: "New trigger" }).click();
  await expect(page.locator(".modal.wide")).toContainText("hasn't been saved yet");
});

// The list is the team's, so a phone with no canvas and a team with no saved
// workflow at all are told the one thing that helps, not "add a step".
test("with nothing saved anywhere, the form says a trigger needs a saved workflow", async ({ page }) => {
  await page.route(/\/api\/workflows$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
  );
  await openBlank(page);
  await openTriggers(page);
  const modal = page.locator(".modal.wide");
  await modal.getByRole("button", { name: "New trigger" }).click();
  await expect(modal).toContainText("A trigger fires a saved workflow, and there isn't one yet.");
  await expect(modal.getByRole("button", { name: "Create trigger" })).toHaveCount(0);
});
