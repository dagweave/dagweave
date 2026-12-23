import { expect, type Page } from "@playwright/test";

// A saved draft laid out on a grid of 320 x 200 flow px, six columns, written to
// localStorage before the app boots. The canvas fixture of the canvas specs.

export const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];

export type Box = { x: number; y: number; width: number; height: number };

export function gridDraft(n: number, name = "grid") {
  return {
    workflowId: "",
    name,
    nodes: Array.from({ length: n }, (_, i) => ({
      id: `n${i + 1}`,
      typeId: "git-checkout",
      config: { url: "https://github.com/acme/repo.git", ref: "main" },
      position: { x: (i % 6) * 320, y: Math.floor(i / 6) * 200 },
      label: `Step ${i + 1}`,
    })),
    edges: [],
  };
}

// onboarded: false leaves the first-run flag unset, so the tour opens on an empty canvas.
export async function seedDraft(page: Page, n: number, opts: { onboarded?: boolean } = {}) {
  const draft = n > 0 ? JSON.stringify(gridDraft(n)) : null;
  await page.addInitScript(
    ([d, onboarded]) => {
      if (onboarded) localStorage.setItem("dagweave:onboarded:v1", "1");
      if (d) localStorage.setItem("dagweave:draft:v1", d);
      else localStorage.removeItem("dagweave:draft:v1");
    },
    [draft, opts.onboarded !== false] as const,
  );
}

export async function viewportState(page: Page) {
  return page.evaluate(() => {
    const v = document.querySelector(".react-flow__viewport") as HTMLElement | null;
    const m = /translate\(\s*(-?[\d.e+-]+)px[, ]+\s*(-?[\d.e+-]+)px\s*\)\s*scale\(\s*([\d.e+-]+)/.exec(v?.style.transform ?? "");
    return m ? { x: +m[1], y: +m[2], scale: +m[3] } : { x: 0, y: 0, scale: 1 };
  });
}

// The viewport has stopped moving: the same transform on four reads in a row.
export async function settled(page: Page) {
  let prev = "";
  let same = 0;
  for (let i = 0; i < 80 && same < 4; i++) {
    const s = JSON.stringify(await viewportState(page));
    same = s === prev ? same + 1 : 0;
    prev = s;
    await page.waitForTimeout(60);
  }
  expect(same, "viewport never settled").toBeGreaterThanOrEqual(4);
}

// Open the app on a seeded draft and wait for its first fit.
export async function openGrid(page: Page, n: number, opts: { onboarded?: boolean } = {}) {
  await seedDraft(page, n, opts);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  if (n > 0) {
    await expect(page.locator(".react-flow__node").first()).toBeVisible();
    await expect.poll(async () => (await viewportState(page)).x !== 0 || (await viewportState(page)).scale !== 1).toBe(true);
  }
  await settled(page);
}

export async function paneInfo(page: Page) {
  return page.evaluate(() => {
    const el = document.querySelector(".canvas-wrap") as HTMLElement;
    const cs = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    const num = (p: string) => parseFloat(cs.getPropertyValue(p));
    return {
      box: { x: r.x, y: r.y, width: r.width, height: r.height },
      inset: num("--canvas-inset-top"),
      insetBottom: num("--canvas-inset-bottom"),
      notice: num("--notice-stack-h"),
      tour: num("--tour-h"),
    };
  });
}

export async function nodeBoxes(page: Page): Promise<Box[]> {
  return page.evaluate(() =>
    [...document.querySelectorAll(".react-flow__node")].map((n) => {
      const r = n.getBoundingClientRect();
      return { x: r.x, y: r.y, width: r.width, height: r.height };
    }),
  );
}

export function intersects(a: Box, b: Box) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

export async function box(page: Page, selector: string): Promise<Box> {
  const b = await page.locator(selector).first().boundingBox();
  expect(b, selector).not.toBeNull();
  return b!;
}

// Every node box inside the pane shrunk by the Fit padding. Cards are measured in whole CSS px and
// then scaled, so the tolerance is 2px.
export async function expectFitted(page: Page, nodes?: Box[]) {
  const info = await paneInfo(page);
  expect(Number.isFinite(info.inset), "--canvas-inset-top is a length").toBe(true);
  expect(Number.isFinite(info.insetBottom), "--canvas-inset-bottom is a length").toBe(true);
  const { box: p } = info;
  const top = p.y + info.inset + 24;
  const bottom = p.y + p.height - 24 - info.insetBottom;
  const left = p.x + 56;
  const right = p.x + p.width - 24;
  const boxes = nodes ?? (await nodeBoxes(page));
  expect(boxes.length).toBeGreaterThan(0);
  for (const b of boxes) {
    expect(b.y, "top").toBeGreaterThanOrEqual(top - 2);
    expect(b.y + b.height, "bottom").toBeLessThanOrEqual(bottom + 2);
    expect(b.x, "left").toBeGreaterThanOrEqual(left - 2);
    expect(b.x + b.width, "right").toBeLessThanOrEqual(right + 2);
  }
}

export async function clickFit(page: Page) {
  await page.getByRole("button", { name: "Fit View" }).click();
}
