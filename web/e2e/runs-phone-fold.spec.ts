import { expect, test, type Page } from "@playwright/test";
import { health, mock, run } from "./runs-list-mock";

// How much of the Runs list a phone shows before scrolling, measured by boxes. The API is mocked.

const PHONE = { width: 390, height: 844 };

const runs = [
  run("aaaa1111"),
  run("bbbb2222", { phase: "FAILED", rootCauseNode: "load", rootCauseMessage: "exit code 1" }),
  run("cccc3333"),
];

async function viewOnly(page: Page) {
  const can = { create: false, write: false, run: false, delete: false, manage: false };
  await page.route("**/api/teams", (route) =>
    route.fulfill({ json: { activeTeamId: "t1", teams: [{ id: "t1", name: "Finance", role: "viewer", can }] } }),
  );
}

test.use({ viewport: PHONE });

for (const note of [false, true]) {
  test(`two whole runs show without scrolling, view only note ${note ? "shown" : "absent"}`, async ({ page }) => {
    await mock(page, { runs, workflows: [health("wf-etl", { total: 1234, succeeded: 1200, failed: 34, running: 3, needsApproval: 2 })] });
    if (note) await viewOnly(page);
    await page.goto("/runs");
    await expect(page.locator(".exec-row")).toHaveCount(3);
    await expect(page.locator("#runs-view-only")).toHaveCount(note ? 1 : 0);
    const box = async (l: ReturnType<Page["locator"]>) => (await l.boundingBox())!;
    const [first, second] = [await box(page.locator(".exec-row").nth(0)), await box(page.locator(".exec-row").nth(1))];
    expect(first.y).toBeLessThan(560);
    expect(second.y + second.height).toBeLessThanOrEqual(PHONE.height);
    // Four tiles in one row, and the fifth hidden.
    const tiles = page.locator(".exec-stats > :visible");
    await expect(tiles).toHaveCount(4);
    const tops = await tiles.evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().y)));
    expect(new Set(tops).size).toBe(1);
    // The title and the period buttons share a row.
    const [title, period] = [await box(page.locator(".exec-eyebrow").first()), await box(page.getByRole("group", { name: "Period" }))];
    expect(title.y).toBeLessThan(period.y + period.height);
    expect(period.y).toBeLessThan(title.y + title.height);
    await expect(page.locator(".exec-eyebrow").first()).toHaveText(/All workflows/i, { useInnerText: true });
    expect((await page.locator(".exec-eyebrow").first().innerText()).toLowerCase()).not.toContain("last 30d");
    const link = page.locator(".exec-health").getByTestId("runs-analysis-link");
    expect((await box(link)).height).toBeGreaterThanOrEqual(44);
    for (const b of await page.locator(".exec-health button:visible, .exec-health a:visible").all()) {
      expect((await box(b)).height).toBeGreaterThanOrEqual(44);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(PHONE.width);
  });
}

test("the Analysis link stays when the card fails to load", async ({ page }) => {
  await mock(page);
  await page.route("**/api/metrics/workflows*", (route) => route.fulfill({ status: 500, json: { error: "boom" } }));
  await page.goto("/runs");
  await expect(page.locator(".exec-health").getByTestId("runs-analysis-link")).toBeVisible();
});

test("the Analysis link keeps focus when the counts land", async ({ page }) => {
  await mock(page, { runs, workflows: [health("wf-etl", { total: 3, succeeded: 2, failed: 1 })] });
  let land = () => {};
  const held = new Promise<void>((resolve) => (land = resolve));
  await page.route("**/api/metrics/workflows*", async (route) => {
    await held;
    await route.fallback();
  });
  await page.goto("/runs");
  const link = page.getByTestId("runs-analysis-link");
  await link.focus();
  await expect(page.locator(".exec-rate")).toHaveCount(0);
  land();
  await expect(page.locator(".exec-rate")).toBeVisible();
  await expect(link).toBeFocused();
});
