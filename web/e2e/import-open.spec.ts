import { test, expect, type Page } from "@playwright/test";

async function openImport(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  return modal;
}

test("an imported workflow opens from the results", async ({ page }) => {
  const name = `imported-${Date.now()}`;
  const modal = await openImport(page);
  await modal.getByRole("button", { name: "Save many as workflows" }).click();
  await modal.locator("textarea").fill(
    [
      "apiVersion: argoproj.io/v1alpha1",
      "kind: WorkflowTemplate",
      "metadata:",
      `  name: ${name}`,
      "spec:",
      "  entrypoint: main",
      "  templates:",
      "    - name: main",
      "      container:",
      "        image: alpine:3.20",
      "",
    ].join("\n"),
  );
  await modal.getByRole("button", { name: "Import all" }).click();
  await modal.locator(".import-result.import-imported").getByRole("button", { name }).click();

  await expect(modal).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue(name);
});

test("From GitHub is always there, and offers to connect GitHub when nothing is connected", async ({ page }) => {
  const INSTALL = "https://github.com/apps/dagweave/installations/new";
  await page.route("**/api/git/repos", (route) => route.fulfill({ json: { repos: [], unreachable: [] } }));
  await page.route("**/api/git/status", (route) =>
    route.fulfill({ json: { configured: true, claimable: true, canConnect: true, accounts: [], installUrl: INSTALL } }),
  );
  await page.route("**/api/teams", (route) =>
    route.fulfill({
      json: { teams: [{ id: "t1", name: "Mine", role: "owner", personal: true, can: { create: true, write: true, run: true, delete: true, manage: true } }], activeTeamId: "t1" },
    }),
  );
  const modal = await openImport(page);
  await modal.getByRole("button", { name: "From GitHub" }).click();
  await expect(modal.getByRole("link", { name: "Connect GitHub" })).toHaveAttribute("href", INSTALL);
  await expect(modal).toContainText("Connect GitHub to import or link files from your repositories.");
});
