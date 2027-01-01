import { expect, test, type Page } from "@playwright/test";
import { mock } from "./runs-list-mock";

// The Runs list narrowed to one calendar day. The API is mocked.

test.use({ timezoneId: "Europe/London" });

const day = (page: Page) => page.getByLabel("Day", { exact: true });

test("a day in the URL cuts both lists at its two midnights, and hides the period numbers", async ({ page }) => {
  const asked = await mock(page);
  // The clocks go back on this day, so it is 25 hours long.
  await page.goto("/runs?day=2026-10-25");
  await expect(page.locator(".exec-row")).toHaveCount(1);
  for (const path of ["/api/runs", "/api/runs/adopted"]) {
    const q = asked.filter((u) => u.pathname === path).at(-1)!.searchParams;
    expect([q.get("since"), q.get("until")]).toEqual(["2026-10-24T23:00:00.000Z", "2026-10-26T00:00:00.000Z"]);
  }
  await expect(page.getByRole("status").filter({ hasText: "Show every day" })).toContainText(/25 Oct 2026|Oct 25, 2026/);
  await expect(page.locator(".exec-health")).toHaveCount(0);
  await expect(page.getByTestId("runs-analysis-link")).toBeVisible();
  await expect(page.locator(".exec-filters .exec-tab-count")).toHaveCount(0);
  await expect(page.getByLabel("1 active")).toBeVisible();
  await expect(day(page)).toHaveValue("2026-10-25");
  await expect(page.locator(".exec-list-hint")).not.toContainText("last 30d");

  await page.getByRole("button", { name: "Show every day" }).click();
  await expect(page).toHaveURL(/\/runs$/);
  await expect(page.locator(".exec-health")).toBeVisible();
  await expect.poll(() => asked.filter((u) => u.pathname === "/api/runs").at(-1)!.searchParams.get("until")).toBeNull();
});

test("a day with no runs says no runs match, and Clear filters drops the day", async ({ page }) => {
  await mock(page, { runs: [] });
  await page.goto("/runs?day=2026-12-22");
  await expect(page.getByRole("heading", { name: "No runs match" })).toBeVisible();
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(page).toHaveURL(/\/runs$/);
});

test("a day that is not real, or not yet here, is ignored", async ({ page }) => {
  const asked = await mock(page);
  for (const bad of ["2026-02-30", "2999-01-01", "0002-12-22", "yesterday"]) {
    await page.goto("/runs?day=" + bad);
    await expect(page.locator(".exec-row")).toHaveCount(1);
    await expect(page.locator(".exec-health")).toBeVisible();
    await expect(page.getByRole("button", { name: "Show every day" })).toHaveCount(0);
  }
  expect(asked.every((u) => !u.searchParams.has("until"))).toBe(true);
});

test("the Day field writes the URL, and By workflow clears it", async ({ page }) => {
  await mock(page);
  await page.goto("/runs");
  await page.getByRole("button", { name: /^Filters/ }).click();
  await expect(page.locator(".exec-drawer label").first()).toContainText("Day");
  await day(page).fill("2026-12-22");
  await expect(page).toHaveURL(/day=2026-12-22/);
  await page.getByRole("button", { name: "By workflow" }).click();
  await expect(page).toHaveURL(/group=workflow/);
  await expect(page).not.toHaveURL(/day=/);
});
