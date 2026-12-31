import { expect, test, type Page } from "@playwright/test";

const RUN_ID = "outputs-run";

async function openRun(page: Page, extra: Record<string, unknown>) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [], ...extra },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=outputs`);
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("heading", { name: /^Run / })).toBeAttached();
  return dialog;
}

test("lists the workflow's outputs and each step's", async ({ page }) => {
  const dialog = await openRun(page, {
    outputs: {
      parameters: [
        { name: "env-url", value: "https://pr-123.example.com" },
        { name: "db-password", value: "", redacted: true },
        { name: "log", value: "aaaa", truncated: true },
      ],
      nodes: [{ nodeId: "n1", nodeName: "deploy", parameters: [{ name: "count", value: "3" }] }],
    },
  });

  await expect(dialog.getByRole("heading", { name: "Outputs", exact: true })).toBeVisible();
  const rows = dialog.locator(".run-outputs-table tbody tr");
  await expect(rows).toHaveCount(4);
  await expect(rows.nth(0)).toContainText("Whole run");
  await expect(rows.nth(0)).toContainText("https://pr-123.example.com");
  await expect(rows.nth(1)).toContainText("hidden, it looked like a secret");
  await expect(rows.nth(2)).toContainText("(cut short)");
  await expect(rows.nth(3)).toContainText("deploy");
  await expect(rows.nth(3)).toContainText("count");
});

test("drops the step column when only the workflow returned outputs", async ({ page }) => {
  const dialog = await openRun(page, {
    outputs: { parameters: [{ name: "env-url", value: "https://pr-1.example.com" }] },
  });
  await expect(dialog.locator(".run-outputs-table th")).toHaveText(["Name", "Value"]);
});

test("shows no Outputs section when an older connector reported none", async ({ page }) => {
  const dialog = await openRun(page, {});
  await expect(dialog.getByRole("heading", { name: "Outputs", exact: true })).toHaveCount(0);
});
