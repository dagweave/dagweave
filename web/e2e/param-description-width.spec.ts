import { test, expect } from "@playwright/test";

// The description field on a workflow parameter is identified only by its own
// placeholder, "description (optional)". In the Inspector's narrow panel the name
// takes 28%, the value takes its share, and Required refuses to shrink, so the
// description absorbs what is left. With min-width 0 that is about 35 pixels: a
// blank square with no label, no placeholder anybody can read, and nothing to say
// what it is for.
//
// The floor here is what it takes to read enough of the placeholder to know the
// field is a description, not what it takes to read all of it.
test("a parameter's description field is wide enough to name itself", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflow settings", exact: true })
    .click();

  const section = page
    .locator(".insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();

  // A typical name reads in full and does not scroll inside its box.
  const name = section.locator(".params-name").first();
  await name.fill("target-environment");
  expect(await name.evaluate((el: HTMLInputElement) => el.scrollWidth <= el.clientWidth)).toBe(true);

  const desc = section.locator(".params-desc").first();
  await expect(desc).toBeVisible();
  const box = await desc.boundingBox();
  expect(box, "the description input should be laid out").not.toBeNull();
  expect(
    Math.round(box!.width),
    "description input collapsed to an unlabelled square",
  ).toBeGreaterThanOrEqual(90);
});
