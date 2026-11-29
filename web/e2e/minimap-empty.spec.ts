import { test, expect, type Page } from "@playwright/test";

// The first screen a new account sees is an empty canvas with "Start your workflow"
// and two buttons. Beside it, react-flow's MiniMap would render a blank white panel
// mapping nothing, which reads as something that failed to load and not as
// something with nothing to show yet.
//
// Both halves are pinned. Hiding it unconditionally would be the easy bug to
// write here, and past CULL_ABOVE_NODES the minimap is the only map of the graph
// there is.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

test("an empty canvas shows no map of nothing", async ({ page }) => {
  await openBlank(page);
  await expect(page.locator(".react-flow__minimap")).toHaveCount(0);
});

test("the map comes back as soon as there is something to map", async ({ page }) => {
  await openBlank(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-item").first().click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);

  await expect(page.locator(".react-flow__minimap")).toHaveCount(1);
});
