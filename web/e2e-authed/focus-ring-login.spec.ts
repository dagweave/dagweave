import { test, expect } from "@playwright/test";

// F06: the login screen redeclares its own dark palette, so its focus ring needs its own
// token. Every stop shows a 2px ring at 3:1 or better against the screen, in either
// theme the editor might be set to.

for (const theme of ["light", "dark"]) {
  test(`the login screen's focus ring passes in ${theme}`, async ({ page }) => {
    await page.addInitScript((t: string) => localStorage.setItem("wf-theme", t), theme);
    await page.goto("/");
    await expect(page.locator(".auth-screen")).toBeVisible();
    const lum = (c: number[]) => {
      const f = (v: number) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4);
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]);
    };
    const faults: string[] = [];
    let stops = 0;
    for (let i = 0; i < 12; i++) {
      await page.keyboard.press("Tab");
      if (await page.evaluate(() => document.activeElement === document.body)) break;
      stops++;
      const s = await page.evaluate(() => {
        const el = document.activeElement as HTMLElement;
        const cs = getComputedStyle(el);
        const cv = document.createElement("canvas");
        cv.width = cv.height = 1;
        const cx = cv.getContext("2d")!;
        const px = (css: string) => {
          cx.clearRect(0, 0, 1, 1);
          cx.fillStyle = css;
          cx.fillRect(0, 0, 1, 1);
          return [...cx.getImageData(0, 0, 1, 1).data];
        };
        let bg = [255, 255, 255, 255];
        const screen = el.closest(".auth-screen") as HTMLElement;
        for (let e: HTMLElement | null = el.parentElement; e; e = e.parentElement) {
          const c = px(getComputedStyle(e).backgroundColor);
          if (c[3] === 255) { bg = c; break; }
          if (e === screen) { bg = px(getComputedStyle(e).getPropertyValue("--bg")); break; }
        }
        return { what: el.tagName + "." + el.className, style: cs.outlineStyle, width: parseFloat(cs.outlineWidth), ring: px(cs.outlineColor), bg };
      });
      const a = lum(s.ring);
      const b = lum(s.bg);
      const ratio = (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
      if (s.style === "none" || s.width < 2 || ratio < 3) faults.push(`${s.what} ${s.style} ${s.width}px ${ratio.toFixed(2)}`);
    }
    expect(stops).toBeGreaterThanOrEqual(3);
    expect(faults).toEqual([]);
  });
}
