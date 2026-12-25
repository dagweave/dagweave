import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test, expect, type Page } from "@playwright/test";
import { openWorkflowAdvanced } from "./support/inspector";

// Editor screens that must not show something and then stop: the step a
// workflowTemplateRef-only workflow draws, the exit handler picked by name, and
// the validity banner naming the step it means.

const UPSTREAM = fileURLToPath(new URL("../../corpus/upstream/", import.meta.url));

async function openBlank(page: Page) {
  page.on("dialog", (d) => d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function importExample(page: Page, file: string) {
  await openBlank(page);
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(readFileSync(UPSTREAM + file, "utf8"));
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

function section(page: Page, title: string | RegExp) {
  return page
    .locator("aside.inspector .insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: title }) });
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page.locator(".node-picker-name").filter({ hasText: new RegExp(`^${escaped}$`) });
}

test("the step a workflowTemplateRef-only workflow draws points at workflow settings", async ({ page }) => {
  await importExample(page, "cluster-workflow-template-workflow-template-ref-with-entrypoint-arg-passing.yaml");
  const card = page.locator(".react-flow__node").first();
  // The compiler drops this step, so nothing can be added after it.
  await expect(card.locator(".wf-node-add")).toHaveCount(0);

  await card.click();
  const panel = page.locator("aside.inspector");
  await expect(panel).toContainText(
    "This workflow runs the ClusterWorkflowTemplate cluster-workflow-template-print-message. Its name, entrypoint and arguments are workflow settings.",
  );
  await expect(section(page, "Only run this when…")).toHaveCount(0);
  await expect(section(page, "Advanced (raw)")).toHaveCount(0);

  await panel.getByRole("button", { name: "Edit in Workflow settings" }).click();
  const ref = section(page, /^Advanced$/).locator(".settings-field").filter({ hasText: "Run WorkflowTemplate (ref)" }).locator("input");
  await expect(ref).toHaveValue("cluster-workflow-template-print-message");

  // The card is drawn from the settings, so renaming the ref renames the card.
  await ref.fill("print-it-somewhere-else");
  await expect(card.locator(".wf-node-name")).toHaveText("print-it-somewhere-else");
});

test("the exit handler is picked from the workflow's templates and shows its YAML", async ({ page }) => {
  await importExample(page, "exit-handlers.yaml");
  await openWorkflowAdvanced(page);
  const lifecycle = section(page, /^Lifecycle$/);
  const exit = lifecycle.getByLabel("Exit handler template");
  await expect(exit).toHaveValue("exit-handler");
  await expect(exit.locator("option")).toHaveText(["None", "celebrate", "cry", "exit-handler", "send-email"]);

  await lifecycle.getByText("Show exit-handler's YAML").click();
  await expect(lifecycle.locator(".raw-detail pre")).toContainText("name: notify");

  await exit.selectOption("celebrate");
  await lifecycle.getByText("Show celebrate's YAML").click();
  await expect(lifecycle.locator(".raw-detail pre")).toContainText("echo hooray!");
});

test("the validity banner names the step and takes you to it", async ({ page }) => {
  await openBlank(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await pickItem(page, "Manually").click();
  const trigger = page.locator(".react-flow__node").last();
  await trigger.click();
  await trigger.locator(".wf-node-add").click();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();

  // Name the step, then empty the field the banner will ask for.
  await page.locator(".react-flow__node").last().click();
  const panel = page.locator("aside.inspector");
  await panel.locator(".node-name-field input").fill("deploy");
  await panel.locator("#root_image").fill("");
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  await expect(panel.locator(".node-name-field")).toHaveCount(0);

  await page.locator(".canvas-validity").click();
  const banner = page.locator(".run-error-banner");
  await expect(banner).toContainText('Add image to the "deploy" step.');
  await banner.getByRole("button", { name: "Show step" }).click();
  await expect(panel.locator(".node-name-field input")).toHaveValue("deploy");
  await expect(page.locator(".react-flow__node.selected")).toContainText("deploy");
});
