import { expect, type Locator, type Page } from "@playwright/test";

export const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
] as const;

// Same switch the app's theme toggle throws, applied after load.
export async function setTheme(page: Page, theme: "light" | "dark") {
  await page.evaluate((t) => document.documentElement.setAttribute("data-theme", t), theme);
}

export async function noHorizontalScroll(page: Page) {
  const over = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(over, "the page scrolls sideways").toBeLessThanOrEqual(0);
}

// WCAG contrast of an element's text against what is painted behind it: the first
// ancestor (or itself) with an opaque background, or white if none is.
export async function contrastOf(el: Locator, over?: Locator): Promise<number> {
  const bg = over ? await over.elementHandle() : null;
  return await el.evaluate((node, bgNode) => {
    const parse = (c: string): [number, number, number, number] => {
      const m = c.match(/rgba?\(([^)]+)\)/);
      if (m) {
        const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number);
        return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1];
      }
      const s = c.match(/color\(srgb ([^)]+)\)/);
      if (s) {
        const p = s[1].split(/[ /]+/).filter(Boolean).map(Number);
        return [p[0] * 255, p[1] * 255, p[2] * 255, p.length > 3 ? p[3] : 1];
      }
      return [0, 0, 0, 0];
    };
    const over = (top: number[], under: number[]) => {
      const a = top[3];
      return [0, 1, 2].map((i) => top[i] * a + under[i] * (1 - a)).concat([1]);
    };
    const lum = (c: number[]) => {
      const f = (v: number) => {
        const s = v / 255;
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
      };
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]);
    };
    let back: number[] = [255, 255, 255, 1];
    const chain: Element[] = [];
    for (let n: Element | null = (bgNode as Element | null) ?? node; n; n = n.parentElement) chain.push(n);
    for (const n of chain.reverse()) {
      const c = parse(getComputedStyle(n).backgroundColor);
      if (c[3] > 0) back = over(c, back);
    }
    const fg = over(parse(getComputedStyle(node).color), back);
    const [a, b] = [lum(fg), lum(back)].sort((x, y) => y - x);
    return (a + 0.05) / (b + 0.05);
  }, bg);
}
