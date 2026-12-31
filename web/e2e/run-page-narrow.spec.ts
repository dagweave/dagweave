import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// The run page below 800px is one column that scrolls: the log pane keeps a readable height, the
// failed-step strip names the step in full, and there is no desktop-only note. The API is mocked.

const RUN_ID = "run-page-narrow";
const STEP = "unit-tests-1";
const LOG = Array.from({ length: 160 }, (_, i) =>
  i === 59 ? "10:00:59 ERROR row 60 failed validation" : "10:00:" + String(i % 60).padStart(2, "0") + " INFO processed batch " + i,
).join("\n");

async function open(page: Page, workflowName = "ci-pipeline") {
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName,
        connectorId: "c1",
        phase: "FAILED",
        nodes: [
          { id: "pod-1", name: "package", phase: "SUCCEEDED" },
          { id: "pod-2", name: STEP, phase: "FAILED" },
          { id: "pod-3", name: "build", phase: "PENDING" },
        ],
      },
    }),
  );
  await page.route("**/api/runs/" + RUN_ID + "/rerun", (route) => route.fulfill({ json: { runId: "next-run" } }));
  await mockRunLogs(page, RUN_ID, () => LOG);
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-pane")).toBeVisible();
}

test.describe("390px", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("the page scrolls as one, the log pane is tall and nothing is cut at the right edge", async ({ page }) => {
    await open(page);
    await expect(page.locator(".rp-desktop-note")).toHaveCount(0);
    const pane = page.locator(".rp-pane");
    await expect(pane.locator(".rp-line").first()).toBeAttached();
    expect((await pane.boundingBox())!.height).toBeGreaterThanOrEqual(500);
    expect(await pane.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1);
    await page.locator(".rp").evaluate((el) => {
      el.scrollTop = el.scrollHeight;
    });
    await expect(page.locator(".rp-head")).not.toBeInViewport();
    await expect(pane.locator(".rp-line").last()).toBeInViewport();
    for (const el of [page.getByLabel("Container"), page.getByRole("button", { name: "Copy step log" })]) {
      const box = (await el.boundingBox())!;
      expect(box.x + box.width).toBeLessThanOrEqual(390);
    }
  });

  test("the failed-step strip shows the whole step name with its buttons on screen", async ({ page }) => {
    await open(page);
    const text = page.locator("#rp-strip-text");
    await expect(text).toContainText(STEP);
    expect(await text.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    for (const name of ["Jump to the failure", "Compare with last success"]) {
      const b = page.getByRole("button", { name }).or(page.getByRole("link", { name }));
      await expect(b.first()).toBeInViewport();
      expect((await b.first().boundingBox())!.height).toBeGreaterThanOrEqual(44);
    }
  });

  test("the log toolbar puts search on its own row above the toggles", async ({ page }) => {
    await open(page);
    const [errors, search] = await Promise.all([
      page.getByRole("button", { name: "Errors only" }).boundingBox(),
      page.getByRole("searchbox", { name: "Search the log" }).boundingBox(),
    ]);
    expect(errors!.y).toBeGreaterThan(search!.y);
    await expect(page.getByRole("button", { name: "Keyboard shortcuts" })).toBeHidden();
  });

  test("Jump to the failure brings the error line into view", async ({ page }) => {
    await open(page);
    await page.getByRole("button", { name: "Jump to the failure" }).click();
    await expect(page.locator(".rp-line", { hasText: "row 60 failed validation" })).toBeInViewport();
  });

  test("the Started a new run toast fits the screen", async ({ page }) => {
    await open(page);
    await page.getByRole("button", { name: "Re-run", exact: true }).click();
    await page.getByRole("dialog", { name: "Re-run" }).getByRole("button", { name: /^Re-run/ }).last().click();
    const toast = page.getByRole("status").filter({ hasText: "Started a new run" });
    await expect(toast).toBeVisible();
    const box = (await toast.boundingBox())!;
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
    await expect(toast.getByRole("button", { name: "Dismiss" })).toBeInViewport();
  });
});

test.describe("a phone on its side", () => {
  test.use({ viewport: { width: 844, height: 390 } });

  test("the page scrolls as one, the log can be read and the breadcrumb does not run into itself", async ({ page }) => {
    const long = "release-with-approval-for-the-web-shop-in-every-region";
    await open(page, long);
    const pane = page.locator(".rp-pane");
    await expect(pane.locator(".rp-line").first()).toBeAttached();
    expect((await pane.boundingBox())!.height).toBeGreaterThanOrEqual(230);
    await page.getByRole("button", { name: "Jump to the failure" }).click();
    await expect(page.locator(".rp-line", { hasText: "row 60 failed validation" })).toBeInViewport();
    const crumb = page.getByRole("navigation", { name: "Breadcrumb" });
    const name = crumb.getByText(long);
    // The name's box can end before the id while its text runs on under it, so the box also has to cut the text.
    await expect(name).toHaveCSS("overflow-x", "hidden");
    const [box, id] = await Promise.all([name.boundingBox(), crumb.locator("[aria-current]").boundingBox()]);
    expect(box!.x + box!.width).toBeLessThanOrEqual(id!.x);
  });
});

test.describe("1366px", () => {
  test.use({ viewport: { width: 1366, height: 768 } });

  test("the desktop layout is kept: steps beside the log, the pane fills its column", async ({ page }) => {
    await open(page);
    await expect(page.locator(".rp-desktop-note")).toHaveCount(0);
    const [steps, pane] = await Promise.all([page.locator(".rp-steps").boundingBox(), page.locator(".rp-pane").boundingBox()]);
    expect(pane!.x).toBeGreaterThanOrEqual(steps!.x + steps!.width);
    expect(pane!.height).toBeGreaterThanOrEqual(300);
    await expect(page.locator(".rp-pane")).toBeInViewport();
  });
});

test.describe("steps and their logs", () => {
  const at = (s: number) => new Date(Date.UTC(2026, 0, 5, 10, 0, s)).toISOString();

  async function openRun(page: Page, run: object) {
    await page.route("**/api/runs/" + RUN_ID, (route) =>
      route.fulfill({ json: { id: RUN_ID, workflowId: "wf1", workflowName: "etl", connectorId: "c1", ...run } }),
    );
    await mockRunLogs(page, RUN_ID, (node) => "from " + node);
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/runs/" + RUN_ID);
  }

  const nodes = [
    { id: "p-report", name: "report", phase: "SUCCEEDED", startedAt: at(30), finishedAt: at(31) },
    { id: "p-sum", name: "sum-rows", type: "Retry", phase: "SUCCEEDED", hasPod: false, startedAt: at(10), finishedAt: at(25) },
    { id: "p-sum1", name: "sum-rows(1)", phase: "SUCCEEDED", startedAt: at(20), finishedAt: at(25) },
    { id: "p-extract", name: "extract", phase: "SUCCEEDED", startedAt: at(0), finishedAt: at(8) },
    { id: "p-sum0", name: "sum-rows(0)", phase: "FAILED", startedAt: at(10), finishedAt: at(15) },
    { id: "p-count", name: "count-rows", type: "Skipped", phase: "", message: "when 'false' evaluated false", startedAt: at(9), finishedAt: at(9) },
  ];

  test("All steps joins the logs in the order the steps started", async ({ page }) => {
    await openRun(page, { phase: "SUCCEEDED", nodes });
    await page.getByRole("button", { name: "All steps" }).click();
    await expect(page.locator(".rp-line .rp-text")).toContainText([
      "from p-extract",
      "from p-sum",
      "from p-sum0",
      "from p-sum1",
      "from p-report",
    ]);
  });

  test("All steps numbers each line as its own step does and says which earlier lines are not loaded", async ({ page }) => {
    await openRun(page, { phase: "SUCCEEDED", nodes });
    const long = Array.from({ length: 205 }, (_, i) => "batch " + (i + 1)).join("\n");
    await mockRunLogs(page, RUN_ID, (node) => (node === "p-extract" ? long : "from " + node));
    await page.getByRole("button", { name: "All steps" }).click();
    const rows = page.locator(".rp-line");
    await expect(rows.first()).toContainText("batch 6");
    await expect(rows.first().locator(".rp-ln")).toHaveText("6");
    await expect(rows.filter({ hasText: "from p-sum0" }).locator(".rp-ln")).toHaveText("1");
    await expect(page.locator(".rp-earlier")).toHaveCount(1);
    await expect(page.locator(".rp-earlier")).toContainText("extract");
    // A link to a line opens that step's own log at the same number.
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
    await rows.first().locator(".rp-ln").click();
    const link = new URL(await page.evaluate(() => navigator.clipboard.readText()));
    expect([link.searchParams.get("step"), link.hash]).toEqual(["p-extract", "#L6"]);
  });

  test("a skipped step and a retried step say why they have no log of their own", async ({ page }) => {
    await openRun(page, { phase: "SUCCEEDED", nodes });
    const skipped = page.locator(".rp-step", { hasText: "count-rows" });
    await expect(skipped).toContainText("Skipped");
    await skipped.click();
    await expect(page.getByText("This step was skipped, so it has no log. Reason: when 'false' evaluated false")).toBeVisible();
    await page.locator(".rp-step", { hasText: /^sum-rowsSucceeded/ }).click();
    await expect(page.getByText("This step ran 2 times. Each attempt has its own log.")).toBeVisible();
    await page.getByRole("button", { name: "Attempt 1 (Failed)" }).click();
    await expect(page.locator(".rp-line .rp-text")).toContainText(["from p-sum0"]);
  });

  test("a retried run says it was retried and what each button runs", async ({ page }) => {
    await openRun(page, {
      phase: "FAILED",
      message: "a later report replaced an earlier FAILED verdict on this run",
      nodes: [{ id: "p-report", name: "report", phase: "FAILED" }],
    });
    await expect(page.getByText("the workflow as it was when this run started")).toBeVisible();
    await expect(page.getByText("from step one with the workflow as it is saved now")).toBeVisible();
    await expect(page.getByText(/a later report replaced/)).toHaveCount(0);
    await page.getByRole("link", { name: "Overview" }).click();
    await expect(page.getByText("This run failed at first and was retried.")).toBeVisible();
  });

  test("each output names the step that made it", async ({ page }) => {
    const output = (step: string) => ({ name: "main-logs", bucket: "b", key: `etl-abc12/etl-abc12-main-${step}/main.log` });
    await openRun(page, {
      phase: "SUCCEEDED",
      nodes: [
        { id: "etl-abc12", name: "etl-abc12", type: "DAG", phase: "SUCCEEDED", hasPod: false },
        { id: "etl-abc12-111", name: "extract", type: "Pod", phase: "SUCCEEDED" },
        { id: "etl-abc12-222", name: "report", type: "Pod", phase: "SUCCEEDED" },
      ],
      artifacts: [output("111"), output("222")],
    });
    await page.getByRole("link", { name: /Outputs/ }).click();
    await expect(page.getByText("extract / main-logs")).toBeVisible();
    await expect(page.getByText("report / main-logs")).toBeVisible();
  });

  test("a running step is not told its cluster sends no logs", async ({ page }) => {
    await openRun(page, { phase: "RUNNING", nodes: [{ id: "p-new", name: "new-step", phase: "RUNNING", startedAt: at(0) }] });
    await page.route("**/api/runs/" + RUN_ID + "/nodes/p-new/log*", (route) =>
      route.fulfill({ json: { kind: "collecting", nodeId: "p-new", notHosted: true, message: "none" } }),
    );
    await page.reload();
    await page.locator(".rp-step", { hasText: "new-step" }).click();
    await expect(page.getByText("Logs are on the way.").first()).toBeVisible();
    await expect(page.getByText(/doesn't send step logs/)).toHaveCount(0);
  });
});

test.describe("a jump on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("is not repeated by the next step opened", async ({ page }) => {
    await open(page);
    const pane = page.locator(".rp-pane");
    const top = async () => (await pane.boundingBox())!.y;
    const before = await top();
    await page.getByRole("button", { name: "Jump to the failure" }).click();
    await expect.poll(top).toBeLessThan(before - 50);
    await page.locator(".rp").evaluate((el) => {
      for (let e: Element | null = el; e; e = e.parentElement) e.scrollTop = 0;
      el.querySelectorAll("*").forEach((e) => (e.scrollTop = 0));
    });
    const back = await top();
    await page.locator(".rp-step", { hasText: "package" }).dispatchEvent("click");
    await expect(page.locator(".rp-line").first()).toBeVisible();
    await page.waitForTimeout(1000);
    expect(Math.abs((await top()) - back)).toBeLessThan(50);
  });
});
