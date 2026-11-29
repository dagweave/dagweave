import { test, expect, type Page } from "@playwright/test";

// Who owns Delete and Backspace. React Flow binds them to `document`, so the
// canvas hears them through a modal and with the caret in a text field. Opening
// a subflow drill-in leaves the drilled-into node selected on the main
// canvas, and the modal renders only while that node exists, so one Backspace
// would take both. A fix that stops listening cures that and breaks ordinary
// deletion, so both halves are counted here, off the live DOM.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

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
  await expect(modal).toHaveCount(0);
}

async function loadExample(page: Page, match: string) {
  const yaml = await page.evaluate(async (want: string) => {
    const res = await fetch("/api/examples");
    const list = (await res.json()) as { name: string; yaml: string }[];
    return list.find((e) => e.name.toLowerCase().includes(want))?.yaml ?? null;
  }, match.toLowerCase());
  if (!yaml) throw new Error(`no example matching "${match}"`);
  await importToCanvas(page, yaml);
}

// A nothing-happened check can't await a change, so wait out the frame it would land in.
async function settle(page: Page) {
  await page.evaluate(
    () =>
      new Promise((r) =>
        requestAnimationFrame(() => requestAnimationFrame(() => r(null))),
      ),
  );
}

// The outer canvas only: the drill-in modal renders React Flow nodes of its own.
const outerNodes = (page: Page) => page.locator(".canvas-wrap .react-flow__node");
const outerSelected = (page: Page) =>
  page.locator(".canvas-wrap .react-flow__node.selected");

async function counts(page: Page, when: string) {
  const nodes = await outerNodes(page).count();
  const selected = await outerSelected(page).count();
  const modal = await page.locator(".subflow-modal").count();
  console.log(
    `outer node count ${when} = ${nodes}\nouter selected ${when} = ${selected}\nmodal mounted ${when} = ${modal > 0}`,
  );
  return { nodes, selected, modal: modal > 0 };
}

// recursive-for-loop imports as one raw node, so a stray delete is unmissable.
async function openDrillIn(page: Page) {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  await page
    .locator("#sec-raw-children")
    .getByRole("button", { name: /Open as canvas/ })
    .click();
  await expect(page.locator(".subflow-modal")).toBeVisible();
}

for (const key of ["Delete", "Backspace"]) {
  test(`a drill-in modal keeps ${key} off the canvas behind it`, async ({
    page,
  }) => {
    await openDrillIn(page);
    // Selecting the node is what opened the modal, so the keypress has a target.
    const before = await counts(page, `before ${key}`);
    expect(before.nodes).toBe(1);
    expect(before.selected).toBe(1);
    expect(before.modal).toBe(true);

    // Click a step in the modal, the way anyone reading the nested graph would.
    await page
      .locator(".subflow-modal .react-flow__node", {
        hasText: "iterate-counter",
      })
      .first()
      .click();
    await page.keyboard.press(key);
    await settle(page);

    const after = await counts(page, `after ${key}`);
    expect(after.nodes).toBe(1);
    expect(after.modal).toBe(true);
  });
}

test("with no modal open Delete still removes the selected node", async ({
  page,
}) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  const before = await counts(page, "before Delete");
  expect(before.nodes).toBe(1);
  expect(before.selected).toBe(1);

  await page.keyboard.press("Delete");
  await expect(outerNodes(page)).toHaveCount(0);
  await counts(page, "after Delete");
});

test("with no modal open Backspace still removes the selected node", async ({
  page,
}) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  const before = await counts(page, "before Backspace");
  expect(before.nodes).toBe(1);

  await page.keyboard.press("Backspace");
  await expect(outerNodes(page)).toHaveCount(0);
  await counts(page, "after Backspace");
});

test("Backspace in a drill-in text field edits the text, not the canvas", async ({
  page,
}) => {
  await openDrillIn(page);
  await page
    .locator(".subflow-modal .react-flow__node", { hasText: "iterate-counter" })
    .first()
    .click();
  // An argument field: people type here with a node still selected out on the canvas.
  const arg = page.locator(".subflow-modal .subflow-arg input").first();
  await expect(arg).toBeVisible();
  await arg.fill("12");
  await arg.press("Backspace");
  await settle(page);
  await expect(arg).toHaveValue("1");

  const after = await counts(page, "after Backspace in modal field");
  expect(after.nodes).toBe(1);
  expect(after.modal).toBe(true);
});

test("Backspace in a canvas-side text field edits the text, not the canvas", async ({
  page,
}) => {
  // No modal, so the overlay guard cannot help; only React Flow's own input check.
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  await expect(outerSelected(page)).toHaveCount(1);

  const when = page.locator("#sec-raw-children .raw-child-when").first();
  await when.fill("abc");
  await when.press("Backspace");
  await settle(page);
  await expect(when).toHaveValue("ab");
  const afterInspector = await counts(page, "after Backspace in inspector field");
  expect(afterInspector.nodes).toBe(1);

  // The workflow name: the field most likely to be typed in with a node selected.
  const nameField = page.locator(".name-input");
  await nameField.fill("renamed");
  await nameField.press("Backspace");
  await settle(page);
  await expect(nameField).toHaveValue("rename");
  const afterName = await counts(page, "after Backspace in name field");
  expect(afterName.nodes).toBe(1);
});
