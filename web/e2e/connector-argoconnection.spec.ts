import { test, expect } from "@playwright/test";

// Connecting a cluster is one helm command. The chart also renders the
// ArgoConnection, which would otherwise be a second, hand-applied manifest;
// without it the executor fails with
//   executor: resolver: no ArgoConnection serves namespace "argo"
// So the panel shows one command, once, and nothing to apply after it.
test("adding a cluster shows one helm command and no manifest", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  let listed: object[] = [];
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: listed });
    listed = [{ id: "conn-new", name: "first-cluster", status: "pending" }];
    await route.fulfill({
      json: {
        id: "conn-new",
        name: "first-cluster",
        status: "pending",
        enrollmentToken: "tok-abc",
        helmCommand:
          "helm install first-cluster oci://ghcr.io/dagweave/charts/connector --namespace connector-system --create-namespace --set-string enrollment.token=tok-abc",
      },
    });
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Clusters", exact: true }).click();

  const modal = page.locator(".modal.mid");
  await modal.locator(".workflow-rename input").fill("first-cluster");
  await modal.getByRole("button", { name: "Add cluster" }).click();

  const panel = modal.locator(".connector-enroll");
  await expect(panel.locator(".connector-helm")).toHaveCount(1);
  await expect(panel.locator(".connector-helm")).toContainText("helm install first-cluster");
  await expect(panel).toContainText("shown once");
  await expect(panel.getByRole("button", { name: "Copy command" })).toHaveCount(1);
  await expect(panel.getByRole("link", { name: "Follow the GitOps guide" })).toHaveAttribute(
    "href",
    /docs\.dagweave\.com\/connector\/#install-with-flux-or-argo-cd/,
  );

  // The command appears once in the whole modal, not again in the new row.
  await expect(modal.locator(".connector-item")).toHaveCount(1);
  await expect(modal.getByText("helm install first-cluster")).toHaveCount(1);
  await expect(modal.locator(".connector-hint-pending")).toContainText("Run the command above.");

  await expect(modal).not.toContainText("ArgoConnection");
  await expect(modal.getByRole("button", { name: "Copy manifest" })).toHaveCount(0);
});

// A connector from before chart 0.9.0 is online but serves nothing. The row says
// to upgrade the chart, with the command the API built for it.
test("an old install is told to upgrade the chart", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  const upgrade =
    "helm upgrade old-cluster oci://ghcr.io/dagweave/charts/connector --namespace connector-system --reset-then-reuse-values";
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: [
        {
          id: "conn-old",
          name: "old-cluster",
          status: "online",
          servedInstances: [],
          lastSeenAt: new Date().toISOString(),
          upgradeCommand: upgrade,
        },
      ],
    }),
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Clusters", exact: true }).click();

  const hint = page.locator(".modal.mid .connector-hint-unserved");
  await expect(hint).toContainText("older chart");
  await expect(hint.locator(".connector-helm")).toHaveText(upgrade);
  await expect(hint.getByRole("button", { name: "Copy command" })).toBeVisible();
});
