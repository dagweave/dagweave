import { test, expect } from "@playwright/test";
import { THEMES, VIEWPORTS, prepare } from "./a11y-helpers";
import { RUN_STEPS, card, runningCanvas } from "./a11y-run";

// F09: text on run states and on waiting steps reads at 4.5:1 or better, in both themes.
// The run backend is faked (a11y-run.ts) so a failed run and a waiting step are on screen.

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test.describe(`${theme} ${vp.width}x${vp.height}`, () => {
      test.beforeEach(async ({ page }) => {
        await prepare(page, theme, vp);
        await runningCanvas(page, { terminal: true });
      });

      test("every text node of every step in every phase reads at 4.5:1", async ({ page }) => {
        for (const id of RUN_STEPS) await expect(card(page, id)).toBeVisible();
        const faults = await page.evaluate(() => {
          const a = (window as any).__a11y;
          const out: string[] = [];
          for (const node of document.querySelectorAll(".wf-node")) {
            const phase = (node as HTMLElement).dataset.runPhase ?? "waiting";
            for (const t of a.textContrast(node)) {
              if (t.ratio < 4.5) out.push(`${phase} ${t.el} "${t.text}" ${t.ratio.toFixed(2)}`);
            }
          }
          return out;
        });
        expect(faults).toEqual([]);
      });

      test("the run rail's text reads at 4.5:1", async ({ page }) => {
        await expect(page.locator(".crr-cause-mark")).toBeVisible();
        const faults = await page.evaluate(() => {
          const a = (window as any).__a11y;
          return a
            .textContrast(document.querySelector(".canvas-run-rail"))
            .filter((t: { ratio: number }) => t.ratio < 4.5)
            .map((t: { el: string; text: string; ratio: number }) => `${t.el} "${t.text}" ${t.ratio.toFixed(2)}`);
        });
        expect(faults).toEqual([]);
      });

      test("a waiting step is not faded and is dashed; a running one is solid", async ({ page }) => {
        const waiting = card(page, "later");
        await expect(waiting).toHaveClass(/wf-node-waiting/);
        expect(await waiting.evaluate((el) => getComputedStyle(el).opacity)).toBe("1");
        expect(await waiting.evaluate((el) => getComputedStyle(el).borderStyle)).toBe("dashed");
        expect(await card(page, "going").evaluate((el) => getComputedStyle(el).borderStyle)).toBe("solid");
      });

      test("the waiting step's delete and add controls are at full opacity", async ({ page }) => {
        const product = await card(page, "later").evaluate((el) => {
          const out: number[] = [];
          for (const sel of [".wf-node-delete", ".wf-node-add"]) {
            let p = 1;
            for (let e = el.querySelector(sel) as HTMLElement | null; e; e = e.parentElement) {
              p *= Number(getComputedStyle(e).opacity);
            }
            out.push(p);
          }
          return out;
        });
        expect(product).toEqual([1, 1]);
      });

      test("a state tint is at most 12% of its colour", async ({ page }) => {
        const worst = await page.evaluate(() => {
          const a = (window as any).__a11y;
          const root = getComputedStyle(document.documentElement);
          const surface = a.parse(root.getPropertyValue("--surface-2"));
          const out: Record<string, number> = {};
          for (const [phase, token] of [
            ["FAILED", "--danger"],
            ["ERROR", "--danger"],
            ["RUNNING", "--accent"],
            ["SUCCEEDED", "--success"],
          ]) {
            const node = document.querySelector(`.wf-node[data-run-phase="${phase}"]`);
            if (!node) continue;
            const bg = a.effectiveBg(node);
            const tint = a.parse(root.getPropertyValue(token));
            // The share of the state colour in the card's fill, from its widest channel.
            let best = 0;
            let share = 0;
            for (let i = 0; i < 3; i++) {
              if (Math.abs(tint[i] - surface[i]) > best) {
                best = Math.abs(tint[i] - surface[i]);
                share = (surface[i] - bg[i]) / (surface[i] - tint[i]);
              }
            }
            out[phase] = share;
          }
          return out;
        });
        for (const [phase, share] of Object.entries(worst)) {
          expect(share, `${phase} tint share`).toBeLessThanOrEqual(0.12 + 0.02);
        }
      });

      test("the text tokens read at 4.5:1 on their 12% tints and on surface-3", async ({ page }) => {
        const faults = await page.evaluate(() => {
          const a = (window as any).__a11y;
          const root = getComputedStyle(document.documentElement);
          const get = (n: string) => a.parse(root.getPropertyValue(n));
          const out: string[] = [];
          for (const [text, fill] of [
            ["--danger-text", "--danger"],
            ["--warn-text", "--warn"],
            ["--success-text", "--success"],
            ["--accent-text", "--accent"],
          ]) {
            const fg = get(text);
            if (fg[3] === 0 || root.getPropertyValue(text).trim() === "") {
              out.push(`${text} is not defined`);
              continue;
            }
            const tint = get(fill);
            const bgs: [string, number[]][] = [["surface-3", get("--surface-3")]];
            for (const s of ["--surface", "--surface-2", "--surface-3"]) {
              bgs.push([`12% over ${s}`, a.over([tint[0], tint[1], tint[2], 0.12], get(s))]);
            }
            for (const [name, bg] of bgs) {
              const r = a.ratio(fg, bg);
              if (r < 4.5) out.push(`${text} on ${name} ${r.toFixed(2)}`);
            }
          }
          return out;
        });
        expect(faults).toEqual([]);
      });
    });
  }
}
