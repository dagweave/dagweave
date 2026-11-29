// A schedule's "if the last run is still going" choice: what the form offers, what it posts, and how a row reads.
import { test, expect, type Page } from "@playwright/test";

const TRIGGERS = [
  {
    id: "t1",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "conn-a",
    namespace: "argo",
    type: "cron",
    enabled: true,
    cronSpec: "*/5 * * * *",
    concurrencyPolicy: "Forbid",
    lastFiredAt: "2026-08-01T02:00:00.000Z",
    lastError: "Skipped this run because the last one from this trigger is still going.",
  },
  {
    id: "t2",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "conn-a",
    namespace: "argo",
    type: "cron",
    enabled: true,
    cronSpec: "0 2 * * *",
    concurrencyPolicy: "Allow",
  },
  {
    id: "t3",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "conn-a",
    namespace: "argo",
    type: "cron",
    enabled: true,
    cronSpec: "0 3 * * *",
    concurrencyPolicy: "Replace",
  },
];

async function openTriggers(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [{ id: "conn-a", name: "prod", status: "online" }] })
      : route.fallback(),
  );
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: TRIGGERS }) : route.fallback(),
  );
  await page.route(/\/api\/workflows$/, (route) =>
    route.request().method() === "POST" ? route.fulfill({ json: { id: "w" } }) : route.fallback(),
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await page.locator(".node-picker-item").first().click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await page.waitForTimeout(1800);
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Triggers", exact: true }).click();
  const modal = page.locator(".modal");
  await expect(modal.getByRole("heading", { name: "Triggers" })).toBeVisible();
  return modal;
}

test("a schedule asks what to do when the last run is still going, and posts the answer", async ({ page }) => {
  let posted: Record<string, unknown> | null = null;
  await page.route("**/api/triggers", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    posted = route.request().postDataJSON();
    return route.fulfill({ json: { id: "t9" } });
  });
  const modal = await openTriggers(page);
  await modal.getByRole("button", { name: "New trigger" }).click();

  const choice = modal.getByLabel("If the last run is still going");
  await expect(choice).toHaveCount(0);
  await modal.getByLabel("Type").selectOption("cron");
  await expect(choice.locator("option")).toHaveText(["Run anyway", "Skip this one", "Stop it and start again"]);
  await expect(choice).toHaveValue("Allow");

  await choice.selectOption({ label: "Skip this one" });
  await modal.getByRole("button", { name: "Create trigger" }).click();
  await expect.poll(() => posted?.concurrencyPolicy).toBe("Forbid");
  expect(posted?.type).toBe("cron");
});

test("a webhook posts no policy", async ({ page }) => {
  let posted: Record<string, unknown> | null = null;
  await page.route("**/api/triggers", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    posted = route.request().postDataJSON();
    return route.fulfill({ json: { id: "t9", webhookUrl: "https://hooks.example/t9", secret: "s" } });
  });
  const modal = await openTriggers(page);
  await modal.getByRole("button", { name: "New trigger" }).click();
  await modal.getByLabel("Type").selectOption("webhook");
  await expect(modal.getByLabel("If the last run is still going")).toHaveCount(0);
  await modal.getByRole("button", { name: "Create trigger" }).click();
  await expect.poll(() => posted?.type).toBe("webhook");
  expect(posted).not.toHaveProperty("concurrencyPolicy");
});

test("a row says when its schedule skips or replaces, and says nothing for run anyway", async ({ page }) => {
  const modal = await openTriggers(page);
  await expect(modal.locator(".trigger-row")).toHaveCount(3);

  const policies = modal.locator(".trigger-policy");
  await expect(policies).toHaveText([
    "If the last run is still going, skip this one.",
    "If the last run is still going, stop it and start again.",
  ]);
  await expect(modal.locator(".trigger-row", { hasText: "0 2 * * *" }).locator(".trigger-policy")).toHaveCount(0);
  await expect(modal.locator(".trigger-error")).toContainText("still going");
  await expect(policies.first()).not.toContainText("—");
});
