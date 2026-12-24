import { test, expect, type Page } from "@playwright/test";
import { THEMES, VIEWPORTS, openEditor, prepare } from "./a11y-helpers";
import { runningCanvas } from "./a11y-run";

// F05: every enabled, visible control is at least 24x24 CSS px (WCAG 2.5.8). Exempt:
// disabled controls, React Flow connection handles, native fields, and links inside a
// sentence. The sweep names the selector and the size of whatever falls short.

async function undersized(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const out: string[] = [];
    const name = (el: Element) => {
      const cls = typeof el.className === "string" ? el.className.trim().split(/\s+/).join(".") : "";
      const text = (el.textContent ?? "").trim().slice(0, 18) || el.getAttribute("aria-label") || "";
      return el.tagName.toLowerCase() + (cls ? "." + cls : "") + ` "${text}"`;
    };
    const sel = 'button, [role="button"], .link-button, label';
    for (const el of document.querySelectorAll(sel)) {
      if (el.matches("label") && !el.querySelector('input[type="checkbox"]')) continue;
      if (el.closest(".react-flow__handle") || el.matches(".react-flow__handle")) continue;
      if ((el as HTMLButtonElement).disabled || el.getAttribute("aria-disabled") === "true") continue;
      const cs = getComputedStyle(el);
      if (cs.visibility === "hidden" || cs.display === "none") continue;
      let hidden = false;
      for (let e: Element | null = el; e; e = e.parentElement) {
        if (getComputedStyle(e).opacity === "0" || getComputedStyle(e).visibility === "hidden") hidden = true;
      }
      if (hidden) continue;
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0) continue;
      if (r.width < 24 - 0.01 || r.height < 24 - 0.01) {
        out.push(`${name(el)} is ${Math.round(r.width * 10) / 10}x${Math.round(r.height * 10) / 10}`);
      }
    }
    return out;
  });
}

async function addSuspend(page: Page) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-name").filter({ hasText: /^Suspend$/ }).click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
}

for (const theme of THEMES) {
  for (const vp of VIEWPORTS) {
    test.describe(`${theme} ${vp.width}x${vp.height}`, () => {
      test("(a) the empty canvas", async ({ page }) => {
        await prepare(page, theme, vp);
        await openEditor(page);
        expect(await undersized(page)).toEqual([]);
      });

      test("(b) a selected step, the Workflow tab and one parameter", async ({ page }) => {
        await prepare(page, theme, vp);
        await openEditor(page);
        await addSuspend(page);
        await page.locator(".wf-node").click();
        await page.getByRole("button", { name: "Settings" }).click();
        await page
          .locator(".tb-dropdown")
          .getByRole("menuitem", { name: "Workflow settings", exact: true })
          .click();
        const section = page
          .locator(".insp-section")
          .filter({ has: page.locator(".insp-section-title", { hasText: /^Parameters$/ }) });
        await section.getByRole("button", { name: "Add parameter", exact: true }).click();
        await expect(section.locator(".params-required")).toBeVisible();
        expect(await undersized(page)).toEqual([]);
      });

      test("(c) a run attached with failed and running steps", async ({ page }) => {
        await prepare(page, theme, vp);
        await runningCanvas(page, { terminal: true });
        expect(await undersized(page)).toEqual([]);
      });

      test("(e) the status bar with a message", async ({ page }) => {
        await prepare(page, theme, vp);
        await page.route("**/api/workflows", (route) =>
          route.request().method() === "POST" ? route.fulfill({ status: 500, json: { error: "no" } }) : route.fallback(),
        );
        await openEditor(page);
        await addSuspend(page);
        await page.locator(".name-input").fill("status probe");
        await expect(page.locator(".status-dismiss")).toBeVisible();
        expect(await undersized(page)).toEqual([]);
      });

      test("(f) the run error banner", async ({ page }) => {
        await prepare(page, theme, vp);
        await page.route("**/api/connectors", (route) =>
          route.request().method() === "GET"
            ? route.fulfill({
                json: [
                  {
                    id: "conn-a",
                    name: "prod-cluster",
                    status: "online",
                    servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
                  },
                ],
              })
            : route.fallback(),
        );
        // A step whose required image is empty: Run is refused with a banner.
        await page.addInitScript(() =>
          localStorage.setItem(
            "dagweave:draft:v1",
            JSON.stringify({
              workflowId: "",
              name: "refused",
              trigger: { kind: "manual", position: { x: 0, y: -170 } },
              params: [],
              nodes: [{ id: "s", typeId: "run-container", config: {}, position: { x: 0, y: 0 } }],
              edges: [],
            }),
          ),
        );
        await page.goto("/");
        await expect(page.locator(".name-input")).toBeVisible();
        await page.getByRole("button", { name: "Run", exact: true }).click();
        await expect(page.locator(".run-error-dismiss")).toBeVisible();
        expect(await undersized(page)).toEqual([]);
      });
    });
  }
}

test("(d) the run view's step list and its filters", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[0]);
  const id = "aa11aa11aa11aa11aa11aa11aa11aa11";
  const t0 = Date.now() - 600_000;
  const iso = (s: number) => new Date(t0 + s * 1000).toISOString();
  await page.route(`**/api/runs/${id}`, (route) =>
    route.fulfill({
      json: {
        id,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "FAILED",
        startedAt: iso(0),
        finishedAt: iso(300),
        nodes: ["fetch", "build", "test", "ship"].map((n, i) => ({
          id: n,
          name: n,
          phase: i === 2 ? "FAILED" : "SUCCEEDED",
          startedAt: iso(i * 60),
          finishedAt: iso(i * 60 + 50),
        })),
      },
    }),
  );
  await page.goto(`/runs/${id}?tab=overview`);
  await expect(page.locator(".rp .phase-badge")).toContainText("Failed");
  await expect(page.locator(".rtl-filter").first()).toBeVisible();
  expect(await undersized(page)).toEqual([]);
});

test.describe("hover-only controls", () => {
  for (const vp of VIEWPORTS) {
    test(`delete is 24x24, add 32x32, and both still work at ${vp.width}`, async ({ page }) => {
      await prepare(page, "light", vp);
      await openEditor(page);
      await addSuspend(page);
      const node = page.locator(".wf-node");
      await node.hover();
      for (const sel of [".wf-node-delete", ".wf-node-add"]) {
        // CSS pixels: the canvas may be zoomed, which scales a bounding box.
        const css = await node.locator(sel).evaluate((el) => {
          const cs = getComputedStyle(el);
          return [parseFloat(cs.width), parseFloat(cs.height)];
        });
        // Add is 32 so a fit-view zoom of 0.75 or more still leaves it 24 on screen.
        expect(css, sel).toEqual(sel === ".wf-node-add" ? [32, 32] : [24, 24]);
      }
      const add = (await node.locator(".wf-node-add").boundingBox())!;
      await page.mouse.click(add.x + add.width / 2, add.y + add.height / 2);
      await expect(page.locator(".node-picker")).toBeVisible();
      await page.keyboard.press("Escape");
      await node.hover();
      const del = (await node.locator(".wf-node-delete").boundingBox())!;
      await page.mouse.click(del.x + del.width / 2, del.y + del.height / 2);
      await expect(page.locator(".wf-node")).toHaveCount(0);
    });
  }
});

test("the Run button's More actions caret is as tall as Run and 26 wide", async ({ page }) => {
  await prepare(page, "light", VIEWPORTS[1]);
  await openEditor(page);
  const caret = (await page.locator(".tb-cta-caret").boundingBox())!;
  const main = (await page.locator(".tb-cta-main").boundingBox())!;
  expect(caret.height).toBeCloseTo(main.height, 1);
  expect(caret.width).toBeCloseTo(26, 0);
});

test("a 600px window keeps the 44px button floor", async ({ page }) => {
  await prepare(page, "light", { width: 600, height: 800 });
  await page.goto("/");
  await expect(page.locator(".topbar")).toBeVisible();
  const heights = await page.$$eval(".topbar button:not(:disabled)", (els) =>
    els.map((e) => e.getBoundingClientRect().height).filter((h) => h > 0),
  );
  expect(heights.length).toBeGreaterThan(0);
  for (const h of heights) expect(h).toBeGreaterThanOrEqual(44 - 0.01);
});

test("the checklist's close button is at least 24px", async ({ page }) => {
  // A fresh user: no onboarded key and no draft, so the welcome panel shows first and
  // the checklist mounts once it is skipped.
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/");
  await page.evaluate(() => {
    localStorage.removeItem("dagweave:onboarded:v1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.reload();
  await page.getByRole("button", { name: "Skip" }).click();
  // Two buttons: collapse to the pill, and dismiss.
  const closes = page.locator(".onboarding-checklist-close");
  await expect(closes).toHaveCount(2);
  for (const close of await closes.all()) {
    await expect(close).toBeVisible();
    const box = await close.boundingBox();
    expect(box?.width ?? 0).toBeGreaterThanOrEqual(24 - 0.01);
    expect(box?.height ?? 0).toBeGreaterThanOrEqual(24 - 0.01);
  }
});
