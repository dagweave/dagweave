import { test, expect, type Page } from "@playwright/test";

const base = { workflowId: "w", workflowName: "nightly-etl", connectorId: "prod", namespace: "argo", enabled: true };
const s3 = (id: string, suffix: string) => ({
  ...base,
  id,
  type: "s3",
  config: {
    topicArn: "arn:aws:sns:eu-west-2:123456789012:analytics-landing-objects",
    bucket: "n2-recheck-analytics-landing",
    prefix: "exports/daily/warehouse/orders/region=eu-west-2/",
    suffix,
  },
});
const ROWS = [
  s3("s3-csv-000", ".csv"),
  s3("s3-par-000", ".parquet"),
  {
    ...base,
    id: "gh-000000",
    type: "github",
    gitRepo: "an-organisation-with-a-long-name/analytics-pipelines-monorepo",
    gitBranch: "release/2027-01-quarterly-close",
  },
];
const CRON = {
  ...base,
  id: "cr-000000",
  type: "cron",
  cronSpec: "30 7 * * *",
  nextFireAt: "2027-01-02T07:30:00.000Z",
};

async function open(page: Page, rows: Record<string, unknown>[], url = "/triggers") {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: rows }) : route.fallback(),
  );
  await page.goto(url);
  await expect(page.locator(".trigger-row")).toHaveCount(rows.length);
}

for (const size of [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
]) {
  test(`a long trigger spec shows whole at ${size.width}px`, async ({ page }) => {
    await page.setViewportSize(size);
    await open(page, ROWS);
    const cells = page.locator(".trigger-row .trigger-detail");
    await expect(cells.nth(1)).toContainText("suffix .parquet");
    const cut = await cells.evaluateAll((els) =>
      els
        .filter((e) => e.scrollWidth > e.clientWidth || e.scrollHeight > e.clientHeight)
        .map((e) => `${e.textContent}: ${e.scrollWidth}x${e.scrollHeight} in ${e.clientWidth}x${e.clientHeight}`),
    );
    expect(cut).toEqual([]);
    // A taller row must not run into the one under it.
    const boxes = await page.locator(".trigger-row").evaluateAll((els) =>
      els.map((e) => {
        const row = e.getBoundingClientRect();
        const cell = e.querySelector(".trigger-detail")!.getBoundingClientRect();
        return cell.top >= row.top && cell.bottom <= row.bottom;
      }),
    );
    expect(boxes).toEqual([true, true, true]);
  });
}

for (const [timezoneId, shown] of [
  ["America/New_York", /02:30.*(EST|GMT-5)/],
  ["Asia/Kolkata", /(01:00|13:00).*(IST|GMT\+5:30)/],
  ["UTC", /07:30.*UTC/],
] as const) {
  test.describe(timezoneId, () => {
    test.use({ timezoneId });
    test("Next run names its zone", async ({ page }) => {
      await open(page, [CRON]);
      const next = page.locator(".trigger-row .trigger-next");
      await expect(next).toHaveText(shown);
      await expect(next.locator("[title]")).toHaveAttribute("title", /07:30.*UTC/);
      expect(await next.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
    });
  });
}

test("a disabled schedule trigger's form lists no next runs", async ({ page }) => {
  await open(page, [{ ...CRON, enabled: false, nextFireAt: undefined }], "/triggers?trigger=cr-000000");
  const preview = page.getByTestId("schedule-preview");
  await expect(preview).toHaveText("Disabled: no runs until you enable it.");
  await page.getByLabel("Cron spec").fill("0 9 * *");
  await expect(preview).toHaveText("Not a valid schedule");
});

test("a suspended workflow schedule lists no next runs", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page.locator(".node-picker-name").filter({ hasText: /^On a schedule$/ }).click();
  await page.locator(".wf-trigger-node").click();
  await page.locator(".trigger-cron-input").fill("0 9 * * 1-5");
  await expect(page.getByTestId("schedule-preview")).toContainText("Next runs (UTC)");

  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page.getByRole("menuitem", { name: "Workflow settings" }).click();
  await page.getByLabel("Schedule state").selectOption("true");
  await page.locator(".wf-trigger-node").click();
  await expect(page.getByTestId("schedule-preview")).toHaveText("Suspended: no runs until you make it active.");
});
