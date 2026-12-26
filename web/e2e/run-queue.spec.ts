import { test, expect, type Page } from "@playwright/test";

// E2E for a run dagweave is holding rather than running. What is under test is
// that waiting is visible and undoable: a queued run reads as queued in the list
// instead of hiding inside "running", and the run view offers to drop it.
//
// Health and the run list are stubbed, so nothing here needs a cluster.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();
const AT = new Date(Date.now() - 60 * 1000).toISOString();

const QUEUED_RUN = {
  id: "run-waiting",
  workflowId: "wf",
  workflowName: "nightly-load",
  connectorId: "c1",
  phase: "QUEUED",
  source: "manual",
  createdAt: AT,
};

const RUNNING_RUN = {
  id: "run-going",
  workflowId: "wf",
  workflowName: "nightly-load",
  connectorId: "c1",
  phase: "RUNNING",
  source: "manual",
  createdAt: AT,
  startedAt: AT,
};

// Only the dispatched run is counted: the server leaves a queued one out of the
// aggregates because it has not run, and reports it beside them so the list under
// the row cannot be longer than the row's own total with nothing to say why.
const HEALTH_ROW = {
  workflowId: "wf",
  workflowName: "nightly-load",
  total: 1,
  succeeded: 0,
  failed: 0,
  errored: 0,
  running: 1,
  queued: 1,
  successRate: 0,
  runtimeP50Sec: 0,
  runtimeP95Sec: 0,
  runtimeSamples: 0,
  recentTerminal: 0,
  recentFailed: 0,
  priorTerminal: 0,
  priorFailed: 0,
  lastRunAt: AT,
};

async function openWorkflowRuns(page: Page, runs: unknown[]) {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({
        json: {
          since: SINCE,
          days: 30,
          bucketSeconds: 86400,
          workflows: [
            {
              ...HEALTH_ROW,
              buckets: Array.from({ length: 30 }, () => ({ total: 0, failed: 0, running: 0 })),
            },
          ],
        },
      }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf/runs",
    (route) => route.fulfill({ json: runs }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  // The screen opens on the flat run list; the drill-down lives in the other view.
  await page.getByRole("button", { name: "By workflow" }).click();
  await page.locator(".wf-health-row").first().click();
  await expect(page.locator(".wf-runs")).toBeVisible();
}

test("a waiting run is listed as queued, not folded into running", async ({ page }) => {
  await openWorkflowRuns(page, [QUEUED_RUN, RUNNING_RUN]);

  const rows = page.locator(".wf-runs .exec-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.first().locator(".phase-tag")).toHaveText("Queued");
  await expect(rows.first().locator(".phase-tag-QUEUED")).toHaveCount(1);
  await expect(rows.nth(1).locator(".phase-tag")).toHaveText("Running");
});

test("the run view offers to cancel a queued run and cancels it", async ({ page }) => {
  await page.route("**/api/runs/run-waiting", (route) => route.fulfill({ json: QUEUED_RUN }));
  const cancelled: string[] = [];
  await page.route("**/api/runs/run-waiting/cancel", (route) => {
    cancelled.push(route.request().method());
    return route.fulfill({ status: 204, body: "" });
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto("/runs/run-waiting?tab=overview");
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("heading", { name: /^Run / })).toBeAttached();
  await expect(dialog.locator(".phase-badge")).toHaveText("Queued");

  await dialog.locator(".run-cancel-btn").click();
  // Backing out of the question sends nothing.
  const confirm = page.getByRole("alertdialog", { name: "Cancel this queued run?" });
  await confirm.getByRole("button", { name: "Keep it queued" }).click();
  expect(cancelled).toEqual([]);
  await dialog.locator(".run-cancel-btn").click();
  await confirm.getByRole("button", { name: "Cancel run" }).click();
  await expect.poll(() => cancelled).toEqual(["POST"]);
  // The run is gone, so the view that was showing it goes too.
  await expect(dialog).toHaveCount(0);
});

test("a dispatched run offers no cancel, because stopping it means reaching its cluster", async ({
  page,
}) => {
  await page.route("**/api/runs/run-going", (route) => route.fulfill({ json: RUNNING_RUN }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto("/runs/run-going?tab=overview");
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("heading", { name: /^Run / })).toBeAttached();
  await expect(dialog.locator(".phase-badge")).toHaveText("Running");
  await expect(dialog.locator(".run-cancel-btn")).toHaveCount(0);
});

test("a running run can be stopped, after saying what stopping does", async ({ page }) => {
  await page.route("**/api/runs/run-going", (route) => route.fulfill({ json: RUNNING_RUN }));
  const stopped: string[] = [];
  await page.route("**/api/runs/run-going/stop", (route) => {
    stopped.push(route.request().method());
    return route.fulfill({ status: 204, body: "" });
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto("/runs/run-going?tab=overview");
  const dialog = page.locator(".rp");
  await dialog.getByRole("button", { name: "Stop run" }).click();
  const confirm = page.getByRole("alertdialog", { name: "Stop this run?" });
  await expect(confirm).toContainText("marked Failed");
  await confirm.getByRole("button", { name: "Stop run" }).click();
  await expect.poll(() => stopped).toEqual(["POST"]);
  await expect(dialog.locator(".run-stop-sent")).toBeVisible();
});

const SEEDED = () => {
  localStorage.setItem("dagweave:onboarded:v1", "1");
  localStorage.removeItem("dagweave:draft:v1");
};

const TOO_OLD = "This connector is too old to retry or resume runs. Update the connector to turn them on.";

test("a running run is stopped with its exit handlers, or terminated when they are skipped", async ({ page }) => {
  await page.route("**/api/runs/run-going", (route) => route.fulfill({ json: RUNNING_RUN }));
  const terminated: string[] = [];
  await page.route("**/api/runs/run-going/terminate", (route) => {
    terminated.push(route.request().method());
    return route.fulfill({ status: 204, body: "" });
  });
  await page.addInitScript(SEEDED);

  await page.goto("/runs/run-going?tab=overview");
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("button", { name: "Terminate run" })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Stop run" }).click();
  const confirm = page.getByRole("alertdialog", { name: "Stop this run?" });
  await confirm.getByLabel("Skip exit handlers").check();
  await expect(confirm).toContainText("Exit handlers do not run");
  await confirm.getByRole("button", { name: "Keep running" }).click();
  expect(terminated).toEqual([]);
  await dialog.getByRole("button", { name: "Stop run" }).click();
  await confirm.getByLabel("Skip exit handlers").check();
  await confirm.getByRole("button", { name: "Stop run" }).click();
  await expect.poll(() => terminated).toEqual(["POST"]);
});

test("a run suspended here offers Resume, off with the reason when the connector is too old", async ({
  page,
}) => {
  await page.route("**/api/runs/run-going", (route) =>
    route.fulfill({ json: { ...RUNNING_RUN, controlsUnavailable: TOO_OLD } }),
  );
  const calls: string[] = [];
  await page.route("**/api/runs/run-going/suspend", (route) => {
    calls.push("suspend");
    return route.fulfill({ status: 204, body: "" });
  });
  await page.addInitScript(SEEDED);

  await page.goto("/runs/run-going?tab=overview");
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("button", { name: "Resume run" })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Suspend run" }).click();
  await expect.poll(() => calls).toEqual(["suspend"]);
  const resume = dialog.getByRole("button", { name: "Resume run" });
  await expect(resume).toBeDisabled();
  await expect(resume).toHaveAttribute("title", /too old/);
});

test("a failed run can be retried on the same run", async ({ page }) => {
  await page.route("**/api/runs/run-bad", (route) =>
    route.fulfill({ json: { ...RUNNING_RUN, id: "run-bad", phase: "FAILED", finishedAt: AT, nodes: [{ id: "n1", name: "load", phase: "FAILED" }] } }),
  );
  const retried: string[] = [];
  await page.route("**/api/runs/run-bad/retry", (route) => {
    retried.push(route.request().method());
    return route.fulfill({ status: 204, body: "" });
  });
  await page.addInitScript(SEEDED);

  await page.goto("/runs/run-bad?tab=overview");
  await page.locator(".rp").getByRole("button", { name: /^Retry (failed step|\d+ failed steps)/ }).click();
  await expect.poll(() => retried).toEqual(["POST"]);
});

test("Retry is off, with the reason, when the connector is too old", async ({ page }) => {
  await page.route("**/api/runs/run-bad", (route) =>
    route.fulfill({
      json: { ...RUNNING_RUN, id: "run-bad", phase: "FAILED", finishedAt: AT, controlsUnavailable: TOO_OLD },
    }),
  );
  await page.addInitScript(SEEDED);
  await page.goto("/runs/run-bad?tab=overview");
  const retry = page.locator(".rp").getByRole("button", { name: /^Retry (failed step|\d+ failed steps)/ });
  await expect(retry).toBeDisabled();
  await expect(retry).toHaveAttribute("title", /too old/);
});

// "Two of your team's runs are ahead of it" must name runs the user can see.
test("the runs ahead of a queued run open as the queue", async ({ page }) => {
  await page.route("**/api/runs/run-waiting", (route) =>
    route.fulfill({
      json: { ...QUEUED_RUN, queueWait: { position: 3, reason: "team-ceiling", queuedAt: AT } },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-waiting?tab=overview");
  const dialog = page.locator(".rp");
  await dialog.getByRole("button", { name: "2 of your team's runs" }).click();
  await expect(page).toHaveURL(/\/runs\?phase=queued$/);
  await expect(
    page.getByRole("group", { name: "Filter runs" }).getByRole("button", { name: /^Queued/ }),
  ).toHaveAttribute("aria-pressed", "true");
});
