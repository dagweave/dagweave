import { test, expect, type Page, type Route } from "@playwright/test";
import { rangeBody } from "./run-log-mock";

// The four things a phone is for: see the runs, read one and its logs, stop or
// rerun it, and start one. Plus the editor, which a phone only gets a notice for.
// Everything the server says is mocked, so this pins layout and wiring, not dispatch.

test.use({ viewport: { width: 390, height: 844 } });

// MOBILE_SHOTS=<dir> saves a capture of each screen for a person to look at.
async function shot(page: Page, name: string) {
  const dir = process.env.MOBILE_SHOTS;
  if (dir) await page.screenshot({ path: `${dir}/${name}.png` });
}

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();

const RUNS = [
  {
    id: "run-live",
    workflowId: "wf-etl",
    workflowName: "nightly-etl",
    connectorId: "c1",
    phase: "RUNNING",
    source: "cron",
    startedAt: ago(12 * 60),
    createdAt: ago(12 * 60),
  },
  {
    id: "run-bad",
    workflowId: "wf-export",
    workflowName: "customer-export",
    connectorId: "c1",
    phase: "FAILED",
    source: "webhook",
    startedAt: ago(3600),
    finishedAt: ago(3600 - 95),
    createdAt: ago(3600),
    rootCauseNode: "upload",
    rootCauseMessage: "exit code 1",
  },
  {
    id: "run-ok",
    workflowId: "wf-etl",
    workflowName: "nightly-etl",
    connectorId: "c1",
    phase: "SUCCEEDED",
    source: "manual",
    startedAt: ago(26 * 3600),
    finishedAt: ago(26 * 3600 - 250),
    createdAt: ago(26 * 3600),
  },
];

// The tiles over the list, summed from the same three runs.
const HEALTH = [
  { workflowId: "wf-etl", workflowName: "nightly-etl", total: 2, succeeded: 1, running: 1 },
  { workflowId: "wf-export", workflowName: "customer-export", total: 1, failed: 1 },
].map((h) => ({ failed: 0, errored: 0, succeeded: 0, running: 0, queued: 0, successRate: 0, ...h }));

const NOT_HOSTED =
  "This cluster doesn't send step logs to your Dagweave server, so there are none to show here. " +
  "Its connector keeps them in the cluster or sends them to your own log store. " +
  "To see them here, set logForwarder.enabled=true, logs.sink.type=loki and logs.sink.loki.dagweaveHosted=true in the connector's Helm values.";

function detail(id: string) {
  const r = RUNS.find((x) => x.id === id) ?? RUNS[2];
  const live = r.phase === "RUNNING";
  // The first step takes a minute and the second runs to the end of the run.
  const minuteIn = new Date(Date.parse(r.startedAt) + 60_000).toISOString();
  return {
    ...r,
    nodes: [
      { id: "n-extract", name: "extract", phase: "SUCCEEDED", startedAt: r.startedAt, finishedAt: minuteIn },
      {
        id: "n-load",
        name: "load",
        phase: live ? "RUNNING" : r.phase,
        startedAt: minuteIn,
        ...(live ? {} : { finishedAt: r.finishedAt }),
      },
    ],
  };
}

type Calls = { path: string; body: unknown }[];

async function mockApi(page: Page): Promise<Calls> {
  const calls: Calls = [];
  const json = (route: Route, body: unknown) => route.fulfill({ json: body });
  await page.route(
    (url) => url.pathname.startsWith("/api/"),
    async (route) => {
      const req = route.request();
      const path = new URL(req.url()).pathname;
      const method = req.method();
      if (method === "POST") calls.push({ path, body: req.postDataJSON() ?? null });
      if (path === "/api/runs") return json(route, RUNS);
      if (path === "/api/runs/adopted") return json(route, []);
      if (path === "/api/connectors")
        return json(route, [{ id: "c1", name: "prod-east", status: "online" }]);
      if (path === "/api/metrics/workflows")
        return json(route, { since: ago(30 * 86400), days: 30, bucketSeconds: 86400, workflows: HEALTH });
      if (path === "/api/workflows" && method === "GET")
        return json(route, [
          { id: "wf-etl", name: "nightly-etl" },
          { id: "wf-export", name: "customer-export", folder: "billing" },
        ]);
      if (path === "/api/workflows/wf-export" && method === "GET")
        return json(route, {
          workflowId: "wf-export",
          name: "customer-export",
          nodes: [],
          edges: [],
          params: [{ name: "region", description: "Where the export goes" }, { name: "limit", value: "100" }],
        });
      if (path === "/api/workflows/wf-export/triggers" || path === "/api/workflows/wf-etl/triggers" || (path === "/api/triggers" && method === "GET"))
        return json(route, [
          { id: "t1", workflowId: "wf-export", workflowName: "customer-export", connectorId: "c1", namespace: "jobs", type: "manual", enabled: true },
        ]);
      if (path === "/api/workflows/wf-export/clusters") return json(route, { clusters: [] });
      if (path === "/api/workflows/wf-export/run") return json(route, { runId: "run-ok" });
      if (path === "/api/triggers/t1/fire") return json(route, { runId: "run-ok" });
      if (path === "/api/runs/run-bad/rerun") return json(route, { runId: "run-ok" });
      if (path === "/api/runs/run-live/stop") return route.fulfill({ status: 204 });
      if (path === "/api/workflows/wf-etl/runs") return json(route, RUNS.filter((r) => r.workflowId === "wf-etl"));
      if (path === "/api/workflows/wf-etl/metrics")
        return json(route, {
          since: ago(30 * 86400),
          total: 2,
          succeeded: 1,
          failed: 0,
          errored: 0,
          queued: 0,
          successRate: 1,
          runtimeAvgSec: 250,
          runtimeP50Sec: 250,
          runtimeP95Sec: 250,
          runtimeSamples: 1,
          failedRuntimeP50Sec: 0,
          failedRuntimeSamples: 0,
          daily: [{ day: ago(86400), count: 1, failures: 0 }],
          sources: [{ source: "cron", count: 1 }, { source: "manual", count: 1 }],
        });
      if (path.endsWith("/diff")) return json(route, { compared: [], changes: [], unknown: [] });
      const logs = path.match(/^\/api\/runs\/[^/]+\/nodes\/([^/]+)\/(logs|log-range)$/);
      if (logs) {
        const text = "reading 4,210 rows\nlevel=error msg=\"one row skipped\"\ndone";
        if (logs[1] !== "n-extract") return json(route, { kind: "collecting", nodeId: logs[1], message: NOT_HOSTED, notHosted: true });
        return json(
          route,
          logs[2] === "log-range" ? rangeBody("n-extract", text, {}) : { kind: "content", nodeId: "n-extract", content: text },
        );
      }
      const one = path.match(/^\/api\/runs\/([^/]+)$/);
      if (one) return json(route, detail(one[1]));
      return route.fallback();
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  return calls;
}

// Nothing may push the page sideways; names the widest offender if something does.
async function sideways(page: Page): Promise<string> {
  return page.evaluate(() => {
    const d = document.documentElement;
    if (d.scrollWidth <= d.clientWidth) return "";
    const wide = Array.from(document.querySelectorAll("*"))
      .filter((el) => el.getBoundingClientRect().right > d.clientWidth + 1)
      .map((el) => (el as HTMLElement).className || el.tagName);
    return `${d.scrollWidth - d.clientWidth}px too wide: ${wide.slice(0, 3).join("; ")}`;
  });
}

// Every visible button and field on screen is at least 44px tall.
async function smallTargets(page: Page): Promise<string[]> {
  return page.evaluate(() =>
    Array.from(document.querySelectorAll("button, select, input, a.run-trace-btn"))
      .filter((el) => {
        const r = el.getBoundingClientRect();
        return r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < window.innerHeight;
      })
      .filter((el) => {
        const r = el.getBoundingClientRect();
        return r.height < 43.5 || r.width < 43.5;
      })
      .map((el) => `${(el as HTMLElement).innerText || el.getAttribute("aria-label") || el.className}`),
  );
}

test("the runs list reads at a glance on a phone", async ({ page }) => {
  await mockApi(page);
  await page.goto("/runs");
  const rows = page.locator(".exec-fullscreen .exec-row");
  await expect(rows).toHaveCount(3);

  // Newest first, each with its status, workflow, duration and start.
  await expect(rows.nth(0)).toContainText("Running");
  await expect(rows.nth(0)).toContainText("nightly-etl");
  await expect(rows.nth(0).locator(".exec-dur")).toHaveText(/12m/);
  await expect(rows.nth(0).locator(".exec-when")).toHaveText("12m ago");
  await expect(rows.nth(1)).toContainText("customer-export");
  await expect(rows.nth(1).locator(".exec-dur")).toHaveText("1m35s");
  await expect(rows.nth(1).locator(".exec-cause")).toContainText("upload");
  await expect(rows.nth(2).locator(".exec-when")).toHaveText("1d ago");

  // Running and failed carry a coloured edge; a finished run does not.
  const edge = (i: number) => rows.nth(i).evaluate((el) => getComputedStyle(el).boxShadow);
  expect(await edge(0)).toContain("inset");
  expect(await edge(1)).toContain("inset");
  expect(await edge(2)).toBe("none");

  // The editor's controls are not in the bar, and the desktop view switch is gone.
  await expect(page.locator(".tb-cta-main")).toBeHidden();
  await expect(page.getByRole("button", { name: "By workflow" })).toBeHidden();
  expect(await smallTargets(page)).toEqual([]);
  await shot(page, "runs-light");

  await page.setViewportSize({ width: 360, height: 780 });
  expect(await sideways(page)).toBe("");

  await page.emulateMedia({ colorScheme: "dark" });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  // Buttons ease their colours in; let them land before the capture.
  await page.waitForTimeout(300);
  await shot(page, "runs-dark");
});

test("a run opens full screen with its steps, and a step opens its logs", async ({ page }) => {
  await mockApi(page);
  await page.goto("/runs");
  await page.locator(".exec-row").filter({ hasText: "customer-export" }).click();
  await expect(page).toHaveURL(/\/runs\/run-bad$/);

  const run = page.locator(".rp");
  await expect(run.locator(".phase-badge")).toHaveText("Failed");
  const box = await run.boundingBox();
  expect(box?.width).toBe(390);

  // Each step is a row in the list.
  // The list opens with "All steps", then one row per step.
  const steps = run.locator(".rp-step");
  await expect(steps).toHaveCount(3);
  await expect(steps.nth(1)).toContainText("extract");
  await expect(steps.nth(2)).toContainText("load");

  // The failed step opens itself, and says when the cluster keeps its logs to itself.
  await expect(run.locator(".rp-pane")).toContainText("doesn't send step logs");
  await expect(run.getByRole("link", { name: "How to send step logs to your Dagweave server" })).toBeVisible();

  await steps.nth(1).click();
  await expect(run.locator(".rp-line").first()).toContainText("reading 4,210 rows");
  await expect(run.locator(".rp-error")).toContainText("one row skipped");
  expect(await sideways(page)).toBe("");
  expect(await smallTargets(page)).toEqual([]);
  await shot(page, "run-logs");

  await page.setViewportSize({ width: 360, height: 780 });
  expect(await sideways(page)).toBe("");

  // Close lands on the runs, not on an editor the phone can't use.
  await page.goto("/runs/run-bad");
  await page.locator(".rp").getByRole("link", { name: "Runs", exact: true }).click();
  await expect(page).toHaveURL(/\/runs$/);
});

test("a running run can be stopped and a finished one rerun", async ({ page }) => {
  const calls = await mockApi(page);
  await page.goto("/runs/run-live");
  const run = page.locator(".rp");
  await expect(run.locator(".phase-badge")).toHaveText("Running");
  await expect(run.getByRole("button", { name: "Re-run" })).toBeVisible();
  await shot(page, "run-live");

  await run.getByRole("button", { name: "Stop run" }).click();
  await shot(page, "run-stop-confirm");
  await page.locator(".confirm-dialog").getByRole("button", { name: "Stop run" }).click();
  await expect(run.locator(".run-stop-sent")).toBeVisible();
  expect(calls.map((c) => c.path)).toContain("/api/runs/run-live/stop");

  await page.goto("/runs/run-bad");
  const failed = page.locator(".rp");
  await expect(failed.getByRole("button", { name: "Stop run" })).toHaveCount(0);
  await failed.getByRole("button", { name: "Re-run" }).click();
  await page.getByRole("dialog", { name: "Re-run" }).getByRole("button", { name: "Re-run with the same inputs" }).click();
  // The toast keeps its Dismiss button on the screen, beside a message that wraps.
  const dismiss = page.locator(".rp-run-toast > button");
  const box = (await dismiss.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  expect(box.y + box.height).toBeLessThanOrEqual(844);
  await failed.getByRole("link", { name: "Open the new run" }).click();
  await expect(page).toHaveURL(/\/runs\/run-ok$/);
  expect(calls.map((c) => c.path)).toContain("/api/runs/run-bad/rerun");
});

test("the failed-runs count sits beside the Runs link and not over its label", async ({ page }) => {
  await mockApi(page);
  await page.goto("/runs");
  const badge = page.getByRole("link", { name: /failed run/ });
  await expect(badge).toBeVisible();
  const b = (await badge.boundingBox())!;
  const text = (await page.evaluate(() => {
    const a = [...document.querySelectorAll('nav[aria-label="Main"] a')].find((x) => x.textContent?.trim() === "Runs");
    const r = document.createRange();
    r.selectNodeContents(a!);
    const t = r.getBoundingClientRect();
    return { x: t.x, y: t.y, width: t.width, height: t.height };
  }));
  const apart = b.x >= text.x + text.width - 1 || b.x + b.width <= text.x + 1 || b.y >= text.y + text.height - 1 || b.y + b.height <= text.y + 1;
  expect(apart, JSON.stringify({ b, text })).toBe(true);
  expect(b.x + b.width).toBeLessThanOrEqual(390);
});

test("the time around the steps is named by where it falls", async ({ page }) => {
  await mockApi(page);
  const start = Date.now() - 3600_000;
  const at = (s: number) => new Date(start + s * 1000).toISOString();
  await page.route("**/api/runs/run-ok", (route) =>
    route.fulfill({
      json: {
        ...RUNS[2],
        startedAt: at(0),
        finishedAt: at(1000),
        nodes: [
          { id: "n-a", name: "extract", phase: "SUCCEEDED", startedAt: at(100), finishedAt: at(300) },
          { id: "n-b", name: "load", phase: "SUCCEEDED", startedAt: at(500), finishedAt: at(800) },
        ],
      },
    }),
  );
  await page.goto("/runs/run-ok?tab=overview");
  const totals = page.locator(".rtl-run-legend");
  await expect(totals).toContainText("before the first step");
  await expect(totals).toContainText("between steps");
  await expect(totals).toContainText("after the last step");
});

test("a workflow can be started from a phone, required parameters first", async ({ page }) => {
  const calls = await mockApi(page);
  await page.goto("/runs");
  await page.getByRole("button", { name: "Start a run" }).click();
  const sheet = page.getByRole("dialog", { name: "Start a run" });
  await expect(sheet.locator(".start-run-pick")).toHaveCount(2);
  expect(await smallTargets(page)).toEqual([]);
  await shot(page, "start-pick");

  await sheet.getByRole("button", { name: /customer-export/ }).click();
  const region = sheet.getByLabel("region");
  await expect(region).toBeVisible();
  // A parameter with a default is listed too, at that default.
  await expect(sheet.getByLabel("limit")).toHaveValue("100");
  const go = sheet.getByRole("button", { name: "Run", exact: true });
  await expect(go).toBeDisabled();
  await region.fill("eu-west-1");
  await expect(sheet.getByRole("button", { name: "Run now" })).toBeVisible();
  await shot(page, "start-params");
  await page.setViewportSize({ width: 360, height: 780 });
  expect(await sideways(page)).toBe("");

  await go.click();
  await expect(page).toHaveURL(/\/runs\/run-ok$/);
  const sent = calls.find((c) => c.path === "/api/workflows/wf-export/run");
  expect(sent?.body).toMatchObject({ connectorId: "c1", namespace: "argo", params: { region: "eu-west-1", limit: "100" } });

  // A manual trigger's Run now goes out the same way.
  await page.goto("/runs");
  await page.getByRole("button", { name: "Start a run" }).click();
  await page.getByRole("dialog", { name: "Start a run" }).getByRole("button", { name: /customer-export/ }).click();
  await page.getByLabel("region").fill("us-east-1");
  await page.getByRole("button", { name: "Run now" }).click();
  await expect(page).toHaveURL(/\/runs\/run-ok$/);
  expect(calls.find((c) => c.path === "/api/triggers/t1/fire")?.body).toEqual({ params: { region: "us-east-1", limit: "100" } });
});

test("a run started from a phone names the first namespace that can take it", async ({ page }) => {
  const calls = await mockApi(page);
  const order = ["team-a", "team-b"].map((namespace) => ({ connectorId: "c1", argoInstanceId: "default", namespace }));
  await page.route("**/api/workflows/wf-export/clusters", (route) =>
    route.fulfill({
      json: {
        clusters: order.map((t, i) => ({
          ...t,
          connectorName: "prod-east",
          available: i === 1,
          reason: i === 1 ? undefined : "missing-template",
          rank: i + 1,
        })),
      },
    }),
  );
  await page.goto("/runs");
  await page.getByRole("button", { name: "Start a run" }).click();
  const sheet = page.getByRole("dialog", { name: "Start a run" });
  await sheet.getByRole("button", { name: /customer-export/ }).click();
  await sheet.getByLabel("region").fill("eu-west-1");
  await sheet.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page).toHaveURL(/\/runs\/run-ok$/);
  const sent = calls.find((c) => c.path === "/api/workflows/wf-export/run");
  expect(sent?.body).toMatchObject({ namespace: "team-b", clusters: order });
});

test("the editor on a phone is one line and a way to the runs", async ({ page }) => {
  await mockApi(page);
  await page.goto("/");
  const notice = page.locator(".editor-narrow");
  await expect(notice).toContainText("Editing needs a bigger screen.");
  await expect(page.locator(".react-flow")).toHaveCount(0);
  expect(await sideways(page)).toBe("");
  await notice.getByRole("button", { name: "See your runs" }).click();
  await expect(page).toHaveURL(/\/runs$/);
});

test("a saved workflow opened on a phone points at its own runs", async ({ page }) => {
  await mockApi(page);
  await page.addInitScript(() => {
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "wf-etl",
        name: "nightly-etl",
        params: [],
        nodes: [{ id: "checkout", typeId: "git-checkout", config: { url: "https://example.com/r.git" }, position: { x: 0, y: 0 } }],
        edges: [],
      }),
    );
  });
  await page.goto("/");
  const notice = page.locator(".editor-narrow");
  await expect(notice).toContainText("Editing needs a bigger screen.");
  await expect(notice.getByRole("listitem")).toHaveCount(1);
  await expect(page.locator(".react-flow")).toHaveCount(0);
  await shot(page, "editor-notice");

  await notice.getByRole("button", { name: "See this workflow's runs" }).click();
  const runs = page.getByRole("dialog", { name: "Runs" });
  await expect(runs).toContainText("nightly-etl");
  await expect(runs.locator(".exec-row")).toHaveCount(2);
  expect(await sideways(page)).toBe("");
  expect(await smallTargets(page)).toEqual([]);
  await shot(page, "workflow-runs");

  // The Triggers page fits too, lists the team's triggers under their workflow
  // and not an arbitrary draft's, and its Run now opens the run.
  await page.goto("/triggers");
  const triggers = page.locator(".trig-panel");
  await expect(triggers.getByRole("button", { name: "Run now" })).toBeVisible();
  await expect(triggers.locator(".trigger-group")).toHaveText(["customer-export"]);
  await triggers.getByRole("button", { name: "Edit" }).click();
  await expect(triggers.getByRole("heading", { level: 2, name: "Edit trigger #t1" })).toBeVisible();
  await triggers.getByRole("button", { name: "Close" }).click();
  await expect(triggers).not.toContainText("Add a step");
  expect(await sideways(page)).toBe("");
  await shot(page, "triggers");
  await triggers.getByRole("button", { name: "Run now" }).click();
  await expect(page).toHaveURL(/\/runs\/run-ok$/);
});
