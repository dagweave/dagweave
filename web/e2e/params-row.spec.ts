import { test, expect, type Locator, type Page } from "@playwright/test";
import { VIEWPORTS, openEditor, prepare } from "./a11y-helpers";
import { openHeaderItem } from "./support/header";

// F14: a workflow parameter's row is two fixed lines (name, value, remove / Required,
// description), and Required is a 24px target whose box and word share a centre line.

async function oneParam(page: Page): Promise<Locator> {
  await openEditor(page);
  await openHeaderItem(page, "Workflow settings");
  const section = page
    .locator(".insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();
  const row = section.locator(".params-row").first();
  await expect(row.locator(".params-required")).toBeVisible();
  return row;
}

const rect = (l: Locator) =>
  l.evaluate((el) => {
    const r = el.getBoundingClientRect();
    return { x: r.x, y: r.y, w: r.width, h: r.height, right: r.right };
  });

for (const vp of VIEWPORTS) {
  test.describe(`${vp.width}x${vp.height}`, () => {
    test.beforeEach(async ({ page }) => {
      await prepare(page, "light", vp);
    });

    test("sizes: inputs 31 high, checkbox 16, label and remove 24", async ({ page }) => {
      const row = await oneParam(page);
      for (const sel of [".params-name", ".params-desc"]) {
        expect((await rect(row.locator(sel))).h, sel).toBeCloseTo(31, 0);
      }
      expect((await rect(row.locator("input").nth(1))).h).toBeCloseTo(31, 0);
      const box = await rect(row.getByRole("checkbox", { name: "Required" }));
      expect([box.w, box.h]).toEqual([16, 16]);
      expect((await rect(row.locator(".params-required"))).h).toBeGreaterThanOrEqual(24);
      const rm = await rect(row.getByRole("button", { name: "Remove parameter" }));
      expect([rm.w, rm.h]).toEqual([24, 24]);
      const text = await row.locator(".params-required").evaluate((label) => {
        const walker = document.createTreeWalker(label, NodeFilter.SHOW_TEXT);
        const n = walker.nextNode();
        const range = document.createRange();
        range.selectNodeContents(n!);
        const r = range.getBoundingClientRect();
        return r.top + r.height / 2;
      });
      expect(Math.abs(box.y + box.h / 2 - text), JSON.stringify({ box, text, label: await rect(row.locator(".params-required")), cs: await row.locator(".params-required").evaluate((l) => { const c = getComputedStyle(l); return [c.display, c.alignItems, c.lineHeight, c.paddingTop, c.height]; }) })).toBeLessThanOrEqual(1);
    });

    test("layout: three lines, every field wide enough to read, no overflow even with a long name", async ({ page }) => {
      const row = await oneParam(page);
      await row.locator(".params-name").fill("n".repeat(60));
      const name = await rect(row.locator(".params-name"));
      const value = await rect(row.locator("input").nth(1));
      const req = await rect(row.locator(".params-required"));
      const desc = await rect(row.locator(".params-desc"));
      const rm = await rect(row.getByRole("button", { name: "Remove parameter" }));
      // Line 1: name and Remove. Line 2: default value and Required. Line 3: description.
      expect(Math.abs(name.y + name.h / 2 - (rm.y + rm.h / 2))).toBeLessThanOrEqual(1);
      expect(Math.abs(value.y + value.h / 2 - (req.y + req.h / 2)), JSON.stringify({ value, req })).toBeLessThanOrEqual(1);
      expect(value.y).toBeGreaterThan(name.y + name.h - 1);
      expect(desc.y).toBeGreaterThan(value.y + value.h - 1);
      // The user problem: no field is squeezed, and the description is as wide as the name plus Remove.
      expect(value.w, "default value").toBeGreaterThanOrEqual(110);
      expect(name.w, "name").toBeGreaterThanOrEqual(110);
      expect(Math.abs(desc.x - name.x)).toBeLessThanOrEqual(1);
      expect(Math.abs(desc.right - rm.right)).toBeLessThanOrEqual(1);
      expect(desc.w, "description").toBeGreaterThanOrEqual(name.w);
      const tops = await row.evaluate((el) => {
        const centres = [...el.querySelectorAll(":scope > input, :scope > button, :scope > label")]
          .map((c) => { const r = c.getBoundingClientRect(); return r.top + r.height / 2; })
          .sort((a, b) => a - b);
        return centres.filter((c, i) => i === 0 || c - centres[i - 1] > 3).length;
      });
      expect(tops).toBe(3);
      expect(await row.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    });

    test("keyboard: the word toggles it, Space toggles it, DOM order is visual order", async ({ page }) => {
      const row = await oneParam(page);
      const check = row.getByRole("checkbox", { name: "Required" });
      await row.locator(".params-required").getByText("Required").click();
      await expect(check).toBeChecked();
      await check.focus();
      await page.keyboard.press("Space");
      await expect(check).not.toBeChecked();
      const order = await row.evaluate((el) =>
        [...el.querySelectorAll("input, button")].map((c) =>
          c.classList.contains("params-name") ? "name"
          : c.classList.contains("params-desc") ? "description"
          : c.getAttribute("type") === "checkbox" ? "required"
          : (c.getAttribute("aria-label") ?? "").startsWith("Remove") ? "remove"
          : "default",
        ),
      );
      expect(order).toEqual(["name", "remove", "default", "required", "description"]);
    });

    test("other parameter rows keep their flex layout", async ({ page }) => {
      await openEditor(page);
      await openHeaderItem(page, "Workflow settings");
      const displays = await page.$$eval(".params-row:not(:has(.params-required))", (els) =>
        els.map((e) => getComputedStyle(e).display),
      );
      for (const d of displays) expect(d).toBe("flex");
    });
  });
}

test("Enter on Remove removes the row and focuses the next row's name, then Add parameter", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  const first = await oneParam(page);
  const section = page
    .locator(".insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();
  const names = section.locator(".params-name");
  await expect(names.nth(1)).toBeFocused();
  await names.nth(0).fill("alpha");
  await names.nth(1).fill("beta");
  await first.getByRole("button", { name: "Remove parameter" }).focus();
  await page.keyboard.press("Enter");
  await expect(names).toHaveCount(1);
  await expect(names.first()).toHaveValue("beta");
  await expect(names.first()).toBeFocused();
  await section.getByRole("button", { name: "Remove parameter" }).focus();
  await page.keyboard.press("Enter");
  await expect(names).toHaveCount(0);
  await expect(section.getByRole("button", { name: "Add parameter", exact: true })).toBeFocused();
});

test("Add parameter puts the cursor in the new name box", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  await oneParam(page);
  const section = page
    .locator(".insp-section")
    .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();
  await expect(section.locator(".params-row--param .params-name").nth(1)).toBeFocused();
});
