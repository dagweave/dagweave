import { test, expect } from "@playwright/test";
import { gridDraft } from "./support/canvas-draft";
import { THEMES, VIEWPORTS, contrast, openEditor, prepare } from "./a11y-helpers";

// The minimap is a graphic that carries information (where the cards are), so a card in
// it needs 3:1 against the map's surface, both inside the view and under the mask that
// dims what is outside it. It was 1.2:1 under a near-white mask in light.

type Rgba = [number, number, number, number];
const parse = (css: string): Rgba => {
  const m = /rgba?\(\s*([\d.]+)[ ,]+([\d.]+)[ ,]+([\d.]+)(?:[ ,/]+([\d.]+))?/.exec(css);
  if (!m) throw new Error("not an rgb colour: " + css);
  return [Number(m[1]), Number(m[2]), Number(m[3]), m[4] === undefined ? 1 : Number(m[4])];
};
const over = (f: Rgba, b: Rgba): string =>
  "rgb(" + [0, 1, 2].map((i) => Math.round(f[i] * f[3] + b[i] * (1 - f[3]))).join(",") + ")";

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test(`minimap cards stay readable (${theme} ${vp.width}x${vp.height})`, async ({ page }) => {
      await prepare(page, theme, vp);
      // The map shows past the cull threshold at any width (and from twelve cards in a wide pane).
      await page.addInitScript((d) => localStorage.setItem("dagweave:draft:v1", d), JSON.stringify(gridDraft(151)));
      await openEditor(page);
      await expect(page.locator(".react-flow__minimap-node").first()).toBeVisible();
      const c = await page.evaluate(() => {
        const get = (sel: string, prop: string) => getComputedStyle(document.querySelector(sel)!).getPropertyValue(prop);
        return {
          node: get(".react-flow__minimap-node", "fill"),
          mask: get(".react-flow__minimap-mask", "fill"),
          bg: getComputedStyle(document.querySelector(".react-flow__minimap")!).backgroundColor,
        };
      });
      const bg = parse(c.bg);
      const mask = parse(c.mask);
      const node = parse(c.node);
      const inView = contrast(over(node, bg), over(bg, [255, 255, 255, 1]));
      const dimmed = contrast(over(mask, parse(over(node, bg))), over(mask, bg));
      expect(inView, "card in view, " + c.node + " on " + c.bg).toBeGreaterThanOrEqual(3);
      expect(dimmed, "card under mask " + c.mask).toBeGreaterThanOrEqual(3);
    });
  }
}
