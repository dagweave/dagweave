// node capture-shell.mjs <outDir> [filePrefix...]: screenshots shell-lane prototypes exactly as a user lands on them
// (no scrolling, no injected CSS), records horizontal overflow of the page and of any element, and the page chrome height.
// Files without "--" in their name (the landing state) are shot at all five sizes, state files ("--") at 1280x720 and 390x844.
// Needs CHROMIUM_BIN. Run from tools/.
import { createRequire } from "node:module";
import { writeFileSync, readdirSync, mkdirSync } from "node:fs";
const require = createRequire(new URL("../../../../web/package.json", import.meta.url));
const { chromium } = require("@playwright/test");
const out = process.argv[2];
const prefixes = process.argv.slice(3);
mkdirSync(out, { recursive: true });
const proto = new URL("../prototype/", import.meta.url).pathname;
const SKIP = new Set(["run-page.html", "runs-list.html", "workflow-editor.html", "shell-index.html"]);
const all = readdirSync(proto).filter((f) => f.endsWith(".html") && !SKIP.has(f) && (!prefixes.length || prefixes.some((p) => f.startsWith(p)))).sort();
const full = [[1280, 720], [1366, 768], [1440, 900], [1920, 1080], [390, 844]];
const few = [[1280, 720], [390, 844]];
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_BIN, args: ["--no-sandbox", "--disable-dev-shm-usage"] });
const report = [];
for (const f of all) for (const [w, h] of f.includes("--") ? few : full) {
  const p = await browser.newPage({ viewport: { width: w, height: h } });
  await p.goto("file://" + proto + f);
  const m = await p.evaluate(() => {
    const bad = [...document.querySelectorAll("body *")].filter((e) => { const r = e.getBoundingClientRect(); return r.width && (r.right > innerWidth + 1) && !e.closest(".scrollx"); }).slice(0, 3).map((e) => e.tagName + "." + e.className);
    return { hscroll: document.documentElement.scrollWidth > innerWidth + 1, vscroll: document.documentElement.scrollHeight > innerHeight + 1, offRight: bad, h1: document.querySelectorAll("h1").length, title: document.title };
  });
  report.push({ file: f, w, h, ...m });
  await p.screenshot({ path: out + "/" + f.replace(".html", "") + "-" + w + "x" + h + ".png" });
  await p.close();
}
await browser.close();
writeFileSync(out + "/metrics.json", JSON.stringify(report, null, 1));
const probs = report.filter((r) => r.hscroll || r.offRight.length || r.h1 !== 1);
console.log(all.length + " files, " + report.length + " shots; problems: " + JSON.stringify(probs, null, 1));
