import { expect, test, type Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// Runs and the workflow view on a phone: what a run is called, what the card and the summary
// say, what happens after Run, and layout checked by boxes. The API is mocked.

const PHONE = { width: 390, height: 844 };
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const GONE = "74c11437c84c446e74c11437c84c446e";
const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";
const STEP = "approve-the-production-rollout-of-the-billing-service";

const run = (over: Record<string, unknown>) => ({
  id: RUN_ID,
  workflowId: "wf-etl",
  workflowName: "nightly-etl",
  connectorId: "c1",
  phase: "SUCCEEDED",
  source: "manual",
  actorEmail: "someone-with-a-long-address@example.com",
  canRun: true,
  params: { region: "eu" },
  startedAt: ago(720),
  finishedAt: ago(660),
  ...over,
});

const RUNS = [
  run({}),
  run({ id: "bbbb1111" + "0".repeat(24), workflowId: GONE, workflowName: undefined }),
  run({ id: "cccc1111" + "0".repeat(24), workflowId: GONE, workflowName: undefined, source: "test" }),
];

const health = (workflowId: string, workflowName: string, total: number, awaiting = 0) => ({
  workflowId,
  workflowName,
  total,
  succeeded: total,
  failed: 0,
  errored: 0,
  running: 0,
  queued: 0,
  needsApproval: awaiting,
  successRate: 1,
  runtimeP50Sec: 1,
  runtimeP95Sec: 1,
  runtimeSamples: total,
  failedRuntimeP50Sec: 0,
  failedRuntimeSamples: 0,
  recentTerminal: 0,
  recentFailed: 0,
  priorTerminal: 0,
  priorFailed: 0,
});

async function mock(page: Page, waiting = 2, failing = 9) {
  await page.route(
    (u) => u.pathname.startsWith("/api/"),
    async (route) => {
      const req = route.request();
      const path = new URL(req.url()).pathname;
      if (path === "/api/runs") return route.fulfill({ json: RUNS });
      if (path === "/api/runs/adopted") return route.fulfill({ json: [] });
      if (path === "/api/connectors") return route.fulfill({ json: [{ id: "c1", name: "prod", status: "online" }] });
      if (path === "/api/metrics/workflows")
        return route.fulfill({
          json: {
            since: ago(30 * 86400),
            days: 30,
            bucketSeconds: 86400,
            workflows: [health("wf-etl", "nightly-etl", 3, waiting),
              { ...health("wf-other", "other", 40), failed: failing, succeeded: 31 },],
          },
        });
      if (path === "/api/workflows/wf-etl/clusters") return route.fulfill({ json: { clusters: [] } });
      if (path === "/api/workflows/wf-etl/run") return route.fulfill({ json: { runId: RUN_ID } });
      if (path === "/api/runs/" + RUN_ID)
        return route.fulfill({
          json: run({
            phase: "FAILED",
            nodes: [
              ...Array.from({ length: 5 }, (_, i) => ({ id: "s" + i, name: "step-" + i, phase: "SUCCEEDED" })),
              { id: "p1", name: STEP, phase: "FAILED" },
            ],
            params: Object.fromEntries(Array.from({ length: 12 }, (_, i) => ["param" + i, "v"])),
          }),
        });
      return route.fallback();
    },
  );
  await mockRunLogs(page, RUN_ID, () => "one\nERROR two\nthree");
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
}

test.use({ viewport: PHONE });

test("a run with no workflow name says why instead of showing an id", async ({ page }) => {
  await mock(page);
  await page.goto("/runs");
  const names = page.locator(".exec-row .exec-wf a");
  await expect(names).toHaveText(["nightly-etl", "Deleted workflow #74c11437", "Unsaved workflow"]);
  await page.goto("/runs?workflow=" + GONE);
  await expect(page.locator(".exec-filter-chip")).not.toContainText(GONE);
});

test("the summary card follows the workflow filter", async ({ page }) => {
  await mock(page);
  await page.goto("/runs?workflow=wf-etl");
  await expect(page.locator(".exec-health .exec-eyebrow")).toContainText("nightly-etl");
  await expect(page.locator(".exec-stats > *").first()).toContainText("3");
  await expect(page.locator(".exec-stats > *").first()).not.toContainText("43");
});

test("a run card says who started it, on one line", async ({ page }) => {
  await mock(page);
  await page.goto("/runs");
  const by = page.locator(".exec-row").first().locator(".runs-col-by");
  await expect(by).toBeVisible();
  const box = (await by.boundingBox())!;
  expect(box.height).toBeLessThan(30);
  expect(box.x + box.width).toBeLessThanOrEqual(PHONE.width);
});

test("Run on the phone workflow view opens the run it started", async ({ page }) => {
  await mock(page);
  await page.addInitScript(() =>
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "wf-etl",
        name: "nightly-etl",
        params: [],
        nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }],
        edges: [],
      }),
    ),
  );
  await page.goto("/");
  await page.locator(".phone-wf-actions").getByRole("button", { name: "Run", exact: true }).click();
  const confirm = page.locator(".confirm-dialog");
  await expect(confirm.or(page.locator(".rp"))).toBeVisible();
  if (await confirm.isVisible()) await confirm.locator("button").last().click();
  await expect(page).toHaveURL(new RegExp("/runs/" + RUN_ID + "$"));
});

test("Run on a phone says so when the run was queued", async ({ page }) => {
  await mock(page);
  await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: run({ phase: "QUEUED", nodes: [] }) }));
  await page.addInitScript(() =>
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "wf-etl",
        name: "nightly-etl",
        params: [],
        nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }],
        edges: [],
      }),
    ),
  );
  await page.goto("/");
  await page.locator(".phone-wf-actions").getByRole("button", { name: "Run", exact: true }).click();
  const confirm = page.locator(".confirm-dialog");
  const said = page.getByRole("status").filter({ hasText: "See Runs" });
  await expect(confirm.or(said)).toBeVisible();
  if (await confirm.isVisible()) await confirm.locator("button").last().click();
  await said.getByRole("button", { name: "See Runs" }).click();
  await expect(page).toHaveURL(/\/runs\?phase=queued$/);
});

test("a log line number sits beside its line", async ({ page }) => {
  await mock(page);
  await page.goto("/runs/" + RUN_ID);
  const line = page.locator(".rp-line").first();
  // Where the characters are drawn, not the boxes that hold them.
  const at = (selector: string) =>
    line.locator(selector).evaluate((el) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return range.getBoundingClientRect().toJSON() as DOMRect;
    });
  const [num, text] = [await at(".rp-ln"), await at(".rp-text")];
  expect(Math.abs(num.y - text.y)).toBeLessThan(8);
  expect(num.right).toBeLessThanOrEqual(text.x + 1);
});

test("the re-run sheet opens at its top and keeps Close on screen", async ({ page }) => {
  await mock(page);
  await page.goto("/runs/" + RUN_ID);
  await page.getByRole("button", { name: "Re-run", exact: true }).click();
  const sheet = page.getByRole("dialog", { name: "Re-run" });
  const close = sheet.getByRole("button", { name: "Close" });
  await expect(close).toBeVisible();
  // Nothing, the top bar included, is drawn over it.
  const uncovered = () =>
    close.evaluate((el) => {
      const r = el.getBoundingClientRect();
      return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === el;
    });
  expect(await uncovered()).toBe(true);
  expect(await sheet.evaluate((el) => el.scrollTop)).toBe(0);
  await sheet.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  expect(await uncovered()).toBe(true);
});

test("Retry from a long step name is not cut off", async ({ page }) => {
  await mock(page);
  await page.goto("/runs/" + RUN_ID);
  const retry = page.locator(".rp-retry").first();
  await expect(retry).toBeVisible();
  const box = (await retry.boundingBox())!;
  expect(box.x + box.width).toBeLessThanOrEqual(PHONE.width);
  expect(await retry.evaluate((el) => el.scrollWidth <= el.clientWidth + 1 && el.scrollHeight <= el.clientHeight + 1)).toBe(true);
  // Inside the step list's own scroll area, not under its bottom edge.
  const list = (await page.locator(".rp-steps").boundingBox())!;
  await expect.poll(async () => {
    const b = (await retry.boundingBox())!;
    return b.y + b.height <= list.y + list.height + 1;
  }).toBe(true);
});

test("the header badges say what they count and the bar still fits", async ({ page }) => {
  // The widest both counts get.
  await mock(page, 12, 150);
  await page.goto("/runs");
  const pill = page.locator(".tb-approval-pill");
  await expect(pill).toHaveAccessibleName("12 waiting for approval");
  await expect(pill).toContainText("9+ waiting", { useInnerText: true });
  const failed = page.locator(".tb-runs-badge-pill");
  expect(await failed.evaluate((el) => getComputedStyle(el, "::after").content)).toContain("failed");
  // Every item in the bar is on screen and none is drawn over another.
  const boxes = await page.locator(".tb-nav .tb-tab, .tb-runs-badge-pill, .tb-approval-pill, .topbar-user").evaluateAll((els) =>
    els.map((el) => el.getBoundingClientRect().toJSON() as DOMRect),
  );
  for (const b of boxes) expect(b.right).toBeLessThanOrEqual(PHONE.width);
  const bar = await page.locator(".tb-nav .tb-workflows, .tb-runs-badge-pill, .tb-approval-pill, .tb-nav .tb-triggers, .topbar-user").evaluateAll((els) =>
    els.map((el) => ({ left: el.getBoundingClientRect().left, right: el.getBoundingClientRect().right, cut: el.scrollWidth > el.clientWidth + 1 })),
  );
  bar.forEach((b, i) => {
    expect(b.cut).toBe(false);
    if (i) expect(b.left).toBeGreaterThanOrEqual(bar[i - 1].right - 1);
  });
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("a phone can filter, search and pick a workflow", async ({ page }) => {
  await mock(page);
  await page.goto("/runs");
  const chips = page.getByRole("group", { name: "Filter runs" });
  await expect(chips.getByRole("button")).toHaveText([/^All/, /^Failed/, /^Running/, /^Queued/, /^Needs approval/, /^Rejected *$/]);
  const search = page.getByRole("searchbox", { name: "Search runs" });
  const picker = page.getByRole("combobox", { name: "Workflow" });
  const filters = page.getByRole("button", { name: /^Filters/ });
  const box = async (l: typeof search) => (await l.boundingBox())!;
  for (const b of await chips.getByRole("button").all()) expect((await box(b)).height).toBeGreaterThanOrEqual(44);
  const [s, w, f] = [await box(search), await box(picker), await box(filters)];
  for (const b of [s, w, f]) {
    expect(b.height).toBeGreaterThanOrEqual(44);
    expect(b.x + b.width).toBeLessThanOrEqual(PHONE.width);
  }
  expect(s.width).toBeGreaterThan(PHONE.width - 40);
  expect(w.y).toBeGreaterThan(s.y + s.height - 1);
  expect(Math.abs(w.y - f.y)).toBeLessThan(2);
  await expect(page.getByRole("button", { name: "By workflow" })).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(await page.locator(".exec-fullscreen").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await chips.getByRole("button", { name: /^Queued/ }).click();
  await expect(page).toHaveURL(/\/runs\?phase=queued$/);
});

test("a shared link to rejected runs shows its chip selected and on screen", async ({ page }) => {
  await mock(page);
  await page.route(
    (u) => u.pathname === "/api/runs",
    (route) => route.fulfill({ json: [] }),
  );
  await page.goto("/runs?phase=rejected");
  const chip = page.getByRole("button", { name: "Rejected", exact: true });
  await expect(chip).toHaveAttribute("aria-pressed", "true");
  await expect(chip).toBeInViewport({ ratio: 1 });
  await expect(page.getByRole("heading", { name: "No rejected runs match." })).toBeVisible();
});

test("a waiting run's card says what time it started", async ({ page }) => {
  await mock(page);
  const today = new Date(Date.now() - 1000).toISOString();
  const old = ago(3 * 86400);
  await page.route(
    (u) => u.pathname === "/api/runs",
    (route) =>
      route.fulfill({
        json: [
          run({ phase: "RUNNING", awaitingStep: "gate", startedAt: today, finishedAt: undefined }),
          run({ id: "bbbb1111" + "0".repeat(24), phase: "RUNNING", awaitingStep: "gate", startedAt: old, finishedAt: undefined }),
        ],
      }),
  );
  await page.goto("/runs");
  const when = page.locator(".exec-row .exec-when");
  const [clock, dated] = await page.evaluate(
    ([a, b]) => [new Date(a).toLocaleTimeString(), new Date(b).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" })],
    [today, old],
  );
  await expect(when.first()).toContainText("just now");
  await expect(when.first()).toContainText(clock);
  await expect(when.first()).not.toContainText(dated);
  await expect(when.nth(1)).toContainText(dated);
});
