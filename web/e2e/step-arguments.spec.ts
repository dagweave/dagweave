import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test, expect, type Page } from "@playwright/test";
import { openSection } from "./support/inspector";

// An imported step's own arguments: seen, edited and compiled. Also the inputs a
// step inside a subflow reads, which the expression check has to know about.

const UPSTREAM = fileURLToPath(new URL("../../corpus/upstream/", import.meta.url));

async function importExample(page: Page, file: string) {
  page.on("dialog", (d) => d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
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

const stepYaml = (page: Page) => page.locator("aside.inspector .yaml-preview .cm-content");
const wholeYaml = async (page: Page) => {
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  return page.locator(".yaml-drawer .cm-content");
};

test("a step's own arguments show, edit and reach its task in the YAML", async ({ page }) => {
  await importExample(page, "dag-diamond.yaml");
  await page.locator('.react-flow__node[data-id="B"]').click();

  const args = section(page, /^Arguments$/);
  await expect(args.locator(".params-name")).toHaveValue("message");
  const value = args.getByLabel("Value of message", { exact: true });
  await expect(value).toHaveValue("B");

  // The step YAML keeps the task, which is where the argument lives.
  await openSection(page, /^YAML$/);
  await expect(stepYaml(page)).toContainText("task:");
  await expect(stepYaml(page)).toContainText("value: B");

  await value.fill("hello from B");
  await openSection(page, /^YAML$/);
  await expect(stepYaml(page)).toContainText("value: hello from B");

  // Only B changed: the whole workflow still passes A its own value.
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  const whole = await wholeYaml(page);
  await expect(whole).toContainText("value: hello from B");
  await expect(whole).toContainText("value: A");
});

test("a step calling a WorkflowTemplate Dagweave doesn't have shows what it calls and passes", async ({
  page,
}) => {
  await importExample(page, "workflow-template-dag.yaml");
  await page.locator('.react-flow__node[data-id="A"]').click();

  const calls = section(page, /^Calls$/);
  await expect(calls).toContainText("Runs print-message in the WorkflowTemplate workflow-template-print-message.");
  const value = section(page, /^Arguments$/).getByLabel("Value of message", { exact: true });
  await expect(value).toHaveValue("A");

  await openSection(page, /^About this step$/);
  const info = page.locator("aside.inspector .node-info");
  await expect(info).toContainText("workflow-template-print-message");
  await expect(info.locator(".node-info-args")).toContainText("value: A");
  await expect(page.getByText("Select a step to see its details.")).toHaveCount(0);

  await openSection(page, /^YAML$/);
  await expect(stepYaml(page)).toContainText("templateRef:");
  await expect(stepYaml(page)).toContainText("name: workflow-template-print-message");
  await expect(stepYaml(page)).not.toContainText("# empty workflow");

  await value.fill("edited");
  await openSection(page, /^YAML$/);
  await expect(stepYaml(page)).toContainText("value: edited");
});

test("a step inside a subflow can read the subflow's inputs", async ({ page }) => {
  await importExample(page, "dag-nested.yaml");
  await page.locator('.react-flow__node[data-id="A"]').locator(".wf-node-sub-open").click();
  await expect(page.locator(".drill-crumbs")).toBeVisible();

  // With nothing selected the panel says what the subflow takes.
  const inputs = section(page, "Inputs of nested-diamond");
  await expect(inputs.locator(".raw-child-name")).toHaveText(["message"]);

  await page.locator('.react-flow__node[data-id="B"]').click();
  const args = section(page, /^Arguments$/);
  await expect(args.getByLabel("Value of message", { exact: true })).toHaveValue("{{inputs.parameters.message}}B");

  // The check knows which inputs exist here: a wrong one is named, a right one passes.
  await openSection(page, /^Run this once per item/);
  const loop = section(page, "Run this once per item…");
  await loop.locator(".foreach-select").selectOption("withParam");
  const list = loop.getByLabel("List to repeat over", { exact: true });
  await list.fill("{{inputs.parameters.nope}}");
  await expect(loop.locator(".expr-error")).toContainText("This subflow has no input called 'nope'. Inputs: message.");
  await list.fill("{{inputs.parameters.message}}");
  await expect(loop.locator(".expr-error")).toHaveCount(0);
  await expect(args.locator(".expr-error")).toHaveCount(0);
});
