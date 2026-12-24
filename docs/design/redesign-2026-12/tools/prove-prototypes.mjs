// node prove-prototypes.mjs: opens every prototype page in one headless browser at 1280x720 and 1440x900, fails on any console error, and exercises each behaviour proto.js claims.
import { createRequire } from "node:module";
import { readdirSync } from "node:fs";
const require = createRequire(new URL("../../../../web/package.json", import.meta.url));
const { chromium } = require("@playwright/test");
const proto = new URL("../prototype/", import.meta.url).pathname;
const pages = readdirSync(proto).filter((f) => f.endsWith(".html")).sort();
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_BIN, args: ["--no-sandbox", "--disable-dev-shm-usage"] });
let fails = 0;
const ok = (c, msg) => { console.log((c ? "PASS " : "FAIL ") + msg); if (!c) fails++; };
const open = async (page, f) => { await page.goto("file://" + proto + f); };
for (const [w, h] of [[1280, 720], [1440, 900]]) {
  console.log("== " + w + "x" + h);
  const page = await browser.newPage({ viewport: { width: w, height: h } });
  let errs = [];
  page.on("console", (m) => { if (m.type() === "error") errs.push(m.text()); });
  page.on("pageerror", (e) => errs.push(String(e)));
  // no console errors on any page
  for (const f of pages) { errs = []; await open(page, f); ok(errs.length === 0, "no console errors: " + f + (errs.length ? " " + errs.join(" | ") : "")); }
  // L1: one id and one workflow name per run page
  for (const f of pages.filter((x) => x.startsWith("run-page-") || x === "run-page.html")) {
    await open(page, f);
    const r = await page.evaluate(() => { const t = document.title.split(" · "); const c = document.querySelectorAll(".crumbs a, .crumbs b"); return { tw: t[0], tid: t[t.length - 1], cw: c[1]?.textContent, cid: c[2]?.textContent, full: c[2]?.title, link: c[1]?.getAttribute("href") }; });
    ok(r.tw === r.cw && r.tid === r.cid && r.full.includes(r.cw + "-" + r.cid) && r.link.endsWith("=" + r.cw), "one id and workflow: " + f + " " + r.tw + "/" + r.tid);
  }
  // L1: search fixture count equals marked lines
  await open(page, "run-page-search.html");
  const s = await page.evaluate(() => ({ marked: document.querySelectorAll(".log .ln:has(mark)").length, text: document.querySelector(".hits").textContent, status: document.querySelector(".foot").textContent }));
  ok(s.text.includes(" of " + s.marked + " hits") && s.status.includes(s.marked + " hits"), "search count: " + s.marked + " marked lines; '" + s.text + "'");
  // L1: no design text in the loading state
  await open(page, "run-page-loading.html");
  const lt = await page.evaluate(() => document.querySelector(".foot").textContent);
  ok(!/1,000,000|under 1 second/.test(lt), "loading state text: '" + lt + "'");
  // R1: the first error comes into view by scrolling the real log
  await open(page, "run-page.html");
  const fe = await page.evaluate(() => { const l = document.querySelector(".log"), f = l.querySelector(".first"), lr = l.getBoundingClientRect(), fr = f.getBoundingClientRect(); const lines = [...l.querySelectorAll(".ln")]; return { scrollTop: Math.round(l.scrollTop), linesAbove: Math.round((fr.top - lr.top) / 19), visible: fr.top >= lr.top && fr.bottom <= lr.bottom, firstDomLine: lines[0].dataset.no, errorLine: f.dataset.no, linkTarget: document.querySelector("a[href='#first']") && !!document.getElementById("first") }; });
  ok(fe.scrollTop > 0 && fe.visible && fe.linesAbove >= 3 && Number(fe.firstDomLine) < Number(fe.errorLine) - 50, "first error scrolled into view: " + JSON.stringify(fe));
  // R3: arrow keys over steps
  const keys = await (async () => { const b = page.locator(".slist .sb"); await b.nth(3).focus(); await page.keyboard.press("ArrowDown"); const a = await page.evaluate(() => document.activeElement.querySelector(".nm").textContent); await page.keyboard.press("ArrowUp"); await page.keyboard.press("ArrowUp"); const b2 = await page.evaluate(() => document.activeElement.querySelector(".nm").textContent); await page.keyboard.press("Enter"); const cur = await page.evaluate(() => document.querySelector(".sb[aria-current=step] .nm").textContent); return { down: a, up2: b2, cur }; })();
  ok(keys.down === "push-image" && keys.up2 === "unit-tests", "arrow keys: Down from build-image -> " + keys.down + ", Up twice -> " + keys.up2 + ", Enter selects " + keys.cur);
  // R5: copying several lines gives one line each, timestamp and text together
  const cp = await page.evaluate(() => { const ls = [...document.querySelectorAll(".log .ln")]; const i = ls.findIndex((x) => x.classList.contains("first")); const r = document.createRange(); r.setStartBefore(ls[i]); r.setEndAfter(ls[i + 2]); getSelection().removeAllRanges(); getSelection().addRange(r); let got = null; document.addEventListener("copy", (e) => { got = e.clipboardData.getData("text/plain"); }); document.execCommand("copy"); return got; });
  const cl = (cp || "").split("\n");
  ok(cl.length === 3 && cl.every((x) => /^\d\d:\d\d:\d\d\.\d{3} \S/.test(x)), "copy 3 lines: " + JSON.stringify(cp));
  // R14: the ? hotkey, and no firing while typing
  await open(page, "run-page.html");
  await page.locator(".log").focus(); await page.keyboard.press("?");
  const h1 = await page.evaluate(() => ({ shown: !document.getElementById("helppop").hidden, exp: document.querySelector("[data-help]").getAttribute("aria-expanded") }));
  await page.keyboard.press("Escape");
  const h2 = await page.evaluate(() => ({ shown: !document.getElementById("helppop").hidden, focus: document.activeElement.hasAttribute("data-help") }));
  await page.locator("#ls").focus(); await page.keyboard.press("?");
  const h3 = await page.evaluate(() => !document.getElementById("helppop").hidden);
  ok(h1.shown && h1.exp === "true" && !h2.shown && h2.focus && !h3, "? opens, Esc closes and returns focus to the ? button, ? in the search box does nothing: " + JSON.stringify({ h1, h2, h3 }));
  // R37, L3: Esc and focus return on the Git chip
  await open(page, "workflow-editor-git-conflict.html");
  await page.locator("#gitpop .btn").nth(1).focus(); await page.keyboard.press("Escape");
  const g1 = await page.evaluate(() => ({ shown: !document.getElementById("gitpop").hidden, exp: document.querySelector(".chip.git").getAttribute("aria-expanded"), focus: document.activeElement.classList.contains("git") }));
  await page.locator(".chip.git").click();
  const g2 = await page.evaluate(() => !document.getElementById("gitpop").hidden);
  await page.locator("#gitpop .btn").nth(0).focus(); await page.keyboard.press("Escape");
  const g3 = await page.evaluate(() => ({ shown: !document.getElementById("gitpop").hidden, focus: document.activeElement.classList.contains("git") }));
  ok(!g1.shown && g1.exp === "false" && g1.focus && g2 && !g3.shown && g3.focus, "Git chip: Esc closes and focuses the chip, click reopens, Esc again: " + JSON.stringify({ g1, g2, g3 }));
  // L3 (re-check of 1f5d26f8): popover anchored to its chip, in the Tab path, closed by an outside click, one repo in the long fixture, unlink confirm focus
  for (const f of pages.filter((x) => x.startsWith("workflow-editor"))) {
    await open(page, f);
    if ((await page.locator(".chip.git").getAttribute("aria-expanded")) !== "true") await page.locator(".chip.git").click();
    const a = await page.evaluate(() => { const c = document.querySelector(".chip.git").getBoundingClientRect(), p = document.getElementById("gitpop").getBoundingClientRect(); return { cl: Math.round(c.left), pl: Math.round(p.left), gap: Math.round(p.top - c.bottom), inView: p.right <= innerWidth && p.bottom <= innerHeight }; });
    ok(Math.abs(a.cl - a.pl) <= 1 && a.gap >= 0 && a.gap <= 12 && a.inView, "popover left edge on the chip's left edge, just below it: " + f + " " + JSON.stringify(a));
    await page.locator(".chip.git").focus(); await page.keyboard.press("Tab");
    const t = await page.evaluate(() => ({ inPop: document.getElementById("gitpop").contains(document.activeElement), tag: document.activeElement.textContent.trim().slice(0, 20) }));
    ok(t.inPop, "Tab from the open chip lands in the popover: " + f + " '" + t.tag + "'");
    await page.mouse.click(w - 150, h - 150);
    const o = await page.evaluate(() => ({ shown: !document.getElementById("gitpop").hidden, exp: document.querySelector(".chip.git").getAttribute("aria-expanded") }));
    ok(!o.shown && o.exp === "false", "click outside closes the popover: " + f + " " + JSON.stringify(o));
  }
  await open(page, "workflow-editor-git-long.html");
  const lg = await page.evaluate(() => { const c = document.querySelector(".chip.git"), p = document.getElementById("gitpop"); const repo = c.querySelector(".a").textContent, br = c.querySelector(".b").textContent.replace(/\u00a0/g, " ").replace(/^ · /, ""); return { repo, br, pop: p.querySelector(".gl").textContent, other: /acme\/flows/.test(document.body.textContent) }; });
  ok(lg.pop.includes(lg.repo) && lg.pop.includes(lg.br) && !lg.other, "long fixture: one repo and one branch in chip, tooltip and popover: " + JSON.stringify(lg));
  await open(page, "workflow-editor-git-unlink-confirm.html");
  const u1 = await page.evaluate(() => { const c = document.querySelector(".confirm"); return { modal: c.getAttribute("aria-modal"), role: c.getAttribute("role"), focus: document.activeElement.textContent.trim() }; });
  await page.keyboard.press("Tab"); await page.keyboard.press("Tab");
  const u2 = await page.evaluate(() => document.activeElement.textContent.trim());
  await page.keyboard.press("Escape");
  const u3 = await page.evaluate(() => ({ confirmShown: !document.querySelector(".confirm").hidden, focusUnlink: document.activeElement.hasAttribute("data-unlink"), popShown: !document.getElementById("gitpop").hidden }));
  ok(u1.modal === "true" && u1.role === "alertdialog" && u1.focus === "Cancel" && u2 === "Cancel" && !u3.confirmShown && u3.focusUnlink && u3.popShown, "unlink confirm: aria-modal, focus on Cancel, Tab stays inside, Esc closes it and returns focus to Unlink: " + JSON.stringify({ u1, u2, u3 }));
  await page.locator("[data-unlink]").click();
  const u4 = await page.evaluate(() => ({ shown: !document.querySelector(".confirm").hidden, focus: document.activeElement.textContent.trim() }));
  ok(u4.shown && u4.focus === "Cancel", "Unlink... opens the confirm with focus on Cancel: " + JSON.stringify(u4));
  // L3: the Conflict popover reason, the chip tooltip
  await open(page, "workflow-editor-git-conflict.html");
  const why = await page.evaluate(() => { document.querySelector(".chip.git").click(); return document.getElementById("why-push").textContent; });
  ok(/Git has a newer version/.test(why) && !/matches Git/.test(why), "Conflict popover reason: '" + why + "'");
  for (const f of pages.filter((x) => x.startsWith("workflow-editor"))) {
    await open(page, f);
    const c = await page.evaluate(() => { const c = document.querySelector(".chip.git"), a = c.querySelector(".a"); return { title: c.title, repo: a ? a.textContent + c.querySelector(".b").textContent.replace(/\u00a0/g, " ") : null }; });
    ok(c.repo === null ? /Not linked/.test(c.title) : c.title === c.repo, "chip tooltip names the chip's repo: " + f + " '" + c.title + "'");
  }
  // R22: Started by hidden under 1366, titles on Retried and the group row
  await open(page, "runs-list.html");
  const sb = await page.evaluate(() => getComputedStyle(document.querySelectorAll(".rt th")[3]).display);
  ok((w < 1366) === (sb === "none"), "Started by column at " + w + ": display " + sb);
  await open(page, "runs-list-retry.html");
  const rt = await page.evaluate(() => document.querySelector("a.retried").closest("td").title);
  ok(/7e21c0aa/.test(rt), "Retried cell title: '" + rt + "'");
  await open(page, "run-page.html");
  const gt = await page.evaluate(() => [...document.querySelectorAll(".sb")].find((b) => /scan-images/.test(b.textContent)).title);
  ok(/scan-images/.test(gt), "group row title: '" + gt + "'");
  await page.close();
}
await browser.close();
console.log(fails ? "FAILED: " + fails : "ALL PASSED");
process.exit(fails ? 1 : 0);
