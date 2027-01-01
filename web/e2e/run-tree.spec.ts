import { expect, test } from "@playwright/test";

// A run that started child workflows shows them as a tree; each child opens in the
// viewer with its own graph, and links back to its parent. The server side is
// api/ui_runs_test.go; here the API is mocked.

// RUN_SHOTS=<dir> saves each screen in light and dark for a person to look at.
const SHOTS = process.env.RUN_SHOTS;
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const RUNS = [
  { id: "parent01", workflowId: "wf-p", workflowName: "release", connectorId: "c", phase: "RUNNING", createdAt: ago(300) },
  { id: "child001", workflowId: "wf-a", workflowName: "build-image", connectorId: "c", phase: "SUCCEEDED", parentRunId: "parent01", createdAt: ago(200) },
  { id: "child002", workflowId: "wf-b", workflowName: "run-migrations", connectorId: "c", phase: "RUNNING", parentRunId: "parent01", createdAt: ago(100) },
];

for (const scheme of ["light", "dark"] as const) {
  test(`parent and children show as a tree and link both ways (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    for (const r of RUNS) {
      await page.route(`**/api/runs/${r.id}`, (route) =>
        route.fulfill({ json: { ...r, nodes: [{ id: `${r.id}-n`, name: `${r.workflowName}-step`, phase: r.phase }], artifacts: [], logs: [] } }));
      await page.route(`**/api/runs/${r.id}/tree`, (route) => route.fulfill({ json: { rootId: "parent01", runs: RUNS } }));
    }
    await page.route("**/api/runs/*/nodes/*/logs**", (route) => route.fulfill({ json: { kind: "none", nodeId: "x" } }));
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.removeItem("dagweave:draft:v1");
    });

    await page.goto("/runs/parent01?tab=overview");
    const modal = page.locator(".rp");
    const tree = modal.getByTestId("run-tree");
    await expect(tree.getByRole("button", { name: "build-image" })).toBeVisible();
    await expect(tree.getByRole("button", { name: "run-migrations" })).toBeVisible();
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/run-tree-parent-${scheme}.png` });

    // A child opens with its own graph, and names the run that started it.
    await tree.getByRole("button", { name: "build-image" }).click();
    await expect(page).toHaveURL(/\/runs\/child001/);
    await modal.locator(".rp-tabs").getByText("Overview", { exact: true }).click();
    await expect(modal.getByRole("button", { name: /build-image-step/ }).first()).toBeVisible();
    await expect(modal.getByTestId("run-tree")).toContainText("Started by");
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/run-tree-child-${scheme}.png` });
    await modal.getByTestId("run-tree").getByRole("button", { name: "release" }).first().click();
    await modal.locator(".rp-tabs").getByText("Overview", { exact: true }).click();
    await expect(modal.getByRole("button", { name: /release-step/ }).first()).toBeVisible();
  });
}

test("a deleted workflow in the tree keeps its name, not the Argo one", async ({ page }) => {
  const gone = { ...RUNS[1], workflowName: "", deletedWorkflowName: "weekly-report", argoName: "weekly-report-x7k2p" };
  await page.route("**/api/runs/parent01", (route) => route.fulfill({ json: { ...RUNS[0], nodes: [] } }));
  await page.route("**/api/runs/parent01/tree", (route) => route.fulfill({ json: { rootId: "parent01", runs: [RUNS[0], gone] } }));
  await page.goto("/runs/parent01?tab=overview");
  await expect(page.getByTestId("run-tree").getByRole("button", { name: "weekly-report (deleted)" })).toBeVisible({ timeout: 8000 });
});
