import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// A rejected run reads as a rejection and names who decided; a waiting one says who can approve.

const ID = "run-rejected";
const at = new Date(Date.now() - 60_000).toISOString();
const base = { id: ID, workflowId: "wf1", workflowName: "release", connectorId: "c1", createdAt: at, startedAt: at };
const rejected = {
  ...base,
  phase: "FAILED",
  finishedAt: at,
  message: "Stopped with strategy 'Terminate'",
  rootCauseNode: "approve-prod",
  rootCauseMessage: "Stopped with strategy 'Terminate'",
  rejection: { kind: "rejected", by: "priya@example.com", at, steps: "approve-prod" },
  nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "FAILED" }],
};

async function mock(page: Page, run: object) {
  await page.route("**/api/runs/" + ID, (route) => route.fulfill({ json: run }));
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => route.fulfill({ json: [run] }),
  );
  await mockRunLogs(page, ID, () => "INFO a log line");
}

test("a rejected run names who rejected it and is not shown as failed", async ({ page }) => {
  await mock(page, rejected);
  await page.goto("/runs/" + ID + "?tab=overview");
  const head = page.getByTestId("run-page");
  await expect(head.locator(".rp-head .phase-badge")).toHaveText("Rejected");
  await expect(head.locator(".rp-strip-text")).toContainText("Rejected by priya@example.com at approve-prod.");
  await expect(head.locator(".run-rejected")).toContainText("priya@example.com");
  await expect(head).not.toContainText("strategy 'Terminate'");
  await page.goto("/runs");
  const row = page.locator(".runs-row").first();
  await expect(row).toContainText("Rejected by priya@example.com at approve-prod");
  await expect(row).not.toContainText("Failed");
});

test("a waiting run tells a viewer who can approve it", async ({ page }) => {
  await mock(page, {
    ...base,
    phase: "RUNNING",
    canRun: false,
    awaitingStep: "approve-prod",
    nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "RUNNING" }],
  });
  await page.goto("/runs/" + ID);
  const strip = page.locator(".rp-strip");
  await expect(strip).toContainText("an editor, admin or owner of this team can approve or reject it");
  await expect(strip).not.toContainText("run this again");
});

test("a run can be linked to, and a deleted trigger shows no id", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await mock(page, { ...base, phase: "SUCCEEDED", finishedAt: at, source: "webhook", triggerId: "0123456789abcdef", triggerDeleted: true, nodes: [] });
  await page.goto("/runs/" + ID + "?tab=overview");
  await expect(page.locator(".run-started-by")).toHaveText("Started by a webhook · its trigger has been deleted", { timeout: 5000 });
  await page.getByRole("button", { name: "Copy link" }).click({ timeout: 5000 });
  await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain("/runs/" + ID);
});

test("a rejected run offers no jump to a failure", async ({ page }) => {
  await mock(page, rejected);
  await page.goto("/runs/" + ID);
  await expect(page.locator(".rp-strip-text")).toContainText("Rejected by");
  await expect(page.getByRole("button", { name: /Jump to|Compare with last success/ })).toHaveCount(0);
});

test("a rejected run offers no Retry, only Re-run", async ({ page }) => {
  // With a dependent step, as a retry would have needed one to be worth offering.
  const nodes = [...rejected.nodes, { id: "pod-3", name: "deploy", type: "Pod", phase: "OMITTED" }];
  const retry = page.getByRole("button", { name: /retry/i });
  const head = page.getByTestId("run-page");
  const row = head.locator(".rtl-row", { hasText: "approve-prod" });
  // The same run without the rejection does offer it, so the absence below means something.
  await mock(page, { ...rejected, rejection: undefined, nodes });
  await page.goto("/runs/" + ID);
  await expect(head.getByRole("button", { name: "Retry failed steps" })).toBeVisible();
  await expect(head.getByRole("button", { name: /^Retry from / })).toBeVisible();
  await page.goto("/runs/" + ID + "?tab=overview");
  await expect(head.locator(".run-retry-hint")).toBeVisible();
  await expect(row).toHaveAttribute("aria-expanded", "true");
  await expect(head.getByRole("button", { name: "Retry step" })).toBeVisible();
  await page.goto("/runs");
  await expect(page.locator(".runs-row").getByRole("button", { name: /retry/i })).toBeVisible();

  await page.unrouteAll();
  await mock(page, { ...rejected, nodes });
  await page.goto("/runs/" + ID);
  await expect(head.locator(".rp-head .phase-badge")).toHaveText("Rejected");
  await expect(head.getByRole("button", { name: "Re-run" })).toHaveClass(/rp-primary/);
  await expect(retry).toHaveCount(0);
  await expect(head.locator(".rp-strip-text")).not.toContainText("Retry");
  await page.goto("/runs/" + ID + "?tab=overview");
  await expect(head.locator(".run-rejected")).toBeVisible();
  await expect(head.locator(".run-retry-hint")).toHaveCount(0);
  await expect(row).toHaveAttribute("aria-expanded", "true");
  await expect(retry).toHaveCount(0);
  await page.goto("/runs");
  await expect(page.locator(".runs-row").first()).toContainText("Rejected by");
  await expect(retry).toHaveCount(0);

  // The strip does not say why Retry is off either: nothing offers it.
  await page.unrouteAll();
  await mock(page, { ...rejected, nodes, controlsUnavailable: "This connector is too old to retry or resume runs." });
  await page.goto("/runs/" + ID);
  await expect(page.locator(".rp-strip-text")).toHaveText("Rejected by priya@example.com at approve-prod.");
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("a workflow's run list shows a rejected run without a failure", async ({ page }) => {
    await mock(page, rejected);
    await page.route(/\/api\/workflows\/wf1\/runs(\?.*)?$/, (route) => route.fulfill({ json: [rejected] }));
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.setItem("dagweave:draft:v1", JSON.stringify({ workflowId: "wf1", name: "release", params: [], nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] }));
    });
    await page.goto("/");
    await page.getByRole("button", { name: "See this workflow's runs" }).click();
    const row = page.locator(".exec-row").first();
    await expect(row).toHaveClass(/exec-row-SUPERSEDED/);
    await expect(row).not.toContainText("strategy 'Terminate'");
    await expect(row).toContainText("Rejected by priya@example.com at approve-prod");
  });

  test("the Runs list does not show the starter as the rejecter", async ({ page }) => {
    await mock(page, { ...rejected, actorEmail: "demo@example.com" });
    await page.goto("/runs");
    const row = page.locator(".runs-row").first();
    await expect(row).toContainText("Rejected by priya@example.com at approve-prod");
    const label = await row.locator(".runs-col-by").evaluate((e) => getComputedStyle(e, "::before").content);
    expect(label).toBe('"Started: "');
  });
});
