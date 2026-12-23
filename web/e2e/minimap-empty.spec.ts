import { test, expect, type Page } from "@playwright/test";
import { box, intersects, openGrid } from "./support/canvas-draft";

// The first screen a new account sees is an empty canvas with "Start your workflow"
// and two buttons. Beside it, react-flow's MiniMap would render a blank white panel
// mapping nothing, which reads as something that failed to load and not as
// something with nothing to show yet.
//
// Both halves are pinned. Hiding it unconditionally would be the easy bug to
// write here, and past CULL_ABOVE_NODES the minimap is the only map of the graph
// there is.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

test("an empty canvas shows no map of nothing", async ({ page }) => {
  await openBlank(page);
  await expect(page.locator(".react-flow__minimap")).toHaveCount(0);
});

// A map of a handful of cards says nothing the canvas does not, so it waits for 12 nodes and a pane wide
// enough to spare the room, or for a graph past the cull threshold, where it is the only map there is.
const MAP = ".react-flow__minimap";

for (const [n, size, want] of [
  [0, { width: 1440, height: 900 }, 0],
  [1, { width: 1440, height: 900 }, 0],
  [1, { width: 1072, height: 670 }, 0],
  [11, { width: 1440, height: 900 }, 0],
  [12, { width: 1440, height: 900 }, 1],
  [12, { width: 1072, height: 670 }, 0],
  [151, { width: 1072, height: 670 }, 1],
] as const) {
  test(`${n} nodes at ${size.width}x${size.height}: ${want ? "a map" : "no map"}`, async ({ page }) => {
    await page.setViewportSize(size);
    await openGrid(page, n);
    await expect(page.locator(MAP)).toHaveCount(want);
  });
}

test("the map is 160x110 at 16px from the corner, clear of the controls, and named", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openGrid(page, 12);
  const m = await box(page, MAP);
  expect(m.width).toBeGreaterThanOrEqual(160);
  expect(m.width).toBeLessThanOrEqual(162);
  expect(m.height).toBeGreaterThanOrEqual(110);
  expect(m.height).toBeLessThanOrEqual(112);
  const p = await box(page, ".canvas-wrap");
  expect(Math.abs(p.x + p.width - (m.x + m.width) - 16)).toBeLessThanOrEqual(1);
  expect(Math.abs(p.y + p.height - (m.y + m.height) - 16)).toBeLessThanOrEqual(1);
  for (const sel of [".react-flow__controls", ".canvas-banners"]) {
    expect(intersects(m, await box(page, sel)), sel).toBe(false);
  }
  await expect(page.getByLabel("Graph overview")).toHaveCount(1);
  await page.screenshot({ path: "../scratch-ui/f12-minimap-1440x900.png" });
});

test("the map clears the checklist", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openGrid(page, 12, { onboarded: false });
  await expect(page.locator(".onboarding-checklist")).toBeVisible();
  expect(intersects(await box(page, MAP), await box(page, ".onboarding-checklist"))).toBe(false);
});

test("maximising the inspector hides the map and restoring it brings it back", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openGrid(page, 12);
  await expect(page.locator(MAP)).toHaveCount(1);
  await page.locator(".insp-maximize").click();
  await expect(page.locator(MAP)).toHaveCount(0);
  await page.locator(".insp-maximize").click();
  await expect(page.locator(MAP)).toHaveCount(1);
});

// Run state painted on twelve cards. The fill is read as the browser resolved it, since var() in an
// attribute is not a colour until it is computed.
async function paint(page: Page, phases: Record<string, string>) {
  const nodes = Object.entries(phases).map(([id, phase]) => ({ id, name: id, phase, startedAt: new Date().toISOString() }));
  const frame = { id: "run-map", workflowId: "", connectorId: "", phase: "RUNNING", progress: "0/12", startedAt: new Date().toISOString(), nodes };
  const name = `map-${Date.now()}`;
  const wf = Array.from({ length: 12 }, (_, i) => ({
    id: `n${i + 1}`,
    typeId: "run-container",
    config: { image: "alpine:3.20" },
    position: { x: (i % 6) * 320, y: Math.floor(i / 6) * 200 },
  }));
  const res = await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes: wf, edges: [] } });
  const { id } = (await res.json()) as { id: string };
  await page.route("**/api/connectors", (r) =>
    r.request().method() === "GET"
      ? r.fulfill({ json: [{ id: "c", name: "prod", status: "online", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] }] })
      : r.fallback(),
  );
  await page.route(`**/api/workflows/${id}/run`, (r) => r.fulfill({ json: { runId: "run-map" } }));
  await page.route("**/api/runs/run-map/events", (r) =>
    r.fulfill({ status: 200, headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" }, body: `event: run\ndata: ${JSON.stringify(frame)}\n\n` }),
  );
  await page.route("**/api/runs/run-map", (r) => r.fulfill({ json: frame }));
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
}

function parse(c: string) {
  const p = (/rgba?\(([^)]+)\)/.exec(c)?.[1] ?? "").split(/[ ,/]+/).filter(Boolean).map(Number);
  return { r: p[0], g: p[1], b: p[2], a: p[3] ?? 1 };
}
function lum({ r, g, b }: { r: number; g: number; b: number }) {
  const f = (v: number) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
}

const STATE = { RUNNING: "--accent", SUCCEEDED: "--success", FAILED: "--danger", PENDING: "--warn" } as const;

for (const theme of ["light", "dark"]) {
  test(`map colours follow run state, the mask is light, and each colour has 3:1 on the card in ${theme}`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    const phases: Record<string, string> = { n1: "RUNNING", n2: "SUCCEEDED", n3: "FAILED", n4: "PENDING" };
    await paint(page, phases);
    await page.evaluate((t) => document.documentElement.setAttribute("data-theme", t), theme);
    await expect(page.locator(MAP)).toHaveCount(1);
    const got = await page.evaluate(
      ([map, tokens]) => {
        const resolve = (v: string) => {
          const p = document.createElement("span");
          p.style.color = `var(${v})`;
          document.body.append(p);
          const c = getComputedStyle(p).color;
          p.remove();
          return c;
        };
        const rects = [...document.querySelectorAll(`${map} .react-flow__minimap-node`)].map((r) => getComputedStyle(r).fill);
        const mask = document.querySelector(`${map} .react-flow__minimap-mask`)!;
        const ms = getComputedStyle(mask);
        return {
          rects,
          resolved: Object.fromEntries(tokens.map((t) => [t, resolve(t)])),
          maskFill: ms.fill,
          maskStroke: ms.stroke,
          accent: resolve("--accent"),
          surface: resolve("--surface"),
          neutral: resolve("--text-faint"),
        };
      },
      [MAP, Object.values(STATE)] as const,
    );
    expect(got.rects.length).toBe(12);
    // Node order follows the graph: n1 RUNNING, n2 SUCCEEDED, n3 FAILED, n4 PENDING, the rest neutral.
    const want = [got.resolved["--accent"], got.resolved["--success"], got.resolved["--danger"], got.resolved["--warn"]];
    for (let i = 0; i < 4; i++) expect(got.rects[i], `node ${i + 1}`).toBe(want[i]);
    for (let i = 4; i < 12; i++) expect(got.rects[i]).toBe(got.neutral);
    expect(parse(got.maskFill).a).toBeLessThanOrEqual(0.3);
    expect(got.maskStroke).toBe(got.accent);
    const surface = lum(parse(got.surface));
    // The idle colour is --text-faint, not --border-strong, which is 1.5:1 on the card.
    for (const c of [...want, got.neutral]) {
      const l = lum(parse(c));
      expect((Math.max(l, surface) + 0.05) / (Math.min(l, surface) + 0.05)).toBeGreaterThanOrEqual(3);
    }
  });
}
