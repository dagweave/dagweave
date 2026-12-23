import { expect, test, type Page } from "@playwright/test";
import { VIEWPORTS, box, intersects, openGrid } from "./support/canvas-draft";

// The empty canvas leads with Add a trigger / Add a step. Beneath them: two ordinary buttons, and an
// error block of its own with a Try again, when the catalog could not be loaded.

async function openBlank(page: Page, opts: { onboarded?: boolean } = {}) {
  await openGrid(page, 0, opts);
  await expect(page.locator(".canvas-empty-card")).toBeVisible();
}

const CARD = ".canvas-empty-card";
const TERTIARY = ".canvas-empty-tertiary";

async function offline(page: Page) {
  await page.route("**/api/**", (r) => r.abort());
}

function parse(c: string) {
  const srgb = /color\(srgb ([^)]+)\)/.exec(c);
  if (srgb) {
    const q = srgb[1].split(/[ /]+/).filter(Boolean).map(Number);
    return { r: q[0] * 255, g: q[1] * 255, b: q[2] * 255, a: q[3] ?? 1 };
  }
  const m = /rgba?\(([^)]+)\)/.exec(c);
  if (!m) throw new Error("colour " + c);
  const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number);
  return { r: p[0], g: p[1], b: p[2], a: p[3] ?? 1 };
}
function lum({ r, g, b }: { r: number; g: number; b: number }) {
  const f = (v: number) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
}
function contrast(a: string, b: string) {
  const x = lum(parse(a));
  const y = lum(parse(b));
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

for (const size of VIEWPORTS) {
  const tag = `${size.width}x${size.height}`;

  test(`online: two actions, two tertiary buttons, no status, 24px targets, one-line help at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openBlank(page);
    const actions = page.locator(`${CARD} .canvas-empty-actions button`);
    await expect(actions).toHaveText(["Add a trigger", "Add a step"]);
    await expect(page.locator(`${CARD} ${TERTIARY} button`)).toHaveText(["Import YAML", "Start from an example"]);
    await expect(page.locator(`${CARD} [role="status"]`)).toHaveCount(0);
    const buttons = page.locator(`${CARD} button`);
    for (let i = 0; i < (await buttons.count()); i++) {
      const b = (await buttons.nth(i).boundingBox())!;
      expect(b.height).toBeGreaterThanOrEqual(24);
      expect(b.width).toBeGreaterThanOrEqual(24);
    }
    const help = await page.locator(`${CARD} p`).first().evaluate((p) => ({
      h: p.getBoundingClientRect().height,
      lh: parseFloat(getComputedStyle(p).lineHeight),
    }));
    expect(help.h).toBeLessThan(help.lh * 1.6);
  });

  test(`the tertiary buttons open Import and the library, Add a trigger the picker at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openBlank(page);
    await page.locator(CARD).getByRole("button", { name: "Import YAML" }).click();
    await expect(page.getByRole("heading", { name: /import/i }).first()).toBeVisible();
    await page.keyboard.press("Escape");
    await page.locator(CARD).getByRole("button", { name: "Start from an example" }).click();
    await expect(page.getByRole("heading", { name: /example|librar|template/i }).first()).toBeVisible();
    await page.keyboard.press("Escape");
    await page.locator(CARD).getByRole("button", { name: "Add a trigger" }).click();
    await expect(page.locator(".node-picker")).toBeVisible();
  });

  test(`offline status block, tour open, stays inside the pane and clear of everything at ${tag}`, async ({ page }) => {
    await page.setViewportSize(size);
    await offline(page);
    await openBlank(page, { onboarded: false });
    await expect(page.locator(".modal.onboarding")).toBeVisible();
    const status = page.locator(`${CARD} .error-state`);
    await expect(status).toContainText(/only built-in steps/i);
    await page.waitForTimeout(200);
    const c = await box(page, CARD);
    const pane = await box(page, ".canvas-wrap");
    const inset = await page.locator(".canvas-wrap").evaluate((e) => parseFloat(getComputedStyle(e).getPropertyValue("--canvas-inset-top")));
    expect(c.y).toBeGreaterThanOrEqual(pane.y + inset - 1);
    expect(c.y + c.height).toBeLessThanOrEqual(pane.y + pane.height + 1);
    for (const sel of [".modal.onboarding", ".react-flow__controls"]) {
      expect(intersects(c, await box(page, sel)), sel).toBe(false);
    }
    await page.keyboard.press("Escape");
    await expect(page.locator(".onboarding-checklist")).toBeVisible();
    const c2 = await box(page, CARD);
    expect(intersects(c2, await box(page, ".onboarding-checklist"))).toBe(false);
    expect(intersects(c2, await box(page, ".react-flow__controls"))).toBe(false);
  });
}

test("offline: the error is its own block with a Try again", async ({ page }) => {
  await offline(page);
  await openBlank(page);
  const status = page.locator(`${CARD} .error-state`);
  await expect(status).toContainText(/only built-in steps/i);
  await expect(status.getByRole("button", { name: "Try again" })).toBeVisible();
  expect(await status.locator("button", { hasText: /Import YAML|Start from an example/ }).count()).toBe(0);
  await expect(page.locator(`${CARD} ${TERTIARY}`)).not.toContainText(/built-in/);
});

async function stepCount(page: Page) {
  await page.locator(CARD).getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  const n = await page.locator(".node-picker-item").count();
  await page.keyboard.press("Escape");
  await expect(page.locator(".node-picker")).toHaveCount(0);
  return n;
}

test("offline then Retry succeeds: the block goes, the catalog arrives, focus lands on Add a step", async ({ page }) => {
  await offline(page);
  await openBlank(page);
  const before = await stepCount(page);
  await page.unrouteAll();
  let held: (() => void) | null = null;
  let requests = 0;
  const gate = new Promise<void>((r) => (held = r));
  await page.route("**/api/catalog", async (route) => {
    requests++;
    await gate;
    await route.continue();
  });
  const retry = page.locator(CARD).getByRole("button", { name: "Try again" });
  await retry.click();
  const busy = page.locator(`${CARD} .error-state-retry`);
  await expect(busy).toHaveAttribute("aria-disabled", "true");
  await expect(busy).toHaveText("Trying again…");
  await busy.click({ force: true });
  await page.waitForTimeout(150);
  expect(requests).toBe(1);
  held!();
  await expect(page.locator(`${CARD} .error-state`)).toHaveCount(0);
  await expect(page.locator(CARD).getByRole("button", { name: "Add a step" })).toBeFocused();
  expect(await stepCount(page)).toBeGreaterThan(before);
});

test("offline with Try again failing: the block stays, Try again keeps focus", async ({ page }) => {
  await offline(page);
  await openBlank(page);
  const retry = page.locator(CARD).getByRole("button", { name: "Try again" });
  await retry.focus();
  await retry.press("Enter");
  const status = page.locator(`${CARD} .error-state-again`);
  await expect(status).toContainText(/still can't reach/i);
  await expect(retry).toBeFocused();
  await expect(retry).not.toHaveAttribute("aria-disabled", "true");
});

test("subflow-empty card has one button and no tertiary row", async ({ page }) => {
  await openBlank(page);
  const yaml = await page.evaluate(async () => {
    const list = (await (await fetch("/api/examples")).json()) as { name: string; yaml: string }[];
    return list.find((e) => e.name.toLowerCase() === "dag diamond of steps")?.yaml ?? "";
  });
  expect(yaml).not.toBe("");
  await page.locator(CARD).getByRole("button", { name: "Import YAML" }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
  await page.locator(".react-flow__node", { hasText: "echo-thrice" }).first().locator(".wf-node-sub-open").click();
  await expect(page.locator(".drill-crumbs")).toBeVisible();
  for (let i = 0; i < 10 && (await page.locator(".react-flow__node").count()) > 0; i++) {
    await page.locator(".react-flow__node").first().click();
    await page.keyboard.press("Delete");
  }
  await expect(page.locator(CARD)).toContainText("This subflow is empty");
  await expect(page.locator(`${CARD} button`)).toHaveCount(1);
  await expect(page.locator(`${CARD} ${TERTIARY}`)).toHaveCount(0);
});

for (const theme of ["light", "dark"]) {
  test(`status text and tertiary buttons have 4.5:1 contrast in ${theme}`, async ({ page }) => {
    await offline(page);
    await openBlank(page);
    await page.evaluate((t) => document.documentElement.setAttribute("data-theme", t), theme);
    // The colours transition, so read them once they have arrived.
    await page.waitForTimeout(500);
    const r = await page.evaluate(() => {
      const bg = (() => {
        // the card is 88% surface over the pane: composite it by hand.
        const cs = getComputedStyle(document.querySelector(".canvas-empty-card")!);
        const pane = getComputedStyle(document.querySelector(".canvas-wrap")!).backgroundColor;
        return { card: cs.backgroundColor, pane };
      })();
      const colours = (sel: string) => [...document.querySelectorAll(sel)].map((e) => getComputedStyle(e).color);
      return {
        ...bg,
        status: colours(".canvas-empty-card .error-state-cause"),
        tertiary: colours(".canvas-empty-card .canvas-empty-tertiary button"),
      };
    });
    const parse2 = (c: string) => parse(c);
    const card = parse2(r.card);
    const pane = parse2(r.pane);
    const comp = `rgb(${Math.round(card.r * card.a + pane.r * (1 - card.a))}, ${Math.round(card.g * card.a + pane.g * (1 - card.a))}, ${Math.round(card.b * card.a + pane.b * (1 - card.a))})`;
    expect(r.status.length).toBeGreaterThan(0);
    expect(r.tertiary.length).toBe(2);
    for (const c of [...r.status, ...r.tertiary]) expect(contrast(c, comp)).toBeGreaterThanOrEqual(4.5);
  });
}
