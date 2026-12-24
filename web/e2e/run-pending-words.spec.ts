import { test, expect, type Page } from "@playwright/test";

// A run past dagweave's queue with nothing reported back yet is the third wait.
// QueueWaitLine speaks for a hold in dagweave's own queue and NodeWaitLine for an
// Argo lock on a step; this run has neither a queueWait to describe nor a node to
// hang a line on, so the panel would hold an id, a trigger and nothing else.
//
// The assertion is about the words and the duration, not the cause.
// Nothing on this screen knows the cause, and the line must never imply it does.

const RUN_ID = "pending-run";

function pendingRun(extra: Record<string, unknown> = {}) {
  return {
    id: RUN_ID,
    workflowId: "wf1",
    connectorId: "c1",
    triggerId: "t1",
    phase: "PENDING",
    // Eleven minutes ago, the real observed wait.
    createdAt: new Date(Date.now() - 11 * 60 * 1000).toISOString(),
    nodes: [],
    artifacts: [],
    logs: [],
    ...extra,
  };
}

async function openRun(page: Page, run: Record<string, unknown>) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) => route.fulfill({ json: run }));
  await page.route(`**/api/runs/${RUN_ID}/diff`, (route) =>
    route.fulfill({ json: { compared: [], changes: [], unknown: [] } }),
  );
  await page.route(`**/api/runs/${RUN_ID}/events`, (route) => route.abort());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
}

test("a pending run with nothing reported says so, and says how long", async ({ page }) => {
  await openRun(page, pendingRun());
  const line = page.locator(".run-node-wait", { hasText: "No step has been reported yet" });
  await expect(line).toBeVisible();
  // The duration is required. A line that only says "waiting" is the empty
  // panel with extra steps.
  await expect(line).toContainText(/\d+m/);
});

test("it stays quiet when dagweave's own queue is already explaining the wait", async ({ page }) => {
  await openRun(
    page,
    pendingRun({
      queueWait: {
        queuedAt: new Date(Date.now() - 60 * 1000).toISOString(),
        position: 2,
        reason: "team-ceiling",
      },
    }),
  );
  // Two lines for one wait is worse than none: the reader has to work out
  // whether they are the same wait counted twice.
  await expect(page.locator(".run-node-wait", { hasText: "No step has been reported yet" })).toHaveCount(0);
});
