// node capture-before.mjs <baseUrl> <apiUrl> <outDir>
// Drives the production build (the way web/e2e does) at four viewports and screenshots each state.
import { createRequire } from "node:module";
import { build } from "./fixtures.mjs";
const require = createRequire(new URL("../../../../web/package.json", import.meta.url));
const { chromium } = require("@playwright/test");
const [base, api, out] = process.argv.slice(2);
const wfs = await (await fetch(api + "/api/workflows")).json();
const fx = build(wfs);
const sizes = [[1280, 720], [1366, 768], [1440, 900], [1920, 1080]];
const gitId = fx.by("ci-example");
const link = { workflowId: gitId, repo: "acme/flows", ref: "main", path: "ci/ci-example.yaml", sha: "c1f00dbabe0000000000000000000000000000", contentHash: "h1", name: "ci-example", kind: "Workflow", state: "ok", syncedAt: new Date().toISOString() };

async function mock(page) {
  await page.route((u) => u.pathname === "/api/runs", (r) => r.fulfill({ json: fx.runs.slice().sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt)) }));
  await page.route((u) => u.pathname === "/api/runs/adopted", (r) => r.fulfill({ json: [] }));
  await page.route((u) => /^\/api\/runs\/[^/]+$/.test(u.pathname), (r) => {
    const id = r.request().url().split("/").pop().split("?")[0];
    const run = fx.runs.find((x) => x.id === id);
    return run ? r.fulfill({ json: fx.detail(run) }) : r.fallback();
  });
  await page.route((u) => /\/nodes\/[^/]+\/logs$/.test(u.pathname), (r) => {
    const m = r.request().url().match(/runs\/([^/]+)\/nodes\/([^/?]+)/);
    const run = fx.runs.find((x) => x.id === m[1]);
    return r.fulfill({ json: { kind: "content", nodeId: m[2], content: fx.logFor(run), earlier: "1700000000000000001" } });
  });
  await page.route((u) => /\/api\/runs\/[^/]+\/events$/.test(u.pathname), (r) => r.abort());
  await page.route((u) => u.pathname === "/api/metrics/workflows", (r) => r.fulfill({ json: { since: new Date(Date.now() - 30 * 864e5).toISOString(), days: 30, bucketSeconds: 86400, workflows: fx.health } }));
  await page.route((u) => u.pathname === "/api/connectors", (r) => r.fulfill({ json: fx.connectors }));
  await page.route((u) => u.pathname === "/api/triggers", (r) => r.request().method() === "GET" ? r.fulfill({ json: fx.triggers }) : r.fallback());
  await page.route("**/api/workflows/" + gitId + "/git", (r) => r.request().method() === "GET" ? r.fulfill({ json: link }) : r.fallback());
  await page.route("**/api/workflows/" + gitId + "/git/sync", (r) => r.fulfill({ json: link }));
  await page.route((u) => u.pathname === "/api/workflows", async (r) => {
    if (r.request().method() !== "GET") return r.fallback();
    const real = await r.fetch();
    const rows = (await real.json()).map((w) => (w.id === gitId ? { ...w, git: { repo: link.repo, path: link.path, ref: link.ref } } : w));
    await r.fulfill({ response: real, json: rows });
  });
}
const wait = (p, ms = 700) => p.waitForTimeout(ms);
const states = [
  ["01-first-run", async (p) => { await p.addInitScript(() => localStorage.removeItem("dagweave:onboarded:v1")); await p.goto("/"); await wait(p, 1200); }, true],
  ["02-editor-empty", async (p) => { await p.goto("/"); await wait(p); }],
  ["03-editor-open-workflow", async (p) => { await p.goto("/workflows/" + fx.by("map-reduce")); await wait(p, 1200); }],
  ["04-editor-step-selected", async (p) => { await p.goto("/workflows/" + fx.by("ci-example").replace(gitId, fx.by("dag-diamond"))); await wait(p, 1000); await p.locator(".react-flow__node").first().click().catch(() => {}); await wait(p); }],
  ["05-editor-from-git-banner", async (p) => { await p.goto("/workflows/" + gitId); await wait(p, 1400); }],
  ["06-editor-from-git-dismissed", async (p) => { await p.goto("/workflows/" + gitId); await wait(p, 1200); const d = p.getByTestId("git-link").getByRole("button", { name: /dismiss|hide|close/i }).first(); await d.click().catch(() => {}); await wait(p); }],
  ["07-workflow-menu", async (p) => { await p.goto("/workflows/" + fx.by("map-reduce")); await wait(p, 900); await p.getByRole("button", { name: "Workflow menu" }).click(); await wait(p, 300); }],
  ["08-settings-menu", async (p) => { await p.goto("/workflows/" + fx.by("map-reduce")); await wait(p, 900); await p.getByRole("button", { name: "Settings" }).click(); await wait(p, 300); }],
  ["09-workflows-modal", async (p) => { await p.goto("/"); await wait(p); await p.getByRole("button", { name: "Workflow menu" }).click(); await p.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click(); await wait(p); }],
  ["10-runs-list", async (p) => { await p.goto("/runs"); await wait(p, 1500); }],
  ["11-run-failed", async (p) => { await p.goto("/runs/run-001"); await wait(p, 1500); }],
  ["12-run-failed-step-logs", async (p) => { await p.goto("/runs/run-001"); await wait(p, 1200); await p.locator(".modal").getByRole("button", { name: /build-image/ }).first().click().catch(() => {}); await wait(p, 1200); }],
  ["13-run-running", async (p) => { await p.goto("/runs/run-002"); await wait(p, 1500); }],
  ["14-run-succeeded", async (p) => { await p.goto("/runs/run-003"); await wait(p, 1500); }],
  ["15-run-queued", async (p) => { await p.goto("/runs/run-009"); await wait(p, 1500); }],
  ["16-triggers", async (p) => { await p.goto("/triggers"); await wait(p, 1200); }],
  ["17-settings", async (p) => { await p.goto("/settings"); await wait(p, 1200); }],
  ["18-analysis", async (p) => { await p.goto("/analysis"); await wait(p, 1200); }],
  ["19-resources", async (p) => { await p.goto("/resources"); await wait(p, 1200); }],
];
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_BIN, args: ["--no-sandbox", "--disable-dev-shm-usage"] });
const report = [];
for (const [w, h] of sizes) {
  for (const [name, fn, fresh] of states) {
    const ctx = await browser.newContext({ viewport: { width: w, height: h }, baseURL: base });
    const page = await ctx.newPage();
    await mock(page);
    if (!fresh) await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    try { await fn(page); } catch (e) { console.error(name, w, String(e).slice(0, 120)); }
    const m = await page.evaluate(() => {
      const de = document.documentElement;
      const modal = document.querySelector(".modal");
      const r = modal?.getBoundingClientRect();
      return { hscroll: de.scrollWidth > innerWidth + 1, modalPct: r ? Math.round((r.width * r.height * 100) / (innerWidth * innerHeight)) : null };
    }).catch(() => ({}));
    report.push({ state: name, w, h, ...m });
    await page.screenshot({ path: `${out}/${name}-${w}x${h}.png` });
    await ctx.close();
  }
}
await browser.close();
import { writeFileSync } from "node:fs";
writeFileSync(out + "/metrics.json", JSON.stringify(report, null, 1));
console.log("done", report.length);
