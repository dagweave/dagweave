import { type Locator, type Page } from "@playwright/test";

// Open a collapsed inspector section by its title; a section already open is left alone.
export async function openSection(page: Page, title: string | RegExp) {
  const head = page
    .locator("aside.inspector .insp-section-head")
    .filter({ has: page.locator(".insp-section-title", { hasText: title }) })
    .first();
  if ((await head.getAttribute("aria-expanded")) === "false") await head.click();
}

// Open a section by its anchor id and hand it back. A workflow-level section sits under
// the Workflow tab's Advanced fold, which opens first when the section is not on screen.
export async function secOpen(page: Page, selector: string): Promise<Locator> {
  const section = page.locator(selector);
  await page.locator("aside.inspector .insp-section").first().waitFor();
  if ((await section.count()) === 0) {
    const fold = page
      .locator("aside.inspector .insp-section:not(#sec-advanced) > .insp-section-head")
      .filter({ has: page.locator(".insp-section-title", { hasText: /^Advanced$/ }) });
    if ((await fold.count()) && (await fold.first().getAttribute("aria-expanded")) === "false") {
      await fold.first().click();
    }
  }
  const head = section.locator("> .insp-section-head");
  if ((await head.count()) && (await head.getAttribute("aria-expanded")) === "false") await head.click();
  return section;
}

// Open the Workflow tab's Advanced fold, where the workflow-level settings live.
export async function openWorkflowAdvanced(page: Page) {
  await page.locator("aside.inspector .insp-section").first().waitFor();
  const fold = page
    .locator("aside.inspector .insp-section:not(#sec-advanced) > .insp-section-head")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Advanced$/ }) });
  if ((await fold.count()) && (await fold.first().getAttribute("aria-expanded")) === "false") {
    await fold.first().click();
  }
}
