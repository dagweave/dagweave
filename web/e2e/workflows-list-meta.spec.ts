import { test, expect, type Page } from "@playwright/test";

// Three workflows can share a name. Each row's second line says which is which: a short
// id always, and, once the API carries them, when it was edited, how many steps it has
// and what kind it is. Same-named rows come out newest first, so the order is the same
// on every open.

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];
const DAY = 24 * 3600 * 1000;

type Row = { id: string; name: string; updatedAt?: string; nodeCount?: number; kind?: string; folder?: string };

// Unique per test: the server is shared, so a fixed name would pick up other tests' rows.
async function seedThree(page: Page, name: string): Promise<Row[]> {
  for (let n = 1; n <= 3; n++) {
    const nodes = Array.from({ length: n }, (_, i) => ({ id: `n${i}`, typeId: "run-container", config: { image: "alpine:3.20" } }));
    const res = await page.request.post("/api/workflows", {
      data: { name, kind: "WorkflowTemplate", nodes, edges: [] },
    });
    expect(res.ok()).toBe(true);
  }
  const all = (await (await page.request.get("/api/workflows")).json()) as Row[];
  return all.filter((r) => r.name === name);
}

async function openList(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await expect(page.locator(".ws-body")).toBeVisible();
}

async function mockList(page: Page, rows: Row[]) {
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) => (route.request().method() === "GET" ? route.fulfill({ json: rows }) : route.fallback()),
  );
}

const meta = (page: Page) => page.locator(".ws-item .ws-item-meta");
const short = (id: string) => id.slice(-6);

for (const vp of VIEWPORTS) {
  test.describe(`${vp.width}x${vp.height}`, () => {
    test.use({ viewport: vp });

    test("every row has a distinct short id line, tall enough, with the modal unchanged", async ({ page }) => {
      const name = `rp-${vp.width}-${Date.now()}`;
      const rows = await seedThree(page, name);
      await openList(page);
      const dialogBox = await page.locator(".ws-body").evaluate((e) => {
        const r = e.parentElement!.getBoundingClientRect();
        return [Math.round(r.width), Math.round(r.height)];
      });
      expect(dialogBox).toEqual(vp.width === 1440 ? [960, 660] : [960, 603]);

      const items = page.locator(".ws-item");
      const count = await items.count();
      for (let i = 0; i < count; i++) {
        const text = (await items.nth(i).locator(".ws-item-meta").innerText()).trim();
        expect(text).toMatch(/^#[0-9a-f]{6}/);
        const h = (await items.nth(i).boundingBox())!.height;
        expect(h).toBeGreaterThanOrEqual(56);
        expect(h).toBeLessThanOrEqual(96);
        const name = items.nth(i).locator(".ws-item-name");
        expect(await name.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
      }
      const mine = page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-meta");
      const texts = (await mine.allInnerTexts()).map((t) => t.trim());
      expect(new Set(texts).size).toBe(texts.length);
      for (const r of rows) {
        expect(texts.some((t) => t.startsWith(`#${short(r.id)}`))).toBe(true);
      }
    });
  });
}

test("search finds a row by its short id, with or without the hash", async ({ page }) => {
  const name = `rp-search-${Date.now()}`;
  const rows = await seedThree(page, name);
  await openList(page);
  const search = page.locator(".ws-body input[type='search'], .ws-body input[placeholder*='earch']").first();
  await search.fill(short(rows[0].id));
  await expect(page.locator(".ws-item")).toHaveCount(1);
  await search.fill(`#${short(rows[1].id)}`);
  await expect(page.locator(".ws-item")).toHaveCount(1);
  await search.fill(name);
  await expect(page.locator(".ws-item")).toHaveCount(3);
});

test("with the API fields the line reads id, edited, steps, kind; without them, those parts are left out", async ({ page }) => {
  await mockList(page, [
    { id: "0000000000e67fbb", name: "meta-aa", updatedAt: new Date(Date.now() - 3 * DAY).toISOString(), nodeCount: 3, kind: "WorkflowTemplate" },
    { id: "0000000000aaaaaa", name: "meta-bb", updatedAt: new Date(Date.now() - 3 * DAY).toISOString(), nodeCount: 1, kind: "Workflow" },
    { id: "0000000000bbbbbb", name: "meta-cc" },
  ]);
  await openList(page);
  const text = async (name: string) =>
    (await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-meta").innerText()).replace(/\s+/g, " ").trim();
  expect(await text("meta-aa")).toBe("#e67fbb · edited 3 days ago · 3 steps · Template");
  expect(await text("meta-bb")).toBe("#aaaaaa · edited 3 days ago · 1 step · Workflow");
  // No time or size from the server: those parts are left out, and an empty kind is a template.
  expect(await text("meta-cc")).toBe("#bbbbbb · Template");
});

test("the same name lists newest first, rows without a time last, and the order holds after a reload", async ({ page }) => {
  const at = (d: number) => new Date(Date.now() - d * DAY).toISOString();
  await mockList(page, [
    { id: "000000000000003d", name: "release-pipeline", updatedAt: at(3) },
    { id: "000000000000001d", name: "release-pipeline", updatedAt: at(1) },
    { id: "000000000000000n", name: "release-pipeline" },
    { id: "000000000000005d", name: "release-pipeline", updatedAt: at(5) },
  ]);
  const order = async () =>
    (await page.locator(".ws-item .ws-item-meta").allInnerTexts()).map((t) => t.trim().slice(0, 7));
  await openList(page);
  const want = ["#00001d", "#00003d", "#00005d", "#00000n"];
  expect(await order()).toEqual(want);
  await page.reload();
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  expect(await order()).toEqual(want);
});

test("kind labels, and an unknown kind leaves no dangling dot", async ({ page }) => {
  const kinds: [string, string | null][] = [
    ["", "Template"],
    ["WorkflowTemplate", "Template"],
    ["Workflow", "Workflow"],
    ["ClusterWorkflowTemplate", "Cluster template"],
    ["CronWorkflow", "Cron workflow"],
    ["Mystery", null],
  ];
  await mockList(
    page,
    kinds.map(([kind], i) => ({ id: `00000000000000k${i}`, name: `kind-${i}`, kind, nodeCount: 2 })),
  );
  await openList(page);
  for (const [i, [, label]] of kinds.entries()) {
    const t = (await page.locator(".ws-item").filter({ hasText: `kind-${i}` }).locator(".ws-item-meta").innerText())
      .replace(/\s+/g, " ")
      .trim();
    if (label) expect(t.endsWith(label)).toBe(true);
    else expect(t).toBe(`#0000k${i} · 2 steps`);
    expect(t.endsWith("·")).toBe(false);
  }
});

test("accessibility: the id is spelled out, separators are hidden, the open button starts with the name", async ({ page }) => {
  const name = `rp-a11y-${Date.now()}`;
  const rows = await seedThree(page, name);
  await mockList(page, rows.map((r) => ({ ...r, nodeCount: 2, updatedAt: new Date().toISOString() })));
  await openList(page);
  const item = page.locator(".ws-item").first();
  const id = item.locator(".ws-item-meta").locator("[aria-label^='ID ']");
  await expect(id).toHaveCount(1);
  expect(await id.getAttribute("aria-label")).toMatch(/^ID [0-9a-f]{6}$/);
  const dots = item.locator(".ws-item-meta [aria-hidden='true']");
  expect(await dots.count()).toBeGreaterThan(0);
  await expect(page.getByRole("button", { name: new RegExp(`^${name}`) })).toHaveCount(3);
  // Tab from the search box reaches each row's open button and its menu button, in order.
  await page.locator(".ws-body input").first().focus();
  const seen: string[] = [];
  for (let i = 0; i < 40 && seen.length < 40; i++) {
    await page.keyboard.press("Tab");
    seen.push(await page.evaluate(() => (document.activeElement?.className as string) ?? ""));
  }
  expect(seen.filter((c) => c.includes("ws-item-open")).length).toBeGreaterThanOrEqual(3);
});

test("only the open workflow's row says Open now, inside its meta line", async ({ page }) => {
  const name = `rp-open-${Date.now()}`;
  const rows = await seedThree(page, name);
  await openList(page);
  await page.locator(".ws-item").filter({ hasText: name }).first().locator(".ws-item-open").click();
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  expect(rows.length).toBe(3);
  await expect(page.locator(".ws-item-open-now")).toHaveCount(1);
  await expect(page.locator(".ws-item-meta .ws-item-open-now")).toHaveCount(1);
});

for (const scheme of ["dark", "light"] as const) {
  test(`the meta text is readable on the row (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await seedThree(page, `rp-${scheme}-${Date.now()}`);
    await openList(page);
    const [fg, bg] = await page.locator(".ws-item").first().evaluate((e) => [
      getComputedStyle(e.querySelector(".ws-item-meta")!).color,
      getComputedStyle(e).backgroundColor,
    ]);
    const ratio = await page.evaluate(([a, b]) => {
      const c = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
      const lum = (s: string) => {
        c.clearRect(0, 0, 1, 1);
        c.fillStyle = "#000";
        c.fillStyle = s;
        c.fillRect(0, 0, 1, 1);
        const [r, g, bl] = [...c.getImageData(0, 0, 1, 1).data].slice(0, 3).map((v) => {
          const x = v / 255;
          return x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
        });
        return 0.2126 * r + 0.7152 * g + 0.0722 * bl;
      };
      const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
      return (hi + 0.05) / (lo + 0.05);
    }, [fg, bg]);
    expect(ratio).toBeGreaterThanOrEqual(4.5);
  });
}

test("the real API list carries nodeCount and an updatedAt after an update", async ({ page }) => {
  const res = await page.request.post("/api/workflows", {
    data: { name: "api-fields", kind: "WorkflowTemplate", nodes: [1, 2, 3].map((i) => ({ id: `n${i}`, typeId: "run-container", config: { image: "alpine:3.20" } })), edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  const ir = await (await page.request.get(`/api/workflows/${id}`)).json();
  expect((await page.request.put(`/api/workflows/${id}`, { data: ir })).ok()).toBe(true);
  const rows = (await (await page.request.get("/api/workflows")).json()) as Row[];
  const mine = rows.find((r) => r.id === id)!;
  expect(mine.nodeCount).toBe(3);
  expect(Math.abs(Date.parse(mine.updatedAt!) - Date.now())).toBeLessThan(60_000);
});
