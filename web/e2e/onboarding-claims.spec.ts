import { test, expect } from "@playwright/test";

// The tour is the first thing a new user reads, and it names controls by
// their exact labels: "Add a trigger", "Add a step", "Get YAML" beside Run.
// Renaming any of them makes the tour wrong with no failure anywhere else.
//
// This asserts the four steps render and that every control they name is really
// there. It does not assert the prose, which is free to be rewritten.
test("the tour only names controls that exist", async ({ page }) => {
  // No dagweave:onboarded:v1, because the tour is the thing under test.
  await page.goto("/");

  // .onboarding, since most modals here declare no dialog role.
  const tour = page.locator(".modal.onboarding");
  await expect(tour).toBeVisible();

  // Steps 1 to 3 advance with Next; the last offers Start from scratch instead, so a
  // broken step cannot hide behind Skip.
  for (const title of ["Welcome to Dagweave", "Add a step", "Connect steps"]) {
    await expect(tour).toContainText(title);
    await tour.getByRole("button", { name: "Next" }).click();
  }
  await expect(tour).toContainText("Get the YAML");
  await tour.getByRole("button", { name: "Start from scratch" }).click();
  await expect(tour).toBeHidden();

  // "Click Add a step to put your first step on the canvas."
  await expect(page.getByRole("button", { name: "Add a trigger" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Add a step" })).toBeVisible();

  // "Click the arrow next to Run, then Get YAML." Both halves: the arrow is
  // labelled More actions, and Get YAML is inside it and not on the bar.
  // The dropdown buttons have role="menuitem", so getByRole("button") never
  // matches them, which makes the first half of the claim checkable:
  // Get YAML is not on the bar as a button either.
  await expect(page.getByRole("button", { name: "Get YAML" })).toHaveCount(0);
  await expect(page.getByRole("menuitem", { name: "Get YAML" })).toHaveCount(0);
  // The backdrop has to be gone before the caret is clickable, so wait for it
  // instead of racing the dismissal.
  await expect(page.locator(".onboarding-backdrop")).toHaveCount(0);
  await page.getByRole("button", { name: "More actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Get YAML" })).toBeVisible();
});
