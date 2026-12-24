import { expect, test, type Page } from "@playwright/test";

// A workflow deleted from the cluster but kept in Argo's archive is listed beside the
// live runs, marked Archived, narrows by namespace, name prefix and phase together
// with them, and opens in the run viewer with its graph. The server side is
// api/ui_runs_test.go; here its answers are mocked, including the filtering.

// RUN_SHOTS=<dir> saves each screen in light and dark for a person to look at.
const SHOTS = process.env.RUN_SHOTS;
const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();

const LIVE = { id: "live0001", workflowId: "etl", workflowName: "nightly-etl", connectorId: "c", phase: "RUNNING", source: "cron", createdAt: ago(60), startedAt: ago(60) };
const ARCHIVED = [
  { id: "arch0001", workflowId: "", connectorId: "c", phase: "SUCCEEDED", adopted: true, archived: true, argoNamespace: "data", argoName: "etl-nightly-x1", createdAt: ago(3600), startedAt: ago(3600), finishedAt: ago(3500) },
  { id: "arch0002", workflowId: "", connectorId: "c", phase: "FAILED", adopted: true, archived: true, argoNamespace: "ops", argoName: "report-y2", createdAt: ago(7200), startedAt: ago(7200), finishedAt: ago(7100) },
];

async function open(page: Page) {
  const asked: string[] = [];
  await page.route((u) => u.pathname === "/api/metrics/workflows", (r) =>
    r.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows: [] } }));
  await page.route((u) => u.pathname === "/api/runs/adopted", (r) => r.fulfill({ json: [] }));
  await page.route((u) => u.pathname === "/api/runs/archived/sync", (r) => r.fulfill({ json: { synced: 2, skipped: [] } }));
  await page.route((u) => u.pathname === "/api/runs", (r) => {
    const q = new URL(r.request().url()).searchParams;
    asked.push(q.toString());
    const all = q.get("archived") === "include" ? [LIVE, ...ARCHIVED] : [LIVE];
    const rows = all.filter((x) => {
      const o = x as Record<string, string | undefined>;
      return (
        (!q.get("namespace") || o.argoNamespace === q.get("namespace")) &&
        (!q.get("namePrefix") || (o.argoName ?? o.workflowName ?? "").startsWith(q.get("namePrefix")!)) &&
        (!q.get("phase") || o.phase.toLowerCase() === q.get("phase")!.toLowerCase())
      );
    });
    return r.fulfill({ json: rows });
  });
  await page.route("**/api/runs/arch0001", (r) =>
    r.fulfill({ json: { ...ARCHIVED[0], nodes: [{ id: "arch0001", name: "etl-nightly-x1", phase: "SUCCEEDED", type: "Pod" }], artifacts: [], logs: [] } }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  return asked;
}

for (const scheme of ["light", "dark"] as const) {
  test(`archived runs list beside live ones, filter, and open (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    const asked = await open(page);
    const rows = page.locator(".exec-list .exec-row-global");
    await expect(rows).toHaveCount(3);
    await expect(page.locator(".archived-badge")).toHaveCount(2);
    expect(asked.some((q) => q.includes("archived=include"))).toBe(true);
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/runs-archived-list-${scheme}.png` });

    await page.getByRole("button", { name: /^Filters/ }).click();
    await page.getByLabel("Namespace").fill("data");
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("data/etl-nightly-x1");
    await page.getByLabel("Namespace").fill("");
    await page.getByLabel("Argo name").fill("report");
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("ops/report-y2");
    await page.getByLabel("Argo name").fill("");
    await page.getByRole("button", { name: /^Failed/ }).first().click();
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("report-y2");
    await page.getByRole("button", { name: /^All/ }).first().click();
    await expect(rows).toHaveCount(3);

    await rows.filter({ hasText: "etl-nightly-x1" }).click();
    const modal = page.locator(".modal.code");
    await expect(modal).toBeVisible();
    await expect(modal.locator(".archived-badge")).toBeVisible();
    await expect(modal.getByRole("button", { name: /etl-nightly-x1/ }).first()).toBeVisible();
    await expect(modal.getByRole("button", { name: "Retry run" })).toHaveCount(0);
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/runs-archived-viewer-${scheme}.png` });
  });
}
