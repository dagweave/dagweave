import { test, expect } from "@playwright/test";

// A workflow imported from YAML carries each step's name as its id, not data.name. The inspector's
// Name field must show the title the canvas card shows, and editing it must still rename the step.

const YAML = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: ci-pipeline-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: lint
            template: step
          - name: build
            template: step
            dependencies: [lint]
    - name: step
      container:
        image: alpine:3.20
`;

test("the inspector Name field shows an imported step's canvas title", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 768 });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(YAML);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);

  const card = page.locator(".react-flow__node").filter({ hasText: "lint" }).first();
  await expect(card).toBeVisible();
  await card.click();
  const name = page.locator("aside.inspector .node-name-field input");
  await expect(name).toHaveValue("lint");

  await name.fill("lint-go");
  await expect(page.locator(".react-flow__node").filter({ hasText: "lint-go" })).toHaveCount(1);
  await expect(name).toHaveValue("lint-go");
});
