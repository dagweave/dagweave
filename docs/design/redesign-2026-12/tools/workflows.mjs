// Generates the workflows, triggers, first-run, history, help and sign-in prototypes into ../prototype. Run: node workflows.mjs
import { writeFileSync } from "node:fs";
import { esc, head, foot, page, USERS } from "./shell-chrome.mjs";
const META = import.meta.url;

const dir = new URL("../prototype/", META).pathname;
const written = [];
const out = (name, html) => { writeFileSync(dir + name, html); written.push(name); };
const U = { ...USERS, admin: { name: "Lena Fischer", email: "lena@example.test", init: "LF", role: "Admin", team: "Platform" } };
const longEmail = "firstname.middlenam.lastname.with.many.dots.and.a.very.long.local.part@a-very-long-company-name-for-testing.example.test";
const longWf = "nightly-warehouse-load-and-reconcile-customer-orders-across-eu-and-us-regions-v2";
const longTeam = "Data engineering platform and infrastructure operations for the whole company";
if (longWf.length !== 80) throw new Error("longWf " + longWf.length);
if (longEmail.length !== 120) throw new Error("longEmail " + longEmail.length);
const BD = { failed: ["b-failed", "Failed"], ok: ["b-ok", "Succeeded"], run: ["b-run", "Running"], wait: ["b-wait", "Queued"] };
const sw = (on, label, dis) => `<button type="button" class="sw" role="switch" aria-checked="${on}" aria-label="${esc(label)}" ${dis ? 'aria-disabled="true"' : ""}><i></i></button>`;

const WCSS = `
.page{position:relative}
.ph .cnt{color:var(--text-muted)}.ph .sp2{flex:1}
.relw{position:relative;display:inline-flex;align-items:center}
.relw .menu{top:calc(100% + 4px)}
.split{display:inline-flex}
.split .btn:first-child{border-radius:var(--r-md) 0 0 var(--r-md)}
.split .btn:last-child{border-radius:0 var(--r-md) var(--r-md) 0;border-left-color:rgba(255,255,255,.45);padding:0 var(--sp-4)}
.gsb b{font-weight:650;color:var(--accent-text)}
.ph .reason{white-space:normal}
.fstrip{flex:none;display:flex;align-items:center;gap:var(--sp-5);height:36px;padding:0 var(--page-pad);background:rgba(207,34,46,.07);border-bottom:1px solid rgba(207,34,46,.25);color:var(--danger-text);overflow:hidden;white-space:nowrap}
.fstrip .chips{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;display:block;color:var(--text-muted)}
.fstrip .chips a{color:var(--danger-text);font-weight:600;text-decoration:none}
.fstrip a.all{flex:none;font-weight:650;color:var(--danger-text)}
.wfl{display:grid;grid-template-columns:200px minmax(0,1fr);gap:var(--sp-6);align-items:start}
.fold h2{margin:var(--sp-5) 0 var(--sp-2);padding:0 var(--sp-4);font-size:var(--fs-xs);text-transform:uppercase;letter-spacing:.04em;color:var(--text-faint);font-weight:600}
.fold h2:first-child{margin-top:0}
.fold a{display:flex;justify-content:space-between;gap:var(--sp-3);padding:5px var(--sp-4);border-radius:var(--r-sm);color:var(--text);text-decoration:none;min-width:0}
.fold a span:first-child{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.fold a[aria-current=true]{background:var(--accent-subtle);color:var(--accent-text);font-weight:650}
.fold .c{color:var(--text-faint);font-size:var(--fs-sm)}
.foldsel{display:none;width:100%;height:28px;border:1px solid var(--border-strong);border-radius:var(--r-md);padding:0 var(--sp-4);background:var(--surface);margin-bottom:var(--sp-4)}
.tb{display:flex;align-items:center;gap:var(--sp-4);flex-wrap:wrap;margin-bottom:var(--sp-5)}
.tb .search{flex:1;min-width:150px;max-width:380px;width:auto}
.tb select,.sel{height:28px;border:1px solid var(--border-strong);border-radius:var(--r-md);padding:0 var(--sp-4);background:var(--surface)}
.tb .lab{color:var(--text-muted);font-size:var(--fs-sm);display:inline-flex;align-items:center;gap:var(--sp-3)}
.tb .stat{margin-left:auto}
.wt .nm{white-space:normal;overflow-wrap:anywhere;line-height:1.3;padding-top:var(--sp-3);padding-bottom:var(--sp-3)}
.wt .nm a{font-weight:650;color:var(--text);text-decoration:none}.wt .nm a:hover{text-decoration:underline}
.wt .sub{color:var(--text-faint);font-size:var(--fs-sm);font-weight:400;margin-top:1px}
.pin{display:inline-block;width:8px;height:8px;border-radius:50% 50% 50% 0;transform:rotate(-45deg);background:var(--accent);margin-right:6px;vertical-align:baseline}
.wt td.act,.tt td.act{overflow:visible;position:relative;text-align:right;padding-right:var(--sp-3)}
.wt .lr{text-decoration:none;color:var(--text-muted)}
.mopen{overflow:visible}
.menu .reasonrow{padding:var(--sp-3) var(--sp-4);color:var(--text-muted);font-size:var(--fs-sm);white-space:normal}
.menu [role=menuitem].dng{color:var(--danger-text)}
.menu [aria-disabled=true]{opacity:.55;cursor:not-allowed}
.rowm{position:relative;display:inline-block}
.rowm .menu{top:calc(100% - 2px);min-width:210px;text-align:left}
.pager{display:flex;align-items:center;gap:var(--sp-4);margin-top:var(--sp-5);flex-wrap:wrap}
.pager .pos{color:var(--text-muted)}
.scrim{position:absolute;inset:0;background:rgba(16,24,40,.45);display:grid;place-items:center;z-index:60;padding:var(--sp-5)}
.dlg{background:var(--surface);border-radius:var(--r-lg);box-shadow:0 16px 48px rgba(16,24,40,.3);width:min(460px,100%);padding:var(--sp-6);display:flex;flex-direction:column;gap:var(--sp-4)}
.dlg h2{margin:0;font-size:var(--fs-xl);overflow-wrap:anywhere}.dlg p{margin:0;color:var(--text-muted)}
.dlg .acts{display:flex;gap:var(--sp-4);justify-content:flex-end;flex-wrap:wrap;margin-top:var(--sp-3)}
.dlg ul{margin:0;padding-left:18px;color:var(--text-muted)}
.btn.danger.fill{background:var(--danger);border-color:var(--danger);color:#fff}
.sw{width:32px;height:18px;border-radius:9px;border:1px solid var(--border-strong);background:var(--border-strong);position:relative;cursor:pointer;padding:0;flex:none}
.sw i{position:absolute;top:1px;left:1px;width:14px;height:14px;border-radius:50%;background:#fff}
.sw[aria-checked=true]{background:var(--accent);border-color:var(--accent)}.sw[aria-checked=true] i{left:15px}
.sw[aria-disabled=true]{opacity:.55;cursor:not-allowed}
.wt .skelrow td{height:48px}
.hint{color:var(--text-muted);font-size:var(--fs-sm)}
.dnote{margin-top:var(--sp-6);border:1px dashed var(--border-strong);border-radius:var(--r-lg);padding:var(--sp-4) var(--sp-5);color:var(--text-muted);font-size:var(--fs-sm);background:var(--surface)}
.dnote b{color:var(--text)}
@media (max-width:1180px){.wt .c-tag{display:none}}
@media (max-width:980px){.wt .c-kind,.wt .c-by{display:none}}
@media (max-width:900px){.wfl{grid-template-columns:minmax(0,1fr)}.fold{display:none}.foldsel{display:block}}
@media (max-width:720px){
 .fstrip .chips{display:none}.fstrip .sp3{flex:1}
 .tbl.stack tr{position:relative;padding-right:44px}
 .tbl.stack td[data-l]::before{content:attr(data-l) ": ";color:var(--text-faint)}
 .tbl.stack td.nm{padding-top:2px;font-size:var(--fs-lg)}
 .tbl.stack td.act{position:absolute;right:6px;top:6px;width:auto;padding:0}
 .wt .c-kind,.wt .c-by,.wt .c-tag{display:block}
 .tb .stat{margin-left:0;flex-basis:100%}
 .rowm .menu{right:0}
}`;

const WF = [
 { n: "ci-example", k: "w", s: 7, lr: ["failed", "12m ago"], by: "priya@example.test", ed: "2h ago", ts: "24 Dec 2026, 10:14 UTC", tag: "v1.8.2", pin: 1, f: "ci", l: ["prod"] },
 { n: "data-transformations", k: "w", s: 9, lr: ["wait", "1m ago"], by: "marco@example.test", ed: "yesterday", ts: "23 Dec 2026, 16:40 UTC", tag: "v0.14.0", pin: 1, f: "data", l: ["nightly"] },
 { n: "map-reduce", k: "w", s: 5, lr: ["failed", "1d ago"], by: "marco@example.test", ed: "3d ago", ts: "21 Dec 2026, 09:05 UTC", tag: "", f: "data", l: [] },
 { n: "retry-backoff", k: "w", s: 4, lr: ["failed", "6h ago"], by: "lena@example.test", ed: "5d ago", ts: "19 Dec 2026, 14:22 UTC", tag: "", f: "", l: ["needs-review"] },
 { n: "dag-diamond", k: "w", s: 6, lr: ["ok", "20m ago"], by: "priya@example.test", ed: "6d ago", ts: "18 Dec 2026, 11:03 UTC", tag: "v2.0.1", f: "ci", l: [] },
 { n: "artifact-passing", k: "w", s: 3, lr: ["ok", "2h ago"], by: "dana@example.test", ed: "1w ago", ts: "17 Dec 2026, 08:50 UTC", tag: "v1.2.0", f: "", l: [] },
 { n: "nightly-backup", k: "c", s: 3, lr: ["ok", "10h ago"], by: "dana@example.test", ed: "1w ago", ts: "16 Dec 2026, 17:31 UTC", tag: "v3.1.0", f: "ops", l: ["prod", "nightly"] },
 { n: "warehouse-refresh", k: "c", s: 8, lr: ["ok", "9h ago"], by: "marco@example.test", ed: "2w ago", ts: "10 Dec 2026, 13:12 UTC", tag: "v0.14.0", f: "data", l: ["nightly"] },
 { n: "hello-world", k: "w", s: 1, lr: ["ok", "1h ago"], by: "priya@example.test", ed: "2w ago", ts: "9 Dec 2026, 10:00 UTC", tag: "", f: "", l: [] },
 { n: "coinflip", k: "w", s: 4, lr: ["ok", "8h ago"], by: "priya@example.test", ed: "3w ago", ts: "3 Dec 2026, 15:47 UTC", tag: "", f: "", l: [] },
 { n: "loops", k: "w", s: 5, lr: ["ok", "15h ago"], by: "lena@example.test", ed: "3w ago", ts: "2 Dec 2026, 12:19 UTC", tag: "", f: "", l: [] },
 { n: "release-notes-draft", k: "w", s: 2, lr: null, by: "dana@example.test", ed: "1mo ago", ts: "20 Nov 2026, 09:30 UTC", tag: "", f: "ops", l: ["needs-review"] },
 { n: "cleanup-old-artifacts", k: "c", s: 2, lr: ["ok", "3h ago"], by: "lena@example.test", ed: "1mo ago", ts: "14 Nov 2026, 16:05 UTC", tag: "v1.0.0", f: "ops", l: [] },
 { n: "image-scan", k: "w", s: 6, lr: ["ok", "5h ago"], by: "marco@example.test", ed: "2mo ago", ts: "12 Oct 2026, 11:44 UTC", tag: "v1.4.3", f: "ci", l: ["prod"] },
];
const kindLabel = { w: "Workflow", c: "Cron workflow" };
const menuItems = (role, name) => {
  const it = (t, o = {}) => `<a role="menuitem" href="${o.href || "#"}" ${o.dis ? 'aria-disabled="true"' : ""} class="${o.dng ? "dng" : ""}">${t}</a>`;
  if (role === "viewer") return it("Open", { href: "workflow-editor.html" }) + it("Runs of this workflow", { href: "runs-list.html" }) + it("History", { href: "history.html" }) + it("Share") + `<hr><div class="reasonrow">Rename, Duplicate, Move, Labels and Delete need the Editor role. Pin needs Admin.</div>`;
  const canPin = role === "owner" || role === "admin";
  return it("Open", { href: "workflow-editor.html" }) + it("Runs of this workflow", { href: "runs-list.html" }) + it("History", { href: "history.html" }) + "<hr>" + it("Rename") + it("Duplicate") + it("Share") + it("Move to folder") + it("Add label") + (canPin ? it("Pin for the team") : it("Pin for the team <span class=\"k\">Admin</span>", { dis: 1 })) + "<hr>" + it("Delete", { dng: 1 });
};
const wfRow = (w, o = {}) => {
  const email = o.email || w.by;
  const name = o.name || w.n;
  const sub = [w.f, ...w.l].filter(Boolean).join(" / ");
  const lr = w.lr ? `<a class="lr" href="run-page.html"><span class="badge ${BD[w.lr[0]][0]}">${BD[w.lr[0]][1]}</span> ${w.lr[1]}</a>` : '<span class="faint">No runs yet</span>';
  const open = o.menu;
  return `<tr><td class="nm wrap2">${w.pin ? '<span class="pin" title="Pinned by your team"></span><span class="vh">Pinned by your team: </span>' : ""}<a href="workflow-editor.html">${esc(name)}</a>${sub ? `<div class="sub">${esc(sub)}</div>` : ""}</td><td class="c-kind" data-l="Kind">${kindLabel[w.k]}</td><td class="num" data-l="Steps">${w.s}</td><td data-l="Last run">${lr}</td><td class="c-by muted" data-l="Edited by" title="${esc(email)}">${esc(email)}</td><td class="muted" data-l="Edited" title="${esc(w.ts)}">${w.ed}</td><td class="c-tag" data-l="Git tag">${w.tag ? `<span class="tag git">${w.tag}</span>` : '<span class="faint">None</span>'}</td><td class="act"><span class="rowm"><button type="button" class="iconbtn" aria-haspopup="menu" aria-expanded="${open ? "true" : "false"}" aria-label="Actions for ${esc(name)}">&#8943;</button>${open ? `<div class="menu" role="menu" aria-label="Actions for ${esc(name)}">${menuItems(o.role, name)}</div>` : ""}</span></td></tr>`;
};
const wfHead = '<colgroup><col><col class="c-kind" style="width:106px"><col style="width:56px"><col style="width:196px"><col class="c-by" style="width:150px"><col style="width:88px"><col class="c-tag" style="width:86px"><col style="width:44px"></colgroup><thead><tr><th scope="col">Name</th><th class="c-kind" scope="col">Kind</th><th class="num" scope="col">Steps</th><th scope="col">Last run</th><th class="c-by" scope="col">Edited by</th><th scope="col">Edited</th><th class="c-tag" scope="col">Git tag</th><th scope="col"><span class="vh">Actions</span></th></tr></thead>';
const wfTable = (rows, cls = "") => `<table class="tbl stack wt ${cls}" aria-label="Workflows">${wfHead}<tbody>${rows}</tbody></table>`;
const skelRows = (n) => Array.from({ length: n }, () => `<tr class="skelrow"><td class="nm"><span class="skel" style="width:60%"></span></td><td class="c-kind"><span class="skel" style="width:70%"></span></td><td><span class="skel" style="width:40%"></span></td><td><span class="skel" style="width:70%"></span></td><td class="c-by"><span class="skel" style="width:80%"></span></td><td><span class="skel" style="width:60%"></span></td><td class="c-tag"><span class="skel" style="width:60%"></span></td><td></td></tr>`).join("");
const folders = (cur = "All workflows", n = 14) => {
  const f = (t, c, h = "#") => `<a href="${h}" ${t === cur ? 'aria-current="true"' : ""}><span title="${esc(t)}">${esc(t)}</span><span class="c">${c}</span></a>`;
  return `<nav class="fold" aria-label="Folders and labels"><h2>Folders</h2>${f("All workflows", n)}${f("ci", 4)}${f("data", 3)}${f("ops", 3)}${f("Unfiled", 4)}<h2>Labels</h2>${f("prod", 3)}${f("nightly", 3)}${f("needs-review", 2)}</nav><label class="vh" for="foldsel">Folder or label</label><select class="foldsel" id="foldsel"><option>All workflows (${n})</option><option>Folder: ci (4)</option><option>Folder: data (3)</option><option>Folder: ops (3)</option><option>Label: prod (3)</option><option>Label: nightly (3)</option></select>`;
};
const gsPill = (n, open, c1 = true) => {
  const item = (done, t, d, link) => `<li class="${done ? "done" : ""}"><span class="ck" aria-hidden="true">${done ? "&#10003;" : ""}</span><span><b>${t}</b><span class="hint"> ${done ? "Done. " : ""}${d}</span>${!done && link ? ` <a href="${link[1]}">${link[0]}</a>` : ""}</span><span class="vh">${done ? "Done" : "Not done"}</span></li>`;
  const steps = [[c1, "Connect a cluster", c1 ? "prod-eks is connected." : "A workflow needs a cluster to run on.", ["Connect a cluster", "settings-connect.html"]], [n >= 2, "Create a workflow", n >= 2 ? "ci-example and 13 more exist." : "Start from a template, import YAML or build one.", ["New workflow", "workflow-editor.html"]], [n >= 3, "Run it", "Press Run in the editor, or from the Workflows list.", ["Run a workflow", "workflows-home.html"]], [n >= 4, "Read its log", "Open a run and pick a step.", ["Open Runs", "runs-list.html"]]];
  const pop = open ? `<div class="pop gspop" role="dialog" aria-label="Get started checklist"><h4>Get started, ${n} of 4</h4><p>Progress is shared by everyone on Platform and updates as you work.</p><ol class="cl">${steps.map((s) => item(s[0], s[1], s[2], s[3])).join("")}</ol><div class="foot"><button class="btn sm ghost" type="button">Hide checklist</button><span class="spacer"></span><a href="help.html">Open Help</a></div></div>` : "";
  return `<span class="relw"><button type="button" class="btn sm gsb" aria-haspopup="dialog" aria-expanded="${open ? "true" : "false"}">Get started <b>${n} of 4</b></button>${pop}</span>`;
};
const GSCSS = `
.gspop{width:360px;right:auto;left:0}
ol.cl{list-style:none;margin:0 0 var(--sp-3);padding:0;display:grid;gap:var(--sp-3)}
ol.cl li{display:grid;grid-template-columns:20px 1fr;gap:var(--sp-4);align-items:start}
ol.cl .ck{width:18px;height:18px;border-radius:50%;border:2px solid var(--border-strong);display:grid;place-items:center;font-size:11px;color:#fff;margin-top:1px}
ol.cl li.done .ck{background:var(--success);border-color:var(--success)}
ol.cl li.done b{color:var(--text-muted);font-weight:600}
@media (max-width:720px){.gspop{position:fixed;left:12px;right:12px;top:100px;width:auto}}`;
const stripHtml = (n, names) => `<div class="fstrip" role="status"><b>${n} failed runs in the last 24 hours</b><span class="chips">${names}</span><span class="sp3"></span><a class="all" href="runs-list.html?status=failed">Show failed runs</a></div>`;
const STRIP6 = stripHtml(6, '<a href="run-page.html">ci-example</a> (3), <a href="run-page.html">retry-backoff</a> (2), <a href="run-page.html">map-reduce</a> (1)');
const STRIP40 = stripHtml(40, '<a href="run-page.html">ci-example</a> (11), <a href="run-page.html">retry-backoff</a> (9), <a href="run-page.html">map-reduce</a> (6), <a href="run-page.html">data-transformations</a> (4), <a href="run-page.html">image-scan</a> (3), <a href="run-page.html">warehouse-refresh</a> (2), <a href="run-page.html">dag-diamond</a> (2), <a href="run-page.html">nightly-backup</a> (1), <a href="run-page.html">loops</a> (1), <a href="run-page.html">coinflip</a> (1) and 7 more workflows');
const newBtn = (role, menuOpen) => {
  if (role === "viewer") return `<span class="reason">Viewers cannot create workflows</span><span class="split"><button type="button" class="btn primary" aria-disabled="true">New workflow</button><button type="button" class="btn primary" aria-disabled="true" aria-haspopup="menu" aria-expanded="false" aria-label="More ways to create a workflow">&#9662;</button></span>`;
  const m = menuOpen ? `<div class="menu" role="menu" aria-label="New workflow"><a role="menuitem" href="workflow-editor.html">Blank workflow</a><a role="menuitem" href="library.html">From template <span class="k">Templates</span></a><a role="menuitem" href="#">Import YAML</a><a role="menuitem" href="library.html">Library</a></div>` : "";
  return `<span class="relw"><span class="split"><a class="btn primary" href="workflow-editor.html">New workflow</a><button type="button" class="btn primary" aria-haspopup="menu" aria-expanded="${menuOpen ? "true" : "false"}" aria-label="More ways to create a workflow">&#9662;</button></span>${m}</span>`;
};
const wfPage = (o) => {
  const role = o.role === undefined ? "owner" : o.role;
  const user = o.user === undefined ? U[role] : o.user;
  const rowsHtml = o.rows || WF.map((w, i) => wfRow(w, { role, menu: o.menu === i ? true : undefined })).join("");
  const total = o.total ?? WF.length;
  let body;
  if (o.state === "loading") body = `<div class="tb"><input class="search" type="search" aria-label="Search workflows" placeholder="Search workflows" disabled><span class="hint">Loading workflows</span></div>${wfTable(skelRows(9))}`;
  else if (o.state === "error") body = `<div class="errbox" role="alert"><div><b>Workflows did not load.</b> Your workflows are safe. Try again in a moment.</div><span class="sp"></span><details><summary>Details</summary><span class="mono">GET /api/workflows, 503, request 4c1e7b</span></details><button class="btn" type="button">Try again</button></div>`;
  else if (o.state === "noresults") body = `<div class="tb"><input class="search" type="search" aria-label="Search workflows" value="${esc(o.query)}"><span class="stat">0 of ${total} workflows</span></div><div class="empty"><h2>No workflows match "${esc(o.query)}"</h2><p>Search looks at name, label, folder and description. Check the spelling, or search for part of a name.</p><div class="acts"><button class="btn" type="button">Clear search</button></div></div>`;
  else if (o.state === "custom") body = o.custom;
  else body = `<div class="tb"><input class="search" type="search" aria-label="Search workflows by name, label, folder or description" placeholder="Search name, label, folder, description" ${o.query ? `value="${esc(o.query)}"` : ""}><label class="lab">Sort <select aria-label="Sort workflows"><option ${o.sort ? "" : "selected"}>Recently edited</option><option ${o.sort === "name" ? "selected" : ""}>Name A to Z</option><option>Last run</option></select></label><span class="stat">${o.statText || total + " workflows"}</span></div>${wfTable(rowsHtml, o.menu !== undefined ? "mopen" : "")}${o.pager || ""}`;
  const quiet = o.state === "loading" || o.state === "error";
  const strip = quiet ? "" : o.strip || "";
  const ph = `<div class="ph"><h1>Workflows</h1><span class="cnt">${quiet ? "" : o.cntText || total + " in Platform"}</span><span class="sp2"></span>${o.gs ? gsPill(o.gs[0], o.gs[1], o.gs[2]) : ""}${newBtn(role, o.newMenu)}</div>`;
  const main = o.state === "error" || o.bare ? body : `<div class="wfl">${folders(o.foldCur, total)}<div style="min-width:0">${o.noteTop || ""}${body}</div></div>`;
  return page(o.title || "Workflows", { cur: "wf", failed: o.failed ?? null, user, chip: o.chip || "one", ...(o.hdr || {}) }, ph + strip + (o.notice || "") + `<div class="pgbody"><div class="in">${main}</div></div>` + (o.dialog ? `<div class="scrim">${o.dialog}</div>` : ""), WCSS + GSCSS + (o.css || ""));
};


// ---------- Workflows home states ----------
out("workflows-home.html", wfPage({ failed: 6, strip: STRIP6 }));
out("workflows-home--one.html", wfPage({ rows: wfRow(WF[8], { role: "owner" }), total: 1, cntText: "1 in Platform", statText: "1 workflow" }));
const GEN_A = ["billing", "ingest", "report", "sync", "export", "audit", "ml-train", "etl", "backup", "lint"];
const GEN_B = ["daily", "hourly", "eu", "us", "full", "delta", "staging", "prod"];
const gen = Array.from({ length: 50 }, (_, i) => ({ n: `${GEN_A[i % 10]}-${GEN_B[Math.floor(i / 10) + (i % 3)]}-${String(i + 1).padStart(3, "0")}`, k: i % 7 === 0 ? "c" : "w", s: 2 + (i * 3) % 9, lr: i % 11 === 3 ? ["failed", `${i + 2}h ago`] : i % 13 === 5 ? null : ["ok", `${i % 23 + 1}h ago`], by: ["priya@example.test", "marco@example.test", "dana@example.test", "lena@example.test"][i % 4], ed: `${i % 6 + 1}w ago`, ts: `${(i % 27) + 1} Nov 2026, 1${i % 10}:${String((i * 7) % 60).padStart(2, "0")} UTC`, tag: i % 5 === 0 ? `v1.${i}.0` : "", f: i % 4 ? "" : "data", l: [] })).sort((a, b) => a.n.localeCompare(b.n));
const pager = (a, b, n) => `<div class="pager" role="navigation" aria-label="Pages"><span class="pos">Showing ${a} to ${b} of ${n}</span><span class="spacer"></span><button class="btn sm" type="button" aria-disabled="true">Previous 50</button><span class="reason">You are on the first page</span><button class="btn sm" type="button">Next 50</button></div>`;
out("workflows-home--500.html", wfPage({ failed: 6, strip: STRIP6, rows: gen.map((w) => wfRow(w, { role: "owner" })).join(""), total: 500, cntText: "500 in Platform", statText: "Showing 1 to 50 of 500, A to Z", sort: "name", foldCur: "All workflows", pager: pager(1, 50, 500) }));
out("workflows-home--no-results.html", wfPage({ failed: 6, strip: STRIP6, state: "noresults", query: "nightly-snapshot" }));
out("workflows-home--loading.html", wfPage({ state: "loading", failed: null }));
out("workflows-home--error.html", wfPage({ state: "error", failed: null }));
out("workflows-home--viewer.html", wfPage({ role: "viewer", failed: 6, strip: STRIP6, menu: 3, css: "" }));
const longRows = [
  wfRow({ ...WF[0], pin: 1, f: "continuous-integration-and-delivery-pipelines", l: ["production-critical", "owned-by-platform-team"] }, { role: "admin", name: longWf, email: longEmail }),
  wfRow({ ...WF[1], tag: "v10.221.4-rc.12+build.20261224" }, { role: "admin", name: "data-transformations-for-the-quarterly-finance-close-and-audit-evidence-export", email: longEmail }),
  wfRow(WF[2], { role: "admin" }), wfRow(WF[3], { role: "admin" }), wfRow(WF[4], { role: "admin" }),
].join("");
out("workflows-home--long-names.html", wfPage({ role: "long", failed: 6, strip: STRIP6, rows: longRows, total: 5, cntText: "5 in " + longTeam, statText: "5 workflows", hdr: { teams: 2 } }));
out("workflows-home--strip-40.html", wfPage({ failed: 40, strip: STRIP40 }));
out("workflows-home--row-menu.html", wfPage({ failed: 6, strip: STRIP6, menu: 3, role: "owner" }));
out("workflows-home--new-menu.html", wfPage({ failed: 6, strip: STRIP6, newMenu: true }));
out("workflows-home--delete-confirm.html", wfPage({ failed: 6, strip: STRIP6, dialog: `<div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="dt" aria-describedby="dd"><h2 id="dt">Delete ci-example?</h2><p id="dd">This removes the workflow for everyone on Platform. It cannot be undone from the app.</p><ul><li>Its 2 triggers are deleted and stop firing.</li><li>Its 143 runs are kept. They stay in Runs and show the workflow as deleted.</li><li>Saved versions in History are deleted. Git tags in your repository are not touched.</li></ul><div class="acts"><button class="btn" type="button">Cancel</button><button class="btn danger fill" type="button">Delete workflow</button></div></div>` }));

// ---------- History ----------
const HCSS = WCSS + `.ht td.src{white-space:normal}.ht td.sum{white-space:normal;overflow-wrap:anywhere}.crumbs{flex-wrap:wrap}
@media (max-width:720px){.tbl.stack tr{position:relative;padding-right:12px}.tbl.stack td[data-l]::before{content:attr(data-l) ": ";color:var(--text-faint)}}`;
const hist = [
  ["v42", "24 Dec 2026, 10:14:08 UTC", "Priya Rao", "priya@example.test", "Editor", "", "Raised the build-image timeout from 5m to 10m", 1],
  ["v41", "24 Dec 2026, 09:51:40 UTC", "Priya Rao", "priya@example.test", "Editor", "", "Added step push-image after build-image", 0],
  ["v40", "23 Dec 2026, 17:22:15 UTC", "Marco Silva", "marco@example.test", "Git push", "a3f9c1e", "Synced from main: image tag now comes from a parameter", 0],
  ["v39", "23 Dec 2026, 14:03:52 UTC", "Marco Silva", "marco@example.test", "Git push", "7b20d44", "Synced from main: renamed unit-tests to test", 0],
  ["v38", "22 Dec 2026, 11:38:09 UTC", "ci-bot (API token)", "ci-bot@example.test", "API", "", "Replaced the workflow from a CI job", 0],
  ["v37", "19 Dec 2026, 16:45:31 UTC", "Lena Fischer", "lena@example.test", "Editor", "", "Changed retry limit on checkout to 3", 0],
  ["v36", "18 Dec 2026, 09:12:00 UTC", "Dana Reyes", "dana@example.test", "Editor", "", "Added the notify step", 0],
  ["v35", "16 Dec 2026, 13:30:27 UTC", "Dana Reyes", "dana@example.test", "Editor", "", "Moved the workflow into the ci folder", 0],
  ["v34", "11 Dec 2026, 10:09:46 UTC", "Priya Rao", "priya@example.test", "Git push", "e41c9b0", "Synced from main: new default parameters", 0],
  ["v33", "2 Dec 2026, 15:55:03 UTC", "Marco Silva", "marco@example.test", "Editor", "", "Created from the Library template Build and test", 0],
];
const histRows = (role) => hist.map((h) => `<tr><td data-l="Version"><b>${h[0]}</b>${h[7] ? ' <span class="tag ok">Current</span>' : ""}</td><td data-l="Saved" class="mut">${h[1]}</td><td data-l="By" title="${esc(h[3])}">${esc(h[2])}</td><td class="src" data-l="Source">${h[4] === "Git push" ? `<span class="tag git">Git push</span> <code>${h[5]}</code>` : `<span class="tag">${h[4]}</span>`}</td><td class="sum" data-l="Change">${esc(h[6])}</td><td class="act"><a class="btn sm" href="workflow-editor.html">View</a> ${role === "viewer" ? '<button class="btn sm" type="button" aria-disabled="true">Restore</button>' : h[7] ? "" : '<button class="btn sm" type="button">Restore</button>'}</td></tr>`).join("");
const histPage = (o) => {
  const user = o.user === undefined ? U.owner : o.user;
  const rows = o.empty ? "" : histRows(o.role);
  const tbl = o.empty ? `<div class="empty"><h2>No saved versions to list</h2><p>Edits made before history was kept are not listed. The next time someone saves ci-example, the version appears here.</p><div class="acts"><a class="btn" href="workflow-editor.html">Back to the editor</a></div></div>` : `<table class="tbl stack ht" aria-label="Saved versions of ci-example"><colgroup><col style="width:104px"><col style="width:196px"><col style="width:170px"><col style="width:150px"><col><col style="width:150px"></colgroup><thead><tr><th scope="col">Version</th><th scope="col">Saved</th><th scope="col">By</th><th scope="col">Source</th><th scope="col">Change</th><th scope="col"><span class="vh">Actions</span></th></tr></thead><tbody>${rows}</tbody></table>`;
  const inner = `<div class="ph"><nav class="crumbs" aria-label="Breadcrumb"><a href="workflows-home.html">Workflows</a><span>/</span><a href="workflow-editor.html">ci-example</a><span>/</span></nav><h1>History</h1><span class="cnt">${o.empty ? "No versions" : "10 saved versions, newest first"}</span><span class="sp2"></span><a class="btn" href="workflow-editor.html">Back to the editor</a></div><div class="pgbody"><div class="in"><p class="hint" style="margin-top:0">Anyone who can read this workflow can read its history. Times are shown in UTC, the zone your team uses.${o.role === "viewer" ? "" : ""}</p>${o.role === "viewer" ? '<div class="note" style="margin-bottom:12px"><span class="reason">Restore needs the Editor role. You can still view any version.</span></div>' : ""}${tbl}</div></div>`;
  return page("History of ci-example", { cur: "wf", failed: 6, user }, inner, HCSS);
};
out("history.html", histPage({ role: "owner" }));
out("history--empty.html", histPage({ role: "owner", empty: true }));
out("history--viewer.html", histPage({ role: "viewer", user: U.viewer }));


// ---------- Triggers ----------
const TCSS = WCSS + `
.tt td{height:56px;white-space:normal;vertical-align:middle}
.tt td.tg b{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tt td.tg .s2,.tt td .s2{display:block;color:var(--text-muted);font-size:var(--fs-sm);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tt td.sp b{display:block;font:var(--fs-sm) var(--font-mono);overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:500}
.tt tr.sel td{background:var(--accent-subtle)}
.tt tr.grp th{background:var(--surface);border-bottom:1px solid var(--border);padding:var(--sp-4) var(--sp-5);font-size:var(--fs-md);color:var(--text)}
.tt tr.grp th a{font-weight:650;color:var(--text);text-decoration:none;overflow-wrap:anywhere}
.tt tr.grp th .hint{margin-left:var(--sp-4);font-weight:400}
.tt .acts{display:flex;align-items:center;gap:var(--sp-4);justify-content:flex-end}
.tt td.act{overflow:visible}
.tt .wi{display:inline-grid;place-items:center;width:16px;height:16px;border-radius:50%;background:var(--danger);color:#fff;font-size:11px;font-weight:700;margin-right:5px;vertical-align:middle}
.tt a.tl{color:var(--text);font-weight:650;text-decoration:none;display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.tt a.tl:hover{text-decoration:underline}
.tt .tag.argo{color:var(--artifact);border-color:rgba(124,58,237,.35);background:rgba(124,58,237,.08)}
.tgrid{display:grid;grid-template-columns:minmax(0,1fr);gap:var(--sp-6);align-items:start}
.tgrid.withpanel{grid-template-columns:minmax(0,1fr) 340px}
.tpanel{background:var(--surface);border:1px solid var(--border);border-radius:var(--r-lg);padding:var(--sp-5);position:sticky;top:0}
.tpanel h2{margin:0;font-size:var(--fs-lg);overflow-wrap:anywhere}
.tpanel .hd{display:flex;gap:var(--sp-4);align-items:flex-start;justify-content:space-between;margin-bottom:var(--sp-4)}
.tpanel .fld{margin-bottom:var(--sp-4)}
.tpanel .fld input[readonly]{background:var(--surface-3)}
.tpanel .prev{margin:0;padding:var(--sp-4) var(--sp-5);list-style:none;background:var(--surface-3);border-radius:var(--r-md);font-size:var(--fs-sm);display:grid;gap:2px}
.tpanel .prev li{display:flex;justify-content:space-between;gap:var(--sp-4)}
.tpanel .btns{display:flex;gap:var(--sp-4);align-items:center;flex-wrap:wrap;margin-top:var(--sp-5);padding-top:var(--sp-5);border-top:1px solid var(--border)}
.tpanel .urlbox{display:flex;gap:var(--sp-3);align-items:center}.tpanel .urlbox code{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:5px 6px}
.tpanel .helpbox{margin-top:var(--sp-4);color:var(--text-muted);font-size:var(--fs-sm)}
.tpanel .helpbox p{margin:0 0 var(--sp-3)}
h2.sec2{font-size:var(--fs-lg);margin:var(--sp-7) 0 var(--sp-2)}h2.sec2:first-child{margin-top:0}
.keybox{display:flex;gap:var(--sp-4);align-items:center;background:var(--surface-3);border:1px solid var(--border);border-radius:var(--r-md);padding:var(--sp-4) var(--sp-5)}
.keybox code{flex:1;min-width:0;overflow-wrap:anywhere;border:0;background:none;padding:0}
.withpanel .c-src{display:none}
@media (max-width:1500px){.withpanel col.c-spec{width:150px}}
@media (max-width:1280px){.withpanel col.c-spec{width:120px}.withpanel .hum{display:none}}
@media (max-width:1100px){.tgrid.withpanel{grid-template-columns:minmax(0,1fr)}.tpanel{position:static}.withpanel .c-src{display:table-cell}}
@media (max-width:980px){.tt .c-src{display:none}.tt .hum{display:none}}
@media (max-width:720px){
 .tt .c-src{display:block}.tt .hum{display:block}
 .tbl.stack tr.grp{padding:0}.tbl.stack tr.grp th{display:block}
 .tt td.act{position:static;width:100%}.tt .acts{justify-content:flex-start}
 .tt td.tg b{white-space:normal}
 .tbl.stack tr{padding-right:12px}
 .tt tr.sel td{background:none}
}`;
const TR = [
  { wf: "ci-example", name: "Nightly build", src: "Schedule", spec: "0 2 * * 1-5", hum: "Weekdays at 02:00", ent: "main", cl: "prod-eks", last: ["ok", "10h ago"], next: "Fri 02:00 UTC", nin: "in 13 h", on: true },
  { wf: "ci-example", name: "Main branch push", src: "Webhook", spec: "/hooks/ci-example/9f3a2c", hum: "Signed, GitHub push", ent: "main", cl: "prod-eks", last: ["failed", "12m ago"], next: "on request", nin: "", on: true },
  { wf: "data-transformations", name: "Warehouse refresh", src: "Schedule", spec: "30 3 * * *", hum: "Every day at 03:30", ent: "refresh", cl: "prod-eks", last: ["ok", "9h ago"], next: "Fri 03:30 CET", nin: "in 15 h", tz: "Europe/Berlin", on: true },
  { wf: "data-transformations", name: "Partner file upload", src: "Webhook", spec: "/hooks/data-transformations/p4rtn3r", hum: "Signed, any sender", ent: "ingest", cl: "prod-eks", last: ["ok", "3h ago"], next: "on request", nin: "", on: true, hook: true },
  { wf: "map-reduce", name: "Every 15 minutes", src: "Schedule", spec: "*/15 * * * *", hum: "Every 15 minutes", ent: "main", cl: "prod-eks", last: ["err", "14m ago"], next: "Thu 12:45 UTC", nin: "in 3 min", on: true, err: true },
  { wf: "retry-backoff", name: "Weekly soak test", src: "Schedule", spec: "0 6 * * 6", hum: "Saturdays at 06:00", ent: "main", cl: "staging-gke", last: ["ok", "5d ago"], next: "Paused", nin: "", on: false },
];
const ARGO = [
  { wf: "nightly-backup", spec: "0 */6 * * *", hum: "Every 6 hours", last: ["ok", "10h ago"], next: "Thu 18:00 UTC", nin: "in 5 h" },
  { wf: "cleanup-old-artifacts", spec: "15 4 * * 0", hum: "Sundays at 04:15", last: ["ok", "3d ago"], next: "Sun 04:15 UTC", nin: "in 3 d" },
];
const lastCell = (l, errTitle) => l[0] === "err" ? `<span class="wi" role="img" aria-label="${esc(errTitle)}" title="${esc(errTitle)}">!</span><b style="color:var(--danger-text);font-weight:650">Did not start</b><span class="s2">${l[1]}</span>` : `<span class="badge ${BD[l[0]][0]}">${BD[l[0]][1]}</span><span class="s2">${l[1]}</span>`;
const ERRT = "Did not start: prod-eks was offline at 12:30 UTC";
const tMenu = (t, role) => { const d = role === "viewer"; const it = (x, o = {}) => `<a role="menuitem" href="#" ${d || o.dis ? 'aria-disabled="true"' : ""} class="${o.dng ? "dng" : ""}">${x}</a>`; return it("Edit") + it("Parameters") + (t.hook ? '<a role="menuitem" href="#">Copy URL</a>' + it("New signing key") : "") + "<hr>" + it("Delete", { dng: 1 }) + (d ? '<div class="reasonrow">Needs the Editor role</div>' : ""); };
const trRow = (t, o) => {
  const dis = o.role === "viewer";
  const t1 = o.flat ? esc(t.wf) : esc(t.name);
  const t2 = o.flat ? `${esc(t.name)} &middot; ${t.ent} on ${t.cl}` : `${t.ent} on ${esc(t.cl)}`;
  const title = o.errTitle || ERRT;
  return `<tr class="${o.sel === t.name ? "sel" : ""}"><td data-l="State"><span class="tag ${t.err ? "bad" : t.on ? "ok" : ""}">${t.err ? "Needs attention" : t.on ? "Active" : "Paused"}</span></td><td class="tg" data-l="Target"><a class="tl" href="#" title="${esc(t.name)}">${t1}</a><span class="s2" title="${esc(t2.replace(/&middot;/g, "-"))}">${t2}</span></td><td class="c-src" data-l="Source">${t.src}</td><td class="sp" data-l="Spec" title="${esc(t.spec)}${t.tz ? ", zone " + t.tz : ""}"><b>${esc(t.spec)}</b><span class="s2 hum">${t.hum}</span></td><td data-l="Last run">${lastCell(t.last, title)}</td><td data-l="Next run" title="${t.next === "on request" ? "Runs when the webhook is called" : t.next}">${t.next === "on request" ? '<span class="muted">on request</span><span class="s2">webhook</span>' : t.next === "Paused" ? '<span class="muted">Paused</span><span class="s2">enable to resume</span>' : `${t.next}<span class="s2">${t.nin}</span>`}</td><td class="act"><div class="acts"><button type="button" class="btn sm" ${dis ? 'aria-disabled="true"' : ""} aria-label="Run now: ${esc(t.name)}">Run now</button>${sw(t.on, (t.on ? "Enabled: " : "Disabled: ") + t.name, dis)}<span class="rowm"><button type="button" class="iconbtn" aria-haspopup="menu" aria-expanded="${o.menu === t.name ? "true" : "false"}" aria-label="Actions for trigger ${esc(t.name)}">&#8943;</button>${o.menu === t.name ? `<div class="menu" role="menu" aria-label="Actions for trigger ${esc(t.name)}">${tMenu(t, o.role)}</div>` : ""}</span></div></td></tr>`;
};
const tHead = '<colgroup><col style="width:104px"><col><col class="c-src" style="width:88px"><col class="c-spec" style="width:176px"><col style="width:128px"><col style="width:132px"><col style="width:196px"></colgroup><thead><tr><th scope="col">State</th><th scope="col">Target</th><th class="c-src" scope="col">Source</th><th scope="col">Spec</th><th scope="col">Last run</th><th scope="col">Next run</th><th scope="col"><span class="vh">Actions</span></th></tr></thead>';
const triggersTable = (list, o) => {
  let body;
  if (o.flat) body = `<tbody>${list.map((t) => trRow(t, o)).join("")}</tbody>`;
  else { const g = {}; list.forEach((t) => (g[t.wf] = g[t.wf] || []).push(t)); body = Object.entries(g).map(([w, ts]) => `<tbody><tr class="grp"><th colspan="7" scope="colgroup"><a href="workflow-editor.html">${esc(w)}</a><span class="hint">${ts.length} ${ts.length === 1 ? "trigger" : "triggers"}</span></th></tr>${ts.map((t) => trRow(t, o)).join("")}</tbody>`).join(""); }
  return `<table class="tbl stack tt ${o.menu ? "mopen" : ""}" aria-label="Dagweave triggers">${tHead}${body}</table>`;
};
const argoTable = () => `<table class="tbl stack tt" aria-label="Argo schedules">${tHead}<tbody>${ARGO.map((a) => `<tr><td data-l="State"><span class="tag argo">Argo schedule</span></td><td class="tg" data-l="Target"><a class="tl" href="#" title="${a.wf}">${a.wf}</a><span class="s2">Runs in prod-eks</span></td><td class="c-src" data-l="Source">Argo</td><td class="sp" data-l="Spec" title="${a.spec}"><b>${a.spec}</b><span class="s2 hum">${a.hum}</span></td><td data-l="Last run"><span class="badge b-ok">Succeeded</span><span class="s2">${a.last[1]}</span></td><td data-l="Next run">${a.next}<span class="s2">${a.nin}</span></td><td class="act"><div class="acts"><a class="btn sm" href="workflow-editor.html" aria-label="Open ${a.wf} in the editor">Open in editor</a></div></td></tr>`).join("")}</tbody></table>`;
const panel = (kind, o = {}) => {
  const ro = o.role === "viewer";
  const rd = ro ? "readonly" : "";
  const t = kind === "hook" ? TR[3] : kind === "err" ? TR[4] : o.t || TR[0];
  const isHook = kind === "hook";
  const errBox = kind === "err" ? `<div class="note bad" style="margin-bottom:12px;flex-direction:column;gap:6px" role="status"><span><b>The 12:30 UTC run did not start.</b> The cluster prod-eks was offline, so Dagweave could not create it. It tried 3 times, then gave up. The next run is due at 12:45 UTC.</span><a href="settings-clusters.html">Open Clusters in Settings</a></div>` : "";
  const schedule = `<div class="fld"><span class="l">Starts when</span><div class="seg" role="group" aria-label="Starts when"><button type="button" aria-pressed="${!isHook}">Schedule</button><button type="button" aria-pressed="${isHook}">Webhook</button></div></div>
<div class="fld"><label for="cron">Cron spec</label><input id="cron" class="mono" value="${esc(t.spec)}" ${rd}><span class="h">Five fields: minute, hour, day of month, month, day of week. ${esc(t.spec)} means ${t.hum.toLowerCase()}.</span></div>
<div class="fld"><label for="tz">Time zone</label><select id="tz" ${ro ? 'aria-disabled="true"' : ""}><option>${t.tz || "UTC"}</option></select></div>
<div class="fld"><span class="l">Next runs</span><ul class="prev"><li><span>Fri 25 Dec 02:00 UTC</span><span class="muted">in 13 h</span></li><li><span>Mon 28 Dec 02:00 UTC</span><span class="muted">in 3 d</span></li><li><span>Tue 29 Dec 02:00 UTC</span><span class="muted">in 4 d</span></li></ul><span class="h">Times follow the zone above. Your browser is in GMT.</span></div>
<div class="fld"><label for="ovl">If the last run is still going</label><select id="ovl" ${ro ? 'aria-disabled="true"' : ""}><option>Skip this run</option><option>Start another alongside</option><option>Stop the old run and start this one</option></select><span class="h">Skipped runs are listed in Runs as skipped, so a long run never goes unseen.</span></div>`;
  const hook = `<div class="fld"><span class="l">Starts when</span><div class="seg" role="group" aria-label="Starts when"><button type="button" aria-pressed="false">Schedule</button><button type="button" aria-pressed="true">Webhook</button></div></div>
<div class="fld"><span class="l">Webhook URL</span><div class="urlbox"><code title="https://dagweave.example.test/hooks/data-transformations/p4rtn3r">https://dagweave.example.test/hooks/data-transformations/p4rtn3r</code><button class="btn sm" type="button">Copy URL</button></div><span class="h">Senders sign each request with the signing key. Next run: on request.</span></div>
<div class="fld"><span class="l">Signing key</span><div class="urlbox"><span class="muted">Created 3 Dec 2026 by Dana Reyes</span><span class="spacer"></span><button class="btn sm" type="button" ${ro ? 'aria-disabled="true"' : ""}>New signing key</button></div></div>
<div class="fld"><label for="ovl">If the last run is still going</label><select id="ovl"><option>Start another alongside</option></select><span class="h">Webhook calls are never dropped, so the default is to run alongside.</span></div>`;
  return `<aside class="tpanel" aria-label="Trigger details"><div class="hd"><h2>${esc(t.name)}</h2><button class="iconbtn" type="button" aria-label="Close the trigger panel">&#10005;</button></div>${errBox}
<div class="fld"><label for="tn">Name</label><input id="tn" value="${esc(t.name)}" ${rd}></div>
<div class="fld"><label for="tw">Workflow</label><select id="tw" ${ro ? 'aria-disabled="true"' : ""}><option>${esc(t.wf)}</option></select></div>
<div class="fld"><label for="tc">Runs on</label><select id="tc" ${ro ? 'aria-disabled="true"' : ""}><option>${t.cl}, entry point ${t.ent}</option></select></div>
${isHook ? hook : schedule}
<div class="fld"><span class="l">Parameters</span><button class="btn sm" type="button" style="align-self:flex-start">Edit parameters (2)</button></div>
<div class="btns">${ro ? '<button class="btn primary" type="button" aria-disabled="true">Save changes</button><span class="reason">Needs the Editor role</span>' : '<button class="btn primary" type="button">Save changes</button><button class="btn" type="button">Cancel</button><span class="spacer"></span><button class="btn danger ghost" type="button">Delete trigger</button>'}</div>
<div class="helpbox"><p><b>Run now</b> starts one run straight away and leaves the schedule alone. It needs the Editor role.</p><p>This is a Dagweave trigger: Dagweave starts the run. To let Argo run a schedule inside the cluster, deploy it from the editor as an Argo schedule.</p></div></aside>`;
};
const newTrig = (role, o = {}) => role === "viewer" ? `<span class="reason">Needs the Editor role</span><button class="btn primary" type="button" aria-disabled="true">New trigger</button>` : o.noCluster ? `<span class="reason">Connect a cluster first</span><button class="btn primary" type="button" aria-disabled="true">New trigger</button>` : `<button class="btn primary" type="button">New trigger</button>`;
const trPage = (o) => {
  const role = o.role === undefined ? "owner" : o.role;
  const user = o.user === undefined ? U[role] : o.user;
  const quiet = o.state === "loading" || o.state === "error";
  const ph = `<div class="ph"><h1>Triggers</h1><span class="cnt">${quiet ? "" : o.cnt || "6 triggers and 2 Argo schedules"}</span><span class="sp2"></span>${newTrig(role, o)}</div>`;
  const tools = (filtered) => `<div class="tb"><label class="lab">Workflow <select aria-label="Filter by workflow"><option>${filtered ? "ci-example" : "All workflows"}</option></select></label>${filtered ? '<button class="btn sm" type="button">Clear filter</button>' : ""}<span class="spacer"></span><div class="seg" role="group" aria-label="Layout"><button type="button" aria-pressed="${!o.flat}">Grouped by workflow</button><button type="button" aria-pressed="${!!o.flat}">Flat list</button></div></div>`;
  let main;
  if (o.state === "loading") main = `<table class="tbl stack tt" aria-label="Triggers, loading">${tHead}<tbody>${Array.from({ length: 6 }, () => '<tr><td><span class="skel" style="width:60%"></span></td><td><span class="skel" style="width:70%"></span></td><td class="c-src"><span class="skel" style="width:60%"></span></td><td><span class="skel" style="width:80%"></span></td><td><span class="skel" style="width:60%"></span></td><td><span class="skel" style="width:60%"></span></td><td></td></tr>').join("")}</tbody></table><p class="hint">Loading triggers</p>`;
  else if (o.state === "error") main = `<div class="errbox" role="alert"><div><b>Triggers did not load.</b> Your triggers are unchanged and keep firing. Try again in a moment.</div><span class="sp"></span><details><summary>Details</summary><span class="mono">GET /api/triggers, 500, request 91d20c</span></details><button class="btn" type="button">Try again</button></div>`;
  else if (o.state === "empty") main = `<div class="empty"><h2>${o.noCluster ? "Triggers need a cluster" : "No triggers yet"}</h2><p>${o.noCluster ? "A trigger starts a workflow on a schedule or when a webhook is called, and the run happens on a cluster. No cluster is connected yet." : "A trigger starts a workflow on a schedule or when a webhook is called. Add one to run a workflow without pressing Run."}</p><div class="acts">${o.noCluster ? (role === "owner" || role === "admin" ? '<a class="btn primary" href="settings-connect.html">Connect a cluster</a>' : '<span class="note">Ask an admin to connect a cluster: Dana Reyes or Lena Fischer.</span>') : '<button class="btn primary" type="button">New trigger</button><a class="btn" href="workflows-home.html">Open Workflows</a>'}</div></div>`;
  else if (o.state === "filtered") main = tools(true) + `<div class="empty"><h2>No triggers for ci-example</h2><p>This workflow has no trigger. Add one, or clear the filter to see the rest.</p><div class="acts"><button class="btn primary" type="button">New trigger</button><button class="btn" type="button">Clear filter</button></div></div>`;
  else {
    const list = o.list || TR;
    main = `${o.note || ""}${tools(false)}<h2 class="sec2">Dagweave triggers</h2><p class="hint" style="margin:0 0 8px">Dagweave starts these runs from this server.</p><div class="tgrid ${o.panel ? "withpanel" : ""}"><div style="min-width:0">${triggersTable(list, { ...o, role })}</div>${o.panel ? panel(o.panel, { role, t: o.panelT }) : ""}</div><h2 class="sec2">Argo schedules</h2><p class="hint" style="margin:0 0 8px">Argo starts these inside the cluster. They are read only here: change one in the editor and use Deploy schedule.</p>${argoTable()}${o.dnote || ""}`;
  }
  return page(o.title || "Triggers", { cur: "triggers", failed: o.failed ?? 6, user, chip: o.chip || "one", ...(o.hdr || {}) }, ph + `<div class="pgbody"><div class="in">${main}</div></div>` + (o.dialog ? `<div class="scrim">${o.dialog}</div>` : ""), TCSS + (o.css || ""));
};
out("triggers.html", trPage({ panel: "sched", sel: "Nightly build" }));
out("triggers--row-menu.html", trPage({ menu: "Partner file upload" }));
const dlg = (id, h, body, acts) => `<div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="${id}t"><h2 id="${id}t">${h}</h2>${body}<div class="acts">${acts}</div></div>`;
out("triggers--confirm-key.html", trPage({ panel: "hook", panelT: TR[3], sel: "Partner file upload", dialog: dlg("k", "Create a new signing key for Partner file upload?", "<p>The current webhook URL's signature stops validating. Senders must be updated.</p><p>The new key is shown once, right after you confirm. Copy it then.</p>", '<button class="btn" type="button">Cancel</button><button class="btn primary" type="button">Create new key</button>') }));
out("triggers--new-key.html", trPage({ panel: "hook", panelT: TR[3], sel: "Partner file upload", dialog: dlg("n", "New signing key for Partner file upload", '<p>This is the only time the key is shown. Copy it now and give it to the senders. The old key no longer works.</p><div class="keybox"><code>dwk_live_7Hq2mV9xT4pLr8WcN3sYb6Ze1aKd5UfJ</code><button class="btn sm" type="button">Copy</button></div><span class="reason">After you close this, the key cannot be shown again. Create another key if you lose it.</span>', '<button class="btn primary" type="button">Done</button>') }));
out("triggers--confirm-delete.html", trPage({ panel: "sched", sel: "Nightly build", dialog: dlg("d", "Delete the trigger Nightly build?", "<p>It stops firing now. Its 38 earlier runs are kept in Runs. The workflow ci-example is not changed.</p>", '<button class="btn" type="button">Cancel</button><button class="btn danger fill" type="button">Delete trigger</button>') }));
out("triggers--empty.html", trPage({ state: "empty", failed: null }));
out("triggers--empty--no-cluster.html", trPage({ state: "empty", noCluster: true, chip: "none", failed: null, role: "admin" }));
out("triggers--empty--no-cluster-member.html", trPage({ state: "empty", noCluster: true, chip: "none", failed: null, role: "editor" }));
out("triggers--filtered-empty.html", trPage({ state: "filtered", failed: null }));
out("triggers--error.html", trPage({ state: "error", failed: null }));
out("triggers--loading.html", trPage({ state: "loading", failed: null }));
out("triggers--viewer.html", trPage({ role: "viewer", panel: "sched", sel: "Nightly build", note: '<div class="note info" style="margin-bottom:12px"><span class="reason">You are a Viewer, so this page is read only. Run now starts a run and needs the Editor role. Enabling, Edit and Delete need it too.</span></div>' }));
out("triggers--last-error.html", trPage({ panel: "err", sel: "Every 15 minutes", panelT: TR[4], chip: "offline" }));
out("triggers--auth-off.html", trPage({ user: null, role: "owner", note: '<div class="note warn" style="margin-bottom:12px"><span>Sign-in is off on this server, so anyone who can reach it can edit triggers and call their webhook URLs. Turn on sign-in in <a href="settings-notifications.html">Settings</a> to limit that.</span></div>' }));
const LONGT = { wf: longWf, name: "Reconcile every region at the start of the business day with a very long trigger name", src: "Schedule", spec: "0 0,30 8-18/2 1,15 JAN,FEB,MAR,APR,MAY,JUN,JUL,AUG,SEP,OCT,NOV,DEC MON-FRI", hum: "Twice an hour, 08:00 to 18:00 on weekdays", ent: "run-nightly-reconciliation-with-regional-fan-out", cl: "platform-prod-eu-west-1-blue-green-cluster-01", last: ["ok", "2h ago"], next: "Mon 08:00 CEST", nin: "in 3 d", tz: "Europe/Berlin", on: true };
out("triggers--long.html", trPage({ list: [LONGT, TR[0], TR[1]], panel: "sched", panelT: LONGT, sel: LONGT.name, dnote: '<div class="dnote"><b>Design note, not product UI.</b> When width runs short, the Source column goes first (the spec itself shows whether a trigger is a schedule or a webhook), then the human reading under Spec, then Spec itself shortens to its start and the full text moves to its tooltip and the side panel. Target and Next run never shorten: a name wraps in the panel, and shortens with a full-text tooltip in the table.</div>' }));
out("triggers--flat.html", trPage({ flat: true }));


// ---------- First run, sign in, help ----------
const ACSS = WCSS + GSCSS + `
.auth{flex:1;min-height:0;overflow:auto;display:grid;place-items:center;padding:var(--sp-6) var(--page-pad)}
.acard{width:min(420px,100%);background:var(--surface);border:1px solid var(--border);border-radius:var(--r-lg);box-shadow:var(--shadow);padding:var(--sp-7);display:flex;flex-direction:column;gap:var(--sp-4)}
.acard h1{font-size:var(--fs-2xl);overflow-wrap:anywhere}
.acard .pitch{margin:0;color:var(--text-muted);font-size:var(--fs-lg)}
.acard .fld{margin:0}.acard .fld input{height:34px}
.acard .btn{height:34px;justify-content:center}
.acard .alt{color:var(--text-muted);font-size:var(--fs-sm);margin:0}
.acard .fld input[readonly]{background:var(--surface-3)}
.acard .em{overflow-wrap:anywhere;font-weight:600;color:var(--text)}
.acard .logo{margin-bottom:var(--sp-3)}
kbd{font:var(--fs-sm) var(--font-mono);background:var(--surface);border:1px solid var(--border-strong);border-bottom-width:2px;border-radius:var(--r-sm);padding:1px 6px}
.help2{display:grid;gap:var(--sp-6);max-width:980px}
.help2 h2{font-size:var(--fs-lg);margin:0 0 var(--sp-3)}
.help2 .cards3{margin-top:0}
.chk4{max-width:560px}
.empty .cards3{max-width:900px}
`;
const authPage = (title, inner) => head(title, ACSS) + `<main id="main" class="auth"><div class="acard"><a class="logo" href="#"><i></i>dagweave</a>${inner}</div></main>` + foot;
const PITCH = "Edit Argo workflows as a graph, run them, and read the logs.";
const f = (id, l, v = "", extra = "", h = "") => `<div class="fld"><label for="${id}">${l}</label><input id="${id}" ${extra} value="${esc(v)}">${h ? `<span class="h">${h}</span>` : ""}</div>`;
out("signin.html", authPage("Sign in", `<h1>Sign in to dagweave</h1><p class="pitch">${PITCH}</p>${f("em", "Email", "", 'type="email" autocomplete="username"')}${f("pw", "Password", "", 'type="password" autocomplete="current-password"')}<button class="btn primary" type="button">Sign in</button><p class="alt">Need an account? Ask an admin of your team for an invite. <a href="#">Read the documentation</a></p>`));
out("signin--error.html", authPage("Sign in", `<h1>Sign in to dagweave</h1><p class="pitch">${PITCH}</p><div class="note bad" role="alert"><span>That email and password do not match. Check both and try again, or ask an admin to reset your password.</span></div>${f("em", "Email", longEmail, 'type="email" aria-invalid="true"')}${f("pw", "Password", "", 'type="password"')}<button class="btn primary" type="button">Sign in</button><p class="alt">Need an account? Ask an admin of your team for an invite.</p>`));
out("signin--invited.html", authPage("Join Platform", `<h1>Join Platform</h1><p class="pitch"><b>Lena Fischer</b> invited you to join Platform as an Editor.</p>${f("em", "Email", "priya@example.test", "readonly")}${f("nm", "Your name", "")}${f("pw", "Choose a password", "", 'type="password" autocomplete="new-password"', "At least 12 characters.")}<button class="btn primary" type="button">Join Platform</button><p class="alt">Already have an account? <a href="signin.html">Sign in</a></p>`));
out("signin--invited-long.html", authPage("Join a team", `<h1>Join ${esc(longTeam)}</h1><p class="pitch"><b>Alexandria Montgomery-Featherstonehaugh</b> invited <span class="em">${esc(longEmail)}</span> to join as an Admin.</p>${f("em", "Email", longEmail, "readonly")}${f("nm", "Your name", "")}${f("pw", "Choose a password", "", 'type="password"', "At least 12 characters.")}<button class="btn primary" type="button">Join the team</button>`));
out("first-run-2-new-server.html", authPage("Create your team", `<h1>Create your team</h1><p class="pitch">${PITCH}</p>${f("tn", "Team name", "", 'placeholder="For example, Platform"', "Shown to everyone you invite. You can rename it later.")}${f("em", "Your email", "", 'type="email"')}${f("pw", "Password", "", 'type="password"', "At least 12 characters.")}<button class="btn primary" type="button">Create team</button><p class="alt">You are the first account on this server, so you become its Owner. <a href="#">Read the documentation</a></p>`));

const cards = () => `<div class="cards3"><div class="card"><h3>Start from a template</h3><p>Begin with a build and test pipeline, a data job or a fan-out, then change it to fit.</p><a class="btn" href="library.html">Browse templates</a></div><div class="card"><h3>Import YAML</h3><p>Paste or upload an Argo Workflow you already have. It opens as a graph.</p><a class="btn" href="#">Import YAML</a></div><div class="card"><h3>Build from blank</h3><p>Start with an empty graph and add your first step.</p><a class="btn primary" href="workflow-editor.html">New workflow</a></div></div>`;
const checkCard = (n, c1) => { const d = [c1, n >= 2, n >= 3, n >= 4]; const t = [["Connect a cluster", "A workflow needs a cluster to run on."], ["Create a workflow", "From a template, YAML or blank."], ["Run it", "Press Run in the editor."], ["Read its log", "Open a run and pick a step."]]; return `<section class="card chk4" aria-label="Get started checklist" style="margin:16px auto 0;width:100%"><h3>Get started, ${n} of 4</h3><ol class="cl">${t.map((x, i) => `<li class="${d[i] ? "done" : ""}"><span class="ck" aria-hidden="true">${d[i] ? "&#10003;" : ""}</span><span><b>${x[0]}</b> <span class="hint">${d[i] ? "Done" : x[1]}</span></span></li>`).join("")}</ol><p class="hint">Progress is shared by your team. It disappears when all four are done.</p></section>`; };
out("first-run-1-auth-off.html", wfPage({ user: null, chip: "none", failed: null, state: "custom", bare: true, gs: [0, false, false], title: "Workflows", custom: `<div class="empty" style="margin-top:8px"><h2>No workflows yet</h2><p>Sign-in is off on this server, so everyone who opens it sees the same workflows. Start with one of these.</p>${cards()}<div class="note warn" style="margin-top:16px;text-align:left"><span><b>No cluster connected.</b> You can build workflows now. Connect a cluster to run them, from the cluster chip in the header or in <a href="settings-connect.html">Settings</a>.</span></div></div>` }));
out("first-run-3-invited-member.html", wfPage({ role: "editor", failed: null, gs: [3, false], notice: `<div class="notice info" role="region" aria-label="Welcome"><span><b>Welcome to Platform.</b> Lena Fischer invited you as an Editor. These are your team's workflows. Open one to see how it is built.</span><span class="sp"></span><a href="help.html">What can I do here?</a><button class="btn sm" type="button">Dismiss</button></div>`, rows: WF.map((w) => wfRow(w, { role: "editor" })).join("") }));
out("first-run-3-invited-member--viewer.html", wfPage({ role: "viewer", failed: null, gs: [3, false], notice: `<div class="notice info" role="region" aria-label="Welcome"><span><b>Welcome to Platform.</b> Lena Fischer invited you as a Viewer. You can read workflows and runs. Ask an Admin for the Editor role to change them.</span><span class="sp"></span><button class="btn sm" type="button">Dismiss</button></div>`, rows: WF.map((w) => wfRow(w, { role: "viewer" })).join("") }));
const noCl = (role) => `<div class="note warn" style="margin-bottom:12px;align-items:center;flex-wrap:wrap" role="status"><span><b>No cluster connected.</b> Connect a cluster to run. You can still build and edit workflows.</span><span class="spacer"></span>${role === "viewer" ? '<span>Ask an admin to connect one: Dana Reyes or Lena Fischer.</span>' : '<a class="btn primary sm" href="settings-connect.html">Connect a cluster</a>'}</div>`;
out("first-run-4-no-cluster.html", wfPage({ role: "admin", chip: "none", failed: null, gs: [2, false, false], noteTop: noCl("admin"), rows: WF.map((w) => wfRow({ ...w, lr: null }, { role: "admin" })).join("") }));
out("first-run-4-no-cluster--viewer.html", wfPage({ role: "viewer", chip: "none", failed: null, noteTop: noCl("viewer"), rows: WF.map((w) => wfRow({ ...w, lr: null }, { role: "viewer" })).join("") }));
out("first-run-5-no-workflows.html", wfPage({ role: "admin", failed: null, gs: [1, false], state: "custom", bare: true, custom: `<div class="empty" style="margin-top:8px"><h2>No workflows yet</h2><p>Platform has no workflows. Pick a starting point.</p>${cards()}${checkCard(1, true)}</div>` }));
out("first-run--checklist.html", wfPage({ role: "admin", failed: null, gs: [2, true], rows: WF.map((w) => wfRow({ ...w, lr: null }, { role: "admin" })).join("") }));

const runsPage = (o) => {
  const role = o.role || "admin";
  const inner = `<div class="ph"><h1>Runs</h1><span class="muted">${o.sub || "Everything that ran in the last 7 days"}</span></div><div class="pgbody"><div class="in">${o.body}</div></div>`;
  return page("Runs", { cur: "runs", failed: null, user: U[role], chip: o.chip || "one" }, inner, ACSS);
};
const runBtn = (role) => role === "viewer" ? '<button class="btn primary" type="button" aria-disabled="true">Run a workflow</button><span class="reason">Needs the Editor role</span>' : '<a class="btn primary" href="workflows-home.html">Run a workflow</a>';
out("first-run-6-no-runs.html", runsPage({ sub: "Nothing has run yet", body: `<div class="empty"><h2>No runs yet</h2><p>Every run of every workflow in Platform is listed here, with the step that failed and its log. Open a workflow and press Run to start the first one.</p><div class="acts">${runBtn("admin")}</div></div>` }));
out("first-run-6-no-runs--no-cluster.html", runsPage({ chip: "none", sub: "Nothing has run yet", body: `<div class="empty"><h2>No runs yet, and no cluster to run on</h2><p>Runs happen on a cluster, and none is connected. Your 14 workflows are saved and wait for one.</p><div class="acts"><a class="btn primary" href="settings-connect.html">Connect a cluster</a></div></div>` }));
out("first-run-6-no-runs--no-cluster-viewer.html", runsPage({ role: "viewer", chip: "none", sub: "Nothing has run yet", body: `<div class="empty"><h2>No runs yet, and no cluster to run on</h2><p>Runs happen on a cluster, and none is connected. Your 14 workflows are saved and wait for one.</p><div class="acts"><span class="note">Ask an admin to connect a cluster: Dana Reyes or Lena Fischer.</span></div></div>` }));
out("first-run-7-no-matches.html", runsPage({ body: `<div class="filters"><div class="seg" role="group" aria-label="Status"><button aria-pressed="false">All<span class="c">12</span></button><button aria-pressed="true">Failed<span class="c">0</span></button><button aria-pressed="false">Running<span class="c">1</span></button><button aria-pressed="false">Queued<span class="c">0</span></button></div><input class="search" type="search" placeholder="Filter by workflow or error" aria-label="Filter runs"><div class="seg" role="group" aria-label="Period"><button aria-pressed="true">24h</button><button aria-pressed="false">7d</button><button aria-pressed="false">30d</button></div><span class="stat">0 of 12 runs</span></div><div class="empty"><h2>No runs match failed in the last 24h</h2><p>12 runs started in this period, and none of them failed.</p><div class="acts"><button class="btn" type="button">Clear filters</button><a class="btn" href="runs-list.html">Show failed in the last 7 days</a></div></div>` }));

const sc = [["/", "Focus the search box on a list"], ["g then w", "Go to Workflows"], ["g then r", "Go to Runs"], ["g then t", "Go to Triggers"], ["Ctrl+S", "Save the workflow in the editor"], ["Ctrl+Enter", "Run the workflow in the editor"], ["f", "Next failed step in a run"], ["Esc", "Close a panel or menu"]];
const helpInner = `<div class="ph"><h1>Help</h1><span class="muted">Start here, or find a shortcut</span></div><div class="pgbody"><div class="in help2">
<section aria-labelledby="h-start"><h2 id="h-start">Three ways to start</h2>${cards()}</section>
<section aria-labelledby="h-gs"><h2 id="h-gs">Get started</h2>${checkCard(2, true).replace('style="margin:16px auto 0;width:100%"', 'style="margin:0"').replace("<h3>Get started, 2 of 4</h3>", "<h3>2 of 4 done</h3>")}</section>
<section aria-labelledby="h-k"><h2 id="h-k">Keyboard shortcuts</h2><table class="tbl stack" aria-label="Keyboard shortcuts"><colgroup><col style="width:180px"><col></colgroup><thead><tr><th scope="col">Keys</th><th scope="col">What it does</th></tr></thead><tbody>${sc.map((s) => `<tr><td data-l="Keys"><kbd>${s[0]}</kbd></td><td data-l="Does">${s[1]}</td></tr>`).join("")}</tbody></table></section>
<section aria-labelledby="h-d"><h2 id="h-d">Documentation</h2><p style="margin:0">Guides for editing, running and deploying workflows, and for connecting clusters. <a href="#">Open the documentation</a></p></section>
</div></div>`;
out("help.html", page("Help", { cur: "none", failed: null, user: U.admin }, helpInner, ACSS + "@media (max-width:720px){.tbl.stack td[data-l]::before{content:attr(data-l) ': ';color:var(--text-faint)}}"));

console.log(written.length + " files: " + written.join(" "));
