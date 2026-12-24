import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";

// F06: every focus stop shows a ring of at least 2px at 3:1 against what it sits on,
// pointer focus shows none, and no ring is cut by a clipping parent.

type Stop = { what: string; style: string; width: number; ratio: number };

// The ring of the focused element and its contrast against the parent's effective fill.
async function stop(page: Page): Promise<Stop> {
  return page.evaluate(() => {
    const a = (window as any).__a11y;
    const el = document.activeElement as HTMLElement;
    const cs = getComputedStyle(el);
    const bg = a.effectiveBg(el.parentElement ?? el);
    const c = a.parse(cs.outlineColor);
    return {
      what: a.label(el),
      style: cs.outlineStyle,
      width: parseFloat(cs.outlineWidth),
      ratio: a.ratio(a.over(c, bg), bg),
    };
  });
}

function faults(stops: Stop[]): string[] {
  return stops
    .filter((s) => s.style === "none" || s.width < 2 || s.ratio < 3)
    .map((s) => `${s.what}: ${s.style} ${s.width}px ${s.ratio.toFixed(2)}:1`);
}

async function tabStops(page: Page, n: number): Promise<Stop[]> {
  const out: Stop[] = [];
  for (let i = 0; i < n; i++) {
    await page.keyboard.press("Tab");
    out.push(await stop(page));
  }
  return out;
}

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test.describe(`${theme} ${vp.width}x${vp.height}`, () => {
      test.beforeEach(async ({ page }) => {
        await prepare(page, theme, vp);
        await openEditor(page);
      });

      test("the first 15 stops of the empty editor show a ring", async ({ page }) => {
        expect(faults(await tabStops(page, 15))).toEqual([]);
      });

      test("five stops with a step selected show a ring", async ({ page }) => {
        await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
        await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
        await page.locator(".wf-node").click();
        await page.locator(".wf-node").focus();
        expect(faults(await tabStops(page, 5))).toEqual([]);
      });

      test("a mouse click leaves no ring", async ({ page }) => {
        const btn = page.getByRole("button", { name: "Account menu" });
        await btn.click();
        const ring = await btn.evaluate((el) => ({
          visible: el.matches(":focus-visible"),
          style: getComputedStyle(el).outlineStyle,
        }));
        expect(ring).toEqual({ visible: false, style: "none" });
      });

      test("the canvas controls take an inset ring their pill cannot clip", async ({ page }) => {

        await openEditor(page);

        const t = page.locator(".react-flow__controls-button").first();

        await page.keyboard.press("Shift");

        await t.focus();

        const ring = await t.evaluate((el) => {

          const cs = getComputedStyle(el);

          return [cs.outlineStyle, cs.outlineWidth, cs.outlineOffset];

        });

        expect(ring).toEqual(["solid", "2px", "-2px"]);

      });


      test("a ring is never cut by the clipping parent", async ({ page }) => {
        await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
        await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
        await page.locator(".wf-node").click();
        const targets = [
          page.locator(".insp-section-head").first(),
          page.locator(".inspector .tabs button").first(),
        ];
        for (const t of targets) {
          await expect(t).toBeVisible();
          await page.keyboard.press("Shift");
          await t.focus();
          // The controls ease their outline, so read it once it has settled.
          await t.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
          const cut = await t.evaluate((el) => {
            const cs = getComputedStyle(el);
            const grow = Math.max(0, parseFloat(cs.outlineWidth) + parseFloat(cs.outlineOffset));
            const r = el.getBoundingClientRect();
            const ring = { l: r.left - grow, t: r.top - grow, r: r.right + grow, b: r.bottom + grow };
            for (let p = el.parentElement; p; p = p.parentElement) {
              const o = getComputedStyle(p);
              if (o.overflowX === "visible" && o.overflowY === "visible") continue;
              const pr = p.getBoundingClientRect();
              const x = o.overflowX !== "visible";
              const y = o.overflowY !== "visible";
              if ((x && (ring.l < pr.left - 0.5 || ring.r > pr.right + 0.5)) || (y && (ring.t < pr.top - 0.5 || ring.b > pr.bottom + 0.5))) {
                return `${el.className} ring ${JSON.stringify(ring)} leaves ${p.className} ${JSON.stringify([pr.left, pr.top, pr.right, pr.bottom])}`;
              }
              return "";
            }
            return "";
          });
          expect(cut).toBe("");
        }
      });
    });
  }
}
