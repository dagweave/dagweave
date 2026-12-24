import { test, expect, type Page } from "@playwright/test";

// What the top bar owes a window too narrow for it: nothing in it may be taller
// than the bar, sit outside it, or paint over its neighbour.

async function savedCanvas(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".name-input").fill("e2e topbar width");
  // A config-free Suspend node is the cheapest canvas the autosave will persist.
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
  // The autosave flag is half of what can collide, so wait for it.
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await expect(page.locator(".status")).toHaveCount(0);
}

// What the whole page can say about itself: nothing wide enough to notice may
// finish past the right edge. Names the widest offenders instead of counting
// them, since a number does not say where to look.
async function pageSpill(page: Page): Promise<string> {
  return page.evaluate(() => {
    const d = document.documentElement;
    if (d.scrollWidth <= d.clientWidth) return "";
    const out: string[] = [];
    for (const el of Array.from(document.querySelectorAll("*"))) {
      const r = (el as HTMLElement).getBoundingClientRect();
      if (r.right > d.clientWidth + 1 && r.width > 40) {
        out.push(`${(el as HTMLElement).className || el.tagName} ends at ${Math.round(r.right)}`);
      }
    }
    return `${d.scrollWidth - d.clientWidth}px past the window: ${out.slice(0, 3).join("; ")}`;
  });
}

// Every complaint the bar can make about itself, read off the live boxes.
async function barFaults(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const faults: string[] = [];
    for (const bar of [...document.querySelectorAll(".topbar, .editorbar")] as HTMLElement[]) {
    const box = bar.getBoundingClientRect();
    if (bar.scrollWidth > bar.clientWidth) {
      faults.push(`the bar overflows by ${bar.scrollWidth - bar.clientWidth}px`);
    }
    for (const el of [...bar.children] as HTMLElement[]) {
      const name = el.className || el.tagName.toLowerCase();
      const r = el.getBoundingClientRect();
      if (r.height > box.height) {
        faults.push(`${name} is ${r.height}px tall in a ${box.height}px bar`);
      }
      const spills = el.scrollWidth > el.clientWidth;
      if (spills && getComputedStyle(el).overflowX === "visible") {
        faults.push(`${name} paints ${el.scrollWidth - el.clientWidth}px past its own box`);
      }
    }
    }
    return faults;
  });
}

test("the bar holds its controls from 1280px down to 800px", async ({
  page,
}) => {
  await savedCanvas(page);
  for (const width of [1280, 1072, 900, 800]) {
    await page.setViewportSize({ width, height: 670 });
    expect(await barFaults(page), `at ${width}px`).toEqual([]);
    // The bar is not the only thing that can stick out. A page wider than its own
    // window scrolls sideways, and these are laptop widths, not edge cases. Free to
    // ask for while the canvas is already built and resized.
    expect(await pageSpill(page), `the page at ${width}px`).toEqual("");
  }
});

test("a squeezed control clips itself rather than painting over its neighbour", async ({
  page,
}) => {
  await savedCanvas(page);
  for (const width of [700, 600, 520, 420]) {
    await page.setViewportSize({ width, height: 670 });
    const faults = await barFaults(page);
    // Past its floor the bar runs out of room. That is allowed; the rest is not.
    expect(
      faults.filter((f) => !f.startsWith("the bar overflows")),
      `at ${width}px`,
    ).toEqual([]);
  }
});
