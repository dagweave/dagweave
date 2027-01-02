import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// Rejecting takes an optional reason, and the run page shows it whole.

const ID = "run-reason";
const at = new Date(Date.now() - 60_000).toISOString();
const base = { id: ID, workflowId: "wf1", workflowName: "release", connectorId: "c1", createdAt: at, startedAt: at };
const waiting = {
  ...base,
  phase: "RUNNING",
  awaitingStep: "approve-prod",
  nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "RUNNING" }],
};
const reason = "wrong month\n" + "the figures are for November and not December ".repeat(8) + "x".repeat(60) + " end-of-reason";

async function mock(page: Page, run: object, statuses: number[] = []) {
  const bodies: unknown[] = [];
  await page.route("**/api/runs/" + ID, (route) => route.fulfill({ json: run }));
  await page.route("**/api/runs/" + ID + "/terminate", (route) => {
    bodies.push(route.request().postDataJSON());
    const status = statuses.shift() ?? 204;
    return route.fulfill(status === 204 ? { status, body: "" } : { status, json: { error: "cluster unreachable" } });
  });
  await mockRunLogs(page, ID, () => "INFO a log line");
  return bodies;
}

const open = async (page: Page) => {
  await page.getByRole("button", { name: "Reject", exact: true }).click();
  return page.getByRole("alertdialog");
};

test("the reject dialog sends a trimmed reason and keeps it after a failed request", async ({ page }) => {
  const bodies = await mock(page, waiting, [502]);
  await page.goto("/runs/" + ID);
  let dialog = await open(page);
  await expect(dialog.getByRole("button", { name: "Not yet" })).toBeFocused();
  await expect(dialog).toHaveAccessibleDescription(/The reason is shown on the run to everyone who can see it\./);
  const field = dialog.getByLabel("Reason (optional)");
  await expect(field).toHaveAttribute("rows", "3");
  await expect(field).toHaveAttribute("maxlength", "500");
  await expect(field).toHaveAccessibleDescription("Up to 500 characters");
  await field.fill("  wrong month");
  await field.press("Enter");
  await field.pressSequentially("use November  ");
  expect(bodies).toHaveLength(0);
  await dialog.getByRole("button", { name: "Reject" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "cluster unreachable" })).toBeVisible();
  dialog = await open(page);
  await expect(dialog.getByLabel("Reason (optional)")).toHaveValue("  wrong month\nuse November  ");
  await dialog.getByRole("button", { name: "Reject" }).click();
  await expect(page.locator(".rp-strip-reason")).toHaveText("Reason: wrong month\nuse November", { useInnerText: true });
  expect(bodies[1]).toEqual({ steps: "approve-prod", reason: "wrong month\nuse November" });
});

test("a blank reason is left out and the rejection looks as before", async ({ page }) => {
  const bodies = await mock(page, waiting);
  await page.goto("/runs/" + ID);
  const dialog = await open(page);
  await dialog.getByLabel("Reason (optional)").fill("   ");
  await dialog.getByRole("button", { name: "Reject" }).click();
  await expect(page.locator(".rp-strip-text")).toContainText("at approve-prod.");
  expect(bodies).toEqual([{ steps: "approve-prod" }]);
  await expect(page.locator(".rp-strip-reason")).toHaveCount(0);
});

for (const size of [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
]) {
  test(`a long reason is shown whole in the strip and the Overview at ${size.width}x${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    await mock(page, {
      ...base,
      phase: "FAILED",
      finishedAt: at,
      rejection: { by: "dana@example.com", at, steps: "approve-prod", reason },
      nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "FAILED" }],
    });
    await page.goto("/runs/" + ID + "?tab=overview");
    for (const sel of [".rp-strip-reason", ".run-rejected-reason"]) {
      const line = page.locator(sel);
      await expect(line).toHaveText("Reason: " + reason, { useInnerText: true });
      const clipped = await line.evaluate((e) => e.scrollWidth > e.clientWidth + 1 || e.scrollHeight > e.clientHeight + 1);
      expect(clipped, sel).toBe(false);
    }
    // The strip grows around the line and does not cut it.
    expect(await page.locator(".rp-strip").evaluate((e) => e.scrollHeight <= e.clientHeight + 1)).toBe(true);
    // Not scrollIntoViewIfNeeded: it leaves a line cut by a fraction of a pixel where it is.
    await page.locator(".rp-strip-reason").evaluate((e) => e.scrollIntoView({ block: "center" }));
    await expect(page.locator(".rp-strip-reason")).toBeInViewport({ ratio: 1 });
  });
}
