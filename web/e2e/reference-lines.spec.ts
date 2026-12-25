// A step whose expression reads another step's output gets a dotted line from
// that step, drawn off the text and never saved. A reference to a step that
// doesn't run first is marked, and its problem offers to make it run first.
import { readFileSync } from "node:fs";
import { openSection } from "./support/inspector";
import { fileURLToPath } from "node:url";
import { test, expect, type Page } from "@playwright/test";
import { expressionScope } from "../src/expressionScope";
import { variables } from "../src/expressionWords";
import type { RFEdge, RFNode } from "../src/graph";

const UPSTREAM = fileURLToPath(new URL("../../corpus/upstream/", import.meta.url));

async function importYaml(page: Page, yaml: string) {
  page.on("dialog", (d) => d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

const reads = (depends: string) => `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata: {name: reads-a}
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - {name: a, template: say}
      - {name: b, template: say, ${depends}when: "{{tasks.a.outputs.result}} == hi"}
  - name: say
    script: {image: alpine:3.20, command: [sh], source: echo hi}
`;

const refLines = (page: Page) => page.locator(".react-flow__edge.wf-edge-ref");

async function workflowYaml(page: Page) {
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  if (!(await page.locator(".yaml-drawer").isVisible())) {
    await page.getByRole("button", { name: "YAML", exact: true }).click();
  }
  return page.locator(".yaml-drawer .cm-content");
}

test("a reference to an upstream step draws a dotted line beside its edge", async ({ page }, testInfo) => {
  await importYaml(page, reads("depends: a, "));
  await expect(page.locator(".react-flow__edge.wf-edge-control")).toHaveCount(1);
  const line = refLines(page);
  await expect(line).toHaveCount(1);
  await expect(line).not.toHaveClass(/wf-edge-ref-late/);
  await expect(line.locator("title")).toHaveText("b reads a in:\nOnly run this when: {{tasks.a.outputs.result}} == hi");
  await page.locator(".react-flow").screenshot({ path: testInfo.outputPath("reference-line.png") });

  await expect(await workflowYaml(page)).toContainText("depends: a");
});

test("a reference to a step that doesn't run first offers to run after it", async ({ page }, testInfo) => {
  await importYaml(page, reads(""));
  await expect(page.locator(".react-flow__edge.wf-edge-control")).toHaveCount(0);
  await expect(refLines(page)).toHaveClass(/wf-edge-ref-late/);
  await expect(refLines(page).locator("title")).toContainText("b reads a, which doesn't run first");
  await page.locator(".react-flow").screenshot({ path: testInfo.outputPath("reference-line-late.png") });

  await page.locator('.react-flow__node[data-id="b"]').click();
  const when = page
    .locator("aside.inspector .insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: "Only run this when…" }) });
  await openSection(page, /^Only run this when/);
  await expect(when.locator(".expr-error")).toContainText("The step 'a' doesn't finish before this one");
  await when.getByRole("button", { name: "Run after a" }).click();

  await expect(page.locator(".react-flow__edge.wf-edge-control")).toHaveCount(1);
  await expect(when.locator(".expr-error")).toHaveCount(0);
  await expect(refLines(page)).not.toHaveClass(/wf-edge-ref-late/);
  await expect(await workflowYaml(page)).toContainText("depends: a");
});

test("an imported workflow's references are drawn", async ({ page }) => {
  await importYaml(page, readFileSync(UPSTREAM + "dag-conditional-parameters.yaml", "utf8"));
  const lines = refLines(page);
  await expect(lines).toHaveCount(2);
  await expect(lines.locator("title")).toHaveText([
    "heads reads flip-coin in:\nOnly run this when: {{tasks.flip-coin.outputs.result}} == heads",
    "tails reads flip-coin in:\nOnly run this when: {{tasks.flip-coin.outputs.result}} == tails",
  ]);
});

// No browser: a step's when runs before the step, so a wire into it is read through its source.
test("a wire into a step is offered under the output feeding it", () => {
  const port = (name: string) => ({ name, type: "parameter" as const });
  const nodes: RFNode[] = [
    { id: "A", type: "workflow", position: { x: 0, y: 0 }, data: { typeId: "run-script", label: "A", ports: { inputs: [], outputs: [port("x")] }, config: {} } },
    { id: "B", type: "workflow", position: { x: 0, y: 0 }, data: { typeId: "run-script", label: "B", ports: { inputs: [port("p")], outputs: [] }, config: {} } },
  ];
  const edges: RFEdge[] = [{ id: "e", source: "A", target: "B", sourceHandle: "out:x", targetHandle: "in:p", data: { kind: "data" } }];
  const scope = expressionScope("B", nodes, edges, []);
  expect(scope.ports).toEqual({ p: "tasks.A.outputs.parameters.x" });
  const offer = variables(scope, null, false).find((o) => o.label === "tasks.A.outputs.parameters.x");
  expect(offer?.detail).toBe("Output of A, wired into p");
});
