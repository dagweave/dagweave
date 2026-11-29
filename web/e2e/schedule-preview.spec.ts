import { test, expect } from "@playwright/test";

// The schedule field previews the next runs, so a cron typo shows before a run fails to happen.
test("the schedule field previews the next runs and names a bad spec", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();

  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page
    .locator(".node-picker-name")
    .filter({ hasText: /^On a schedule$/ })
    .click();
  await page.locator(".wf-trigger-node").click();

  const spec = page.locator(".trigger-cron-input");
  await spec.fill("0 9 * * 1-5");
  const preview = page.getByTestId("schedule-preview");
  await expect(preview).toContainText("Next runs (UTC)");
  await expect(preview).toContainText("09:00");

  await spec.fill("0 9 * *");
  await expect(preview).toHaveText("Not a valid schedule");
});
