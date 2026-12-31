import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";
import { actorWords, startedBy } from "../src/runWords";

// The run page after the second user test: a badge that follows the run when the stream goes
// quiet, a log error that names no backend, the failure line, one Stop button, the hints on the
// re-run buttons, the words on the time gaps, who started a run, and the outputs list.
// The API is mocked; the server side has its own Go tests.

const RUN_ID = "run-d1";
const SEEDED = () => {
  localStorage.setItem("dagweave:onboarded:v1", "1");
  localStorage.removeItem("dagweave:draft:v1");
};

const NODES = [
  { id: "wf-d1-a", name: "extract", phase: "SUCCEEDED" },
  { id: "wf-d1-b", name: "load", phase: "FAILED" },
];

function runDoc(over: Record<string, unknown> = {}) {
  return { id: RUN_ID, workflowId: "wf1", workflowName: "etl", connectorId: "c1", phase: "FAILED", nodes: NODES, ...over };
}

async function openRun(page: Page, doc: Record<string, unknown> = {}, query = "") {
  await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: runDoc(doc) }));
  await page.addInitScript(SEEDED);
  await page.goto("/runs/" + RUN_ID + query);
  await expect(page.locator(".rp")).toBeVisible();
}

test.describe("badge follows the run", () => {
  async function stalled(page: Page) {
    let phase = "RUNNING";
    await page.clock.install();
    // The stream opens and says nothing, as it does on a phone that slept.
    await page.route("**/api/runs/" + RUN_ID + "/events**", () => new Promise(() => undefined));
    await page.route("**/api/runs/" + RUN_ID, (route) =>
      route.fulfill({ json: runDoc({ phase, nodes: [{ id: "wf-d1-a", name: "extract", phase }] }) }),
    );
    await page.addInitScript(SEEDED);
    await page.goto("/runs/" + RUN_ID);
    await expect(page.locator(".rp .phase-badge")).toHaveText("Running");
    return () => {
      phase = "SUCCEEDED";
    };
  }

  test("a silent stream still ends on Succeeded within 15 seconds", async ({ page }) => {
    const finish = await stalled(page);
    finish();
    await page.clock.runFor(16_000);
    await expect(page.locator(".rp .phase-badge")).toHaveText("Succeeded");
  });

  test("coming back to the page asks at once", async ({ page }) => {
    const finish = await stalled(page);
    finish();
    await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
    await expect(page.locator(".rp .phase-badge")).toHaveText("Succeeded");
  });

  test("a failed final fetch is tried once more", async ({ page }) => {
    let calls = 0;
    await page.route("**/api/runs/" + RUN_ID + "/events**", (route) =>
      route.fulfill({
        status: 200,
        headers: { "content-type": "text/event-stream" },
        body: 'event: run\ndata: {"phase":"SUCCEEDED"}\n\n',
      }),
    );
    await page.route("**/api/runs/" + RUN_ID, (route) => {
      calls++;
      if (calls === 2) return route.fulfill({ status: 500, json: { error: "boom" } });
      return route.fulfill({
        json: runDoc({ phase: calls === 1 ? "RUNNING" : "SUCCEEDED", artifacts: calls > 2 ? [{ name: "report", bucket: "b", key: "wf-d1/wf-d1-a/report" }] : [] }),
      });
    });
    await page.addInitScript(SEEDED);
    await page.goto("/runs/" + RUN_ID + "?tab=outputs");
    await expect(page.locator(".rp").getByText("extract / report")).toBeVisible({ timeout: 10_000 });
  });
});

test("a log that cannot load says so and names no backend", async ({ page }) => {
  await mockRunLogs(page, RUN_ID, () => "");
  const leak = { error: "loki query failed: max entries limit per query exceeded: 2147483647 > 5000" };
  await page.route("**/api/runs/" + RUN_ID + "/nodes/*/log**", (route) => route.fulfill({ status: 502, json: leak }));
  await openRun(page, {}, "?step=wf-d1-b");
  const panel = page.locator(".rp-pane");
  await expect(panel).toContainText("Could not load this log.");
  await expect(panel.getByRole("button", { name: "Retry" })).toBeVisible();
  await expect(panel).not.toContainText("Reason:");
  const text = (await page.locator("body").innerText()) ?? "";
  expect(text).not.toMatch(/loki/i);
  expect(text).not.toMatch(/max entries/i);
});

test("a failed step opens on its last error, and the button says so", async ({ page }) => {
  const log = ["10:00:01 ERROR retrying after a timeout", ...Array.from({ length: 300 }, (_, i) => "10:00:02 INFO line " + i), "10:05:00 ERROR the load failed"].join("\n");
  await mockRunLogs(page, RUN_ID, () => log);
  await openRun(page, {}, "?step=wf-d1-b");
  await expect(page.locator(".rp-status")).toContainText("the last error");
  await expect(page.locator(".rp-status")).toContainText("line 302 of 302");
  await expect(page.getByRole("button", { name: "Jump to the failure" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Jump to first error" })).toHaveCount(0);
});

test("stopping: one button, a checkbox for the exit handlers, and terminate only when ticked", async ({ page }) => {
  const calls: string[] = [];
  await page.route("**/api/runs/" + RUN_ID + "/stop", (route) => {
    calls.push("stop");
    return route.fulfill({ status: 204, body: "" });
  });
  await page.route("**/api/runs/" + RUN_ID + "/terminate", (route) => {
    calls.push("terminate");
    return route.fulfill({ status: 204, body: "" });
  });
  await openRun(page, { phase: "RUNNING", nodes: [{ id: "wf-d1-a", name: "extract", phase: "RUNNING" }] });
  const rp = page.locator(".rp");
  await expect(rp.getByRole("button", { name: "Terminate run" })).toHaveCount(0);
  await rp.getByRole("button", { name: "Stop run" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Stop this run?" });
  // Keyboard: the box is reached by Tab and Esc closes the dialog.
  await page.keyboard.press("Tab");
  const box = dialog.getByRole("checkbox", { name: "Skip exit handlers" });
  await expect(box).toBeVisible();
  await box.focus();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  expect(calls).toEqual([]);

  await rp.getByRole("button", { name: "Stop run" }).click();
  await expect(dialog).toContainText("Exit handlers still run");
  await dialog.getByRole("button", { name: "Stop run" }).click();
  await expect.poll(() => calls).toEqual(["stop"]);
});

test("a failed run explains Retry and Re-run, and the drawer warns and describes", async ({ page }) => {
  await page.route("**/api/workflows/wf1", (route) =>
    route.fulfill({ json: { name: "etl", nodes: [], edges: [], params: [{ name: "region", value: "eu", description: "Where the data lives" }] } }),
  );
  await openRun(page, { params: { region: "eu" } });
  const rp = page.locator(".rp");
  await expect(rp.locator(".run-retry-hint")).toContainText("Retry failed steps runs only the failed steps again, with the same inputs");
  await rp.getByRole("button", { name: "Re-run", exact: true }).click();
  const drawer = page.getByRole("dialog", { name: "Re-run" });
  await expect(drawer).toContainText("This run failed with these inputs.");
  await expect(drawer).toContainText("Where the data lives");
});

test("a run that succeeded shows no retry hint and no failure note", async ({ page }) => {
  await openRun(page, { phase: "SUCCEEDED", nodes: [{ id: "wf-d1-a", name: "extract", phase: "SUCCEEDED" }], params: { region: "eu" } });
  await expect(page.locator(".run-retry-hint")).toHaveCount(0);
  await page.locator(".rp").getByRole("button", { name: "Re-run", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Re-run" })).not.toContainText("This run failed");
});

test("the time before the first step reads as that, not as starting", async ({ page }) => {
  const t0 = Date.now() - 3 * 3600_000;
  const iso = (ms: number) => new Date(ms).toISOString();
  await openRun(page, {
    phase: "SUCCEEDED",
    createdAt: iso(t0),
    startedAt: iso(t0),
    finishedAt: iso(t0 + 2 * 3600_000 + 60_000),
    nodes: [{ id: "wf-d1-a", name: "extract", phase: "SUCCEEDED", startedAt: iso(t0 + 3600_000), finishedAt: iso(t0 + 2 * 3600_000) }],
  }, "?tab=overview");
  const legend = page.locator(".rtl-run-legend");
  await expect(legend).toContainText("before the first step");
  await expect(legend).not.toContainText(/\d starting/);
});

test.describe("who started a run", () => {
  test("an API token reads as one, without the old suffix", () => {
    const me = { status: "authed", email: "a@b.co" } as const;
    expect(actorWords("helm install (team token)")).toBe('API token "helm install"');
    expect(startedBy("manual", "helm install (team token)", me)).toBe('Started by API token "helm install"');
    expect(startedBy("manual", "chart install (team token)", me)).not.toContain("(team token)");
    expect(startedBy("manual", "x@y.co", me)).toBe("Started by x@y.co");
    expect(actorWords("CI bot")).toBe("CI bot");
  });

  test("the run header shows the token name and the schedule", async ({ page }) => {
    await openRun(page, { source: "manual", actorEmail: "helm install (team token)" }, "?tab=overview");
    const line = page.locator(".run-started-by");
    await expect(line).toContainText('Started by API token "helm install"');
    await expect(line).not.toContainText("(team token)");
    await openRun(
      page,
      { source: "manual", actorEmail: "dana@example.com", triggeredBy: { kind: "api-token", name: "ci" } },
      "?tab=overview",
    );
    await expect(line).toContainText('Started by dana@example.com with API token "ci"');
  });

  test("a scheduled run names its schedule", async ({ page }) => {
    await openRun(page, { source: "cron", triggerId: "trig-12345678", trigger: { id: "trig-12345678", type: "cron", cronSpec: "0 6 * * *", workflowId: "wf1", connectorId: "c1", namespace: "n", enabled: true } }, "?tab=overview");
    await expect(page.locator(".run-started-by")).toContainText("Started by schedule");
    await expect(page.locator(".run-started-by")).toContainText("(0 6 * * *)");
  });

  test("the line names a webhook, a schedule and a person once each", async ({ page }) => {
    const line = page.locator(".run-started-by");
    const id = "trig-12345678";
    const trigger = { id, type: "webhook", workflowId: "wf1", connectorId: "c1", namespace: "n", enabled: true };
    await openRun(page, { source: "webhook", triggerId: id, trigger }, "?tab=overview");
    await expect(line).toHaveText("Started by a webhook trigger trig-123");
    await openRun(page, { source: "cron", triggerId: id, trigger: { ...trigger, type: "cron", cronSpec: "0 6 * * *" } }, "?tab=overview");
    await expect(line).toHaveText("Started by schedule trig-123 (0 6 * * *)");
    await openRun(page, { source: "manual", actorEmail: "ann@example.com" }, "?tab=overview");
    await expect(line).toHaveText("Started by ann@example.com");
  });

  test("the line names an S3 trigger as S3, and an SNS one as SNS", async ({ page }) => {
    const line = page.locator(".run-started-by");
    const id = "trig-12345678";
    const trigger = { id, type: "s3", workflowId: "wf1", connectorId: "c1", namespace: "n", enabled: true };
    await openRun(page, { source: "s3", triggerId: id, trigger }, "?tab=overview");
    await expect(line).toHaveText("Started by an S3 event through an S3 trigger trig-123");
    await openRun(page, { source: "sns", triggerId: id, trigger: { ...trigger, type: "sns" } }, "?tab=overview");
    await expect(line).toHaveText("Started by an SNS message through an SNS trigger trig-123");
  });
});

test.describe("outputs", () => {
  test("each file names its step, and a file with no store says so", async ({ page }) => {
    await openRun(
      page,
      { phase: "SUCCEEDED", artifacts: [{ name: "main-logs", bucket: "b", key: "wf-d1/wf-d1-a/main.log" }, { name: "main-logs", bucket: "b", key: "wf-d1/wf-d1-b/main.log" }, { name: "main-logs" }] },
      "?tab=outputs",
    );
    const rows = page.locator("table.run-artifact-files tbody tr");
    await expect(rows.nth(0)).toContainText("extract / main-logs");
    await expect(rows.nth(1)).toContainText("load / main-logs");
    await expect(rows.nth(2)).toContainText("Not stored");
    for (let i = 0; i < 3; i++) {
      await expect(rows.nth(i).locator("td").first()).not.toHaveText("");
      await expect(rows.nth(i).locator("td.run-mono")).not.toHaveText("");
    }
  });

  test("no outputs says so", async ({ page }) => {
    await openRun(page, { phase: "SUCCEEDED", artifacts: [] }, "?tab=outputs");
    await expect(page.locator(".run-no-outputs")).toHaveText("This run produced no outputs.");
  });

  test.describe("on a phone", () => {
    test.use({ viewport: { width: 390, height: 844 } });
    test("files stack as cards that fit the screen", async ({ page }) => {
      await openRun(page, { phase: "SUCCEEDED", artifacts: [{ name: "report", bucket: "bucket", key: "wf-d1/wf-d1-a/report.html" }] }, "?tab=outputs");
      const row = page.locator("table.run-artifact-files tbody tr").first();
      await expect(row.locator("td.run-mono")).toBeVisible();
      const [name, where] = await Promise.all([row.locator("td").first().boundingBox(), row.locator("td.run-mono").boundingBox()]);
      expect(where!.y).toBeGreaterThan(name!.y);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    });

    test("after a step is chosen the log pane is tall and on screen", async ({ page }) => {
      await mockRunLogs(page, RUN_ID, () => Array.from({ length: 100 }, (_, i) => "INFO line " + i).join("\n"));
      await openRun(page);
      await page.locator(".rp-step", { hasText: "extract" }).click();
      const pane = page.locator(".rp-pane");
      await pane.scrollIntoViewIfNeeded();
      const box = (await pane.boundingBox())!;
      expect(box.height).toBeGreaterThanOrEqual(240);
      await expect(pane).toBeInViewport();
    });
  });
});
