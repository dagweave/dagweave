import { test, expect, type Page } from "@playwright/test";

// Escape closes every modal. useDialog provides it; a modal that rolls a bare
// backdrop with onClick={onClose} would not.
//
// Escape is the visible half. The other half is why useDialog's backdrop
// is not a plain onClick: a drag that starts on text inside the modal and releases
// outside it lands a click on the backdrop, so selecting a stack trace would
// close the modal and throw away the scroll position and the selection.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function wfMenu(page: Page, label: string) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: label, exact: true }).click();
}

async function gear(page: Page, label: string) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: label, exact: true }).click();
}

const MODALS = [
  { name: "Workflows", open: (p: Page) => wfMenu(p, "Workflows"), backdrop: ".ws-overlay" },
  { name: "Import", open: (p: Page) => wfMenu(p, "Import") },
  { name: "Library", open: (p: Page) => wfMenu(p, "Library") },
  { name: "Clusters", open: (p: Page) => gear(p, "Clusters") },
  { name: "Triggers", open: (p: Page) => gear(p, "Triggers") },
];

for (const m of MODALS) {
  test(`${m.name} closes on Escape`, async ({ page }) => {
    await openBlank(page);
    await m.open(page);
    const backdrop = page.locator(m.backdrop ?? ".modal-backdrop");
    await expect(backdrop).toBeVisible();

    await page.keyboard.press("Escape");
    await expect(backdrop).toHaveCount(0);
  });
}

test("a drag that starts inside the modal and ends on the backdrop does not close it", async ({
  page,
}) => {
  await openBlank(page);
  await wfMenu(page, "Import");
  const backdrop = page.locator(".modal-backdrop");
  const panel = page.locator(".modal").first();
  await expect(panel).toBeVisible();

  // Press inside the panel, release well outside it. A plain onClick backdrop
  // treats that as a dismiss and would lose the modal while selecting text.
  const box = await panel.boundingBox();
  if (!box) throw new Error("the modal has no box to drag out of");
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width + 80, box.y + box.height / 2, { steps: 8 });
  await page.mouse.up();

  await expect(backdrop).toBeVisible();
});
