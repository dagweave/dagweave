// The expression builder on a step's `when`, withParam and depends fields, and
// the plain box plus its one-line check.
import { test, expect, type Page } from "@playwright/test";
import { openSection } from "./support/inspector";

const MANIFEST = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: expr-
spec:
  entrypoint: main
  arguments:
    parameters:
      - name: env
        value: prod
  templates:
    - name: main
      dag:
        tasks:
          - name: fetch
            template: fetch
          - name: report
            template: report
            depends: fetch
    - name: fetch
      container:
        image: alpine:3.20
        command: [sh, -c, "echo 3 > /tmp/count"]
      outputs:
        parameters:
          - name: count
            valueFrom:
              path: /tmp/count
    - name: report
      container:
        image: alpine:3.20
        command: [echo, hi]
`;

const RECURSIVE = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: loop-
spec:
  entrypoint: loop
  templates:
    - name: loop
      steps:
        - - name: flip
            template: flip
        - - name: again
            template: loop
            when: "{{steps.flip.outputs.result}} == tails"
    - name: flip
      script:
        image: python:alpine3.6
        command: [python]
        source: print("heads")
`;

const WHEN = "This step runs only if";

async function open(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(MANIFEST);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
  await page.locator(".wf-node").filter({ hasText: "report" }).first().click();
}

async function openBuilder(page: Page, label = WHEN) {
  if (label === WHEN) await openSection(page, /^Only run this when/);
  await page.getByRole("button", { name: `Open the builder for ${label}` }).click();
  const editor = page.getByRole("textbox", { name: label });
  await expect(editor).toHaveAttribute("contenteditable", "true");
  return editor;
}

async function typeInto(page: Page, editor: ReturnType<Page["getByRole"]>, text: string) {
  await editor.click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("Backspace");
  await page.keyboard.type(text);
}

test("autocomplete offers the outputs of the step before this one", async ({ page }) => {
  await open(page);
  const editor = await openBuilder(page);
  await typeInto(page, editor, "{{tasks.f");
  const list = page.locator(".cm-tooltip-autocomplete");
  await expect(list).toContainText("tasks.fetch.outputs.parameters.count");
  await expect(list).toContainText("tasks.fetch.outputs.result");
  await list.getByText("tasks.fetch.outputs.parameters.count").click();
  await page.keyboard.type("}} > 0");
  await expect(editor).toHaveText("{{tasks.fetch.outputs.parameters.count}} > 0");
  await expect(page.getByTestId("expr-argo")).toContainText(`when: "{{tasks.fetch.outputs.parameters.count}} > 0"`);
  await expect(page.locator(".expr-error")).toHaveCount(0);
});

test("a wrong output name is explained in a sentence under the field", async ({ page }) => {
  await open(page);
  const editor = await openBuilder(page);
  await typeInto(page, editor, "{{tasks.fetch.outputs.parameters.rows}} > 0");
  await expect(page.locator(".expr-error")).toHaveText(
    "The step 'fetch' has no output called 'rows'. Its outputs are: count.",
  );
  await expect(page.locator(".expr-problem")).toHaveText("tasks.fetch.outputs.parameters.rows");
  await typeInto(page, editor, '{{workflow.parameters.env}} == "prod');
  await expect(page.locator(".expr-error")).toHaveText("Missing closing quote.");
});

test("Try it runs the condition against sample values and says the type", async ({ page }) => {
  await open(page);
  const editor = await openBuilder(page);
  await typeInto(page, editor, "{{=asInt(tasks.fetch.outputs.parameters.count) > 2}}");
  await page.locator(".expr-try summary").click();
  await page
    .locator(".expr-try-value")
    .filter({ hasText: "tasks.fetch.outputs.parameters.count" })
    .locator("input")
    .fill("5");
  await page.locator(".expr-try-run").click();
  await expect(page.getByTestId("expr-result")).toContainText("Result: true");
  await expect(page.getByTestId("expr-result")).toContainText("(true or false)");

  await page.locator(".expr-try-value").filter({ hasText: "count" }).locator("input").fill("1");
  await page.locator(".expr-try-run").click();
  await expect(page.getByTestId("expr-result")).toContainText("Result: false");
});

test("Try it can start from the last run's real values", async ({ page }) => {
  await page.route(
    (url) => /^\/api\/workflows\/[^/]+\/runs$/.test(url.pathname),
    (route) => route.fulfill({ json: [{ id: "r1", workflowId: "w", connectorId: "c", phase: "SUCCEEDED" }] }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs/r1",
    (route) =>
      route.fulfill({
        json: {
          id: "r1",
          workflowId: "w",
          connectorId: "c",
          phase: "SUCCEEDED",
          finishedAt: "2026-09-20T10:00:00Z",
          params: { env: "prod" },
          outputs: { nodes: [{ nodeId: "n1", nodeName: "expr-abc.fetch", parameters: [{ name: "count", value: "7" }] }] },
        },
      }),
  );
  await open(page);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  const editor = await openBuilder(page);
  await typeInto(page, editor, "{{tasks.fetch.outputs.parameters.count}} > 5");
  await page.locator(".expr-try summary").click();
  await page.getByRole("button", { name: /Use values from the run on/ }).click();
  await expect(page.locator(".expr-try-value input")).toHaveValue("7");
  await page.locator(".expr-try-run").click();
  await expect(page.getByTestId("expr-result")).toContainText("Result: true");
  await expect(page.getByTestId("expr-result")).toContainText("Argo reads 7 > 5");
});

test("snippets fill in the patterns people get wrong, with this step's names", async ({ page }) => {
  await open(page);
  const editor = await openBuilder(page);
  await page.getByRole("button", { name: "Text to a number" }).click();
  await expect(editor).toHaveText("{{=asInt(tasks.fetch.outputs.result) > 10}}");
  await expect(page.locator(".expr-error")).toHaveCount(0);
  await page.getByRole("button", { name: "Compare an output" }).click();
  await expect(editor).toHaveText('{{tasks.fetch.outputs.parameters.count}} == "yes"');

  // The depends field has its own snippet: run whether fetch succeeded or was skipped.
  await openSection(page, /^Wait for/);
  await page.getByRole("combobox", { name: "Run this step after" }).selectOption({ label: "Something else (write an expression)" });
  const depends = await openBuilder(page, "Run this step after");
  await page.getByRole("button", { name: "Succeeded or skipped" }).click();
  await expect(depends).toHaveText("(fetch.Succeeded || fetch.Skipped)");
  await expect(page.getByTestId("expr-argo").last()).toContainText("depends: (fetch.Succeeded || fetch.Skipped)");
  await typeInto(page, depends, "fetch.Finished");
  await expect(page.locator(".expr-error")).toContainText("'Finished' isn't a result a step can have.");
});

test("the plain box still says when a field won't parse", async ({ page }) => {
  await open(page);
  await openSection(page, /^Only run this when/);
  const box = page.getByRole("textbox", { name: WHEN });
  await box.fill("{{tasks.fetch.outputs.parameters.rows}} > 0");
  await expect(page.locator(".expr-error")).toHaveText(
    "The step 'fetch' has no output called 'rows'. Its outputs are: count.",
  );
});

test("the builder reads the items typed for a loop, one per line", async ({ page }) => {
  await open(page);
  await openSection(page, /^Run this once per item/);
  await page.locator("#sec-loop select").selectOption("withItems");
  const editor = await openBuilder(page, "Items");
  await typeInto(page, editor, "{{workflow.parameters.env}}");
  await page.keyboard.press("Enter");
  await page.keyboard.type("staging");
  await expect(page.getByTestId("expr-argo")).toContainText("withItems:");
  await expect(page.getByTestId("expr-argo")).toContainText("- staging");
  await expect(page.locator(".expr-error")).toHaveCount(0);
  await typeInto(page, editor, "{{workflow.parameters.nope}}");
  await expect(page.locator(".expr-error")).toContainText("There's no workflow parameter called 'nope'.");
});

test("the builder reads a range's count, start and end", async ({ page }) => {
  await open(page);
  await openSection(page, /^Run this once per item/);
  await page.locator("#sec-loop select").selectOption("withSequence");
  const editor = await openBuilder(page, "Count");
  await typeInto(page, editor, "{{workflow.parameters.nope}}");
  await expect(page.locator(".expr-error")).toContainText("There's no workflow parameter called 'nope'.");
  await typeInto(page, editor, "3");
  await expect(page.locator(".expr-error")).toHaveCount(0);
  await expect(page.getByTestId("expr-argo")).toContainText("count:");
  await page.getByRole("button", { name: "Open the builder for Start" }).click();
  await page.getByRole("button", { name: "Open the builder for End" }).click();
});

test("a string setting on a step has the builder too", async ({ page }) => {
  await open(page);
  const editor = await openBuilder(page, "Image");
  await typeInto(page, editor, "{{workflow.parameters.nope}}");
  await expect(page.locator(".expr-error")).toContainText("There's no workflow parameter called 'nope'.");
});

test("each step of an imported sub-workflow has the builder on its when", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(RECURSIVE);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
  await page.locator(".wf-node").filter({ hasText: "loop" }).first().click();
  const editor = await openBuilder(page, "When again runs");
  await typeInto(page, editor, "{{steps.flip.outputs.result}} == heads");
  await expect(page.locator(".expr-error")).toHaveCount(0);
  await expect(page.getByTestId("expr-argo")).toContainText("when:");
});
