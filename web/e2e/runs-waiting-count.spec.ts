import { expect, test } from "@playwright/test";
import { ago, health, mock, run } from "./runs-list-mock";

// A run waiting for approval is not a running one. The API is mocked.

test("the Running texts say that waiting runs are counted apart", async ({ page }) => {
  await mock(page, { workflows: [health("wf-etl", { total: 6, running: 1, needsApproval: 2 })] });
  await page.goto("/runs");
  await expect(page.locator(".exec-filters").getByRole("button", { name: /^Running/ })).toHaveAttribute(
    "title",
    /Runs waiting for approval have their own tab\./,
  );
  await expect(page.locator(".exec-stats").getByRole("button", { name: /Running/ })).toHaveAttribute("title", /Needs approval/);
  await page.goto("/runs?group=workflow");
  await expect(page.locator(".wf-health-row .wf-num").first()).toHaveAttribute("title", /1 still in flight, 2 waiting for approval/);
});

test.describe("one workflow's runs", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("count what the server calls running, and send waiting ones to All", async ({ page }) => {
    await mock(page);
    const waiting = run("bbbb2222", { phase: "RUNNING", awaitingStep: "approve", finishedAt: undefined });
    await page.route("**/api/workflows/wf-etl/metrics*", (route) =>
      route.fulfill({
        json: {
          since: ago(30 * 86400), total: 6, succeeded: 3, failed: 0, errored: 0, running: 1, needsApproval: 2, queued: 0,
          successRate: 1, runtimeAvgSec: 1, runtimeP50Sec: 1, runtimeP95Sec: 1, runtimeSamples: 3,
          failedRuntimeP50Sec: 0, failedRuntimeSamples: 0, daily: [], sources: [],
        },
      }),
    );
    await page.route("**/api/workflows/wf-etl/runs?*", (route) =>
      route.fulfill({ json: new URL(route.request().url()).searchParams.get("phase") ? [] : [waiting] }),
    );
    // One frame for a run that already waits, and one for a run that does not.
    const frame = (id: string, over: object) =>
      `event: run\ndata: ${JSON.stringify({ id: id.padEnd(32, "0"), workflowId: "wf-etl", phase: "RUNNING", startedAt: ago(5), ...over })}\n\n`;
    let stream = false;
    await page.route("**/api/workflows/wf-etl/runs/events", async (route) => {
      await expect.poll(() => stream, { timeout: 15_000 }).toBe(true);
      await route.fulfill({
        contentType: "text/event-stream",
        body: frame("cccc3333", { awaitingStep: "approve" }) + frame("dddd4444", { awaitingStep: "" }),
      });
    });
    await page.addInitScript(() =>
      localStorage.setItem(
        "dagweave:draft:v1",
        JSON.stringify({ workflowId: "wf-etl", name: "nightly-etl", params: [], nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }], edges: [] }),
      ),
    );
    await page.goto("/");
    await page.getByRole("button", { name: "See this workflow's runs" }).click();
    const dialog = page.getByRole("dialog", { name: "Runs" });
    await expect(dialog.locator(".exec-row .phase-tag")).toHaveText(["Needs approval"]);
    const tab = dialog.getByRole("button", { name: /^Running/ });
    await expect(tab).toContainText("1");
    await tab.click();
    await expect(dialog).toContainText("Runs waiting for approval are under All");
    await expect(dialog.locator(".exec-row")).toHaveCount(0);
    stream = true;
    await expect(dialog.locator(".exec-row .exec-id")).toHaveText(["#dddd4444"]);
  });

  // The stream sends no first frame, so the page must not need to have seen the wait.
  for (const [where, listed] of [["in the list", true], ["older than the loaded page", false]] as const) {
    test(`count a run as running once its wait is approved, ${where}`, async ({ page }) => {
      await mock(page);
      let approved = false;
      await page.route("**/api/workflows/wf-etl/metrics*", (route) =>
        route.fulfill({
          json: {
            since: ago(30 * 86400), total: 6, succeeded: 3, failed: 0, errored: 0, running: approved ? 2 : 1, needsApproval: approved ? 1 : 2, queued: 0,
            successRate: 1, runtimeAvgSec: 1, runtimeP50Sec: 1, runtimeP95Sec: 1, runtimeSamples: 3,
            failedRuntimeP50Sec: 0, failedRuntimeSamples: 0, daily: [], sources: [],
          },
        }),
      );
      const waiting = run("bbbb2222", { phase: "RUNNING", awaitingStep: "approve", finishedAt: undefined });
      await page.route("**/api/workflows/wf-etl/runs?*", (route) => route.fulfill({ json: [listed ? waiting : run("aaaa1111")] }));
      await page.route("**/api/workflows/wf-etl/runs/events", async (route) => {
        await expect.poll(() => approved, { timeout: 15_000 }).toBe(true);
        await route.fulfill({
          contentType: "text/event-stream",
          body: `event: run\ndata: ${JSON.stringify({ id: waiting.id, workflowId: "wf-etl", phase: "RUNNING", awaitingStep: "", startedAt: ago(5) })}\n\n`,
        });
      });
      await page.addInitScript(() =>
        localStorage.setItem(
          "dagweave:draft:v1",
          JSON.stringify({ workflowId: "wf-etl", name: "nightly-etl", params: [], nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }], edges: [] }),
        ),
      );
      await page.goto("/");
      await page.getByRole("button", { name: "See this workflow's runs" }).click();
      const dialog = page.getByRole("dialog", { name: "Runs" });
      await expect(dialog.locator(".exec-row")).toHaveCount(1);
      const tab = dialog.locator(".exec-tab", { hasText: "Running" });
      await expect(tab).toContainText("1");
      approved = true;
      await expect(dialog.locator(".exec-row .phase-tag").first()).toHaveText("Running");
      await expect(tab).toContainText("2");
    });
  }

  test("count a run that failed here as running once it is retried, and as failed when it fails again", async ({ page }) => {
    await mock(page);
    let sent = 0;
    await page.route("**/api/workflows/wf-etl/metrics*", (route) =>
      route.fulfill({
        json: {
          since: ago(30 * 86400), total: 4, succeeded: 3, failed: sent === 2 ? 0 : 1, errored: 0, running: sent === 2 ? 1 : 0, needsApproval: 0, queued: 0,
          successRate: 1, runtimeAvgSec: 1, runtimeP50Sec: 1, runtimeP95Sec: 1, runtimeSamples: 3,
          failedRuntimeP50Sec: 0, failedRuntimeSamples: 0, daily: [], sources: [],
        },
      }),
    );
    const failed = run("bbbb2222", { phase: "FAILED" });
    await page.route("**/api/workflows/wf-etl/runs?*", (route) => route.fulfill({ json: [failed] }));
    // Each connection carries one frame, and the browser connects again for the next.
    let allowed = 1;
    await page.route("**/api/workflows/wf-etl/runs/events", async (route) => {
      await expect.poll(() => sent < allowed, { timeout: 30_000 }).toBe(true);
      sent++;
      const phase = sent === 2 ? "RUNNING" : "FAILED";
      await route.fulfill({
        contentType: "text/event-stream",
        body: `retry: 100\nevent: run\ndata: ${JSON.stringify({ id: failed.id, workflowId: "wf-etl", phase, awaitingStep: "", startedAt: ago(5) })}\n\n`,
      });
    });
    await page.addInitScript(() =>
      localStorage.setItem(
        "dagweave:draft:v1",
        JSON.stringify({ workflowId: "wf-etl", name: "nightly-etl", params: [], nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }], edges: [] }),
      ),
    );
    await page.goto("/");
    await page.getByRole("button", { name: "See this workflow's runs" }).click();
    const dialog = page.getByRole("dialog", { name: "Runs" });
    const running = dialog.locator(".exec-tab", { hasText: "Running" });
    const failures = dialog.locator(".exec-tab", { hasText: "Failed" });
    await expect.poll(() => sent).toBe(1);
    await expect(failures).toContainText("1");
    allowed = 2;
    await expect(dialog.locator(".exec-row .phase-tag")).toHaveText(["Running"]);
    await expect(running).toContainText("1");
    await expect(failures).not.toContainText("1");
    allowed = 3;
    await expect(dialog.locator(".exec-row .phase-tag")).toHaveText(["Failed"]);
    await expect(failures).toContainText("1");
    await expect(running).not.toContainText("1");
  });
});
