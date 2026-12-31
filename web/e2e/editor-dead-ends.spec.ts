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

test("Lifecycle and a search for fail say how failures are heard of and what an exit handler is", async ({ page }) => {
  await openBlank(page);
  await openWorkflowAdvanced(page);
  await page.locator("aside.inspector").getByPlaceholder(/search|filter/i).fill("fail");
  const lifecycle = section(page, /^Lifecycle$/);
  // This server has no sign-in, so it has no alerts pane to link to.
  await expect(lifecycle.getByTestId("run-failed-how")).toContainText("no sign-in");
  await expect(lifecycle.getByRole("link")).toHaveCount(0);
  await expect(lifecycle.getByTestId("exit-handler-what")).toContainText("onExit");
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
// Fan-in: a step with two upstream steps needs a second line into its top tab. The "+"
// below a step once sat over that tab, so the press started a drag of the whole node.
const FAN_IN = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: fan-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: t
          - name: b
            template: t
            depends: a
          - name: c
            template: t
            depends: a
    - name: t
      container:
        image: alpine:3.20
`;

async function openClean(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function importYaml(page: Page, yaml: string) {
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

const stepCard = (page: Page, name: string) =>
  page.locator(".wf-node").filter({ has: page.locator(".wf-node-name", { hasText: new RegExp("^" + name + "$") }) });

test.describe("fan-in at 1366x768", () => {
  test.use({ viewport: { width: 1366, height: 768 } });

  test("the pointer reaches the bottom tab of a hovered step, not the plus button", async ({ page }) => {
    await openClean(page);
    await importYaml(page, FAN_IN);
    const b = stepCard(page, "b");
    await b.hover();
    const box = (await b.locator(".handle.control-out").boundingBox())!;
    const hit = await page.evaluate(
      ([x, y]) => {
        const el = document.elementFromPoint(x, y);
        return { add: !!el?.closest(".wf-node-add"), handle: !!el?.closest(".handle.control-out") };
      },
      [box.x + box.width / 2, box.y + box.height / 2],
    );
    expect(hit).toEqual({ add: false, handle: true });
  });

  test("the plus button still opens the picker after it moved", async ({ page }) => {
    await openClean(page);
    await importYaml(page, FAN_IN);
    const b = stepCard(page, "b");
    await b.hover();
    await b.locator(".wf-node-add").click();
    await expect(page.locator(".node-picker")).toBeVisible();
  });

  test("dragging from a step's bottom tab to another step's top tab draws the line without moving the node", async ({ page }) => {
    await openClean(page);
    await importYaml(page, FAN_IN);
    const b = stepCard(page, "b");
    const c = stepCard(page, "c");
    const before = (await b.boundingBox())!;
    const edges = await page.locator(".react-flow__edge").count();
    await b.hover();
    const from = (await b.locator(".handle.control-out").boundingBox())!;
    const to = (await c.locator(".handle.control-in").boundingBox())!;
    await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
    await page.mouse.down();
    await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 12 });
    await page.mouse.up();
    await expect(page.locator(".react-flow__edge")).toHaveCount(edges + 1);
    const after = (await b.boundingBox())!;
    expect(after.x).toBeCloseTo(before.x, 0);
    expect(after.y).toBeCloseTo(before.y, 0);
  });

  test("typing an unwired step into Run this step after offers Connect, which draws the line and keeps focus in the field", async ({ page }) => {
    await openClean(page);
    await importYaml(page, FAN_IN);
    await stepCard(page, "c").click();
    await page.getByRole("combobox", { name: "Run this step after" }).selectOption({ label: "Something else (write an expression)" });
    const field = page.getByRole("textbox", { name: "Run this step after" });
    await field.fill("a && b");
    const connect = page.getByRole("button", { name: "Connect b" });
    await expect(connect).toBeVisible();
    const edges = await page.locator(".react-flow__edge").count();
    await connect.click();
    await expect(page.locator(".react-flow__edge")).toHaveCount(edges + 1);
    await expect(field).toBeFocused();
    await expect(connect).toHaveCount(0);
  });

  test("Connect on a step that already runs after this one says so and draws nothing", async ({ page }) => {
    await openClean(page);
    await importYaml(page, FAN_IN);
    // Wire b into c, then ask b to wait for c: c already runs after b.
    await stepCard(page, "c").click();
    await page.getByRole("combobox", { name: "Run this step after" }).selectOption({ label: "Something else (write an expression)" });
    await page.getByRole("textbox", { name: "Run this step after" }).fill("a && b");
    await page.getByRole("button", { name: "Connect b" }).click();
    await stepCard(page, "b").click();
    await page.getByRole("combobox", { name: "Run this step after" }).selectOption({ label: "Something else (write an expression)" });
    const field = page.getByRole("textbox", { name: "Run this step after" });
    await field.fill("a && c");
    const edges = await page.locator(".react-flow__edge").count();
    await page.getByRole("button", { name: "Connect c" }).click();
    await expect(page.getByText("c already runs after this step")).toBeVisible();
    await expect(page.locator(".react-flow__edge")).toHaveCount(edges);
  });
});

// Leaving a saved workflow that is still called "Untitled workflow": the guard offers a name.
// "Close" here is the breadcrumb, which goes to the list. The top-nav tab keeps the canvas.
const UNTITLED = "Untitled workflow";

async function savedUntitled(page: Page) {
  await openClean(page);
  await importYaml(page, FAN_IN);
  const nameInput = page.locator(".name-input");
  await nameInput.fill(UNTITLED);
  await nameInput.blur();
  await expect(page.locator(".tb-save")).toContainText("Saved");
}

const nameDialog = (page: Page) => page.getByRole("dialog", { name: "Name this workflow" });

const untitledRows = (page: Page) => page.locator(".ws-item").filter({ hasText: UNTITLED }).count();

test.describe("naming an untitled workflow on the way out", () => {
  test.use({ viewport: { width: 1366, height: 768 } });

  test("Close offers a name; Enter saves it and the list has that one row and no new untitled one", async ({ page }) => {
    await savedUntitled(page);
    await page.locator(".tb-crumb").click();
    const dialog = nameDialog(page);
    await expect(dialog).toBeVisible();
    const input = dialog.getByLabel("Workflow name");
    await expect(input).toBeFocused();
    const wanted = "named-" + Date.now();
    await input.fill(wanted);
    await page.keyboard.press("Enter");
    await expect(dialog).toHaveCount(0);
    await expect(page).toHaveURL(/\/workflows$/);
    await expect(page.locator(".ws-item").filter({ hasText: wanted })).toHaveCount(1);
    const stillUntitled = await untitledRows(page);
    await page.reload();
    await expect(page.locator(".ws-item").filter({ hasText: wanted })).toHaveCount(1);
    expect(await untitledRows(page)).toBe(stillUntitled);
  });

  test("Blank workflow offers the same name dialog, and a blank name cannot be saved", async ({ page }) => {
    await savedUntitled(page);
    await page.locator(".tb-new").click();
    await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Blank workflow", exact: true }).click();
    const dialog = nameDialog(page);
    await expect(dialog).toBeVisible();
    const save = dialog.getByRole("button", { name: "Save name" });
    await dialog.getByLabel("Workflow name").fill("   ");
    await expect(save).toBeDisabled();
    await dialog.getByLabel("Workflow name").fill("blank-" + Date.now());
    await expect(save).toBeEnabled();
    await save.click();
    await expect(dialog).toHaveCount(0);
    await expect(page.locator(".canvas-empty")).toBeVisible();
  });

  test("Leave untitled goes on and keeps the untitled row", async ({ page }) => {
    await savedUntitled(page);
    await page.locator(".tb-crumb").click();
    await nameDialog(page).getByRole("button", { name: "Leave untitled" }).click();
    await expect(nameDialog(page)).toHaveCount(0);
    await expect(page).toHaveURL(/\/workflows$/);
    expect(await untitledRows(page)).toBeGreaterThan(0);
  });

  test("Escape cancels and stays on the canvas", async ({ page }) => {
    await savedUntitled(page);
    await page.locator(".tb-crumb").click();
    await expect(nameDialog(page)).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(nameDialog(page)).toHaveCount(0);
    await expect(page.locator(".wf-node")).not.toHaveCount(0);
  });

  test("a refused rename keeps the dialog open with the reason, and Leave untitled still works", async ({ page }) => {
    await savedUntitled(page);
    await page.route(/\/api\/workflows\/[^/]+$/, (route) =>
      route.request().method() === "PUT" ? route.fulfill({ status: 403, json: { error: "read only token" } }) : route.fallback(),
    );
    await page.locator(".tb-crumb").click();
    const dialog = nameDialog(page);
    await dialog.getByLabel("Workflow name").fill("nope");
    await dialog.getByRole("button", { name: "Save name" }).click();
    await expect(dialog.getByRole("alert")).toContainText("Couldn't rename.");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Leave untitled" }).click();
    await expect(page).toHaveURL(/\/workflows$/);
  });

  test("the Workflows tab shows no dialog and keeps the canvas", async ({ page }) => {
    await savedUntitled(page);
    await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Workflows", exact: true }).click();
    await expect(page).toHaveURL(/\/workflows$/);
    await expect(nameDialog(page)).toHaveCount(0);
    await page.goBack();
    await expect(page.locator(".wf-node")).not.toHaveCount(0);
  });

  test("unsaved edits get the existing confirm, not the name dialog", async ({ page }) => {
    await page.route("**/api/workflows", (route) =>
      route.request().method() === "POST" ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fallback(),
    );
    await openClean(page);
    await importYaml(page, FAN_IN);
    await page.locator(".tb-crumb").click();
    await expect(page.getByRole("alertdialog", { name: "Close without saving?" })).toBeVisible();
    await expect(nameDialog(page)).toHaveCount(0);
  });
});
