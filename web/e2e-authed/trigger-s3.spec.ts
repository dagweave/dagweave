import { test, expect, type Page } from "@playwright/test";
import { asNewOwner } from "./authed";

// What an sns or s3 trigger's row says it listens to and last heard, and editing its source.

const TOPIC = "arn:aws:sns:us-east-1:123456789012:uploads";
const S3 = {
  id: "feedface0123456789abcdef01234567",
  workflowId: "wf1",
  connectorId: "c1",
  namespace: "argo",
  type: "s3",
  enabled: true,
  config: { bucket: "lake", prefix: "incoming/", suffix: ".csv", topicArn: TOPIC },
};

async function openTriggers(page: Page, trigger: object) {
  await page.route(
    (url) => url.pathname === "/api/triggers",
    (route) => route.fulfill({ json: [trigger] }),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/triggers");
  const row = page.locator(".trigger-row");
  await expect(row).toBeVisible({ timeout: 30_000 });
  return row;
}

test.beforeEach(async ({ context, page }) => {
  await asNewOwner(context, page, `trigs3-${Date.now()}`);
});

test("an s3 row shows its filters, its topic and that nothing is recorded", async ({ page }) => {
  const row = await openTriggers(page, S3);
  await expect(row).toContainText("s3://lake, prefix incoming/, suffix .csv");
  await expect(row).toContainText(`Topic ${TOPIC}`);
  await expect(row).toContainText("Last event: none recorded");
});

test("a refused event is said whole on a phone, without sideways scroll", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const detail = `Key incoming/${"x".repeat(80)}.txt does not end with .csv`;
  const row = await openTriggers(page, {
    ...S3,
    lastEventAt: new Date().toISOString(),
    lastEventOutcome: "refused",
    lastEventDetail: detail,
  });
  const line = row.locator(".trigger-event.refused");
  await expect(line).toContainText(`refused. ${detail}`);
  expect(await line.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("editing an s3 trigger sends its source, and a refusal sits under its field", async ({ page }) => {
  let body: Record<string, unknown> = {};
  await page.route(`**/api/triggers/${S3.id}`, (route) => {
    body = route.request().postDataJSON();
    return route.fulfill({
      status: 400,
      json: { error: "s3Bucket must be the bucket name only, such as my-data-bucket" },
    });
  });
  const row = await openTriggers(page, S3);
  await row.getByRole("button", { name: /^Edit trigger/ }).click();
  await page.getByLabel("Bucket").fill("s3://lake");
  await page.getByLabel("Key suffix (optional)").fill("");
  await page.getByRole("button", { name: "Save" }).click();

  await expect(page.getByRole("alert").filter({ hasText: "Bucket must be the bucket name only" })).toBeVisible();
  await expect(page.getByLabel("Bucket")).toHaveValue("s3://lake");
  await expect(page.getByLabel("Bucket")).toHaveAttribute("aria-describedby", "trigger-bucket-error");
  expect(body).toMatchObject({ s3Bucket: "s3://lake", s3Prefix: "incoming/", s3Suffix: "", snsTopicArn: TOPIC });
});
