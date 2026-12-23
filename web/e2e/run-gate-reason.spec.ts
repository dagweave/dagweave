import { test, expect, type Page } from "@playwright/test";

// Both branches of the not-yet-saved reason, because inverting the condition
// would leave a suite that still passes. An empty canvas and a populated one
// want different sentences.
//
// App.tsx's autosave returns early when the root graph has no nodes, so on an
// empty canvas a save is not late, it is impossible: there is nothing to save
// and no button that would do it. Naming an action the reader cannot take is a
// defect.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

test("an empty canvas is told to add a step, not to save nothing", async ({ page }) => {
  await openBlank(page);
  const run = page.locator(".tb-cta-main");
  await expect(run).toBeDisabled();
  await run.focus();
  await expect(page.locator("#run-gate-reason")).toHaveText("Add a step to run this");
});

test("a canvas with a step in it goes back to naming the save", async ({ page }) => {
  await openBlank(page);
  // Hold the save open so the reason cannot race the autosave debounce: the
  // point is the sentence on an unsaved-but-populated canvas, deterministically.
  await page.route("**/api/workflows", async (route) => {
    if (route.request().method() === "POST") return route.abort();
    return route.fallback();
  });

  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);

  const run = page.locator(".tb-cta-main");
  await expect(run).toHaveAttribute("aria-disabled", "true");
  await run.focus();
  await expect(page.locator("#run-gate-reason")).toHaveText("Save your workflow first");
});
