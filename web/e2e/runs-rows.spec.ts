import { test, expect, type Page, type Route } from "@playwright/test";
import { mkdirSync } from "node:fs";

// The runs list as a place to act: each run is a link, Retry says where it went, a list under the
// pointer does not move, the filters live in the address, and the columns fit at 1280.
// Everything the API says is stubbed; what is under test is the screen.

const SHOTS = process.env.RUNS_SHOTS;
const POLL_MS = 5000;
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();

type Row = Record<string, unknown>;

function health(workflowId: string, over: Row = {}): Row {
  return {
    workflowId,
    workflowName: workflowId,
    total: 0,
    succeeded: 0,
    failed: 0,
    errored: 0,
    running: 0,
    queued: 0,
    successRate: 0,
    runtimeP50Sec: 0,
    runtimeP95Sec: 0,
    runtimeSamples: 0,
    failedRuntimeP50Sec: 0,
    failedRuntimeSamples: 0,
    recentTerminal: 0,
    recentFailed: 0,
    priorTerminal: 0,
    priorFailed: 0,
    ...over,
  };
}

function run(over: Row): Row {
  return {
    id: "r",
    workflowId: "ci-example",
    workflowName: "ci-example",
    connectorId: "c1",
    phase: "SUCCEEDED",
    source: "cron",
    startedAt: ago(720),
    finishedAt: ago(660),
    ...over,
  };
}

const FAILED = run({
  id: "fail1111",
  phase: "FAILED",
  rootCauseNode: "build-image",
  rootCauseMessage: "exit code 1",
});

type Stub = {
  runs: Row[];
  workflows?: Row[];
  retry?: (route: Route) => Promise<void> | void;
  // Holds the runs request until this settles, to look at the list while it loads.
  hold?: Promise<void>;
};

async function open(page: Page, stub: Stub, url = "/runs") {
  const state = { runs: stub.runs, asked: [] as URLSearchParams[], retries: [] as string[] };
  await page.route(
    (u) => u.pathname.startsWith("/api/"),
    async (route) => {
      const u = new URL(route.request().url());
      if (u.pathname === "/api/runs") {
        state.asked.push(u.searchParams);
        if (stub.hold) await stub.hold;
        const wf = u.searchParams.get("workflowId");
        return route.fulfill({ json: wf ? state.runs.filter((r) => r.workflowId === wf) : state.runs });
      }
      if (u.pathname === "/api/metrics/workflows") {
        return route.fulfill({
          json: { since: ago(30 * 86400), days: 30, bucketSeconds: 86400, workflows: stub.workflows ?? [] },
        });
      }
      const retry = u.pathname.match(/^\/api\/runs\/([^/]+)\/retry$/);
      if (retry && route.request().method() === "POST") {
        state.retries.push(retry[1]);
        if (stub.retry) return stub.retry(route);
        return route.fulfill({ status: 204 });
      }
      if (u.pathname === "/api/runs/adopted") return route.fulfill({ json: [] });
      if (u.pathname === "/api/connectors") return route.fulfill({ json: [{ id: "c1", name: "prod", status: "online" }] });
      return route.fallback();
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(url);
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  return state;
}

const rows = (page: Page) => page.locator(".exec-list .exec-row-global");

test("a run is a link, and its Retry button names the run", async ({ page }) => {
  await open(page, { runs: [FAILED, run({ id: "ok222222" })] });
  const link = rows(page).first().getByRole("link", { name: "ci-example" });
  await expect(link).toHaveAttribute("href", "/runs/fail1111");
  await expect(rows(page).first().getByRole("button", { name: /^Retry ci-example, run \d+m ago$/ })).toBeVisible();
  // A succeeded run has nothing to retry.
  await expect(rows(page).nth(1).getByRole("button")).toHaveCount(0);
  // The cause is cut to fit and says the whole of it on hover.
  await expect(rows(page).first().locator(".exec-cause")).toHaveAttribute("title", /build-image: exit code 1/);

  await link.click();
  await expect(page).toHaveURL(/\/runs\/fail1111$/);
});

test("a cause that already opens with the step name says it once", async ({ page }) => {
  await open(page, {
    runs: [
      run({ id: "dup11111", phase: "FAILED", rootCauseNode: "unit-tests", rootCauseMessage: "unit-tests: exit 1 (TestSettlementMatch)" }),
      run({ id: "plain222", phase: "FAILED", rootCauseNode: "build-image", rootCauseMessage: "exit code 1" }),
    ],
  });
  await expect(rows(page).first().locator(".exec-cause")).toHaveText("unit-tests: exit 1 (TestSettlementMatch)");
  await expect(rows(page).nth(1).locator(".exec-cause")).toHaveText("build-image: exit code 1");
});

test("Retry shows it is working, then where it went, and cannot be sent twice", async ({ page }) => {
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => (release = r));
  const state = await open(page, {
    runs: [FAILED],
    retry: async (route) => {
      await gate;
      await route.fulfill({ status: 204 });
    },
  });
  const button = rows(page).first().getByRole("button", { name: /^Retry ci-example/ });
  await button.click();
  await expect(button).toHaveAttribute("aria-disabled", "true");
  await expect(button).toHaveText(/Retrying/);
  await button.click({ force: true });
  release();
  const done = rows(page).first().getByRole("link", { name: /^Retried: #fail1111$/ });
  await expect(done).toHaveAttribute("href", "/runs/fail1111");
  await expect(page.getByRole("status")).toContainText("ci-example");
  expect(state.retries).toEqual(["fail1111"]);
});

test("a failed Retry is an alert that stays, with the reason and a way to the run", async ({ page }) => {
  await open(page, {
    runs: [FAILED],
    retry: (route) => route.fulfill({ status: 409, json: { error: "the workflow expired" } }),
  });
  const button = rows(page).first().getByRole("button", { name: /^Retry ci-example/ });
  await button.click();
  const alert = page.locator(".exec-toast-error");
  await expect(alert).toHaveAttribute("role", "alert");
  await expect(alert).toContainText("ci-example");
  await expect(alert).toContainText("the workflow expired");
  await expect(alert.getByRole("link", { name: "Details" })).toHaveAttribute("href", "/runs/fail1111");
  // The button is back, so the person can try again, and the alert waits for them to dismiss it.
  await expect(button).toHaveText("Retry");
  await expect(button).not.toHaveAttribute("aria-disabled", "true");
  await expect(alert).toBeVisible();
  await alert.getByRole("button", { name: "Dismiss" }).click();
  await expect(alert).toHaveCount(0);
});

test("running and queued rows say what they are doing and link to the run", async ({ page }) => {
  await open(page, {
    runs: [
      run({ id: "run11111", phase: "RUNNING", finishedAt: undefined }),
      run({ id: "que22222", phase: "QUEUED", message: "waiting: 3 runs ahead on prod-eks", startedAt: undefined, finishedAt: undefined, createdAt: ago(30) }),
    ],
  });
  const running = rows(page).first().locator(".exec-cause");
  await expect(running.getByRole("link", { name: "Logs" })).toHaveAttribute("href", "/runs/run11111");
  const queued = rows(page).nth(1).locator(".exec-cause");
  await expect(queued).toContainText("3 runs ahead on prod-eks");
  await expect(queued.getByRole("link", { name: "Details" })).toHaveAttribute("href", "/runs/que22222");
});

test("rows do not move under the pointer, and new runs wait behind a button", async ({ page }) => {
  await page.clock.install();
  const a = run({ id: "aaaa1111", workflowName: "alpha" });
  const b = run({ id: "bbbb2222", workflowName: "beta" });
  const state = await open(page, { runs: [a, b] });
  await expect(rows(page)).toHaveCount(2);

  // Nobody is in the table: a new run just arrives.
  const c = run({ id: "cccc3333", workflowName: "gamma" });
  state.runs = [c, a, b];
  await page.clock.runFor(POLL_MS);
  await expect(rows(page)).toHaveCount(3);
  await expect(page.getByRole("button", { name: /new run/ })).toHaveCount(0);

  // The pointer is on a row: the next run waits, and nothing under the pointer shifts.
  await rows(page).nth(1).hover();
  const d = run({ id: "dddd4444", workflowName: "delta" });
  state.runs = [d, c, a, b];
  await page.clock.runFor(POLL_MS);
  await expect(page.getByRole("button", { name: "1 new run, show" })).toBeVisible();
  await expect(rows(page)).toHaveCount(3);
  await expect(rows(page).first().locator(".exec-wf")).toHaveText("gamma");

  await page.getByRole("button", { name: "1 new run, show" }).click();
  await expect(rows(page)).toHaveCount(4);
  await expect(rows(page).first().locator(".exec-wf")).toHaveText("delta");
});

test("the workflow, search and sort narrow and order what is loaded", async ({ page }) => {
  const runs = [
    run({ id: "aaaa1111", workflowId: "export", workflowName: "customer-export", startedAt: ago(600), finishedAt: ago(590) }),
    run({ id: "bbbb2222", workflowId: "ci", workflowName: "ci-example", startedAt: ago(1200), finishedAt: ago(900), phase: "FAILED", rootCauseNode: "upload", rootCauseMessage: "denied" }),
    run({ id: "cccc3333", workflowId: "ci", workflowName: "ci-example", startedAt: ago(1800), finishedAt: ago(1780) }),
  ];
  await open(
    page,
    { runs, workflows: [health("export", { workflowName: "customer-export" }), health("ci", { workflowName: "ci-example" })] },
    "/runs?workflow=ci",
  );
  await expect(rows(page)).toHaveCount(2);
  await expect(page.locator(".exec-filter-chip")).toContainText("ci-example");
  await page.getByRole("button", { name: "Show every workflow" }).click();
  await expect(page).not.toHaveURL(/workflow=/);
  await expect(rows(page)).toHaveCount(3);

  await page.getByLabel("Search runs").fill("denied");
  await expect(rows(page)).toHaveCount(1);
  await page.getByLabel("Search runs").fill("");

  // The Took header sorts: longest first, then shortest first, then the list's own order.
  const took = page.getByRole("columnheader", { name: /^Took/ });
  await expect(took).toHaveAttribute("aria-sort", "none");
  await took.getByRole("button").click();
  await expect(took).toHaveAttribute("aria-sort", "descending");
  await expect(rows(page).first().locator(".exec-id")).toHaveText("#bbbb2222");
  await took.getByRole("button").click();
  await expect(took).toHaveAttribute("aria-sort", "ascending");
  await expect(rows(page).first().locator(".exec-id")).toHaveText("#aaaa1111");
  await took.getByRole("button").click();
  await expect(took).toHaveAttribute("aria-sort", "none");
});

test("namespace, Argo name and test runs are in the Filters drawer, with a count", async ({ page }) => {
  const state = await open(page, { runs: [FAILED] });
  const button = page.getByRole("button", { name: /^Filters/ });
  await expect(button).toHaveAttribute("aria-expanded", "false");
  await button.click();
  await page.getByLabel("Namespace").fill("ci");
  await page.getByLabel("Show test runs").check();
  await expect(button).toContainText("2");
  await expect.poll(() => state.asked.at(-1)?.get("namespace")).toBe("ci");
  await expect.poll(() => state.asked.at(-1)?.get("includeTest")).toBe("true");
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("Namespace")).toHaveCount(0);
});

test("the success rate counts finished runs only, in the period the chips use", async ({ page }) => {
  await open(page, {
    runs: [FAILED],
    workflows: [health("ci", { total: 13, succeeded: 7, failed: 4, running: 1, queued: 1 })],
  });
  await expect(page.locator(".exec-rate")).toContainText("11 finished");
  await expect(page.locator(".exec-rate")).toContainText("64%");
  await expect(page.locator(".exec-rate")).toContainText("7 of 11");
  await expect(page.getByRole("button", { name: "How the success rate is counted" })).toHaveAttribute("title", /.+/);
});

test("By workflow is in the address, so a reload and a shared link open it", async ({ page }) => {
  await open(page, { runs: [FAILED], workflows: [health("ci", { total: 3, succeeded: 3 })] }, "/runs?group=workflow");
  await expect(page.locator(".wf-health-row")).toHaveCount(1);
  await page.locator(".exec-tab", { hasText: /^Runs/ }).click();
  await expect(page).not.toHaveURL(/group=/);
  await expect(rows(page)).toHaveCount(1);
  await page.getByRole("button", { name: "By workflow" }).click();
  await expect(page).toHaveURL(/group=workflow/);
  await page.reload();
  await expect(page.locator(".wf-health-row")).toHaveCount(1);
});

test("two failed runs of one workflow differ by their 8-character ids", async ({ page }) => {
  await open(page, {
    runs: [
      run({ ...FAILED, id: "ab12cd34-0000" }),
      run({ ...FAILED, id: "ab12ef56-0000" }),
    ],
  });
  await expect(rows(page).first().locator(".exec-id")).toHaveText("#ab12cd34");
  await expect(rows(page).nth(1).locator(".exec-id")).toHaveText("#ab12ef56");
  await expect(rows(page).first().locator(".exec-id")).toHaveAttribute("title", /ab12cd34-0000/);
});

test("the period and the other filters are in the address and survive a reload", async ({ page }) => {
  const state = await open(page, { runs: [FAILED] });
  await page.getByRole("button", { name: "7d", exact: true }).click();
  await expect(page).toHaveURL(/range=7d/);
  await page.reload();
  await expect(page.getByRole("button", { name: "7d", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("button", { name: "30d", exact: true })).toHaveAttribute("aria-pressed", "false");

  await page.getByLabel("Search runs").fill("exit");
  await expect(page).toHaveURL(/q=exit/);
  await page.getByRole("button", { name: /^Filters/ }).click();
  await page.getByLabel("Namespace").fill("ci");
  await page.getByLabel("Argo name").fill("build-");
  await page.getByLabel("Show test runs").check();
  await expect(page).toHaveURL(/namespace=ci/);
  await expect(page).toHaveURL(/name=build-/);
  await expect(page).toHaveURL(/test=1/);

  // A shared link opens the same list: the drawer is open with its three values, the search and the period are set.
  await page.reload();
  await expect(page.getByLabel("Search runs")).toHaveValue("exit");
  await expect(page.getByLabel("Namespace")).toHaveValue("ci");
  await expect(page.getByLabel("Argo name")).toHaveValue("build-");
  await expect(page.getByLabel("Show test runs")).toBeChecked();
  await expect(page.getByRole("button", { name: "7d", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect.poll(() => state.asked.at(-1)?.get("namespace")).toBe("ci");
  await expect.poll(() => state.asked.at(-1)?.get("namePrefix")).toBe("build-");

  // Clear filters drops them from the address but keeps the period.
  await page.getByLabel("Search runs").fill("zzz-nothing");
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(page).toHaveURL(/\/runs\?range=7d$/);
});

test("keyboard focus stays on the row's control when Retry becomes Retried", async ({ page }) => {
  await open(page, { runs: [FAILED] });
  const button = rows(page).first().getByRole("button", { name: /^Retry ci-example/ });
  await button.focus();
  await page.keyboard.press("Enter");
  const done = rows(page).first().getByRole("link", { name: /^Retried:/ });
  await expect(done).toBeFocused();
});

test("the list shows a skeleton and says it is busy while it loads", async ({ page }) => {
  let release: () => void = () => {};
  const hold = new Promise<void>((r) => (release = r));
  const opened = open(page, { runs: [FAILED], hold });
  const table = page.getByRole("table", { name: "Runs" });
  await expect(table).toHaveAttribute("aria-busy", "true");
  await expect(page.locator(".runs-skel").first()).toBeVisible();
  release();
  await opened;
  await expect(rows(page)).toHaveCount(1);
  await expect(table).not.toHaveAttribute("aria-busy", "true");
  await expect(page.locator(".runs-skel")).toHaveCount(0);
});

test("Runs for this workflow goes to the list filtered to it, not to a dialog", async ({ page }) => {
  await open(
    page,
    { runs: [FAILED], workflows: [health("ci-example", { total: 3, succeeded: 2, failed: 1 })] },
    "/runs?group=workflow",
  );
  await page.locator(".wf-health-row").click();
  await page.locator(".wf-health-acts").getByRole("button", { name: "Runs for this workflow" }).click();
  await expect(page).toHaveURL(/\/runs\?workflow=ci-example$/);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.locator(".exec-filter-chip")).toContainText("ci-example");
  await expect(rows(page)).toHaveCount(1);
});

for (const [width, height] of [
  [1280, 720],
  [1440, 900],
] as const) {
  test(`the columns fit at ${width}x${height}, and Started by shows only from 1366`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await open(page, {
      runs: [
        FAILED,
        run({ id: "run11111", phase: "RUNNING", finishedAt: undefined, workflowName: "a-workflow-with-a-rather-long-name-for-the-column" }),
        run({ id: "ok222222", actorEmail: "someone.with.a.long.address@example.com", source: "manual" }),
      ],
      workflows: [health("ci", { total: 3 })],
    });
    await expect(rows(page)).toHaveCount(3);
    const by = page.getByRole("columnheader", { name: "Started by" });
    if (width >= 1366) await expect(by).toBeVisible();
    else await expect(by).toBeHidden();
    // Nothing is wider than the page, and no cell spills past its row.
    const overflow = await page.evaluate(() => {
      const row = document.querySelector(".exec-list .exec-row-global") as HTMLElement;
      const edge = row.getBoundingClientRect().right;
      const spill = Array.from(row.children).filter((c) => (c as HTMLElement).getBoundingClientRect().right > edge + 1).length;
      return { page: document.documentElement.scrollWidth - window.innerWidth, spill };
    });
    expect(overflow).toEqual({ page: 0, spill: 0 });
    if (SHOTS) {
      mkdirSync(SHOTS, { recursive: true });
      await page.screenshot({ path: `${SHOTS}/runs-list-${width}x${height}.png` });
    }
  });
}
