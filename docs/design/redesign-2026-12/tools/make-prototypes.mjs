// Generates the three static prototypes into ../prototype. Run: node make-prototypes.mjs
import { writeFileSync } from "node:fs";
const dir = new URL("../prototype/", import.meta.url).pathname;
const head = (title) => `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${title}</title><link rel="stylesheet" href="app.css"></head><body>`;
const gh = (cur) => `<header class="gh"><a class="logo" href="#"><i></i>dagweave</a>
<nav class="nav" aria-label="Main"><a href="workflow-editor.html" ${cur === "wf" ? 'aria-current="page"' : ""}>Workflows</a><a href="runs-list.html" ${cur === "runs" ? 'aria-current="page"' : ""}>Runs <span class="n">6</span></a><a href="#">Triggers</a></nav>
<span class="sp"></span><a class="chip" href="#"><span class="d"></span>prod-eks</a><button class="iconbtn" aria-label="Theme">&#9680;</button><button class="iconbtn" aria-label="Settings">&#9881;</button><span class="avatar">PR</span></header>`;

// ---------- runs list ----------
const R = [
 ["failed","ci-example","run-001","Schedule","12m ago","3m24s","build-image","exit code 1: go test ./... failed in pkg/store"],
 ["run","ci-example","run-002","Webhook","2m ago","2m19s"],
 ["wait","data-transformations","run-009","priya@acme.dev","1m ago","queued"],
 ["ok","dag-diamond","run-014","priya@acme.dev","20m ago","1m18s"],
 ["ok","map-reduce","run-006","Schedule","45m ago","12m12s"],
 ["failed","retry-backoff","run-012","API","1h ago","6m00s","flaky","exit code 1 after 5 attempts"],
 ["ok","hello-world","run-018","Schedule","1h ago","12s"],
 ["ok","artifact-passing","run-016","GitHub push","2h ago","2m00s"],
 ["ok","ci-example","run-003","Webhook","3h ago","4m06s"],
 ["failed","ci-example","run-004","Webhook","6h ago","2m54s","build-image","exit code 1: go test ./... failed in pkg/store"],
 ["ok","coinflip","run-021","priya@acme.dev","8h ago","24s"],
 ["failed","map-reduce","run-008","Schedule","1d ago","30s","split","pod deleted: node pressure eviction"],
 ["ok","loops","run-022","priya@acme.dev","15h ago","54s"],
];
const bd = { failed: ["b-failed","Failed"], ok: ["b-ok","Succeeded"], run: ["b-run","Running"], wait: ["b-wait","Queued"] };
const rows = R.map(([p,w,id,src,ago,dur,node,msg]) => `<tr class="${p==="failed"?"f":""}"><td><span class="badge ${bd[p][0]}">${bd[p][1]}</span></td><td class="wf">${w}</td><td class="why">${msg?`<b>${node}</b> ${msg}`:""}</td><td class="muted">${src}</td><td class="muted mut">${ago}</td><td class="num">${dur}</td><td class="row-act">${p==="failed"?'<button class="btn">Retry</button>':""}</td></tr>`).join("");
writeFileSync(dir + "runs-list.html", head("Runs") + gh("runs") + `<main class="page"><div class="ph"><h1>Runs</h1><span class="muted">Everything that ran in the last 7 days</span></div>
<div class="rl"><div class="filters">
<div class="seg" role="group" aria-label="Status"><button aria-pressed="true">All<span class="c">24</span></button><button aria-pressed="false">Failed<span class="c hot">6</span></button><button aria-pressed="false">Running<span class="c">1</span></button><button aria-pressed="false">Queued<span class="c">2</span></button></div>
<input class="search" type="search" placeholder="Filter by workflow or error" aria-label="Filter runs">
<div class="seg" role="group" aria-label="Period"><button aria-pressed="false">24h</button><button aria-pressed="true">7d</button><button aria-pressed="false">30d</button></div>
<div class="seg" role="group" aria-label="Group"><button aria-pressed="true">Newest</button><button aria-pressed="false">By workflow</button></div>
<span class="stat">24 runs &middot; 6 failed &middot; 75% succeeded</span></div>
<table class="rt"><colgroup><col style="width:112px"><col style="width:17%"><col><col style="width:13%"><col style="width:84px"><col style="width:78px"><col style="width:96px"></colgroup>
<thead><tr><th>Status</th><th>Workflow</th><th>Why it failed</th><th>Started by</th><th>When</th><th style="text-align:right">Took</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></main></body></html>`);

// ---------- run page ----------
const steps = [["ok","checkout","38s",0,12],["ok","unit-tests","38s",12,14],["bad","build-image","38s",26,14,1],["wait","push-image","",0,0],["wait","notify","",0,0]];
const stepHtml = steps.map(([k,n,t,l,w,cur]) => `<div class="step ${k==="bad"?"fail":""}" ${cur?'aria-current="true"':""}><span class="ic ${k}"></span><span class="nm">${n}</span><span class="t">${t||"not run"}</span>${w?`<span class="bar"><i style="left:${l}%;width:${w}%"></i></span>`:""}</div>`).join("");
const esc = (s) => s.replace(/&/g,"&amp;").replace(/</g,"&lt;");
const lines = []; const mm = [];
const T = (s) => { const d = new Date(Date.UTC(2026,11,24,11,16,0) + s*1000); return d.toISOString().slice(11,23); };
for (let i = 0; i < 118; i++) {
  const lvl = i % 41 === 7 ? "WARN" : "INFO";
  const msg = i % 29 === 3 ? "retrying request to registry.acme.dev (attempt " + (1+i%3) + "/3)" : "compiled package pkg/mod" + (i*7%340) + "/svc" + (i%17) + " in " + (20+(i*7)%400) + "ms";
  lines.push({ no: 3980+i, ts: T(i*1.4), lvl, msg });
}
const tail = ["--- FAIL: TestStoreCommit (0.84s)","    store_test.go:212: expected 3 rows, got 2","panic: runtime error: index out of range [2] with length 2","goroutine 41 [running]:","acme/pkg/store.(*Tx).Commit(0xc0001a2000)","\t/src/pkg/store/tx.go:88 +0x1c5","FAIL\tacme/pkg/store\t0.91s","exit code 1"];
tail.forEach((m,j) => lines.push({ no: 4098+j, ts: T(166+j*0.1), lvl: "ERROR", msg: m, first: j===0 }));
const lnHtml = lines.map((l) => { const c = l.lvl==="ERROR"?"e":l.lvl==="WARN"?"w":""; let m = esc(l.msg); if (/pkg\/mod1[0-9]\//.test(l.msg) && l.lvl==="INFO" && l.no%9===0) m = m.replace(/(pkg\/mod\d+)/,"<mark>$1</mark>"); return `<div class="ln ${c} ${l.first?"first":""}"><span class="no">${l.no}</span><span class="ts">${l.ts}</span><span class="tx">${l.lvl.padEnd(5)} ${m}</span></div>`; }).join("");
writeFileSync(dir + "run-page.html", head("Run run-001") + gh("runs") + `<main class="page">
<div class="ph"><div class="crumbs"><a href="runs-list.html">Runs</a>/<a href="workflow-editor.html">ci-example</a>/<b class="mono">run-001</b></div><span class="badge b-failed">Failed</span>
<div class="metas"><span><b>3m24s</b> took</span><span>started 12m ago by a schedule</span><span class="opt">on <b>prod-eks</b></span><span class="opt">image=ghcr.io/acme/api &middot; branch=main</span></div><span style="flex:1"></span>
<button class="btn">Re-run</button><button class="btn primary">Retry from build-image</button></div>
<div class="cause"><b>build-image failed</b><span class="mono">exit code 1: go test ./... failed in pkg/store</span><span class="sp"></span><button class="btn">Jump to error</button></div>
<div class="rp"><aside class="steps" aria-label="Steps"><h2>Steps <input class="search" style="width:120px;height:24px" placeholder="Filter" aria-label="Filter steps"></h2>${stepHtml}</aside>
<section class="reader" aria-label="Logs"><div class="rtabs" role="tablist"><a href="#" aria-current="true">Logs</a><a href="#">Overview</a><a href="#">Parameters</a><a href="#">Outputs</a><a href="#">Changes</a></div>
<div class="lt"><span class="who">build-image</span><input type="search" placeholder="Search in log" value="pkg/mod1" aria-label="Search log"><span class="hits">1 of 14</span><button class="tg" aria-pressed="false">Errors only</button><button class="tg" aria-pressed="true">Timestamps</button><button class="tg" aria-pressed="false">Wrap</button><span class="sp"></span><button class="tg" aria-pressed="false">Follow</button><button class="tg">All containers</button><button class="tg">Download</button></div>
<div class="logwrap"><div class="log" tabindex="0" role="log" aria-label="build-image log">${lnHtml}</div><div class="mm" aria-hidden="true"><i style="top:94%;height:5px"></i><i class="w" style="top:6%"></i><i class="w" style="top:36%"></i><i class="w" style="top:66%"></i></div></div>
</section></div></main></body></html>`);

// ---------- editor ----------
const nodes = [["checkout","git clone &middot; container",60,190,0],["unit-tests","go test &middot; container",330,190,0],["build-image","buildkit &middot; container",600,190,1],["push-image","registry &middot; container",330,330,0],["notify","slack &middot; http",600,330,0]];
const nh = nodes.map(([n,s,x,y,sel]) => `<div class="node" style="left:${x}px;top:${y}px" ${sel?'aria-selected="true"':""}><div class="k"><i></i>${n}</div><div class="s">${s}</div></div>`).join("");
const eh = `<div class="edge" style="left:270px;top:222px;border-left:0;border-top:2px solid var(--border-strong);width:60px"></div><div class="edge" style="left:540px;top:222px;border-left:0;border-top:2px solid var(--border-strong);width:60px"></div><div class="edge" style="left:705px;top:262px;height:68px"></div>`;
writeFileSync(dir + "workflow-editor.html", head("ci-example") + gh("wf") + `<main class="page">
<div class="ph"><div class="crumbs"><a href="#">Workflows</a>/<b>ci-example</b></div><span class="faint">Saved</span>
<a class="chip git" href="#" aria-haspopup="dialog" title="This workflow is read from Git. Click for details.">&#9095; From Git &middot; acme/flows &middot; main</a>
<span style="flex:1"></span><a class="muted" href="runs-list.html">Last run failed 12m ago</a><button class="btn">YAML</button><button class="btn">Test</button><button class="btn primary">Run</button></div>
<div class="ed"><div class="cv" aria-label="Workflow canvas">${eh}${nh}
<div class="gitpop" role="dialog" aria-label="From Git"><h4>From Git</h4><p>acme/flows &middot; ci/ci-example.yaml on main at c1f00db. Git owns this file, so edits here are not saved. They go to Git when you push.</p><div style="display:flex;gap:6px"><button class="btn primary">Push to Git</button><button class="btn">See changes</button><button class="btn danger">Unlink</button></div></div>
<div class="zoom"><button aria-label="Zoom in">+</button><button aria-label="Zoom out">&minus;</button><button aria-label="Fit">&#9635;</button></div>
<div class="tray"><button class="btn primary">+ Step</button><button class="btn">+ Trigger</button><button class="btn">Undo</button></div></div>
<aside class="insp" aria-label="Inspector"><div class="tabs"><a href="#" aria-current="true">Step</a><a href="#">Workflow</a></div>
<div class="sec"><h3>build-image <span class="faint">container</span></h3><div class="fld"><label>Name</label><input value="build-image"></div><div class="fld"><label>Image</label><input value="gcr.io/kaniko-project/executor"></div><div class="fld"><label>Command</label><input value="/kaniko/executor --context ."></div></div>
<div class="sec"><h3>Last run of this step <a href="run-page.html">Open run</a></h3><div class="mini"><span class="ic bad"></span><span>Failed &middot; exit code 1</span><span class="faint">12m ago</span></div><div class="mini"><span class="ic ok"></span><span>Succeeded</span><span class="faint">3h ago</span></div></div>
<button class="more">Inputs and outputs <span>3</span></button><button class="more">Retries and timeouts <span>&rsaquo;</span></button><button class="more">Resources <span>&rsaquo;</span></button><button class="more">Advanced <span>&rsaquo;</span></button></aside></div></main></body></html>`);
console.log("prototypes written");
