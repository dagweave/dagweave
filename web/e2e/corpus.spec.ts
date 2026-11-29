import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test, expect, type Page } from "@playwright/test";

// Smoke test: load every bundled example through the real UI and assert it
// renders without crashing the canvas. The Go corpus test already proves
// decompile->compile round-trips; this catches the distinct frontend risk of
// fromIR throwing or React error-bounding on some shape.
//
// One test per example. Sharing one budget across all of them would let a single
// slow import blow the deadline, and Playwright would close the browser mid-loop
// and fail every remaining example against a dead page.

// Playwright builds its test list before any browser exists, so the examples are
// enumerated off disk instead of from GET /api/examples. Same bytes either way:
// the server embeds this directory (corpus/corpus.go).
const UPSTREAM = fileURLToPath(new URL("../../corpus/upstream/", import.meta.url));
const EXAMPLES = readdirSync(UPSTREAM)
  .filter((f) => f.endsWith(".yaml"))
  .sort();
if (EXAMPLES.length < 100) {
  throw new Error(`expected the vendored corpus, found ${EXAMPLES.length} examples in ${UPSTREAM}`);
}

// Examples that legitimately render an empty canvas: either they reference an
// external WorkflowTemplate (workflowTemplateRef) and carry no templates of their
// own, or they are a headless template library (WorkflowTemplate/ClusterWorkflow-
// Template definitions with no runnable entrypoint), so there is no node to draw.
// They must still import without crashing (the pageerror check covers that), but
// asserting a node on them is invalid. Keep this set tight; it is the exact list
// of 0-node corpus examples.
const NO_NODE_EXAMPLES = new Set<string>([
  "dag-inline-cronworkflow.yaml",
  // A headless ClusterWorkflowTemplate LIBRARY: it defines templates but has no
  // runnable workflow entrypoint to invoke, so there is genuinely nothing to render.
  "cluster-workflow-template-clustertemplates.yaml",
  // NOTE: the four workflowTemplateRef-invoking examples render a single
  // "WorkflowTemplate reference" node, so they are not
  // exempt: cluster/namespaced × bare/entrypoint-arg-passing.
]);

async function openBlank(page: Page) {
  page.on("dialog", (d) => d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// Paste a manifest into the Import modal's canvas mode; the modal closes only
// once the decompile has landed on the canvas.
async function importToCanvas(page: Page, yaml: string) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Import", exact: true })
    .click();
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  // An unsaved canvas asks once before it is replaced.
  const replace = modal.getByRole("button", { name: "Replace canvas", exact: true });
  await Promise.race([modal.waitFor({ state: "detached" }), replace.waitFor()]);
  if (await replace.isVisible()) await replace.click();
  await expect(modal).toHaveCount(0);
}

test.describe("bundled examples render on the canvas", () => {
  // One page for the file, not the per-test fixture: a context each costs 4x the suite.
  let page: Page;
  let pageErrors: string[] = [];

  test.beforeAll(async ({ browser }, testInfo) => {
    // browser.newPage() ignores the project's `use`, so baseURL has to be handed over.
    page = await browser.newPage({ baseURL: testInfo.project.use.baseURL });
    page.on("pageerror", (e) => pageErrors.push(String(e)));
    await openBlank(page);
  });

  test.afterAll(async () => {
    await page.close();
  });

  test.beforeEach(() => {
    pageErrors = [];
  });

  // An import that failed or timed out leaves its modal over the next example.
  test.afterEach(async () => {
    if (test.info().status === test.info().expectedStatus) return;
    await page
      .locator(".modal.code")
      .getByRole("button", { name: "Close" })
      .click({ timeout: 2000 })
      .catch(() => {});
  });

  for (const filename of EXAMPLES) {
    test(`renders ${filename}`, async () => {
      await importToCanvas(page, readFileSync(UPSTREAM + filename, "utf8"));

      // Every upstream example with templates of its own renders at least one node;
      // the ref-only examples (NO_NODE_EXAMPLES) legitimately render an empty canvas.
      if (!NO_NODE_EXAMPLES.has(filename)) {
        await expect(page.locator(".react-flow__node").first()).toBeVisible({ timeout: 8000 });
      }
      expect(pageErrors, `${filename} raised a page error`).toEqual([]);
    });
  }
});
