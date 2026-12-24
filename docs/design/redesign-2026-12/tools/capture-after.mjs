// node capture-after.mjs <outDir>: screenshots the prototypes at the four sizes and records horizontal overflow.
import { createRequire } from "node:module";
import { writeFileSync } from "node:fs";
const require = createRequire(new URL("../../../../web/package.json", import.meta.url));
const { chromium } = require("@playwright/test");
const out = process.argv[2];
const proto = new URL("../prototype/", import.meta.url).pathname;
const sizes = [[1280, 720], [1366, 768], [1440, 900], [1920, 1080]];
const pages = [["editor", "workflow-editor.html"], ["editor-step-selected-git-details", "workflow-editor.html"], ["run-page-logs", "run-page.html"], ["runs-list", "runs-list.html"]];
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_BIN, args: ["--no-sandbox", "--disable-dev-shm-usage"] });
const report = [];
for (const [w, h] of sizes) for (const [name, f] of pages) {
  const p = await browser.newPage({ viewport: { width: w, height: h } });
  await p.goto("file://" + proto + f);
  if (name === "run-page-logs") await p.evaluate(() => { const l = document.querySelector(".log"); l.scrollTop = l.scrollHeight; });
  if (name === "editor") await p.addStyleTag({ content: ".gitpop{display:none}" });
  const m = await p.evaluate(() => ({ hscroll: document.documentElement.scrollWidth > innerWidth + 1, vscroll: document.documentElement.scrollHeight > innerHeight + 1 }));
  const log = await p.evaluate(() => { const l = document.querySelector(".log"); if (!l) return null; const r = l.getBoundingClientRect(); return { logPx: Math.round(r.width) + "x" + Math.round(r.height), logPct: Math.round(r.width * r.height * 100 / (innerWidth * innerHeight)) }; });
  report.push({ name, w, h, ...m, ...(log || {}) });
  await p.screenshot({ path: `${out}/${name}-${w}x${h}.png` });
  await p.close();
}
await browser.close();
writeFileSync(out + "/metrics.json", JSON.stringify(report, null, 1));
console.log(JSON.stringify(report.filter((r) => r.hscroll || r.logPct)));
