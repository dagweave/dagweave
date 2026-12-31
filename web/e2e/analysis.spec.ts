import { test, expect, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";

// E2E for the Analysis page. /api/analysis is stubbed with the shape api/analysis.go
// returns; the Go test in api/analysis_test.go checks the same figures against
// seeded runs. What is under test here is the page: p95 per template, the
// regression mark, ten slowest steps, flaky steps, failures grouped by error, the
// runs-by-steps grid, and the run links.

const SHOTS = process.env.ANALYSIS_SHOTS;
const NOW = Date.now();
const iso = (hoursAgo: number) => new Date(NOW - hoursAgo * 3600 * 1000).toISOString();

function step(name: string, p95: number, over: Record<string, unknown> = {}) {
  return {
    workflowId: "wf-etl",
    workflowName: "nightly-etl",
    step: name,
    runs: 20,
    failures: 0,
    samples: 20,
    p50Sec: p95 / 2,
    p95Sec: p95,
    flipRate: 0,
    latestRunId: "run-latest",
    ...over,
  };
}

const slowest = Array.from({ length: 10 }, (_, i) => step(`slow-step-${i + 1}`, 600 - i * 40));

const series = (vals: number[]) =>
  vals.map((v, i) => ({
    start: iso((vals.length - i) * 24),
    runs: v ? 3 : 0,
    failed: 0,
    successRate: 1,
    p95Sec: v,
    samples: v ? 3 : 0,
  }));

const analysis = (workflowId: string) => ({
  since: iso(14 * 24),
  days: 14,
  baselineSince: iso(28 * 24),
  flipThreshold: 0.3,
  truncated: false,
  templates: [
    {
      workflowId: "wf-etl",
      workflowName: "nightly-etl",
      runs: 24,
      successRate: 0.75,
      p50Sec: 300,
      p95Sec: 900,
      samples: 18,
      baselineRuns: 20,
      baselineSuccessRate: 0.95,
      baselineP95Sec: 400,
      baselineSamples: 19,
      regression: true,
      latestRunId: "run-latest",
      series: series([300, 320, 310, 500, 700, 900, 880]),
    },
    {
      workflowId: "wf-export",
      workflowName: "calm-export",
      runs: 12,
      successRate: 1,
      p50Sec: 60,
      p95Sec: 80,
      samples: 12,
      baselineRuns: 12,
      baselineSuccessRate: 1,
      baselineP95Sec: 82,
      baselineSamples: 12,
      regression: false,
      latestRunId: "run-export",
      series: series([70, 75, 80, 78, 80, 79, 80]),
    },
  ],
  slowestSteps: slowest,
  flakySteps: [step("load-warehouse", 120, { runs: 20, failures: 8, flipRate: 0.45 })],
  failureClusters: [
    {
      message: "connection refused: warehouse:5432",
      count: 6,
      workflows: ["nightly-etl"],
      steps: ["load-warehouse"],
      firstSeen: iso(70),
      lastSeen: iso(3),
      runIds: ["run-f1", "run-f2"],
    },
    {
      message: "timeout waiting for upstream",
      count: 2,
      workflows: ["calm-export"],
      steps: [],
      firstSeen: iso(40),
      lastSeen: iso(30),
      runIds: ["run-f3"],
    },
  ],
  grid: {
    workflowId,
    workflowName: workflowId === "wf-export" ? "calm-export" : "nightly-etl",
    steps: ["extract", "transform", "load-warehouse"],
    runs: [
      { id: "run-latest", createdAt: iso(2), phase: "Failed", cells: ["succeeded", "succeeded", "failed"] },
      { id: "run-prev", createdAt: iso(26), phase: "Succeeded", cells: ["succeeded", "succeeded", "succeeded"] },
      { id: "run-old", createdAt: iso(50), phase: "Failed", cells: ["succeeded", "skipped", ""] },
    ],
  },
});

async function open(page: Page, seen: string[]) {
  await page.route(
    (url) => url.pathname === "/api/analysis",
    (route) => {
      const u = new URL(route.request().url());
      seen.push(u.search);
      return route.fulfill({ json: analysis(u.searchParams.get("workflow") ?? "wf-etl") });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/analysis");
  await expect(page.getByRole("heading", { name: "Analysis" })).toBeVisible();
}

test("lists p95 per template and marks the one that rose", async ({ page }) => {
  await open(page, []);
  const rows = page.locator(".an-template-row");
  await expect(rows).toHaveCount(2);
  const etl = rows.filter({ hasText: "nightly-etl" });
  await expect(etl.locator(".an-p95")).toHaveText("15m00s");
  await expect(etl).toContainText("Regression");
  await expect(etl).toContainText("+125%");
  await expect(etl).toContainText("75%");
  const calm = rows.filter({ hasText: "calm-export" });
  await expect(calm).not.toContainText("Regression");
  await expect(calm.locator(".an-p95")).toHaveText("1m20s");
});

test("shows the ten slowest steps, flaky steps and failures grouped by error", async ({ page }) => {
  await open(page, []);
  await expect(page.getByTestId("an-slowest").locator(".an-step-row")).toHaveCount(10);
  await expect(page.getByTestId("an-slowest").locator(".an-step-row").first()).toContainText("slow-step-1");

  const flaky = page.getByTestId("an-flaky").locator(".an-step-row");
  await expect(flaky).toHaveCount(1);
  await expect(flaky).toContainText("load-warehouse");
  await expect(flaky).toContainText("45%");

  const clusters = page.locator(".an-cluster");
  await expect(clusters).toHaveCount(2);
  await expect(clusters.first()).toContainText("connection refused: warehouse:5432");
  await expect(clusters.first().locator(".an-count")).toHaveText("6");
});

test("lays runs against steps and opens a run from it", async ({ page }) => {
  const seen: string[] = [];
  await open(page, seen);
  const grid = page.getByTestId("an-grid");
  await expect(grid.locator(".an-grid-row")).toHaveCount(3);
  await expect(grid.locator(".an-grid-row").first().locator("td[data-cell=failed]")).toHaveCount(1);
  await expect(grid.locator("td[data-cell=skipped]")).toHaveCount(1);
  await expect(grid.locator("td[data-cell=none]")).toHaveCount(1);

  await page.getByLabel("Template for the grid").selectOption("wf-export");
  await expect.poll(() => seen.some((s) => s.includes("workflow=wf-export"))).toBe(true);
  await expect(page.getByRole("heading", { name: "Runs by steps" })).toBeVisible();

  await page.locator(".an-grid-row").first().getByRole("button").click();
  await expect(page).toHaveURL(/\/runs\/run-latest/);
});

test("reaches the page from the menu and returns to the editor", async ({ page }) => {
  await page.route((url) => url.pathname === "/api/analysis", (route) => route.fulfill({ json: analysis("wf-etl") }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.goto("/runs");
  await page.getByTestId("runs-analysis-link").click();
  await expect(page).toHaveURL(/\/analysis$/);
  await expect(page.getByRole("heading", { name: "Analysis" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Back to editor" })).toHaveCount(0);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
});

for (const scheme of ["light", "dark"] as const) {
  test(`screenshot in ${scheme} mode`, async ({ page }) => {
    test.skip(!SHOTS, "set ANALYSIS_SHOTS to a directory to write screenshots");
    mkdirSync(SHOTS!, { recursive: true });
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize({ width: 1400, height: 1000 });
    await open(page, []);
    await expect(page.locator("html")).toHaveAttribute("data-theme", scheme);
    await expect(page.getByTestId("an-grid")).toBeVisible();
    await page.locator(".an-body").evaluate((el) => (el.scrollTop = 0));
    await page.screenshot({ path: `${SHOTS}/analysis-${scheme}.png` });
    await page.locator(".an-body").evaluate((el) => (el.scrollTop = el.scrollHeight));
    await page.screenshot({ path: `${SHOTS}/analysis-${scheme}-lower.png` });
  });
}
