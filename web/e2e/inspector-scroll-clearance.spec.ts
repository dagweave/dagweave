import { test, expect, type Page } from "@playwright/test";

// A section the inspector scrolls to must not land flush against the search row. The
// scripted jumps (the maximized section nav, and scrollIntoView on a section) put the
// section's top edge 0px from the search box's border; scroll-padding on the scroller
// leaves the same air above a jump target that the form has at rest.

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];

async function openNode(page: Page): Promise<void> {
  const name = `scroll-clearance-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: {
      name,
      kind: "WorkflowTemplate",
      nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }],
      edges: [],
    },
  });
  expect(res.ok()).toBe(true);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await page.locator(".react-flow__node").first().click();
  await expect(page.locator(".insp-search input")).toBeVisible();
}

// The distance from the scroller's top edge to a section, once the (smooth) scroll has stopped.
async function gapAfterSettle(page: Page, sel: string): Promise<number> {
  return page.evaluate(async (s) => {
    const body = document.querySelector(".insp-content .tab-body") as HTMLElement;
    const target = document.querySelector(s) as HTMLElement;
    let last = -1;
    let still = 0;
    while (still < 3) {
      await new Promise((r) => requestAnimationFrame(r));
      still = body.scrollTop === last ? still + 1 : 0;
      last = body.scrollTop;
    }
    return target.getBoundingClientRect().top - body.getBoundingClientRect().top;
  }, sel);
}

const token = (page: Page) =>
  page.evaluate(() => {
    const probe = document.createElement("div");
    probe.style.height = "var(--sp-5)";
    document.body.appendChild(probe);
    const px = getComputedStyle(probe).height;
    probe.remove();
    return px;
  });

for (const vp of VIEWPORTS) {
  test.describe(`${vp.width}x${vp.height}`, () => {
    test.use({ viewport: vp });

    test("the search row stays static and the scroller keeps scroll padding", async ({ page }) => {
      await openNode(page);
      expect(await page.locator(".insp-search").evaluate((e) => getComputedStyle(e).position)).toBe("static");
      const space = await token(page);
      const pad = await page.locator(".insp-content .tab-body").evaluate((e) => {
        const s = getComputedStyle(e);
        return [s.scrollPaddingTop, s.scrollPaddingBottom];
      });
      expect(pad).toEqual([space, space]);
    });

    test("a section jumped to from the bottom lands with air under the search row", async ({ page }) => {
      await openNode(page);
      const space = parseFloat(await token(page));
      const body = page.locator(".insp-content .tab-body");
      await body.evaluate((e) => e.scrollTo({ top: e.scrollHeight, behavior: "instant" }));
      await page.evaluate(() =>
        document.querySelector("#sec-identity")!.scrollIntoView({ behavior: "smooth", block: "start" }),
      );
      expect(Math.abs((await gapAfterSettle(page, "#sec-identity")) - space)).toBeLessThanOrEqual(1);
    });

    test("the maximized section nav lands each section with the same air", async ({ page }) => {
      await openNode(page);
      await page.getByRole("button", { name: "Maximize inspector" }).click();
      const space = parseFloat(await token(page));
      const items = page.locator(".insp-nav button");
      const body = page.locator(".insp-content .tab-body");
      for (let i = 0; i < 3; i++) {
        await body.evaluate((e) => e.scrollTo({ top: e.scrollHeight, behavior: "instant" }));
        const nav = items.nth(i);
        await nav.click();
        const gap = await page.evaluate(async (idx) => {
          const b = document.querySelector(".insp-content .tab-body") as HTMLElement;
          let last = -1;
          let still = 0;
          while (still < 3) {
            await new Promise((r) => requestAnimationFrame(r));
            still = b.scrollTop === last ? still + 1 : 0;
            last = b.scrollTop;
          }
          const t = document.querySelectorAll(".insp-section")[idx] as HTMLElement;
          const atMax = b.scrollTop + b.clientHeight >= b.scrollHeight - 1;
          return { gap: t.getBoundingClientRect().top - b.getBoundingClientRect().top, atMax };
        }, i);
        expect(gap.atMax || Math.abs(gap.gap - space) <= 1, `nav item ${i}: gap ${gap.gap}`).toBe(true);
      }
    });

    for (const scheme of ["dark", "light"] as const) {
      test(`Tab never leaves a focused field under the search row (${scheme})`, async ({ page }) => {
        await page.emulateMedia({ colorScheme: scheme });
        await openNode(page);
        await page.locator(".insp-search input").focus();
        const seen: string[] = [];
        for (let i = 0; i < 40; i++) {
          await page.keyboard.press("Tab");
          const r = await page.evaluate(() => {
            const el = document.activeElement as HTMLElement | null;
            const body = document.querySelector(".insp-content .tab-body") as HTMLElement;
            if (!el || !body.contains(el)) return null;
            const b = el.getBoundingClientRect();
            const s = body.getBoundingClientRect();
            const cx = b.left + b.width / 2;
            const cy = b.top + b.height / 2;
            const hit = document.elementFromPoint(cx, cy);
            const cs = getComputedStyle(el);
            return {
              above: b.top - s.top,
              below: s.bottom - b.bottom,
              hit: !!hit && (hit === el || el.contains(hit)),
              ring: cs.outlineStyle !== "none" || cs.boxShadow !== "none",
            };
          });
          if (!r) continue;
          expect(r.above).toBeGreaterThanOrEqual(0);
          expect(r.below).toBeGreaterThanOrEqual(0);
          expect(r.hit).toBe(true);
          expect(r.ring).toBe(true);
          seen.push("ok");
        }
        expect(seen.length).toBeGreaterThan(5);
      });
    }
  });
}
