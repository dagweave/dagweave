import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// What the build check of the run page found: a running log that never reloaded, a #L link that
// opened elsewhere, raw colour codes, a bare error for a run that would not load, a tab stop per
// line, a status line that kept an old sentence, and no sentence about the screen size.
// The log API is mocked; the server side has its own tests.

const RUN_ID = "run-page-fixes";
const LONG = Array.from({ length: 3000 }, (_, i) =>
  i === 59 ? "10:00:59 ERROR row 60 failed validation" : "10:00:" + String(i % 60).padStart(2, "0") + " INFO processed batch " + i,
).join("\n");

type State = { phase: string; progress?: string; plannedSteps?: { name: string }[]; nodes?: { id: string; name: string; phase: string; [more: string]: unknown }[] };

async function mock(page: Page, state: State, logFor: (node: string) => string = () => LONG) {
  const hits = { run: 0 };
  await page.route("**/api/runs/" + RUN_ID, (route) => {
    hits.run++;
    const failed = state.phase === "FAILED";
    const live = state.phase === "RUNNING";
    return route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "ci-pipeline",
        connectorId: "c1",
        phase: state.phase,
        progress: state.progress,
        plannedSteps: state.plannedSteps,
        nodes: state.nodes ?? [
          { id: "pod-1", name: "package", phase: "SUCCEEDED" },
          { id: "pod-2", name: "unit-tests", phase: live ? "RUNNING" : failed ? "FAILED" : "SUCCEEDED", startedAt: new Date(Date.now() - 60000).toISOString() },
          { id: "pod-3", name: "build", phase: "PENDING" },
        ],
      },
    });
  });
  const seen = await mockRunLogs(page, RUN_ID, logFor);
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  return { seen, hits };
}

const pane = (page: Page) => page.getByRole("region", { name: /Log of unit-tests/ });

test("a running step's log keeps reloading while the run is polled", async ({ page }) => {
  let calls = 0;
  const { seen, hits } = await mock(page, { phase: "RUNNING" }, () => {
    calls++;
    return Array.from({ length: 10 + calls }, (_, i) => "INFO line " + i).join("\n");
  });
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(pane(page).locator(".rp-line").first()).toBeVisible();
  const before = await pane(page).locator(".rp-line").count();
  // The run is fetched every 2 seconds and the log every 3: a poll must not restart the log's timer.
  await expect.poll(() => seen.length, { timeout: 15_000 }).toBeGreaterThanOrEqual(3);
  expect(hits.run).toBeGreaterThanOrEqual(3);
  await expect.poll(() => pane(page).locator(".rp-line").count()).toBeGreaterThan(before + 1);
});

// The window the log reloads is a fixed tail, so its row count stops growing: the line numbers and the total are what move.
const growing = () => {
  let calls = 0;
  return () => {
    calls++;
    return Array.from({ length: 800 + calls * 10 }, (_, i) => "INFO line " + i).join("\n");
  };
};

test("the pause banner counts the lines that arrived since the reader scrolled up", async ({ page }) => {
  await mock(page, { phase: "RUNNING" }, growing());
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(pane(page).locator(".rp-line").first()).toBeVisible();
  await page.getByLabel("Follow").check();
  await pane(page).evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event("scroll"));
  });
  const banner = page.locator(".rp-paused");
  await expect(banner).toContainText("Paused: you scrolled up. 0 new lines.");
  await expect(banner).toContainText(/Paused: you scrolled up\. (?!0 new)[\d,]+ new lines\./, { timeout: 15_000 });
});

test("the status line keeps the line count of a running step current, also after Jump to latest", async ({ page }) => {
  await mock(page, { phase: "RUNNING" }, growing());
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  const status = page.locator(".rp-status");
  await expect(status).toContainText(/^Opened at the end of the log, [\d,]+ lines\.$/);
  const read = async () => Number(((await status.innerText()).match(/([\d,]+) lines\.$/) ?? ["", "0"])[1].replace(/,/g, ""));
  const first = await read();
  await expect.poll(read, { timeout: 15_000 }).toBeGreaterThan(first);
  await page.getByLabel("Follow").check();
  await pane(page).evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event("scroll"));
  });
  await page.locator(".rp-paused").getByRole("button", { name: "Jump to latest" }).click();
  await expect(status).toContainText("Jumped to the latest line");
  const jumped = await read();
  await expect.poll(read, { timeout: 15_000 }).toBeGreaterThan(jumped);
});

test("a retried step has one name in the list, the log heading and the strip, and the retry counts steps", async ({ page }) => {
  await mock(
    page,
    {
      phase: "FAILED",
      nodes: [
        { id: "b0", name: "build(0)", phase: "FAILED" },
        { id: "b1", name: "build(1)", phase: "FAILED" },
        { id: "b2", name: "build(2)", phase: "SUCCEEDED" },
        { id: "t", name: "test", phase: "FAILED" },
        { id: "l", name: "lint", phase: "FAILED" },
      ],
    },
    () => "INFO x",
  );
  await page.goto("/runs/" + RUN_ID + "?step=b1");
  await expect(page.getByRole("region", { name: "Log of build, attempt 2 of 3" })).toBeVisible();
  await expect(page.locator(".rp-steps .rp-step-name").getByText("attempt 2", { exact: true })).toBeVisible();
  await expect(page.locator(".rp-strip-text")).toContainText("build, attempt 1 of 3 failed");
  await expect(page.getByRole("button", { name: "Retry 2 failed steps" })).toBeVisible();
  const retry = page.locator(".rp-retry").first();
  const visible = (await retry.innerText()).trim();
  await expect(page.getByRole("button", { name: visible, exact: true }).first()).toBeVisible();
  expect(visible).toBe("Retry from build, attempt 1 of 3");
});

test("a step that finishes while open says so in the status line", async ({ page }) => {
  const state: State = { phase: "RUNNING" };
  await mock(page, state, () => "INFO working\nINFO working more");
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(page.locator(".rp-status")).toContainText("Opened at the end");
  state.phase = "SUCCEEDED";
  await expect(page.locator(".rp-status")).toContainText("The step finished", { timeout: 15_000 });
});

test("a #L link opens on that line, in the loaded part or beyond it", async ({ page }) => {
  await mock(page, { phase: "FAILED" });
  await page.goto("/runs/" + RUN_ID + "?step=pod-2#L300");
  await expect(pane(page).locator('[data-n="300"]')).toBeInViewport();
  await expect(page.locator(".rp-status")).toContainText("Opened at line 300");
  await expect(page.locator(".rp-status")).not.toContainText("first error");
  await page.goto("about:blank");
  await page.goto("/runs/" + RUN_ID + "?step=pod-2#L2500");
  await expect(pane(page).locator('[data-n="2500"]')).toBeInViewport();
  await expect(page.locator(".rp-status")).toContainText("Opened at line 2,500");
});

test("colour codes are drawn as colour, not printed", async ({ page }) => {
  await mock(page, { phase: "FAILED" }, () => "\u001b[31mred text\u001b[0m and \u001b[1;32mbold green\u001b[0m\nINFO plain");
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  const line = pane(page).locator(".rp-line").first();
  await expect(line).toContainText("red text and bold green");
  expect(await line.innerText()).not.toContain("[31m");
  expect(await line.innerText()).not.toContain(String.fromCharCode(27));
  await expect(line.locator(".ansi-fg-31")).toHaveText("red text");
  await expect(line.locator(".ansi-fg-32.ansi-bold")).toHaveText("bold green");
  const red = await line.locator(".ansi-fg-31").evaluate((el) => getComputedStyle(el).color);
  const plain = await pane(page).locator(".rp-line").nth(1).locator(".rp-text").evaluate((el) => getComputedStyle(el).color);
  expect(red).not.toBe(plain);
});

test("a run that will not load says so, with Retry and the reason", async ({ page }) => {
  let fail = true;
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    fail
      ? route.fulfill({ status: 500, json: { error: "boom" } })
      : route.fulfill({ json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [] } }),
  );
  await page.route("**/api/runs/" + RUN_ID + "/events", (route) => route.abort());
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/runs/" + RUN_ID);
  const box = page.getByRole("alert").filter({ hasText: "Could not load this run" });
  await expect(box).toBeVisible();
  await expect(box.getByRole("button", { name: "Retry" })).toBeVisible();
  await expect(box).toContainText("Reason:");
  await expect(box).toContainText("boom");
  fail = false;
  await box.getByRole("button", { name: "Retry" }).click();
  await expect(page.locator(".phase-badge")).toBeVisible();
  await expect(box).toHaveCount(0);
});

test("a run still loading shows a skeleton marked busy", async ({ page }) => {
  let release: () => void = () => undefined;
  const gate = new Promise<void>((r) => (release = r));
  await page.route("**/api/runs/" + RUN_ID, async (route) => {
    await gate;
    await route.fulfill({ json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [] } });
  });
  await page.route("**/api/runs/" + RUN_ID + "/events", (route) => route.abort());
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator('[aria-busy="true"]')).toBeVisible();
  await expect(page.locator(".rp-skel").first()).toBeVisible();
  release();
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0);
});

test("the line numbers are not tab stops and the l key copies a link to the line", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await mock(page, { phase: "FAILED" });
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(pane(page).locator(".rp-line").first()).toBeVisible();
  const stops = await pane(page).locator("button.rp-ln").evaluateAll((els) => els.filter((e) => (e as HTMLElement).tabIndex >= 0).length);
  expect(stops).toBe(0);
  await pane(page).focus();
  await page.keyboard.press("l");
  await expect(page.locator(".rp-toast")).toContainText("Copied link to line");
  const link = await page.evaluate(() => navigator.clipboard.readText());
  expect(link).toMatch(/step=pod-2#L\d+$/);
});

test("the status line follows the log: a cleared search, a minimap jump, errors only, a waiting step", async ({ page }) => {
  await mock(page, { phase: "FAILED" });
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  const status = page.locator(".rp-status");
  await expect(status).toContainText("the last error");

  const search = page.getByRole("searchbox", { name: "Search the log" });
  await search.fill("zzz-not-there");
  await expect(status).toContainText("No matches");
  await search.fill("");
  await expect(status).toContainText("Showing lines");
  await expect(status).not.toContainText("No matches");

  const mini = page.locator(".rp-mini");
  const box = (await mini.boundingBox())!;
  await page.mouse.click(box.x + box.width * 0.5, box.y + box.height / 2);
  await expect(status).toContainText("Moved to line");
  await expect(status).not.toContainText("first error");

  await page.getByRole("button", { name: "Errors only" }).click();
  await expect(status).toContainText("Errors only");

  await page.locator(".rp-step", { hasText: "build" }).click();
  await expect(status).toContainText("has not started");
  await expect(status).not.toContainText("Errors only");
});

test("on a phone the run page has no desktop note and the toolbar does not overlap", async ({ page }) => {
  await mock(page, { phase: "FAILED" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(pane(page).locator(".rp-line").first()).toBeVisible();
  const boxes = await page
    .locator(".rp-tools .rp-btn, .rp-tools .rp-search, .rp-tools label")
    .evaluateAll((els) =>
      els
        .map((e) => e.getBoundingClientRect())
        .filter((r) => r.width > 0 && r.height > 0)
        .map((r) => ({ l: r.left, t: r.top, r: r.right, b: r.bottom })),
    );
  expect(boxes.length).toBeGreaterThan(5);
  for (let i = 0; i < boxes.length; i++)
    for (let j = i + 1; j < boxes.length; j++) {
      const a = boxes[i];
      const b = boxes[j];
      const overlap = Math.min(a.r, b.r) - Math.max(a.l, b.l) > 2 && Math.min(a.b, b.b) - Math.max(a.t, b.t) > 2;
      expect(overlap, "toolbar controls " + i + " and " + j + " overlap").toBe(false);
    }
  await expect(page.locator(".rp-desktop-note")).toHaveCount(0);
});

test("the group holding the step being read can be shut and opened", async ({ page }) => {
  await mock(page, {
    phase: "FAILED",
    nodes: [
      { id: "b0", name: "build(0)", phase: "FAILED" },
      { id: "b1", name: "build(1)", phase: "FAILED" },
    ],
  });
  await page.goto("/runs/" + RUN_ID + "?step=b1");
  const group = page.locator(".rp-group");
  const nested = page.locator(".rp-nested .rp-step");
  await expect(group).toHaveAttribute("aria-expanded", "true");
  await expect(nested).toHaveCount(2);
  await group.click();
  await expect(group).toHaveAttribute("aria-expanded", "false");
  await expect(nested).toHaveCount(0);
  await group.click();
  await expect(group).toHaveAttribute("aria-expanded", "true");
  await expect(nested).toHaveCount(2);
});

test("a step retried by its own strategy counts as one failed step, and each attempt's name can be read", async ({ page }) => {
  await mock(page, {
    phase: "FAILED",
    nodes: [
      { id: "r", name: "sum-the-orders-of-the-day", type: "Retry", phase: "FAILED" },
      { id: "r-0", name: "sum-the-orders-of-the-day(0)", type: "Pod", phase: "FAILED" },
      { id: "r-1", name: "sum-the-orders-of-the-day(1)", type: "Pod", phase: "FAILED" },
    ],
  });
  await page.goto("/runs/" + RUN_ID + "?step=r-1");
  await expect(page.getByRole("button", { name: "Retry failed steps" })).toBeVisible();
  const names = page.locator(".rp-nested .rp-step-name");
  await expect(names).toHaveText(["attempt 1", "attempt 2"]);
  expect(await names.evaluateAll((els) => els.every((el) => el.scrollWidth <= el.clientWidth))).toBe(true);
});

test("a retry says it was sent and the run's new state arrives without a reload", async ({ page }) => {
  const state: State = { phase: "FAILED" };
  await mock(page, state);
  let retries = 0;
  await page.route("**/api/runs/" + RUN_ID + "/retry", (route) => {
    retries++;
    return route.fulfill({ status: 204, body: "" });
  });
  await page.goto("/runs/" + RUN_ID);
  await page.getByRole("button", { name: "Retry failed steps" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Retrying the failed steps. This page follows the run." })).toBeVisible();
  expect(retries).toBe(1);
  state.phase = "RUNNING";
  await expect(page.locator(".phase-badge")).toHaveText("Running", { timeout: 6000 });
  state.phase = "SUCCEEDED";
  await expect(page.locator(".phase-badge")).toHaveText("Succeeded", { timeout: 20_000 });
  await expect(page.getByText("Retrying the failed steps.")).toHaveCount(0);
});

test("a retry the cluster never reports is said to be late, and can be sent again", async ({ page }) => {
  await page.clock.install();
  await mock(page, { phase: "FAILED" });
  await page.route("**/api/runs/" + RUN_ID + "/retry", (route) => route.fulfill({ status: 204, body: "" }));
  await page.goto("/runs/" + RUN_ID);
  const button = page.getByRole("button", { name: "Retry failed steps" });
  await button.click();
  await expect(button).toBeDisabled();
  await page.clock.runFor(21_000);
  await expect(page.getByText("The cluster has not reported the retry yet.")).toBeVisible();
  await expect(button).toBeEnabled();
});

test("a retried run's duration says it includes the retry", async ({ page }) => {
  await mock(page, { phase: "SUCCEEDED" });
  await page.route("**/api/runs/" + RUN_ID, async (route) =>
    route.fulfill({
      json: {
        id: RUN_ID, workflowId: "wf1", workflowName: "ci-pipeline", connectorId: "c1", phase: "SUCCEEDED",
        startedAt: "2026-01-01T10:00:00Z", finishedAt: "2026-01-01T10:02:18Z",
        message: "a later report replaced an earlier FAILED verdict on this run", nodes: [],
      },
    }),
  );
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-dur")).toHaveText("2m18s including the retry");
});

test("a step the run's end caught before its pod says it never started", async ({ page }) => {
  const at = "2026-01-01T10:00:00Z";
  await mock(page, {
    phase: "FAILED",
    nodes: [{ id: "pod-9", name: "deploy", type: "Pod", phase: "FAILED", message: "workflow shutdown with strategy: Terminate", startedAt: at, finishedAt: at }],
  });
  await page.route("**/api/runs/" + RUN_ID + "/nodes/*/log-range**", (route) =>
    route.fulfill({ json: { kind: "collecting", nodeId: "pod-9", message: "This cluster doesn't send step logs to your Dagweave server.", notHosted: true } }),
  );
  await page.goto("/runs/" + RUN_ID + "?step=pod-9");
  await expect(page.getByText("This step never started, so it has no log.")).toBeVisible();
  await expect(page.getByText("doesn't send step logs")).toHaveCount(0);
});

test("a retried step counts once in the run page's step total", async ({ page }) => {
  const nodes = [
    { id: "r", name: "build", phase: "RUNNING", type: "Retry", children: ["t0", "t1"] },
    { id: "t0", name: "build(0)", phase: "FAILED", type: "Pod" },
    { id: "t1", name: "build(1)", phase: "RUNNING", type: "Pod" },
  ];
  const state: State = { phase: "RUNNING", progress: "0/2", plannedSteps: [{ name: "build" }], nodes };
  await mock(page, state);
  await page.goto("/runs/" + RUN_ID);
  const strip = page.locator(".rp-strip-text");
  await expect(strip).toContainText("0/1 steps");
  await page.getByRole("link", { name: "Overview" }).click();
  const line = page.locator(".run-detail .modal-hint", { hasText: RUN_ID });
  await expect(line).toHaveText(RUN_ID + " · 0/1 steps");
  // Without the workflow's steps, and once it is over, the page prints the count with no word or "steps" after it.
  state.plannedSteps = undefined;
  await expect(line).toHaveText(RUN_ID + " · 0/1");
  await expect(strip).toContainText("0/1 steps");
});
