import { test, expect, type Page } from "@playwright/test";
import { ago, mock, run } from "./runs-list-mock";

// A cluster that has stopped answering, said on every screen that shows its runs.

const cluster = (over: Record<string, unknown> = {}) => ({
  id: "c1",
  name: "prod-east",
  status: "online",
  kind: "cluster",
  lastSeenAt: ago(120),
  ...over,
});
const quiet = cluster({ unresponsive: true });
const gone = cluster({ status: "offline", lastSeenAt: ago(900) });
const laptop = cluster({ id: "c2", name: "dana-laptop", kind: "local", status: "offline", disconnected: true });

const running = run("aaaa1111", { phase: "RUNNING", finishedAt: undefined });
const waiting = run("bbbb2222", { phase: "PENDING", startedAt: undefined, finishedAt: undefined, createdAt: ago(60) });

async function withClusters(page: Page, clusters: unknown[]) {
  await page.route("**/api/connectors", (route) => route.fulfill({ json: clusters }));
}

async function openRun(page: Page, detail: Record<string, unknown>, query = "?tab=overview") {
  await mock(page);
  await page.route(`**/api/runs/${detail.id}`, (route) =>
    route.fulfill({ json: { nodes: [], artifacts: [], logs: [], ...detail } }),
  );
  await page.route(`**/api/runs/${detail.id}/diff`, (route) => route.fulfill({ json: { compared: [], changes: [], unknown: [] } }));
  await page.route(`**/api/runs/${detail.id}/events`, (route) => route.abort());
  await page.goto(`/runs/${detail.id}${query}`);
}

test("the runs list marks what it last knew and says why a run waits", async ({ page }) => {
  await mock(page, { runs: [running, waiting] });
  await withClusters(page, [quiet]);
  await page.goto("/runs");
  await expect(page.getByRole("status").filter({ hasText: "prod-east isn't responding. Its runs show their last known status, from" })).toBeVisible();
  await expect(page.getByText("Last known: running")).toBeVisible();
  await expect(page.getByText("Waiting for prod-east, which isn't responding.")).toBeVisible();
  // The clock stopped at the last message: 12 minutes of run less the 2 of silence, with its time.
  await expect(page.locator(".exec-dur", { hasText: /^10m.*at / })).toBeVisible();
  await expect(page.getByRole("button", { name: "prod-east isn't responding" })).toContainText("! prod-east not responding");
});

test("offline is not called unresponsive", async ({ page }) => {
  await mock(page, { runs: [waiting] });
  await withClusters(page, [gone]);
  await page.goto("/runs");
  await expect(page.getByText("Waiting for prod-east, which is offline.")).toBeVisible();
  await expect(page.getByText("isn't responding")).toHaveCount(0);
});

test("a laptop that is away gets none of it", async ({ page }) => {
  await mock(page, { runs: [run("cccc3333", { connectorId: "c2", phase: "RUNNING", finishedAt: undefined })] });
  await withClusters(page, [laptop]);
  await page.goto("/runs");
  await expect(page.getByText("Running", { exact: true }).first()).toBeVisible();
  await expect(page.locator(".cluster-note")).toHaveCount(0);
});

test("the run page holds the clock and says how old its news is", async ({ page }) => {
  await withClusters(page, [quiet]);
  await openRun(page, running);
  await expect(page.locator(".rp-strip-text")).toContainText(/^Last known: Running, 10m/);
  await expect(page.locator(".rp-dur")).toContainText(/^10m.* at /);
  await expect(page.locator(".cluster-note")).toContainText("prod-east isn't responding. This is how the run stood at");
});

test("a run never picked up names the cluster it waits for", async ({ page }) => {
  await withClusters(page, [gone]);
  await openRun(page, waiting);
  await expect(page.locator(".rp-strip-text")).toHaveText("Waiting for prod-east, which is offline.");
});

test("the log panel does not promise lines that cannot arrive", async ({ page }) => {
  await withClusters(page, [quiet]);
  await page.route("**/api/runs/*/nodes/*/log*", (route) => route.fulfill({ json: { kind: "collecting" } }));
  const node = { id: "n1", name: "extract", phase: "RUNNING", type: "Pod", startedAt: ago(700) };
  await openRun(page, { ...running, nodes: [node] }, "?step=n1");
  await expect(page.getByText("prod-east isn't responding, so no new log lines can arrive.")).toBeVisible();
});

test("the clusters page says not responding in words", async ({ page }) => {
  await mock(page);
  await withClusters(page, [quiet]);
  await page.goto("/settings/clusters");
  await expect(page.locator(".row-state", { hasText: "NOT RESPONDING" })).toBeVisible();
  await expect(page.getByText("It counts as offline after 5 minutes.")).toBeVisible();
});

test("the start panel warns and still lets the run go", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 780 });
  await mock(page);
  await withClusters(page, [quiet]);
  await page.route("**/api/workflows", (route) => route.fulfill({ json: [{ id: "wf-etl", name: "nightly-etl" }] }));
  await page.route("**/api/workflows/wf-etl", (route) => route.fulfill({ json: { id: "wf-etl", name: "nightly-etl", nodes: [], edges: [] } }));
  await page.route("**/api/workflows/wf-etl/triggers", (route) => route.fulfill({ json: [] }));
  await page.route("**/api/workflows/wf-etl/clusters", (route) => route.fulfill({ json: { clusters: [] } }));
  await page.goto("/runs");
  await page.getByRole("button", { name: "Start a run" }).click();
  const sheet = page.getByRole("dialog", { name: "Start a run" });
  await sheet.getByRole("button", { name: /nightly-etl/ }).click();
  await expect(sheet.getByRole("status")).toHaveText("prod-east isn't responding. The run starts when it is back.");
  await expect(sheet.getByRole("button", { name: "Run", exact: true })).toBeEnabled();
});
