import { expect, type Locator, type Page } from "@playwright/test";

// Shared by the accessibility specs (target-size, focus-ring, dialog-focus,
// run-contrast, params-row, theme-toggle). No dependency: the colour maths is WCAG 2.x
// relative luminance, and the in-page half reads the browser's own computed colours.

export const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
] as const;
export const THEMES = ["light", "dark"] as const;
export type Theme = (typeof THEMES)[number];

function channels(css: string): [number, number, number] {
  const m = /rgba?\(\s*([\d.]+)[ ,]+([\d.]+)[ ,]+([\d.]+)/.exec(css);
  if (!m) throw new Error(`not an rgb() colour: ${css}`);
  return [Number(m[1]), Number(m[2]), Number(m[3])];
}

function luminance([r, g, b]: [number, number, number]): number {
  const lin = (v: number) => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

/** WCAG contrast ratio of two opaque rgb() strings. */
export function contrast(fg: string, bg: string): number {
  const a = luminance(channels(fg));
  const b = luminance(channels(bg));
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}

/** boundingBox() that throws when the element has none. */
export async function box(l: Locator) {
  const b = await l.boundingBox();
  if (!b) throw new Error(`no box for ${l}`);
  return b;
}

/**
 * Skips onboarding and pins the theme before the first paint (the key the boot script
 * in app/layout reads), and installs window.__a11y for the in-page measurements.
 */
export async function prepare(page: Page, theme: Theme, vp: { width: number; height: number }) {
  await page.setViewportSize(vp);
  await page.addInitScript((t: string) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
    localStorage.setItem("wf-theme", t);
  }, theme);
  await page.addInitScript({ content: PAGE_JS });
}

export async function openEditor(page: Page) {
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// window.__a11y: effectiveBg composites every non-transparent background-color up to
// html (node tints are color-mix over the surface); effectiveFg applies the opacity of
// the element and its ancestors over that. Colours of any CSS syntax are read through a
// 1px canvas, so color-mix() results need no parser of their own.
const PAGE_JS = `
(() => {
  const cv = document.createElement("canvas");
  cv.width = cv.height = 1;
  const cx = cv.getContext("2d", { willReadFrequently: true });
  const parse = (css) => {
    cx.clearRect(0, 0, 1, 1);
    cx.fillStyle = "#000";
    cx.fillStyle = css;
    cx.fillRect(0, 0, 1, 1);
    const d = cx.getImageData(0, 0, 1, 1).data;
    return [d[0], d[1], d[2], d[3] / 255];
  };
  const over = (top, under) => {
    const a = top[3];
    return [0, 1, 2].map((i) => top[i] * a + under[i] * (1 - a)).concat([1]);
  };
  const lum = (c) => {
    const f = (v) => { const s = v / 255; return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4); };
    return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]);
  };
  const ratio = (a, b) => {
    const x = lum(a), y = lum(b);
    return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
  };
  const effectiveBg = (el) => {
    const layers = [];
    for (let e = el; e; e = e.parentElement) {
      const c = parse(getComputedStyle(e).backgroundColor);
      if (c[3] > 0) layers.push(c);
      if (c[3] === 1) break;
    }
    let acc = [255, 255, 255, 1];
    for (let i = layers.length - 1; i >= 0; i--) acc = over(layers[i], acc);
    return acc;
  };
  const effectiveFg = (el) => {
    let op = 1;
    for (let e = el; e; e = e.parentElement) op *= Number(getComputedStyle(e).opacity);
    const c = parse(getComputedStyle(el).color);
    return over([c[0], c[1], c[2], c[3] * op], effectiveBg(el));
  };
  const label = (el) => {
    const cls = typeof el.className === "string" ? el.className.trim().split(/\\s+/).join(".") : "";
    return el.tagName.toLowerCase() + (cls ? "." + cls : "");
  };
  // Every descendant of root (and root) with a direct, non-blank text node.
  const textContrast = (root) => {
    const out = [];
    const els = [root, ...root.querySelectorAll("*")];
    for (const el of els) {
      const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
      if (!own) continue;
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0 || getComputedStyle(el).visibility === "hidden") continue;
      const bg = effectiveBg(el);
      const fg = effectiveFg(el);
      out.push({ el: label(el), text: el.textContent.trim().slice(0, 24), ratio: ratio(fg, bg) });
    }
    return out;
  };
  window.__a11y = { parse, over, ratio, effectiveBg, effectiveFg, textContrast, label };
})();
`;
