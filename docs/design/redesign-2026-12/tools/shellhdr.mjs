// shellhdr: L4 global header, L7 editor header/inspector and the dialog error rule. Run: node shellhdr.mjs (writes ../prototype/header*, editor-*, dialog-*).
import { writeFileSync } from "node:fs";
import { esc, head, foot, CHIPS, chipBtn, chipPop, USERS, avatarMenu } from "./shell-chrome.mjs";
const dir = new URL("../prototype/", import.meta.url).pathname;
const out = (name, html) => writeFileSync(dir + name + ".html", html);
const cut = (s, n) => s.slice(0, n);

// ---------- users and long values ----------
const LONG_TEAM = cut("Data engineering platform and infrastructure operations team of the EMEA region", 60);
const LONG_EMAIL = cut("alexandria.montgomery-featherstonehaugh.platform-oncall.rotation@a-very-long-company-name-for-testing.example.test", 120).padEnd(120, "x");
const LONG_USER = { ...USERS.long, email: LONG_EMAIL, team: LONG_TEAM };
const LONG_CLUSTER = cut("platform-prod-eu-west-1-blue-green-cluster-01", 36);
CHIPS.long36 = { label: LONG_CLUSTER, dot: "", aria: "Cluster " + LONG_CLUSTER + ", connected" };
const LONG_NAME = cut("nightly-warehouse-load-and-reconcile-customer-orders-with-billing-exports-for-finance-emea", 80);
const LONG_GIT = cut("From Git · acme-platform-engineering/data-pipelines-and-orchestration · release/2026-12-hotfix-warehouse", 97);
const USER_ADMIN = { name: "Sam Okafor", email: "sam@example.test", init: "SO", role: "Admin", team: "Platform" };
const ROLE_USERS = { owner: USERS.owner, admin: USER_ADMIN, editor: USERS.editor, viewer: USERS.viewer };

// ---------- shared css for these pages ----------
const BASE = `
.ph{position:relative;z-index:10}
.menu{width:300px;max-width:calc(100vw - 16px)}
.menu .who{margin-bottom:var(--sp-3)}
.menu [aria-disabled=true]{opacity:.6;cursor:not-allowed}
.menu .k{white-space:nowrap}
.menu .danger{color:var(--danger-text)}
.nav .nf a{text-decoration:none}
.specwrap{padding:var(--sp-6) var(--page-pad) var(--sp-7);overflow:auto;flex:1;min-height:0}
.specwrap>.in{max-width:1760px;margin:0 auto}
.grid{display:grid;gap:var(--sp-6);grid-template-columns:repeat(auto-fill,minmax(min(100%,340px),1fr));align-items:start}
.sp-card{background:var(--surface);border:1px solid var(--border);border-radius:var(--r-lg);padding:var(--sp-5);min-width:0}
.sp-card h2,.sp-card h3{margin:0 0 var(--sp-3);font-size:var(--fs-lg)}
.sp-card .cap{color:var(--text-muted);font-size:var(--fs-sm);margin:0 0 var(--sp-4)}
.sec2{margin:var(--sp-7) 0 var(--sp-4);font-size:var(--fs-xl)}
.stage{position:relative;min-height:60px}
.stage .pop,.stage .menu{position:static;width:auto;max-width:100%;box-shadow:none}
.stage .chipwrap{margin-bottom:var(--sp-4)}
.kv{display:grid;grid-template-columns:auto 1fr;gap:4px var(--sp-5);margin:0}.kv dt{color:var(--text-muted)}.kv dd{margin:0;min-width:0;overflow-wrap:anywhere}
.in p{max-width:78ch}
ul.plain{margin:0;padding-left:18px}ul.plain li{margin:3px 0}
ol.tabord{margin:0;padding:0;list-style:none;counter-reset:s;display:grid;gap:var(--sp-3)}
ol.tabord li{counter-increment:s;display:flex;gap:var(--sp-5);align-items:baseline;padding:var(--sp-3) var(--sp-4);border:1px solid var(--border);border-radius:var(--r-md);background:var(--surface)}
ol.tabord li::before{content:counter(s);font-weight:700;min-width:22px;color:var(--accent-text)}
ol.tabord b{white-space:nowrap}.tabord span{color:var(--text-muted)}
.avatarbtn.focus{outline:2px solid var(--accent);outline-offset:2px}
.nfstrip{display:flex;align-items:center;height:36px;gap:2px;padding:0 var(--sp-4);border:1px solid var(--border);border-radius:var(--r-md);background:var(--surface)}
.nfstrip a{color:var(--text-muted);text-decoration:none;font-weight:500;padding:0 var(--sp-4)}
.nfstrip .nf{display:flex;align-items:center;margin-right:var(--sp-3)}
.nfstrip .nf a{background:var(--danger);color:#fff;border-radius:9px;font-size:var(--fs-xs);font-weight:700;line-height:16px;padding:0 6px}
@media (min-width:721px) and (max-width:1439px){.gh .chipbtn .nm,.gh .chipbtn .caret{display:none}.gh .chipbtn{padding:0 8px}}
@media (max-width:720px){.gh .logo{font-size:var(--fs-lg)}}
`;

// ---------- global header (local wrapper over shell-chrome's builders) ----------
// o: {cur, chip, chipOpen, user (null = no sign-in), avatarOpen, failed (null = loading), teams, navOpen, focusAvatar}
const hdr = (o = {}) => {
  const f = o.failed;
  const user = o.user === undefined ? USERS.owner : o.user;
  const cur = (k) => (o.cur === k ? 'aria-current="page"' : "");
  const cap = f > 99 ? "99+" : f;
  const failed = f > 0 ? `<span class="nf"><a href="runs-list.html?status=failed" aria-label="${cap} failed, ${f} failed runs in the last 24 hours. Show them">${cap} failed</a></span>` : "";
  const key = o.chip || "one";
  const chip = chipBtn(key, o.chipOpen).replace("<button ", `<button title="${esc(CHIPS[key].label || "Loading clusters")}" `);
  let av = avatarMenu(user, o.avatarOpen, o.teams || 1);
  if (o.focusAvatar) av = av.replace('class="avatarbtn"', 'class="avatarbtn focus"');
  if (user && user.role === "Viewer") av = av.replace(">Settings</a>", '>Settings <span class="k">Read only</span></a>');
  const fl = f > 0 ? `<a href="runs-list.html?status=failed" class="row"><span class="d" style="width:7px;height:7px;border-radius:50%;background:var(--danger)"></span>${f} failed runs, last 24 hours</a>` : "";
  const mp = o.navOpen ? `<div class="mpanel" id="mpanel"><a href="workflows-home.html" ${cur("wf")}>Workflows</a><a href="runs-list.html" ${cur("runs")}>Runs</a>${fl}<a href="triggers.html" ${cur("triggers")}>Triggers</a><div class="row"><span class="d" style="width:7px;height:7px;border-radius:50%;background:var(--success)"></span><span>prod-eks, connected</span><span class="spacer"></span><a href="settings-clusters.html" style="border:0;height:auto">Change</a></div><a href="settings-notifications.html">Settings</a></div>` : "";
  return `<header class="gh"><a class="logo" href="workflows-home.html"><i></i>dagweave</a>
<nav class="nav" aria-label="Main"><a href="workflows-home.html" ${cur("wf")}>Workflows</a><a href="runs-list.html" ${cur("runs")}>Runs</a>${failed}<a href="triggers.html" ${cur("triggers")}>Triggers</a></nav>
<span class="sp"></span>
<button class="btn sm navtoggle" type="button" aria-haspopup="true" aria-expanded="${o.navOpen ? "true" : "false"}" aria-controls="mpanel">Menu</button>
<div class="wrap">${chip}${o.chipOpen ? chipPop(key) : ""}</div>
${av}${mp}</header>`;
};
const pg = (title, o, inner, css = "") => head(title, BASE + css) + hdr(o) + `<main class="page" id="main">${inner}</main>` + foot;
const btn = (label, cls = "", extra = "") => `<button class="btn ${cls}" type="button" ${extra}>${label}</button>`;
const dis = (label, reason, cls = "") => `<button class="btn ${cls}" type="button" aria-disabled="true">${label}</button><span class="reason">${reason}</span>`;

// ================= L4: header pages =================
const WF = [
  ["ci-example", "Failed 12m ago", "Marco Silva", "12m ago"],
  ["data-transformations", "Queued", "Priya Rao", "1h ago"],
  ["nightly-warehouse-load", "Succeeded 6h ago", "Dana Reyes", "6h ago"],
  ["dag-diamond", "Succeeded 20m ago", "Priya Rao", "2h ago"],
  ["map-reduce", "Failed 1d ago", "Marco Silva", "1d ago"],
  ["artifact-passing", "Succeeded 2h ago", "Dana Reyes", "3d ago"],
  [LONG_NAME, "Succeeded 1d ago", "Alexandria Montgomery-Featherstonehaugh", "4d ago"],
  ["retry-backoff", "Failed 1h ago", "Marco Silva", "5d ago"],
];
const wfPage = (role = "owner", extra = "") => {
  const rows = WF.map(([n, l, e, u]) => `<tr><td title="${esc(n)}"><a href="editor-landing.html">${esc(n)}</a></td><td data-l="Last run">${l}</td><td data-l="Edited by" title="${esc(e)}">${esc(e)}</td><td data-l="Updated" class="muted">${u}</td></tr>`).join("");
  const create = role === "viewer" ? dis("New workflow", "Viewers cannot create workflows. Ask an Editor or Owner.", "primary") : btn("New workflow", "primary");
  return `<div class="ph"><h1>Workflows</h1><span class="muted">8 workflows in Platform</span><span class="spacer"></span>${create}</div>
<div class="pgbody"><div class="in">${extra}<table class="tbl stack"><colgroup><col style="width:36%"><col style="width:20%"><col style="width:28%"><col></colgroup><thead><tr><th>Name</th><th>Last run</th><th>Edited by</th><th>Updated</th></tr></thead><tbody>${rows}</tbody></table></div></div>`;
};
const STACKCSS = ".tbl.stack td[data-l]::before{content:attr(data-l) ': ';color:var(--text-faint)}@media (min-width:721px){.tbl.stack td[data-l]::before{content:none}}";
const side = (title, items) => `<div class="note" style="margin-bottom:var(--sp-5);flex-direction:column"><b>${title}</b><ul class="plain">${items.map((i) => "<li>" + i + "</li>").join("")}</ul></div>`;

out("header-landing", pg("Workflows", { cur: "wf", failed: 6 }, wfPage("owner"), STACKCSS));
out("header--avatar-menu", pg("Account menu", { cur: "wf", failed: 6, avatarOpen: true, teams: 2 }, wfPage("owner"), STACKCSS));
out("header--avatar-menu-viewer", pg("Account menu, Viewer", { cur: "wf", failed: 6, avatarOpen: true, user: USERS.viewer, teams: 1 }, wfPage("viewer", side("What a Viewer sees", ["Settings opens read only. Panes that need a higher role say which role.", "New workflow is shown but off, with the reason beside it.", "Run and Retry stay on the run page, off, with the role named."])), STACKCSS));
out("header--avatar-menu-auth-off", pg("Menu, no sign-in", { cur: "wf", failed: 6, avatarOpen: true, user: null }, wfPage("owner", side("No sign-in on this server (auth off)", ["The button is a plain Menu: no name, no team, no Sign out.", "Settings panes that exist here: Clusters, Git, Notifications, Setup. People, Team, Security, API tokens and Audit need sign-in and are not listed.", "Everyone who opens the page is an Owner of the one local team."])), STACKCSS));
out("header--avatar-menu-long", pg("Account menu, long names", { cur: "wf", failed: 6, avatarOpen: true, user: LONG_USER, teams: 2 }, wfPage("owner"), STACKCSS));
out("header--viewer", pg("Workflows, Viewer", { cur: "wf", failed: 6, user: USERS.viewer }, wfPage("viewer", side("Viewer rules for the header", ["Every primary stays visible and off, with the role named beside it.", "Triggers is a tab: a read-only table, its Edit actions off with the same reason."])), STACKCSS));

// ---- narrow Menu form (390): forced at any width inside a phone-wide frame ----
const NARROW = `@media (min-width:721px){body{max-width:390px;margin:0 auto;border:1px solid var(--border-strong)}
.gh .nav,.gh .chip,.gh>.wrap .chipbtn{display:none}.gh .navtoggle{display:inline-flex}
.mpanel{display:block;position:absolute;left:0;right:0;top:100%;background:var(--surface);border-bottom:1px solid var(--border-strong);box-shadow:0 8px 24px rgba(16,24,40,.16);padding:var(--sp-4) var(--page-pad)}
.mpanel a,.mpanel .row{display:flex;align-items:center;gap:var(--sp-4);height:40px;color:var(--text);text-decoration:none;border-bottom:1px solid var(--border)}}
.mpanel a[aria-current=page]{font-weight:650;color:var(--accent-text)}`;
out("header--narrow-menu", pg("Menu, phone", { cur: "runs", failed: 6, navOpen: true }, `<div class="pgbody" style="padding-top:300px"><div class="in"><h1>Run run-001</h1>
<p class="muted">Phones get the one-row header: logo, a Menu button with the three tabs, the cluster and Settings, and the account button. The page behind keeps working.</p>
<div class="note info" style="flex-direction:column"><b>Phone rules</b><ul class="plain"><li>The failed-run alert opens /runs/:id, which works read only on a phone: steps, logs, the cause.</li><li>Run and Retry stay, as buttons the size of a thumb.</li><li>Editing the canvas is not designed for a phone: the editor shows the canvas and an Inspector button.</li><li>Esc or a tap outside closes the panel and puts focus back on Menu.</li></ul></div></div></div>`, NARROW));

// ---- keyboard ----
const stops = [
  ["Skip to content", "First stop on every page. Jumps over the header to the main area."],
  ["dagweave logo", "Link to Workflows."],
  ["Workflows", "Current page is announced as current."],
  ["Runs", "Link to the runs list."],
  ["6 failed", "Link to Runs filtered to failed. Its name says how many and for how long."],
  ["Triggers", "Link to the triggers page."],
  ["Cluster chip", "Button. Enter opens the popover; the cluster list is a radio group with arrow keys; Esc closes and focus returns here."],
  ["Account button", "Button with a menu. Enter or Down opens it, arrows move, Esc closes and focus returns here."],
  ["Main content", "The page header, then the page. 8 stops in the header, not 7 plus two icon buttons."],
];
out("header--keyboard", pg("Keyboard, header", { cur: "wf", failed: 6, focusAvatar: true }, `<div class="specwrap"><div class="in"><h1>Keyboard walk of the header</h1>
<p>The account button has focus in this drawing: a 2px ring with a 2px gap, in the accent colour, on every control. Tab order follows reading order, left to right.</p>
<ol class="tabord">${stops.map(([a, b]) => "<li><b>" + a + "</b><span>" + b + "</span></li>").join("")}</ol></div></div>`));

// ---- states sheet ----
const FSTATES = [["Loading", null, "Nothing is drawn. Never a 0 and never a spinner, so the tabs do not jump."], ["0 failed", 0, "Nothing is drawn. Runs is a plain tab."], ["6 failed", 6, "A red pill reading 6 failed, a link to Runs filtered to failed."], ["100 failed", 100, "Capped at 99+ failed. The link name carries the real count."], ["128 failed", 128, "Also 99+ failed. The tabs to its right move by the width of 99+ and no more."]];
const strip = (f) => { const cap = f > 99 ? "99+" : f; return `<div class="nfstrip"><a href="runs-list.html">Workflows</a><a href="runs-list.html">Runs</a>${f > 0 ? `<span class="nf"><a href="runs-list.html?status=failed">${cap} failed</a></span>` : ""}<a href="triggers.html">Triggers</a></div>`; };
const chipCards = ["none", "one", "many", "offline", "local", "loading", "error", "long"].map((k) => `<section class="sp-card" aria-label="Cluster chip, ${k}"><h3>${k}</h3><div class="stage"><div class="chipwrap">${chipBtn(k, true)}</div>${chipPop(k)}</div></section>`).join("");
out("header-states", pg("Header states", { cur: "wf", failed: 6 }, `<div class="specwrap"><div class="in"><h1>Header states</h1>
<p class="muted">Every state of the cluster chip, drawn with its popover open, then the failed count.</p>
<h2 class="sec2">Cluster chip</h2><div class="grid">${chipCards}</div>
<div class="note info" style="margin-top:var(--sp-6);flex-direction:column"><b>What "active cluster" means</b><p style="margin:0">The chip is your own default for a manual Run. It is kept per user in the browser profile and saved to your account, so it follows you to another browser. A trigger carries its own target and ignores the chip. The Run popover repeats "Runs on" with the cluster and a Change link, so the target is never hidden. Below 1440 the chip is a dot with the cluster name as its tooltip and accessible name, because the Run popover still names it.</p></div>
<h2 class="sec2">Failed count on Runs</h2><div class="grid">${FSTATES.map(([t, f, c]) => `<section class="sp-card" aria-label="${t}"><h3>${t}</h3>${strip(f)}<p class="cap" style="margin-top:var(--sp-4)">${c}</p></section>`).join("")}</div>
<div class="note" style="margin-top:var(--sp-5);flex-direction:column"><b>Definition</b><p style="margin:0">Runs in your team that failed in the last 24 hours and were not followed by a success of the same workflow. It is the same for everyone in the team, not per person. It is capped at 99+. While loading it is absent, never 0. The link name reads, for example, "6 failed runs in the last 24 hours. Show them".</p></div></div></div>`, ".grid .sp-card .chipwrap .chip{max-width:100%}"));

// ---- mapping page (documentation, not product UI) ----
const MAP = [
  ["Hamburger menu", "New", "Hamburger, kept until L6", "New workflow button on Workflows, with a menu for template and import", "L6"],
  ["Hamburger menu", "Close workflow", "Hamburger", "Breadcrumb: Workflows / name. Leaving with unsaved work asks first", "L7"],
  ["Hamburger menu", "Workflows", "Workflows tab opens WorkflowsModal", "Workflows tab is the page /workflows", "L6"],
  ["Hamburger menu", "Runs for this workflow", "Hamburger", "Editor ... menu, Runs of this workflow, and the Last run link", "L7"],
  ["Hamburger menu", "Import", "Hamburger", "New workflow menu, and Import YAML in the editor ... menu", "L6, L7"],
  ["Hamburger menu", "WorkflowTemplates", "Hamburger", "Workflows page, Templates filter (content, not Settings)", "L6"],
  ["Hamburger menu", "Publish as WorkflowTemplate", "Hamburger", "Editor ... menu", "L7"],
  ["Hamburger menu", "Library", "Hamburger", "+ Step on the canvas tray and the empty canvas, a picker modal", "L7"],
  ["Gear menu", "Workflow settings", "Gear", "Workflow tab of the inspector", "L7"],
  ["Gear menu", "Clusters", "Gear, then Settings, Clusters from the avatar menu", "Settings, Clusters, and the cluster chip popover", "L5"],
  ["Gear menu", "Triggers", "Triggers tab opens TriggersModal", "Triggers tab is the page /triggers", "L9"],
  ["Gear menu", "Analysis", "Gear", "Runs, By workflow. Slowest steps, Flaky steps and Failures by error: Insights view on Runs (open decision)", "L2"],
  ["Gear menu", "Resources", "Gear", "Settings, Clusters, Live objects", "L5"],
  ["Gear menu", "Git integration", "Avatar menu, Settings", "Settings, Git, and the Git chip in the editor", "L5, L3"],
  ["Gear menu", "Team settings", "Avatar menu, Settings", "Settings, Team (team switcher in the avatar menu)", "L5"],
  ["Gear menu", "Security", "Avatar menu, Settings", "Settings, Security", "L5"],
  ["Gear menu", "API tokens", "Avatar menu, Settings", "Settings, API tokens", "L5"],
  ["Gear menu", "Audit log", "Avatar menu, Settings", "Settings, Audit", "L5"],
  ["Gear menu", "Admin stats (superadmin)", "Avatar menu, Settings", "Settings, Admin", "L5"],
  ["Gear menu", "Setup (instance admin)", "Avatar menu, Settings", "Settings, Setup", "L5"],
  ["Gear menu", "How Dagweave works", "Avatar menu, Help and tour", "Avatar menu, Help and tour; tour is also the empty Workflows state", "L4, L8"],
  ["Gear menu", "Documentation", "Avatar menu", "Avatar menu, Documentation", "L4"],
  ["Header", "Theme toggle", "Avatar menu, Theme (light, dark, system)", "Same", "L4"],
  ["Header", "Email and Sign out", "Avatar menu", "Same; absent when sign-in is off", "L4"],
  ["Header", "Runs button and failed badge", "Runs tab opens the runs list; badge is a sibling link", "Same, as a page", "L1, L2, L4"],
  ["Header", "Where this runs button", "Cluster chip popover", "Cluster chip, and Runs on in the Run popover", "L4, L7"],
  ["Run dropdown", "Run / Deploy schedule (primary)", "Stays, in the editor page header", "Run for Workflow and WorkflowTemplate, Deploy schedule for CronWorkflow", "L7"],
  ["Run dropdown", "Test", "Stays", "Stays, off with a reason when there is no cluster", "L7"],
  ["Run dropdown", "Get YAML", "Arrow menu", "Arrow menu, and the YAML button opens the drawer with Copy and Download", "L7"],
  ["Run dropdown", "Push to Git", "Arrow menu", "Arrow menu and the Git chip popover", "L3, L7"],
  ["Run dropdown", "On <machine> (your machines)", "Arrow menu", "Cluster list in the Run popover, My machine, yours only", "L7"],
  ["Run dropdown", "Remove schedule, Deployed to", "Arrow menu", "Schedule state in the Workflow tab and beside Deploy schedule", "L7"],
  ["Inspector and toast", "Inspector search fields", "Inspector", "Kept, in the tab they filter", "L7"],
  ["Inspector and toast", "Inspector expand arrow", "Inspector", "Kept: widens to 520px", "L7"],
  ["Inspector and toast", "Saved as a button, Retry", "Header status", "Saved text; Retry appears with a failed save", "L7"],
  ["Inspector and toast", "Workflow loaded toast and its Dismiss", "Toast", "Dropped: opening a workflow needs no message. Error toasts keep their close", "L7"],
];
const mrows = MAP.map(([g, i, a, b, l]) => `<tr><td data-l="Group">${g}</td><th scope="row" data-l="v0.1.6 item">${esc(i)}</th><td data-l="Interim home">${esc(a)}</td><td data-l="Final home">${esc(b)}</td><td data-l="Retired by">${l}</td></tr>`).join("");
out("header-mapping", head("Where every v0.1.6 menu item goes", `.doc{flex:1;min-height:0;overflow:auto;padding:var(--sp-6) var(--page-pad) var(--sp-7)}.doc>div{max-width:1200px;margin:0 auto}.doc h1{font-size:var(--fs-2xl)}.doc p{max-width:75ch}
table.map{width:100%;border-collapse:collapse;background:var(--surface);border:1px solid var(--border)}table.map th,table.map td{padding:var(--sp-4) var(--sp-5);border-bottom:1px solid var(--border);text-align:left;vertical-align:top;overflow-wrap:anywhere}table.map thead th{background:var(--surface-3);font-size:var(--fs-sm);color:var(--text-muted)}table.map tbody th{font-weight:600}
@media (max-width:720px){table.map thead{display:none}table.map,table.map tbody,table.map tr,table.map td,table.map th{display:block;width:100%}table.map tr{padding:var(--sp-4) 0;border-bottom:2px solid var(--border-strong)}table.map td,table.map th{border:0;padding:2px var(--sp-5)}table.map td::before,table.map th::before{content:attr(data-l) ': ';color:var(--text-faint);font-weight:400}}`) + `<main class="doc" id="main"><div><h1>Where every v0.1.6 menu item goes</h1>
<p>This is documentation, not product screen. It answers review findings H1 and H2: while the old modals still exist, L4 ships the three tabs and the avatar menu and each entry opens the existing modal. The hamburger and the gear are removed in the lane that replaces the last of their items. Items come from web/src/TopBar.tsx.</p>
<table class="map"><caption class="vh">Each v0.1.6 item with its interim home, final home and the lane that retires it</caption><thead><tr><th scope="col">Group</th><th scope="col">v0.1.6 item</th><th scope="col">Interim home</th><th scope="col">Final home</th><th scope="col">Retired by</th></tr></thead><tbody>${mrows}</tbody></table>
<p class="muted">Open decisions: which Analysis views survive as Insights; whether Close workflow needs a confirm beyond Leave without saving.</p></div></main>` + foot);

// ================= L7: editor =================
const EDCSS = `
.ph.edh{flex-wrap:nowrap;gap:var(--sp-4);min-height:48px;position:relative;z-index:10}
.edh .crumbs{flex:0 1 auto;min-width:0}.edh .crumbs>a,.edh .crumbs>span{flex:none}
.ttlbox{display:flex;align-items:center;gap:2px;min-width:0}
h1.ttlh{font-size:var(--fs-xl);font-weight:650;margin:0;display:flex;min-width:0}
.ttl{field-sizing:content;font:inherit;font-weight:650;border:1px solid transparent;border-radius:var(--r-md);background:none;height:28px;padding:0 6px;min-width:70px;max-width:100%;text-overflow:ellipsis;color:var(--text)}
.ttlbox:hover .ttl{border-color:var(--border-strong);background:var(--surface)}
.ttl:focus,.ttl.focus{border-color:var(--accent);background:var(--surface);outline:2px solid var(--accent-subtle)}
.ttl[aria-invalid=true]{border-color:var(--danger);background:var(--surface)}
.ttl[readonly]{cursor:default}
.pen{color:var(--text-faint);font-size:var(--fs-md);opacity:.55;flex:none}.ttlbox:hover .pen,.ttlbox:focus-within .pen,.ttlbox.editing .pen{opacity:1;color:var(--accent-text)}
.edh .save{flex:0 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--text-faint)}
.save.bad{color:var(--danger-text)}.save.warn{color:var(--warn-text)}
.gitbtn{cursor:pointer;font:inherit;font-size:var(--fs-sm);max-width:260px;min-width:0;flex:0 1 auto}.gitbtn .nm{overflow:hidden;text-overflow:ellipsis}
.gitbtn:not(.git){color:var(--text-muted)}
.gitbtn[aria-expanded=true]{box-shadow:0 0 0 2px var(--accent-subtle)}
.edh .spacer{flex:1 1 0;min-width:0}
.lastrun{flex:0 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--text-muted);text-decoration:none}.lastrun:hover{text-decoration:underline}
.lastrun .d{display:inline-block;width:7px;height:7px;border-radius:50%;background:var(--danger);margin-right:6px}
.edh .wrap{height:auto;flex:none;position:relative}
.edh .menu{top:calc(100% + 4px)}
.split{display:inline-flex}.split .btn:first-child{border-top-right-radius:0;border-bottom-right-radius:0}
.split .caret{border-radius:0 var(--r-md) var(--r-md) 0;padding:0 7px;border-left:1px solid rgba(255,255,255,.45)}
.btn[aria-expanded=true]{box-shadow:0 0 0 2px var(--accent-subtle)}
.iconb{width:28px;padding:0;justify-content:center;font-size:16px;line-height:1}
.schedst{white-space:nowrap;color:var(--success-text);font-size:var(--fs-sm);display:inline-flex;align-items:center;gap:6px}.schedst .d{width:7px;height:7px;border-radius:50%;background:var(--success)}
.rpop,.gp{position:absolute;top:calc(100% + 4px);right:0;width:400px;max-width:calc(100vw - 16px);max-height:calc(100vh - 110px);display:flex;flex-direction:column;background:var(--surface);border:1px solid var(--border-strong);border-radius:var(--r-lg);box-shadow:0 12px 30px rgba(16,24,40,.18);z-index:30;text-align:left;font-weight:400}
.gp{left:0;right:auto;width:340px;padding:var(--sp-5)}.gp h4{margin:0 0 var(--sp-3);font-size:var(--fs-md)}.gp p{margin:0 0 var(--sp-4);color:var(--text-muted)}
.rpop .hd{padding:var(--sp-5) var(--sp-6);border-bottom:1px solid var(--border);display:flex;gap:var(--sp-4);align-items:center}.rpop .hd b{font-size:var(--fs-lg)}
.rpop .bd{padding:var(--sp-5) var(--sp-6);overflow:auto;min-height:0;flex:1}
.rpop .ft{padding:var(--sp-5) var(--sp-6);border-top:1px solid var(--border);display:flex;gap:var(--sp-4);align-items:center;flex-wrap:wrap;background:var(--surface);border-radius:0 0 var(--r-lg) var(--r-lg)}
.where{display:flex;align-items:center;gap:var(--sp-4);padding:var(--sp-4) var(--sp-5);margin-bottom:var(--sp-5);background:var(--surface-3);border-radius:var(--r-md);min-width:0}
.where .nm{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:0 1 auto}.where .d{width:7px;height:7px;border-radius:50%;background:var(--success);flex:none}.where .d.off{background:var(--danger)}
.where a{margin-left:auto;flex:none}
.plabel{font-size:var(--fs-sm);color:var(--text-muted);font-weight:600;margin:0 0 var(--sp-4)}
.req{color:var(--danger-text);font-weight:400;font-size:var(--fs-xs);margin-left:4px}
.fld textarea{min-height:30px;width:100%}.fld .cnt{color:var(--text-muted);font-size:var(--fs-sm)}
.prm{margin-bottom:var(--sp-4)}
.ed{position:relative}
.cvin{position:absolute;inset:0}
.insp .itabs{display:flex;border-bottom:1px solid var(--border);flex:none;align-items:stretch}
.itabs [role=tab]{flex:1;border:0;background:none;padding:var(--sp-4) 0;color:var(--text-muted);font-weight:550;border-bottom:2px solid transparent;margin-bottom:-1px;cursor:pointer}
.itabs [role=tab][aria-selected=true]{color:var(--text);border-bottom-color:var(--accent)}
.itabs .iexp{flex:none;width:34px;border:0;border-left:1px solid var(--border);background:none;cursor:pointer;color:var(--text-muted)}
.insp .more{cursor:pointer}
.two{display:grid;grid-template-columns:1fr 1fr;gap:var(--sp-4)}
.argrow{display:grid;grid-template-columns:20px 1fr 28px;gap:var(--sp-3);align-items:center;margin-bottom:var(--sp-3)}.argrow .idx{color:var(--text-faint);font-size:var(--fs-xs);text-align:right}
.argrow input{font-family:var(--font-mono);font-size:var(--fs-sm)}.argrow .x{height:28px;border:1px solid var(--border);border-radius:var(--r-md);background:none;cursor:pointer}
.mono-ta{font-family:var(--font-mono)!important;font-size:var(--fs-sm)!important;line-height:1.5;white-space:pre;overflow:auto}
.spec-note{position:absolute;left:var(--sp-5);top:var(--sp-5);max-width:340px;z-index:2;background:var(--surface);border:1px solid var(--border-strong);border-radius:var(--r-lg);padding:var(--sp-4) var(--sp-5);box-shadow:var(--shadow);font-size:var(--fs-sm)}
.spec-note b{display:block;margin-bottom:2px}.spec-note p{margin:2px 0;color:var(--text-muted)}.spec-note ul{margin:2px 0;padding-left:16px}
.node:focus-visible,.node.kfocus{outline:2px solid var(--accent);outline-offset:3px}
.drawer{position:absolute;right:0;top:0;bottom:0;width:min(640px,64%);background:var(--surface);border-left:1px solid var(--border-strong);box-shadow:-8px 0 24px rgba(16,24,40,.12);display:flex;flex-direction:column;z-index:8}
.drawer .dh{display:flex;align-items:center;gap:var(--sp-4);padding:var(--sp-4) var(--sp-5);border-bottom:1px solid var(--border)}.drawer .dh h2{margin:0;font-size:var(--fs-lg)}
.yaml{margin:0;flex:1;min-height:0;overflow:auto;background:var(--log-bg);color:var(--log-text);font:var(--fs-sm)/1.6 var(--font-mono);padding:var(--sp-4) 0}.yaml span.l{display:block;padding:0 var(--sp-5) 0 52px;position:relative;white-space:pre}.yaml span.l::before{content:attr(data-n);position:absolute;left:0;width:38px;text-align:right;color:var(--log-faint)}
.bd{position:fixed;inset:0;background:rgba(16,24,40,.45);display:grid;place-items:center;z-index:60;padding:24px}
.dlg{width:min(520px,100%);max-height:calc(100vh - 48px);display:flex;flex-direction:column;background:var(--surface);border:1px solid var(--border-strong);border-radius:var(--r-lg);box-shadow:0 16px 48px rgba(16,24,40,.3)}
.dlg .dh{display:flex;align-items:center;gap:var(--sp-4);padding:var(--sp-5) var(--sp-6);border-bottom:1px solid var(--border);flex:none}.dlg .dh h2{margin:0;font-size:var(--fs-xl);flex:1;min-width:0}
.dlg .db{padding:var(--sp-5) var(--sp-6);overflow:auto;min-height:0;flex:1}
.dlg .df{display:flex;gap:var(--sp-4);align-items:center;justify-content:flex-end;flex-wrap:wrap;padding:var(--sp-5) var(--sp-6);border-top:1px solid var(--border);flex:none}
.dlg .df .reason{margin-right:auto}
.hint{position:absolute;top:calc(100% + 2px);left:0;z-index:12;background:var(--surface);border:1px solid var(--border-strong);border-radius:var(--r-md);padding:var(--sp-3) var(--sp-5);font-size:var(--fs-sm);color:var(--text-muted);box-shadow:var(--shadow);white-space:nowrap}
.hint.bad{color:var(--danger-text);border-color:rgba(207,34,46,.4);white-space:normal;width:360px;max-width:80vw}
.ic{display:inline-block;width:8px;height:8px;border-radius:50%}.ic.ok{background:var(--success)}.ic.bad{background:var(--danger)}
@media (max-width:1100px){.ed,.ed.wide{grid-template-columns:1fr}.ed .insp{display:none}.ed.drawer-open .insp{display:flex;position:absolute;inset:0;z-index:6}.drawer{width:100%}}
@media (max-width:720px){.ph.edh{flex-wrap:wrap}.edh .wrap{position:static}.edh .rpop,.edh .menu,.edh .gp{left:12px;right:12px;width:auto;top:100%;max-width:none}.edh .spacer{flex-basis:100%;height:0}.spec-note{position:static;max-width:none;margin:8px}.cvin{top:0}}
`;

const NODES = [["checkout", "git clone &middot; container", 60, 190], ["unit-tests", "go test &middot; container", 330, 190], ["build-image", "buildkit &middot; container", 600, 190], ["push-image", "registry &middot; container", 330, 330], ["notify", "slack &middot; http", 600, 330]];
const EDGES = `<div class="edge" aria-hidden="true" style="left:270px;top:222px;border-left:0;border-top:2px solid var(--border-strong);width:60px"></div><div class="edge" aria-hidden="true" style="left:540px;top:222px;border-left:0;border-top:2px solid var(--border-strong);width:60px"></div><div class="edge" aria-hidden="true" style="left:705px;top:262px;height:68px"></div>`;
// canvas: sel = selected step name, kfocus = step drawn with the keyboard focus ring, note = specimen note html, extra = overlays inside the canvas
const canvas = ({ sel = "build-image", kfocus = "", note = "", extra = "", empty = false } = {}) => {
  const nh = NODES.map(([n, s, x, y]) => `<div class="node ${kfocus === n ? "kfocus" : ""}" role="option" tabindex="${n === sel ? 0 : -1}" aria-selected="${n === sel}" aria-label="Step ${n}, ${s.split(" &")[0]}" style="left:${x}px;top:${y}px"><div class="k"><i></i>${n}</div><div class="s">${s}</div></div>`).join("");
  const emptyHtml = `<div class="empty" style="position:absolute;left:50%;top:40%;transform:translate(-50%,-50%);margin:0;width:min(560px,92%)"><h2>Start your workflow</h2><p>Pick one of three ways. You can change your mind later.</p><div class="acts"><button class="btn primary" type="button">Add a step</button><button class="btn" type="button">Start from a template</button><button class="btn" type="button">Import YAML</button></div></div>`;
  return `<div class="cv scrollx" aria-label="Workflow canvas"><div class="cvin" role="listbox" aria-label="Workflow steps">${empty ? emptyHtml : EDGES + nh}</div>${note}${extra}<div class="zoom"><button type="button" aria-label="Zoom in">+</button><button type="button" aria-label="Zoom out">&minus;</button><button type="button" aria-label="Fit to screen">&#9635;</button></div><div class="tray"><button class="btn primary" type="button">+ Step</button><button class="btn" type="button">+ Trigger</button><button class="btn" type="button">Undo</button></div></div>`;
};

// ---- saved state text ----
const SAVE = {
  saved: ["Saved", ""], saving: ["Saving", ""], unsaved: ["Unsaved changes", "warn"],
  offline: ["Not saved: you are offline", "bad"], conflict: ["Not saved: edited by someone else", "bad"], perm: ["Not saved: you can only view this workflow", "bad"],
  git: ["Edits are not saved here, push to Git", "warn"], readonly: ["Read only", ""], newwf: ["Not saved yet", "warn"], dup: ["Not saved", "bad"],
};
const saveHtml = (k, extra = "") => `<span class="save ${SAVE[k][1]}" aria-live="polite" title="${SAVE[k][0]}">${SAVE[k][0]}</span>${extra}`;

// ---- git chip and popover ----
const gitChip = (kind, open) => {
  const lab = kind === "unlinked" ? "Not linked" : kind === "long" ? LONG_GIT : "From Git · acme/flows · main";
  return `<button class="chip gitbtn ${kind === "unlinked" ? "" : "git"}" type="button" aria-haspopup="dialog" aria-expanded="${!!open}" title="${esc(lab)}"><span aria-hidden="true">&#9095;</span><span class="nm">${esc(lab)}</span></button>`;
};
const gitPop = (kind) => kind === "unlinked"
  ? `<div class="gp" role="dialog" aria-label="Git"><h4>Not linked to Git</h4><p>Link this workflow to a file in a repository and Git becomes its source of truth. Edits are then pushed there instead of saved here.</p><div style="display:flex;gap:6px"><button class="btn primary" type="button">Link to Git</button></div><p style="margin:var(--sp-5) 0 var(--sp-4);padding-top:var(--sp-4);border-top:1px solid var(--border)">Or export once. Push to Git writes a copy to a repository. It is one way: later edits here do not follow it.</p><button class="btn" type="button">Push to Git</button></div>`
  : `<div class="gp" role="dialog" aria-label="Git"><h4>From Git</h4><p>acme/flows, ci/ci-example.yaml on main at c1f00db. Git owns this file, so edits here are not saved. They go to Git when you push.</p><div style="display:flex;gap:6px;flex-wrap:wrap"><button class="btn primary" type="button">Push to Git</button><button class="btn" type="button">See changes</button><button class="btn danger" type="button">Unlink</button></div></div>`;

// ---- workflow actions menu ----
const WM = [["Rename", "Editor"], ["Duplicate", "Editor"], ["Share", "Editor"], "-", ["Move to folder", "Editor"], ["Add label", "Editor"], "-", ["Publish as WorkflowTemplate", "Editor"], ["Import YAML", "Editor"], "-", ["History", null], ["Runs of this workflow", null], "-", ["Delete", "Owner or Admin"]];
const wmenu = (viewer) => `<div class="menu wmenu" role="menu" aria-label="Workflow actions">${WM.map((i) => i === "-" ? "<hr>" : (viewer && i[1]) ? `<button role="menuitem" type="button" aria-disabled="true">${i[0]}<span class="k">Needs ${i[1]}</span></button>` : `<button role="menuitem" type="button" class="${i[0] === "Delete" ? "danger" : ""}">${i[0]}</button>`).join("")}${viewer ? '<div class="lbl" style="text-transform:none;letter-spacing:0">You are a Viewer of Platform. Items that need a higher role show the role.</div>' : ""}</div>`;

// ---- run popover ----
const ta = (id, name, val, o = {}) => `<div class="fld prm"><label for="${id}">${name}${o.req ? '<span class="req">required</span>' : ""}</label><textarea id="${id}" rows="${o.rows || 2}" ${o.err ? `aria-invalid="true" aria-describedby="${id}-e"` : ""}>${esc(val)}</textarea>${o.err ? `<span class="e" id="${id}-e">${o.err}</span>` : ""}${o.cnt ? `<span class="cnt">${o.cnt}</span>` : ""}</div>`;
const where = (cl = "prod-eks", off = false) => `<div class="where"><span class="d ${off ? "off" : ""}"></span><span>Runs on</span><b class="nm" title="${esc(cl)}">${esc(cl)}</b>${off ? '<span class="tag bad">offline</span>' : ""}<a href="settings-clusters.html">Change</a></div>`;
const P3 = [["image_tag", "v1.14.2", 1], ["branch", "main", 1], ["notify_channel", "#platform-ci", 0]];
const MANY = ["image_tag", "branch", "registry", "platform", "go_version", "test_pattern", "parallelism", "cache_enabled", "cache_repo", "build_args", "target_arch", "push_image", "notify_channel", "retry_limit", "timeout_minutes", "sign_image", "sbom", "scan_severity", "deploy_env", "config_json"];
const MANYV = ["v1.14.2", "main", "registry.acme.dev/platform", "linux/amd64", "1.23.4", "./...", "4", "true", "registry.acme.dev/platform/cache", "GOFLAGS=-trimpath", "amd64", "true", "#platform-ci", "3", "30", "true", "true", "HIGH,CRITICAL", "staging", ""];
const BIG = (() => { const parts = []; for (let i = 0; parts.join(",\n").length < 4100; i++) parts.push(`  "flag_${String(i).padStart(2, "0")}": {"enabled": ${i % 3 !== 0}, "weight": ${i * 7 % 100}, "owners": ["platform", "data"]}`); return ("{\n" + parts.join(",\n") + "\n}").slice(0, 4000); })();
const runPop = (kind = "ok", cl = "prod-eks") => {
  let body = "", ft = `<button class="btn primary" type="button">Run</button><button class="btn" type="button">Cancel</button>`;
  if (kind === "ok") body = where(cl) + `<div class="plabel">Parameters (3)</div>` + P3.map(([n, v, r], i) => ta("p" + i, n, v, { req: r })).join("");
  if (kind === "invalid") {
    body = where(cl) + `<div class="plabel">Parameters (3)</div>` + ta("p0", "image_tag", "", { req: 1, err: "Image tag is required. For example v1.14.2." }) + ta("p1", "branch", "main", { req: 1 }) + ta("p2", "replicas", "three", { err: "replicas must be a whole number, for example 3." });
    ft = `<button class="btn primary" type="button" aria-disabled="true">Run</button><span class="reason">Fix 2 parameters to run</span><span class="spacer"></span><button class="btn" type="button">Cancel</button>`;
  }
  if (kind === "many") {
    body = where(cl) + `<div class="plabel">Parameters (20)</div>` + MANY.map((n, i) => n === "config_json" ? ta("p" + i, n, BIG, { rows: 8, cnt: "4,000 characters. Long values scroll inside the field." }) : ta("p" + i, n, MANYV[i], { rows: 1, req: i < 2 })).join("");
  }
  if (kind === "offline") {
    body = where(cl, true) + `<p style="margin:0 0 var(--sp-4)"><b>prod-eks is offline.</b> It was last seen 14 minutes ago. You can keep editing and saving. Run is paused until it reconnects, or you can run on another cluster.</p><div class="pop" style="position:static;width:auto;box-shadow:none;border:0;padding:0"><div class="opt" role="menuitemradio" aria-checked="false"><span class="d"></span><span class="nm">staging-gke</span><button class="btn sm" type="button">Run here instead</button></div></div>`;
    ft = `<button class="btn primary" type="button" aria-disabled="true">Run</button><span class="reason">prod-eks is offline</span><span class="spacer"></span><a href="settings-connect.html">Reconnect help</a>`;
  }
  if (kind === "nocluster") {
    body = `<p style="margin:0 0 var(--sp-4)"><b>A workflow needs a cluster to run on.</b> You have none connected yet. Connecting one takes about five minutes and you can keep editing meanwhile.</p><p class="muted" style="margin:0">Test needs a cluster too, because it runs your steps on sample data.</p>`;
    ft = `<a class="btn primary" href="settings-connect.html">Connect a cluster</a><span class="spacer"></span><button class="btn" type="button">Not now</button>`;
  }
  const title = kind === "nocluster" ? "Connect a cluster" : "Run ci-example";
  return `<div class="rpop" role="dialog" aria-label="${title}"><div class="hd"><b>${title}</b></div><div class="bd">${body}</div><div class="ft">${ft}</div></div>`;
};
const caretMenu = (cron) => `<div class="menu" role="menu" aria-label="More run actions">${cron ? '<button role="menuitem" type="button">Run once now</button>' : ""}<button role="menuitem" type="button">Get YAML</button><button role="menuitem" type="button">Push to Git</button>${cron ? '<hr><button role="menuitem" type="button" class="danger">Remove schedule</button>' : ""}</div>`;

// ---- editor page header ----
// o: name, readonly, placeholder, git (unlinked|linked|long), save (html), lastrun (html|""), act (run|cron|nocluster|offline|viewer), open (run|caret|menu|git|null), pop (html), menuViewer, renaming, nameErr, hint
const phdr = (o = {}) => {
  const open = o.open || null;
  const name = o.name === undefined ? "ci-example" : o.name;
  const sched = `<span class="schedst"><span class="d"></span>Schedule active, next fire 02:00 UTC</span>`;
  const caretOpen = open === "caret";
  const split = (label, aria = "", reasonHtml = "") => `${reasonHtml}<span class="wrap"><span class="split"><button class="btn primary" type="button" ${aria} aria-haspopup="dialog" aria-expanded="${open === "run"}">${label}</button><button class="btn primary caret" type="button" aria-haspopup="menu" aria-expanded="${caretOpen}" aria-label="More run actions">&#9662;</button></span>${open === "run" ? o.pop : ""}${caretOpen ? caretMenu(o.act === "cron") : ""}</span>`;
  const yaml = `<button class="btn" type="button" aria-expanded="${!!o.yamlOpen}" aria-controls="yaml-drawer">YAML</button>`;
  let acts;
  const a = o.act || "run";
  if (a === "run") acts = yaml + btn("Test") + split("Run");
  if (a === "cron") acts = yaml + sched + split("Deploy schedule");
  if (a === "viewer") acts = yaml + `<button class="btn" type="button" aria-disabled="true">Test</button><button class="btn primary" type="button" aria-disabled="true">Run</button><span class="reason">Viewers cannot run or test workflows</span>`;
  if (a === "nocluster") acts = yaml + dis("Test", "Needs a cluster") + `<span class="wrap"><button class="btn primary" type="button" aria-haspopup="dialog" aria-expanded="${open === "run"}">Connect a cluster</button>${open === "run" ? o.pop : ""}</span>`;
  if (a === "offline") acts = yaml + dis("Test", "prod-eks is offline") + `<span class="wrap"><button class="btn primary" type="button" aria-disabled="true" aria-haspopup="dialog" aria-expanded="${open === "run"}">Run</button>${open === "run" ? o.pop : ""}</span>`;
  const gitc = o.git ? `<span class="wrap">${gitChip(o.git, open === "git")}${open === "git" ? gitPop(o.git) : ""}</span>` : "";
  const more = `<span class="wrap"><button class="btn iconb" type="button" aria-haspopup="menu" aria-expanded="${open === "menu"}" aria-label="Workflow actions" title="Workflow actions">&#8943;</button>${open === "menu" ? wmenu(o.menuViewer) : ""}</span>`;
  return `<div class="ph edh"><div class="crumbs"><a href="workflows-home.html">Workflows</a><span aria-hidden="true">/</span><div class="ttlbox ${o.renaming ? "editing" : ""}" style="position:relative"><h1 class="ttlh"><input class="ttl ${o.renaming ? "focus" : ""}" id="wfname" type="text" aria-label="Workflow name" value="${esc(name)}" placeholder="${esc(o.placeholder || "")}" title="${esc(name)}" ${o.readonly ? "readonly" : ""} ${o.nameErr ? 'aria-invalid="true" aria-describedby="wfname-e"' : ""}></h1><span class="pen" aria-hidden="true">&#9998;</span>${o.hint || ""}</div></div>
${o.save || saveHtml("saved")}${gitc}<span class="spacer"></span>${o.lastrun === undefined ? `<a class="lastrun" href="run-page.html"><span class="d"></span>Last run failed 12m ago</a>` : o.lastrun}${acts}${more}</div>`;
};

const INSP_STEP = (o = {}) => `<div class="sec"><h3>build-image <span class="faint">container</span></h3><div class="fld"><label for="s-name">Name</label><input id="s-name" value="build-image"></div><div class="fld"><label for="s-img">Image</label><input id="s-img" value="gcr.io/kaniko-project/executor"></div><div class="fld"><label for="s-cmd">Command</label><input id="s-cmd" class="mono" value="/kaniko/executor --context ."></div></div>
<div class="sec"><h3>Last run of this step <a href="run-page.html">Open run</a></h3><div class="mini"><span class="ic bad"></span><span>Failed &middot; exit code 1</span><span class="faint">12m ago</span></div><div class="mini"><span class="ic ok"></span><span>Succeeded</span><span class="faint">3h ago</span></div></div>
<button class="more" type="button" aria-expanded="false">Inputs and outputs <span>3</span></button><button class="more" type="button" aria-expanded="false">Retries and timeouts <span>&rsaquo;</span></button><button class="more" type="button" aria-expanded="false">Resources <span>&rsaquo;</span></button><button class="more" type="button" aria-expanded="false">Advanced <span>&rsaquo;</span></button>`;
const insp = (tab, inner, o = {}) => `<aside class="insp" aria-label="Inspector"><div class="itabs" role="tablist" aria-label="Inspector"><button role="tab" id="t-step" aria-selected="${tab === "step"}" aria-controls="tp" tabindex="${tab === "step" ? 0 : -1}">Step</button><button role="tab" id="t-wf" aria-selected="${tab === "wf"}" aria-controls="tp" tabindex="${tab === "wf" ? 0 : -1}">Workflow</button><button class="iexp" type="button" aria-pressed="${!!o.wide}" aria-label="${o.wide ? "Narrow the inspector" : "Widen the inspector"}" title="${o.wide ? "Narrow the inspector" : "Widen the inspector"}">&#8646;</button></div><div role="tabpanel" id="tp" aria-labelledby="${tab === "step" ? "t-step" : "t-wf"}">${inner}</div></aside>`;
const editor = ({ file, t, hdr: ho = { cur: "wf", failed: 6 }, ph, cv = canvas(), ins = insp("step", INSP_STEP()), cls = "", css = "", over = "" }) => out(file, pg(t, ho, `${phdr(ph)}<div class="ed ${cls}">${cv}${ins}</div>${over}`, EDCSS + css));

const E = (file, t, o = {}) => editor({ file, t, ...o });
const VIEWER_H = { cur: "wf", failed: 6, user: USERS.viewer };
// 1 landing: nothing open, no injected css
E("editor-landing", "ci-example", { ph: { git: "unlinked" } });
// 2 workflow menu
E("editor--workflow-menu", "Workflow actions", { ph: { git: "unlinked", open: "menu" } });
E("editor--workflow-menu-viewer", "Workflow actions, Viewer", { hdr: VIEWER_H, ph: { git: "unlinked", open: "menu", menuViewer: true, act: "viewer", readonly: true, save: saveHtml("readonly") } });
// 3 rename
E("editor--rename", "Rename workflow", { ph: { git: "unlinked", name: "ci-example-v2", renaming: true, hint: '<div class="hint" role="status">Enter saves. Esc cancels. The web address stays the same.</div>' } });
const renameNote = `<div class="spec-note"><b>Rename, all three errors</b><ul><li>Duplicate: A workflow named "nightly-warehouse-load" already exists in Platform. Choose another name.</li><li>Empty: A workflow needs a name. Press Esc to keep "ci-example".</li><li>Too long: Names are up to 200 characters. This one has 213.</li></ul><p>The field keeps what you typed and nothing is saved until the name is valid. Enter or leaving the field saves a valid name. The address is /workflows/wf-7k2m9q and does not change.</p></div>`;
E("editor--rename-error", "Rename workflow, error", { ph: { git: "unlinked", name: "nightly-warehouse-load", renaming: true, nameErr: true, save: saveHtml("dup"), hint: '<div class="hint bad" id="wfname-e" role="alert">A workflow named "nightly-warehouse-load" already exists in Platform. Choose another name.</div>' }, cv: canvas({ note: renameNote }) });
// 4 run popover
E("editor--run-popover", "Run popover", { ph: { git: "unlinked", open: "run", pop: runPop("ok") } });
E("editor--run-popover-invalid", "Run popover, invalid", { ph: { git: "unlinked", open: "run", pop: runPop("invalid") } });
E("editor--run-popover-many", "Run popover, 20 parameters", { ph: { git: "unlinked", open: "run", pop: runPop("many") } });
E("editor--run-no-cluster", "Run, no cluster", { hdr: { cur: "wf", failed: 6, chip: "none" }, ph: { git: "unlinked", act: "nocluster", open: "run", pop: runPop("nocluster") } });
E("editor--run-cluster-offline", "Run, cluster offline", { hdr: { cur: "wf", failed: 6, chip: "offline" }, ph: { git: "unlinked", act: "offline", open: "run", pop: runPop("offline") } });
E("editor--run-viewer", "Run, Viewer", { hdr: VIEWER_H, ph: { git: "unlinked", act: "viewer", readonly: true, save: saveHtml("readonly") } });
const kinds = `<div class="spec-note"><b>The primary follows the output kind</b><ul><li>Workflow and WorkflowTemplate: Run. The arrow menu holds Get YAML and Push to Git.</li><li>CronWorkflow: Deploy schedule, with the schedule state beside it. The arrow menu holds Run once now, Get YAML and Push to Git.</li></ul><p>Test is hidden for a schedule: Run once now is how you try it.</p></div>`;
E("editor--run-cron", "Deploy schedule", { ph: { git: "unlinked", name: "nightly-warehouse-load", act: "cron", open: "caret" }, cv: canvas({ note: kinds }) });
// 5 workflow tab
const prm = (n, v) => `<div class="fld prm"><label for="w-${n}">${n}</label><textarea id="w-${n}" rows="1">${esc(v)}</textarea></div>`;
const wfAbout = `<div class="sec"><h3>About this workflow</h3><dl class="kv"><dt>Owner</dt><dd>Platform</dd><dt>Edited by</dt><dd>Marco Silva, 12m ago</dd><dt>Created</dt><dd>Nov 2, by Dana Reyes</dd><dt>Labels</dt><dd>ci, platform</dd></dl></div><button class="more" type="button" aria-expanded="false">Advanced <span>&rsaquo;</span></button><p class="h faint" style="margin:var(--sp-3) var(--sp-5)">Output kind, Placement, Pod resources, Resource claims, Metadata, Storage</p>`;
const wfTab = (n) => { const all = MANY.slice(0, n).map((k, i) => [k, k === "config_json" ? "{...}" : MANYV[i] || "value"]); const ps = n === 3 ? P3.map(([k, v]) => [k, v]) : all; return `<div class="sec"><h3>Parameters <span class="faint">${n}</span><button class="btn sm" type="button">Add parameter</button></h3>${ps.map(([k, v]) => prm(k, v)).join("")}</div>` + wfAbout; };
const wfInsp = (inner) => insp("wf", inner);
E("editor--workflow-tab", "Workflow tab", { ph: { git: "unlinked" }, cv: canvas({ sel: "" }), ins: wfInsp(wfTab(3)), cls: "drawer-open" });
E("editor--workflow-tab-20", "Workflow tab, 20 parameters", { ph: { git: "unlinked" }, cv: canvas({ sel: "" }), ins: wfInsp(wfTab(20)), cls: "drawer-open" });
const cronTab = `<div class="sec"><h3>Schedule <span class="faint">CronWorkflow</span></h3>
<div class="fld"><label for="c-s">Schedule</label><input id="c-s" class="mono" value="0 2 * * *" aria-describedby="c-sh"><span class="h" id="c-sh">Every day at 02:00</span></div>
<div class="two"><div class="fld"><label for="c-tz">Timezone</label><select id="c-tz"><option>UTC</option></select></div><div class="fld"><label for="c-cp">Concurrency policy</label><select id="c-cp"><option>Forbid</option></select></div></div>
<div class="two"><div class="fld"><label for="c-sd">Starting deadline</label><input id="c-sd" value="300 seconds"></div><div class="fld"><label for="c-ok">Keep successful runs</label><input id="c-ok" value="3"></div></div>
<div class="two"><div class="fld"><label for="c-fl">Keep failed runs</label><input id="c-fl" value="1"></div><div class="fld"><span class="l">Schedule state</span><span class="schedst" style="min-height:30px"><span class="d"></span>Active, next fire 02:00 UTC</span></div></div>
<div style="display:flex;gap:6px"><button class="btn sm" type="button">Pause schedule</button><button class="btn sm danger" type="button">Remove schedule</button></div></div>
<div class="sec"><h3>Parameters <span class="faint">3</span><button class="btn sm" type="button">Add parameter</button></h3>${P3.map(([k, v]) => prm(k, v)).join("")}</div>` + wfAbout;
E("editor--workflow-tab-cron", "Workflow tab, CronWorkflow", { ph: { git: "unlinked", name: "nightly-warehouse-load", act: "cron" }, cv: canvas({ sel: "" }), ins: wfInsp(cronTab), cls: "drawer-open" });
// 6 step command, inspector widened to 520px
const argRows = ["--cache=true", "--cache-repo=registry.acme.dev/platform/cache", "--snapshot-mode=redo", "--build-arg=GO_VERSION=1.23.4"].map((a, i) => `<div class="argrow"><span class="idx">${i + 1}</span><input value="${esc(a)}" aria-label="Argument ${i + 1}"><button class="x" type="button" aria-label="Remove argument ${i + 1}">&times;</button></div>`).join("");
const CMD120 = "/kaniko/executor --context=dir:///workspace --dockerfile=/workspace/build/Dockerfile --destination=registry.acme.dev/ci:latest";
const SCRIPT = "set -euo pipefail\nexport GOFLAGS=-trimpath\ncd /workspace\nif ! go vet ./...; then\n  echo \"vet failed, see the log above\" >&2\n  exit 1\nfi\ngo test ./... -run \"$TEST_PATTERN\" -parallel \"$PARALLELISM\"\n/kaniko/executor --context=. --destination=\"$REGISTRY/ci-example:$IMAGE_TAG\"";
const cmdTab = `<div class="sec"><h3>build-image <span class="faint">container</span></h3><div class="fld"><label for="s-name">Name</label><input id="s-name" value="build-image"></div><div class="fld"><label for="s-img">Image</label><input id="s-img" value="gcr.io/kaniko-project/executor"></div>
<div class="fld"><label for="s-cmd">Command <span class="faint" style="font-weight:400">${CMD120.length} characters, wraps</span></label><textarea id="s-cmd" rows="3">${esc(CMD120)}</textarea></div>
<div class="fld"><span class="l">Args <span class="faint" style="font-weight:400">4, one per row</span></span>${argRows}<div><button class="btn sm" type="button">Add argument</button></div></div>
<div class="fld"><label for="s-sc">Script <span class="faint" style="font-weight:400">runs in the image's shell, in place of Command</span></label><textarea id="s-sc" class="mono-ta" rows="9" wrap="off">${esc(SCRIPT)}</textarea></div></div>`;
E("editor--step-command", "Step command and args", { ph: { git: "unlinked" }, cls: "wide drawer-open", ins: insp("step", cmdTab, { wide: true }), css: ".ed.wide{grid-template-columns:1fr 520px}@media (max-width:1100px){.ed.wide{grid-template-columns:1fr}}" });
// 7 yaml drawer
const YL = ["apiVersion: argoproj.io/v1alpha1", "kind: Workflow", "metadata:", "  generateName: ci-example-", "  labels:", "    team: platform", "spec:", "  entrypoint: main", "  arguments:", "    parameters:", "      - name: image_tag", "        value: v1.14.2", "      - name: branch", "        value: main", "  templates:", "    - name: main", "      dag:", "        tasks:", "          - name: checkout", "            template: checkout", "          - name: unit-tests", "            template: unit-tests", "            dependencies: [checkout]", "          - name: build-image", "            template: build-image", "            dependencies: [unit-tests]", "          - name: push-image", "            template: push-image", "            dependencies: [unit-tests]", "          - name: notify", "            template: notify", "            dependencies: [build-image]", "    - name: build-image", "      container:", "        image: gcr.io/kaniko-project/executor", "        command: [/kaniko/executor]", "        args: [--context=., --cache=true]"];
const drawer = `<div class="drawer" id="yaml-drawer" role="dialog" aria-label="YAML"><div class="dh"><h2>YAML</h2><span class="tag">Read only</span><span class="spacer"></span><button class="btn sm" type="button">Copy</button><button class="btn sm" type="button">Download</button><button class="btn sm" type="button" aria-label="Close YAML">Close</button></div><pre class="yaml" tabindex="0" aria-label="Workflow YAML">${YL.map((l, i) => `<span class="l" data-n="${i + 1}">${esc(l)}</span>`).join("")}</pre><div class="dh" style="border-top:1px solid var(--border);border-bottom:0"><span class="muted">Read only. Change the workflow on the canvas or in Git, and this view follows.</span></div></div>`;
E("editor--yaml", "YAML", { ph: { git: "unlinked", yamlOpen: true }, cv: canvas({ extra: drawer }) });
// 8 new workflow, leave dialog
const leave = `<div class="bd"><div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="lv-t" style="width:min(440px,100%)"><div class="dh"><h2 id="lv-t">Leave without saving?</h2></div><div class="db"><p style="margin:0">This workflow has changes that were not sent yet. If you leave now they are lost.</p></div><div class="df"><button class="btn" type="button">Leave without saving</button><button class="btn primary" type="button">Keep editing</button></div></div></div>`;
const newNote = `<div class="spec-note" style="top:auto;bottom:70px;left:60px"><b>New workflow, no id yet</b><p>The address is /workflows/new. The first save, which includes autosave after 2 seconds idle, creates the workflow and the address becomes /workflows/wf-7k2m9q without a reload. Leaving before that asks the question above.</p></div>`;
E("editor--new", "New workflow", { ph: { name: "", placeholder: "New workflow", save: saveHtml("newwf"), git: "unlinked", lastrun: "", act: "run" }, cv: canvas({ empty: true, extra: newNote }), over: leave });
// 9 keyboard
const kb = `<div class="spec-note"><b>Keyboard model</b><ul><li>Tab enters the canvas once, on the selected step. Arrows move to the connected step.</li><li>Enter selects the step and opens it in the inspector. Space does the same.</li><li>Delete asks "Delete step push-image?" and removes it only on Enter in the dialog.</li><li>Tab leaves the canvas for the inspector tab list. Left and Right switch Step and Workflow. Esc closes any popover and returns focus to its button.</li></ul></div>`;
E("editor--keyboard", "Keyboard, editor", { ph: { git: "unlinked" }, cv: canvas({ kfocus: "unit-tests", note: kb }) });
// 10 long header
const longNote = `<div class="spec-note" style="top:auto;bottom:70px;left:60px"><b>Long values, one line</b><p>Name: 80 characters, ellipsis, full name in the tooltip and on focus. Git chip: 97 characters capped at 260px. Cluster: 36 characters capped at 260px. Measured: the page header is 48px high, so the global and page headers together are 92px, the same as with short names. The name gives way first, never the actions.</p></div>`;
E("editor--long-header", "Long names", { hdr: { cur: "wf", failed: 6, chip: "long36" }, ph: { name: LONG_NAME, git: "long", save: saveHtml("git") }, cv: canvas({ note: "", extra: longNote }), css: "@media (min-width:721px){.gh .chipbtn .nm,.gh .chipbtn .caret{display:inline!important}}" });
// 11 git states
E("editor--git-unlinked", "Git, not linked", { ph: { git: "unlinked", open: "git" } });
E("editor--git-linked", "Git, linked", { ph: { git: "linked", save: saveHtml("git") } });

// 12 saved states sheet
const mini = (k, extra = "", note = "") => `<section class="sp-card" aria-label="${SAVE[k][0]}"><div class="edh" style="display:flex;align-items:center;gap:var(--sp-4);min-height:40px;padding:0 var(--sp-4);border:1px solid var(--border);border-radius:var(--r-md);flex-wrap:wrap"><span class="crumbs"><a href="workflows-home.html">Workflows</a>/<b>ci-example</b></span>${saveHtml(k, extra)}</div><p class="cap" style="margin-top:var(--sp-4)">${note}</p></section>`;
out("editor--saved-states", pg("Saved states", { cur: "wf", failed: 6 }, `<div class="specwrap"><div class="in"><h1>Saved states</h1>
<p>The workflow saves by itself after 2 seconds without typing. "Unsaved changes" means the change has not been sent yet, and only shows during that wait or while offline. "Saving" shows while the request runs.</p>
<div class="grid">${mini("saved", "", "Everything you see is stored.")}${mini("saving", "", "The request is in flight. Editing continues.")}${mini("unsaved", "", "A change is waiting for the 2 second pause. It goes out by itself.")}
${mini("offline", `<button class="btn sm" type="button">Retry</button>`, "Your changes stay in this tab. Retry now, or it tries again when you are back online.")}
${mini("conflict", `<button class="btn sm" type="button">Reload</button><button class="btn sm" type="button">Keep mine</button>`, "Marco Silva saved a newer version 2 minutes ago. Reload shows theirs and drops your edits here. Keep mine saves yours over theirs.")}
${mini("perm", "", "Your role changed to Viewer while you edited. Copy what you need with YAML, then ask an Owner or Admin for the Editor role.")}
${mini("git", `<button class="btn sm primary" type="button">Push to Git</button>`, "When the Git chip says From Git, Git owns the file. Saved is replaced by this text, so the header never says Saved while the chip says edits are not saved.")}</div></div></div>`));

// ================= dialogs =================
const dlgPage = (file, t, dialog, note = "", css = "") => out(file, pg(t, { cur: "wf", failed: 6 }, wfPage("owner"), STACKCSS + EDCSS + css).replace("</main>", `</main>${dialog}${note}`));
const floating = (b, text) => `<div class="spec-note" style="position:fixed;left:16px;bottom:16px;top:auto;z-index:70"><b>${b}</b><p>${text}</p></div>`;
const shareBody = `<div class="fld"><label for="sh-t">Share with</label><div style="display:flex;gap:6px;flex-wrap:wrap"><select id="sh-t" style="flex:1;min-width:140px"><option>Data engineering</option></select><select id="sh-r" aria-label="Role" style="width:110px"><option>Viewer</option></select><button class="btn" type="button">Add</button></div><span class="h">They can open and run it. Only Editors can change it.</span></div><div class="plabel" style="margin-top:var(--sp-5)">Who has access</div>
<table class="tbl stack"><tbody><tr><td>Platform <span class="faint">your team</span></td><td>Editor</td><td></td></tr><tr><td>Data engineering</td><td>Viewer</td><td><button class="btn sm" type="button">Remove</button></td></tr></tbody></table>`;
const dlg = (id, title, body, foot, extra = "") => `<div class="bd"><div class="dlg" role="dialog" aria-modal="true" aria-labelledby="${id}" ${extra}><div class="dh"><h2 id="${id}">${title}</h2><button class="btn sm ghost" type="button" aria-label="Close">Close</button></div><div class="db">${body}</div><div class="df">${foot}</div></div></div>`;
dlgPage("dialog-share", "Share", dlg("sh1", "Share ci-example", shareBody, `<button class="btn primary" type="button">Done</button>`));
const detailsLine = (s) => `<details style="margin-top:var(--sp-4)"><summary class="faint">Details</summary><span class="mono faint">${s}</span></details>`;
dlgPage("dialog-share--error", "Share, error", dlg("sh2", "Share ci-example", `<div class="errbox" role="alert" style="align-items:flex-start;flex-direction:column"><b>Sharing could not be loaded.</b><span>Nothing was changed. Try again, or close this and come back later.</span><button class="btn" type="button">Try again</button>${detailsLine("Status 404, request 7f3a91c2e0, 12:41:07 UTC")}</div><p class="note warn" style="margin-top:var(--sp-5)"><b>Specimen note</b> Cause: see spec section 8</p>`, `<button class="btn" type="button">Close</button>`));
// the dialog error rule
const frag = (id, title, body, foot) => `<div class="dlg" role="group" aria-labelledby="${id}" style="width:auto;max-height:none;box-shadow:none"><div class="dh"><h2 id="${id}">${title}</h2></div><div class="db">${body}</div><div class="df">${foot}</div></div>`;
const outcome = (n, t, when, inner) => `<section class="sp-card" aria-label="${t}"><h2>${n}. ${t}</h2><p class="cap">${when}</p>${inner}</section>`;
out("dialog-error-rule", pg("Dialog error rule", { cur: "wf", failed: 6 }, `<div class="specwrap"><div class="in"><h1>Dialog error rule</h1>
<p>Every call a dialog makes can fail in three ways. Each has its own copy, and none of them shows a status line to the person. Status and request id live in a collapsed Details line, for support.</p>
<div class="grid">
${outcome(1, "Feature unavailable on this server", "The server does not have the feature. Say what is needed and who can change it, or hide the entry when nobody in this team can.", frag("o1", "Share ci-example", `<div class="note info" style="flex-direction:column"><b>Sharing is not turned on for this server.</b><span>Sharing needs teams. An instance admin can turn them on in Settings, Setup.</span></div>`, `<button class="btn" type="button">Close</button>`))}
${outcome(2, "You lack permission", "The server answers that your role is too low. Name the role that is needed and who can grant it.", frag("o2", "Share ci-example", `<div class="note"><b>Sharing needs the Editor role.</b><span>You are a Viewer of Platform. Ask an Owner or Admin of Platform to change your role.</span></div>`, `<button class="btn" type="button">Close</button>`))}
${outcome(3, "Something failed", "Anything else: a timeout, a server error, no network. Say what happened to the person's data, and offer Try again.", frag("o3", "Share ci-example", `<div class="errbox" role="alert" style="align-items:flex-start;flex-direction:column"><b>Sharing could not be loaded.</b><span>Nothing was changed. Try again, or close this and come back later.</span><button class="btn" type="button">Try again</button>${detailsLine("Status 500, request 7f3a91c2e0, 12:41:07 UTC")}</div>`, `<button class="btn" type="button">Close</button>`))}
</div>
<div class="note" style="margin-top:var(--sp-6);flex-direction:column"><b>Rules</b><ul class="plain"><li>No three-digit status, "Not Found", "Forbidden" or "Internal Server Error" outside the Details line.</li><li>Every dialog keeps a Close, so an error is never a trap.</li><li>The first failing request of every dialog is covered, not only Share.</li></ul></div>
<p class="note warn" style="margin-top:var(--sp-5)"><b>Cause: see spec section 8</b></p></div></div>`));
// tall dialog
const files = Array.from({ length: 18 }, (_, i) => ["ci/" + ["ci-example", "nightly-warehouse-load", "dag-diamond", "map-reduce", "artifact-passing", "retry-backoff"][i % 6] + (i > 5 ? "-v" + (Math.floor(i / 6) + 1) : "") + ".yaml", ["changed", "added", "changed"][i % 3]]);
const tall = `<div class="fld"><label for="pg-r">Repository</label><select id="pg-r"><option>acme/flows</option></select></div><div class="fld"><label for="pg-b">Branch</label><input id="pg-b" value="release/2026-12-hotfix"></div><div class="fld"><label for="pg-m">Commit message</label><textarea id="pg-m" rows="3">Update ci-example: build with cache, notify on failure</textarea></div><div class="plabel">Changes in this push (18 files)</div>` + `<table class="tbl stack"><tbody>${files.map(([f, s]) => `<tr><td class="mono" style="font-size:var(--fs-sm)">${f}</td><td><span class="tag ${s === "added" ? "ok" : ""}">${s}</span></td></tr>`).join("")}</tbody></table>`;
dlgPage("dialog--tall", "Push to Git", dlg("pg1", "Push to Git", tall, `<button class="btn" type="button">Cancel</button><button class="btn primary" type="button">Push to Git</button>`), floating("Dialogs never exceed the viewport", "The header and footer stay pinned and the body scrolls. A dialog that holds a table, a log or a wizard is a page instead."));
console.log("shellhdr: done");
