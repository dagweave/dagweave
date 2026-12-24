// Settings (L5) and Connect wizard prototypes. Run: node settings.mjs  (writes ../prototype/settings*.html)
import { writeFileSync } from "node:fs";
import { page, esc, USERS } from "./shell-chrome.mjs";
const dir = new URL("../prototype/", import.meta.url).pathname;
const W = (f, h) => writeFileSync(dir + f + ".html", h);

const ADMIN = { name: "Jonas Weber", email: "jonas@example.test", init: "JW", role: "Admin", team: "Platform" };
const U = { owner: USERS.owner, admin: ADMIN, editor: USERS.editor, viewer: USERS.viewer };
const RANK = { viewer: 0, editor: 1, admin: 2, owner: 3 };
const WF = "nightly-etl";
const WF80 = "nightly-customer-orders-warehouse-load-with-currency-conversion-and-late-arrival";
const TEAM60 = "Data engineering platform and infrastructure operations team";
const EMAILTAIL = "@a-very-long-company-name.example.test";
const EMAIL120 = "alexandria.montgomery-featherstonehaugh.platform-engineering-and-infrastructure-operations-lead-emea".slice(0, 120 - EMAILTAIL.length) + EMAILTAIL;
if (WF80.length !== 80 || TEAM60.length !== 60 || EMAIL120.length !== 120) console.log("length check", WF80.length, TEAM60.length, EMAIL120.length);

const PANES = [
 ["You", "notifications", "Notifications", "viewer"],
 ["Team", "team", "Team", "viewer"], ["Team", "people", "People", "viewer"], ["Team", "groups", "Groups", "viewer"], ["Team", "signin", "Sign-in", "admin"], ["Team", "organisation", "Organisation", "owner"],
 ["Workspace", "clusters", "Clusters", "viewer"], ["Workspace", "live-objects", "Live objects", "editor"], ["Workspace", "git", "Git", "editor"], ["Workspace", "tokens", "API tokens", "editor"], ["Workspace", "security", "Security", "admin"], ["Workspace", "audit", "Audit log", "admin"], ["Workspace", "server", "Server", "admin"],
];
const NOAUTH = ["clusters", "live-objects", "git", "tokens", "server"];
const visible = (role) => PANES.filter((p) => (role === "none" ? NOAUTH.includes(p[1]) : RANK[role] >= RANK[p[3]]));

const css = `
.ph{justify-content:flex-start}.ph .back{margin-left:auto;display:inline-flex;gap:6px;max-width:min(46ch,60vw);color:var(--accent-text);text-decoration:none;min-width:0}
.ph .back span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.set{display:grid;grid-template-columns:clamp(200px,16vw,240px) minmax(0,1fr);gap:var(--sp-7);align-items:start}
.sl{position:sticky;top:0;min-width:0}
.me{padding:var(--sp-4) var(--sp-5);margin-bottom:var(--sp-5);border:1px solid var(--border);background:var(--surface);border-radius:var(--r-lg);display:flex;flex-direction:column;gap:2px;min-width:0}
.me b,.me>span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;display:block}.me>span{color:var(--text-muted);font-size:var(--fs-sm)}.me .tag{align-self:flex-start;margin-top:var(--sp-2)}
.sl .gl{margin:var(--sp-5) var(--sp-5) var(--sp-2);font-size:var(--fs-xs);text-transform:uppercase;letter-spacing:.04em;color:var(--text-faint)}
.sl ul{list-style:none;margin:0;padding:0}
.sl a{display:flex;align-items:center;gap:var(--sp-3);height:30px;padding:0 var(--sp-5);border-radius:var(--r-md);color:var(--text);text-decoration:none;border-left:3px solid transparent}
.sl a>span:first-child{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.sl a:hover{background:var(--surface-3)}.sl a[aria-current=page]{background:var(--accent-subtle);border-left-color:var(--accent);font-weight:650}
.dirty{width:8px;height:8px;border-radius:50%;background:var(--warn);flex:none}
.pane{background:var(--surface);border:1px solid var(--border);border-radius:var(--r-lg);min-width:0}
.pane>.hd{padding:var(--sp-6) var(--sp-7) var(--sp-5);border-bottom:1px solid var(--border)}
.pane h2{margin:0 0 2px;font-size:var(--fs-2xl);font-weight:650;overflow-wrap:anywhere}.pane .hd p{margin:0;color:var(--text-muted);max-width:78ch}
.pane>.bd{padding:var(--sp-6) var(--sp-7)}
.ps{margin-bottom:var(--sp-7)}.ps:last-child{margin-bottom:0}.ps h3{margin:0 0 var(--sp-3);font-size:var(--fs-lg)}.ps>p{margin:0 0 var(--sp-5);color:var(--text-muted);max-width:78ch}
.form{max-width:640px}
.fld{margin-bottom:var(--sp-5)}
.fld input[disabled],.chk input[disabled]{cursor:not-allowed}
.foot2{display:flex;gap:var(--sp-5);align-items:center;flex-wrap:wrap;padding-top:var(--sp-5);border-top:1px solid var(--border);margin-top:var(--sp-6)}
.dis{display:inline-flex;gap:var(--sp-4);align-items:center;flex-wrap:wrap}
.rowbtns{display:flex;gap:var(--sp-3);flex-wrap:wrap;align-items:center}
.kv{display:grid;grid-template-columns:minmax(120px,200px) 1fr;gap:var(--sp-3) var(--sp-5);margin:0}.kv dt{color:var(--text-muted)}.kv dd{margin:0;min-width:0;overflow-wrap:anywhere}
.alertcard{border:1px solid var(--border-strong);border-left:3px solid var(--danger);border-radius:var(--r-md);padding:var(--sp-5);background:var(--bg);max-width:560px}
.alertcard b{display:block}.alertcard .m{color:var(--text-muted);font-size:var(--fs-sm)}.alertcard ul{margin:var(--sp-3) 0 0;padding-left:18px}
.urlbox{display:flex;gap:var(--sp-4);align-items:center;min-width:0}.urlbox code{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:5px 8px}
.scrim{position:fixed;inset:0;background:rgba(16,24,40,.35);display:grid;place-items:center;z-index:60;padding:var(--sp-6)}
.dlg{background:var(--surface);border:1px solid var(--border-strong);border-radius:var(--r-lg);box-shadow:0 12px 30px rgba(16,24,40,.25);padding:var(--sp-6);width:min(440px,100%)}
.dlg h2{margin:0 0 var(--sp-3);font-size:var(--fs-xl)}.dlg p{margin:0 0 var(--sp-5);color:var(--text-muted)}.dlg .acts{display:flex;gap:var(--sp-4);justify-content:flex-end;flex-wrap:wrap}
.spin{width:14px;height:14px;border:2px solid var(--border-strong);border-top-color:var(--accent);border-radius:50%;animation:rot 1s linear infinite;flex:none}@keyframes rot{to{transform:rotate(360deg)}}
.steps3{list-style:none;margin:0 0 var(--sp-6);padding:0;display:grid;gap:var(--sp-5)}
.steps3 li{display:grid;grid-template-columns:28px minmax(0,1fr);gap:var(--sp-5);align-items:start}
.steps3 .n{width:24px;height:24px;border-radius:50%;border:1px solid var(--border-strong);display:grid;place-items:center;font-weight:700;font-size:var(--fs-sm);background:var(--surface-3)}
.steps3 .n.done{background:var(--success);border-color:var(--success);color:#fff}
.steps3 h3{margin:2px 0 var(--sp-2);font-size:var(--fs-lg)}.steps3 p{margin:0 0 var(--sp-3);color:var(--text-muted)}
.cmdrow{display:flex;gap:var(--sp-4);align-items:flex-start}.cmdrow pre{flex:1;min-width:0}
.status{display:flex;gap:var(--sp-5);align-items:center;padding:var(--sp-5);border:1px solid var(--border-strong);border-radius:var(--r-lg);background:var(--surface-3);flex-wrap:wrap}
.status.ok{background:rgba(26,127,55,.07);border-color:rgba(26,127,55,.3)}.status.bad{background:rgba(154,103,0,.08);border-color:rgba(154,103,0,.3)}
.status .sp2{flex:1;min-width:120px}
.checks{display:grid;gap:var(--sp-5);margin:0 0 var(--sp-5);padding:0;list-style:none}.checks li{border:1px solid var(--border);border-radius:var(--r-md);padding:var(--sp-5)}.checks b{display:block}.checks p{margin:2px 0 0;color:var(--text-muted)}
.skelrow{display:grid;gap:var(--sp-4)}
.pill{display:inline-flex;align-items:center;gap:6px}.pill i{width:7px;height:7px;border-radius:50%;background:var(--success);display:block}.pill i.off{background:var(--danger)}
.rank{list-style:none;margin:0;padding:0;border:1px solid var(--border);border-radius:var(--r-lg);overflow:hidden}.rank li{display:flex;gap:var(--sp-5);align-items:center;padding:var(--sp-4) var(--sp-5);border-bottom:1px solid var(--border);min-width:0}.rank li:last-child{border:0}.rank .nm{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.rank .no{width:22px;color:var(--text-faint);font-variant-numeric:tabular-nums}
.scrollx{overflow-x:auto}
.tbl td>span[title]{display:block;overflow:hidden;text-overflow:ellipsis}
@media (max-width:720px){
 .set{grid-template-columns:minmax(0,1fr);gap:var(--sp-5)}.sl{position:static}
 .sl .scrollx ul{display:flex;gap:2px;white-space:nowrap}.sl .scrollx{display:flex}.sl .gl{display:none}.sl a{border-left:0;border-bottom:2px solid transparent;border-radius:0}.sl a[aria-current=page]{border-bottom-color:var(--accent)}
 .ph .back{margin-left:0;max-width:100%}
 .pane>.hd,.pane>.bd{padding:var(--sp-5)}
 .kv{grid-template-columns:1fr}.cmdrow{flex-direction:column}.tbl.stack td[data-l]::before{content:attr(data-l) ": ";color:var(--text-faint)}
 .rank li{flex-wrap:wrap}.urlbox{flex-wrap:wrap}
}
`;

const btn = (l, o = {}) => `<button class="btn ${o.p ? "primary" : ""} ${o.d ? "danger" : ""} ${o.sm ? "sm" : ""}" type="button"${o.off ? ' aria-disabled="true"' : ""}${o.ctl ? ' aria-haspopup="menu" aria-expanded="false"' : ""}>${l}</button>`;
const dis = (l, reason, o = {}) => `<span class="dis">${btn(l, { ...o, off: true })}<span class="reason">${reason}</span></span>`;
const saveOff = (role) => dis("Save", role === "viewer" ? "Your role is Viewer. Ask an Admin to change this." : "Nothing changed yet.", { p: true });
const fld = (id, label, val, o = {}) => `<div class="fld"><label for="${id}">${label}</label><input id="${id}" value="${esc(val)}"${o.off ? ' disabled aria-disabled="true"' : ""}${o.ph ? ' placeholder="' + o.ph + '"' : ""}>${o.h ? '<span class="h">' + o.h + "</span>" : ""}</div>`;
const chk = (id, label, on, o = {}) => `<div class="chk"><input type="checkbox" id="${id}"${on ? " checked" : ""}${o.off ? ' disabled aria-disabled="true"' : ""}><label for="${id}">${label}${o.note ? '<br><span class="reason">' + o.note + "</span>" : ""}</label></div>`;
const T = (label, cols, rows) => `<table class="tbl stack" aria-label="${label}"><colgroup>${cols.map((c) => '<col style="width:' + (c[1] || "auto") + '">').join("")}</colgroup><thead><tr>${cols.map((c) => "<th>" + c[0] + "</th>").join("")}</tr></thead><tbody>${rows.map((r) => "<tr>" + r.map((c, i) => "<td" + (i > 0 && cols[i][0] && c !== "" ? ' data-l="' + cols[i][0] + '"' : "") + (cols[i][2] ? ' class="' + cols[i][2] + '"' : "") + ">" + c + "</td>").join("") + "</tr>").join("")}</tbody></table>`;
const ti = (s) => `<span title="${esc(s)}">${esc(s)}</span>`;
const pill = (c, t) => `<span class="pill"><i class="${c}"></i>${t}</span>`;
const sec = (h, intro, body) => `<section class="ps"><h3>${h}</h3>${intro ? "<p>" + intro + "</p>" : ""}${body}</section>`;
const note = (cls, body) => `<div class="note ${cls}" role="${cls === "bad" ? "alert" : "note"}"><div>${body}</div></div>`;
const roleTag = (r) => `<span class="tag ${r === "Owner" || r === "Admin" ? "git" : ""}">${r}</span>`;
const gap = `<div style="height:var(--sp-5)"></div>`;

function frame(file, o) {
 const role = o.role || "owner";
 const user = role === "none" ? null : o.user || U[role];
 const list = visible(role);
 const wf = o.wf || WF;
 const groups = ["You", "Team", "Workspace"].map((g) => {
  const items = list.filter((p) => p[0] === g);
  if (!items.length) return "";
  return `<p class="gl" id="g-${g}">${g}</p><ul aria-labelledby="g-${g}">${items.map((p) => `<li><a href="settings-${p[1]}.html" title="${p[2]}"${p[1] === o.pane ? ' aria-current="page"' : ""}><span>${p[2]}</span>${o.dirty && p[1] === o.pane ? '<span class="dirty" title="Unsaved changes"></span><span class="vh">Unsaved changes</span>' : ""}</a></li>`).join("")}</ul>`;
 }).join("");
 const me = user ? `<div class="me"><b title="${esc(user.name)}">${esc(user.name)}</b><span title="${esc(user.email)}">${esc(user.email)}</span><span title="${esc(user.team)}">${esc(user.team)}</span><span class="tag ${role === "owner" || role === "admin" ? "git" : ""}">Your role: ${user.role}</span></div>`
  : `<div class="me"><b>No sign-in</b><span>Anyone who can reach this server has full access.</span></div>`;
 const title = o.title || (PANES.find((p) => p[1] === o.pane) || [0, 0, "Settings"])[2];
 const inner = `<div class="ph"><h1>Settings</h1><a class="back" href="workflow-editor.html" title="Back to ${esc(wf)}"><span aria-hidden="true">&#8592;</span><span>Back to ${esc(wf)}</span></a></div>
<div class="pgbody"><div class="in"><div class="set"><nav class="sl" aria-label="Settings panes">${me}<div class="scrollx">${groups}</div></nav>
<section class="pane" aria-labelledby="pt"${o.busy ? ' aria-busy="true"' : ""}><div class="hd"><h2 id="pt">${o.heading || title}</h2>${o.desc ? "<p>" + o.desc + "</p>" : ""}</div><div class="bd">${o.body}</div></section></div></div></div>${o.overlay || ""}`;
 W(file, page(title + ", Settings", { cur: "none", user, chip: o.chip || "one", teams: role === "none" ? 1 : 2 }, inner, css));
}
const P = (key, o) => frame(o.file || "settings-" + key, { pane: key, ...o });

// ---------- Notifications (form) ----------
const alertSample = `<div class="alertcard" role="group" aria-label="Sample alert"><b>nightly-etl failed 3 times in the last hour</b><span class="m">Platform, 11:00 to 12:00 UTC</span><ul><li>Run 4821 failed at load-orders: exit code 1</li><li>Run 4820 failed at load-orders: exit code 1</li><li>Run 4819 failed at extract: connection timed out</li></ul><span class="m">Open the Runs page to retry them.</span></div>`;
const notifBody = (role, dirty) => {
 const off = role === "viewer";
 return `<form class="form" onsubmit="return false">
${sec("Where alerts go", "", `<div class="note warn"><div><b>Email: not set up on this server. Slack: none.</b><br>The run-failure alert below is on, but it cannot reach anyone by email or Slack yet. Until a channel is set up you only see failures in the red count next to Runs. ${off ? "An Admin sets up email in Server." : 'An Admin sets up email and Slack in <a href="settings-server.html">Server</a>.'}</div></div>`)}
${sec("Run failures", "", `
${chk("n1", "Alert when a run fails", true, { off, note: "On by default for new teams only. Teams that existed before this release keep the setting they had." })}
${chk("n2", "Only for workflows I created or run", dirty, { off })}
<fieldset style="border:0;padding:0;margin:var(--sp-5) 0"><legend style="font-weight:600;font-size:var(--fs-sm);padding:0 0 var(--sp-3)">Send to</legend>
${chk("d1", "In the app (the count next to Runs)", true, { off: true, note: "Always on" })}
${chk("d2", "Email", false, { off: true, note: "Not set up on this server." })}
${chk("d3", "Slack", false, { off: true, note: "No Slack channel connected." })}</fieldset>
<div class="fld"><span style="font-weight:600;font-size:var(--fs-sm)">How often</span><span class="h">One alert per failed run, grouped per workflow per hour. If a workflow fails five times in an hour you get one alert that lists five runs.</span></div>`)}
${sec("What an alert looks like", "", alertSample)}
<div class="foot2">${dirty ? btn("Save", { p: true }) + '<span class="reason">You have unsaved changes.</span>' : saveOff(role)}</div></form>`;
};
const notifDesc = "Alerts for this team's runs. Applies to you.";
P("notifications", { body: notifBody("owner", false), desc: notifDesc });
P("notifications", { file: "settings-notifications--dirty", dirty: true, body: notifBody("owner", true), desc: notifDesc, overlay: `<div class="scrim"><div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="lt" aria-describedby="ld"><h2 id="lt">Leave without saving?</h2><p id="ld">You changed Notifications and have not saved. If you leave now, the change is lost.</p><div class="acts">${btn("Keep editing")}${btn("Discard changes", { d: true })}${btn("Save and leave", { p: true })}</div></div></div>` });
P("notifications", { file: "settings-notifications--viewer", role: "viewer", body: notifBody("viewer", false), desc: notifDesc });

// ---------- People (table) ----------
const members = [
 ["Dana Reyes", "dana@example.test", "Owner", "All workflows", "Now", "you"],
 ["Jonas Weber", "jonas@example.test", "Admin", "All workflows", "20 minutes ago"],
 ["Marco Silva", "marco@example.test", "Editor", "12 workflows", "Today, 09:41"],
 ["Priya Rao", "priya@example.test", "Viewer", "4 workflows", "Yesterday"],
 ["Alexandria Montgomery-Featherstonehaugh", EMAIL120, "Editor", "2 workflows", "3 days ago"],
];
const peopleRows = (role) => members.map(([n, e, r, sh, la, me]) => [
 `<div style="line-height:1.25;overflow:hidden;text-overflow:ellipsis"><b title="${esc(n)}">${esc(n)}</b>${me ? ' <span class="faint">(you)</span>' : ""}<br><span class="muted" title="${esc(e)}">${esc(e)}</span></div>`, roleTag(r), `<a href="settings-groups.html">${sh}</a>`, la,
 me ? `<span class="reason">Only Owner</span>` : role === "owner" || role === "admin" ? `<div class="rowbtns">${btn("Change role", { sm: 1, ctl: 1 })}${btn("Remove", { sm: 1, d: 1 })}</div>` : "" ]);
const peopleBody = (role, noUrl) => {
 const adm = role === "owner" || role === "admin";
 const link = noUrl ? note("warn", `<b>Invite links need the server's public URL, and it is not set.</b><br>Without it a link would point at an address nobody else can open. Only an Admin can set it: under <a href="settings-server.html">Server, Public URL</a>. Then come back here.<div style="margin-top:var(--sp-4)" class="rowbtns"><a class="btn primary" href="settings-server.html" style="text-decoration:none">Set the public URL in Server</a>${btn("Copy invite link", { off: 1 })}<span class="reason">Available once the public URL is set.</span></div>`)
  : `<div class="fld" style="max-width:760px"><label for="il">Invite link</label><div class="urlbox"><code id="il" title="https://dagweave.platform.example.test/invite/k3x9f2a7c1b84d6e">https://dagweave.platform.example.test/invite/k3x9f2a7c1b84d6e</code>${btn("Copy invite link")}${btn("Make a new link", { sm: 1 })}</div><span class="h">Anyone who opens it joins Platform as an Editor. Expires in 6 days. Built from the public URL set in Server.</span></div>`;
 return sec("Members", "5 people. Owner and Admin manage the team, Editor builds and runs workflows, Viewer reads.", T("Members", [["Member", "34%"], ["Role", "88px"], ["Shared workflows", "130px"], ["Last active", "130px"], ["", "auto"]], peopleRows(role)))
 + (adm ? sec("Invite people", "", link + `<div class="bar2" style="margin-top:var(--sp-5);align-items:flex-end"><div class="fld" style="margin:0;flex:1;min-width:220px;max-width:360px"><label for="ie">Email address</label><input id="ie" placeholder="name@example.test"></div><div class="fld" style="margin:0"><label for="ir">Role</label><select id="ir"><option>Editor</option><option>Viewer</option><option>Admin</option></select></div>${dis("Send invite", "This server cannot send email yet. Share the link instead.", { p: 1 })}</div>`)
  + sec("Pending invites", "", T("Pending invites", [["Email", "40%"], ["Role", "100px"], ["Invited", "140px"], ["", "auto"]], [["sam.okafor@example.test", "Editor", "2 days ago", `<div class="rowbtns">${btn("Copy link", { sm: 1 })}${btn("Revoke", { sm: 1, d: 1 })}</div>`]]))
  : note("", "Your role is " + U[role].role + ". Only Owners and Admins invite people or change roles. You see who is in the team and what is shared with you."));
};
P("people", { body: peopleBody("owner"), desc: "Everyone in Platform, their roles and pending invites." });
P("people", { file: "settings-people--no-public-url", role: "admin", body: peopleBody("admin", true), desc: "Everyone in Platform, their roles and pending invites." });

// ---------- Groups ----------
const gbtns = `<div class="rowbtns">${btn("Members", { sm: 1 })}${btn("Delete", { sm: 1, d: 1 })}</div>`;
const shareLink = `<a href="workflow-editor.html">Open Share</a>`;
P("groups", { desc: "Sets of people you share workflows with.", body: sec("Groups", "Groups are what you pick when you share a workflow. Share a workflow with a group and everyone in it gets that access.", `<div class="bar2">${btn("Create group", { p: 1 })}</div>` + T("Groups", [["Group", "34%"], ["Members", "100px"], ["Workflows shared", "150px"], ["Default access", "130px"], ["", "auto"]], [
 ["data-engineering", "6", "9", "Can edit", gbtns], ["analysts", "14", "5", "Can view", gbtns],
 [ti("platform-reliability-on-call-rotation-emea-and-apac-weekend-coverage-group"), "3", "2", "Can run", gbtns]]))
 + sec("Shared workflows", "Every share in this team, so you do not have to open each workflow to see who can reach it. Change a share from the workflow's Share button.", T("Shared workflows", [["Workflow", "40%"], ["Shared with", "30%"], ["Access", "110px"], ["", "auto"]], [
 [WF, "data-engineering", "Can edit", shareLink], ["orders-to-warehouse", "analysts", "Can view", shareLink], ["invoice-reconciliation", "Marco Silva", "Can run", shareLink], ["weekly-report", "analysts", "Can view", shareLink]])) });

// ---------- Team ----------
const teamList = (rows) => `<ul class="rank" aria-label="Your teams">${rows.map(([n, active, role]) => `<li><span class="nm" title="${esc(n)}">${esc(n)}</span><span class="tag">${role}</span>${active ? '<span class="tag ok" aria-current="true">Active team</span>' : btn("Switch to this team", { sm: 1 })}</li>`).join("")}</ul>`;
P("team", { desc: "The team you are working in, and the other teams you belong to.", body: sec("Team name", "", `<form class="form" onsubmit="return false">${fld("tn", "Name", "Platform", { h: "Shown in the header menu and in invites." })}<div class="foot2" style="margin-top:0">${dis("Rename", "Nothing changed yet.", { p: 1 })}</div></form>`)
 + sec("Your teams", "Switching teams changes which workflows, runs and clusters you see.", teamList([["Platform", true, "Owner"], ["Growth analytics", false, "Editor"], ["Finance operations", false, "Viewer"]]))
 + sec("Create a team", "You become its Owner. Teams do not share workflows, runs or clusters.", `<div class="bar2" style="align-items:flex-end"><div class="fld" style="margin:0;flex:1;min-width:220px;max-width:380px"><label for="nt">New team name</label><input id="nt" placeholder="For example, Data science"></div>${dis("Create team", "Enter a name first.", { p: 1 })}</div>`)
 + sec("Leave this team", "", dis("Leave Platform", "You are the only Owner. Make someone else an Owner in People first.", { d: 1 })) });

// ---------- Sign-in ----------
P("signin", { role: "admin", desc: "How people sign in to Platform. Applies to the whole team.", body: `<form class="form" onsubmit="return false">${sec("Sign-in methods", "", chk("s1", "Email and password", true) + chk("s2", "Google Workspace", true, { note: "Connected to example.test." }) + chk("s3", "GitHub", false, { note: "Needs a GitHub OAuth app. An Admin adds it in Server." }))}
${sec("Who can join", "", fld("sd", "Allowed email domains", "example.test", { h: "People with an address at these domains can join without an invite. Separate several with commas." }) + `<div class="fld"><label for="sr">Role for people who join this way</label><select id="sr"><option>Viewer</option><option>Editor</option></select></div>`)}
${sec("Sessions", "", fld("ss", "Sign people out after (hours of inactivity)", "12"))}
<div class="foot2">${saveOff("admin")}</div></form>` });

// ---------- Clusters ----------
const clusterTable = (rows) => T("Clusters", [["Cluster", "30%"], ["Status", "120px"], ["Last seen", "120px"], ["Version", "100px"], ["Used by", "auto"]], rows);
const dsTable = T("Data sources", [["Name", "26%"], ["Type", "130px"], ["Status", "200px"], ["Used by", "auto"]], [["warehouse-postgres", "PostgreSQL", pill("", "Reachable"), "4 workflows"], ["raw-events-bucket", "S3 bucket", pill("", "Reachable"), "3 workflows"], ["crm-export", "HTTP API", pill("off", "Unreachable since 09:12"), "1 workflow"]]);
const myMachines = T("Your machines", [["Machine", "30%"], ["Status", "150px"], ["Last seen", "120px"], ["", "auto"]], [["dana-laptop", pill("", "Listening"), "Just now", `<div class="rowbtns">${btn("Disconnect", { sm: 1 })}</div>`]]);
const clDesc = "Where runs execute, which cluster wins when several can run a workflow, and the data sources runs read from.";
P("clusters", { desc: clDesc, body:
 sec("Clusters", "A run goes to one cluster. Only Admins connect or remove clusters.", `<div class="bar2"><a class="btn primary" href="settings-connect.html" style="text-decoration:none">Connect a cluster</a></div>` + clusterTable([["prod-eks", pill("", "Connected"), "Just now", "0.1.6", "11 workflows"], ["staging-gke", pill("", "Connected"), "Just now", "0.1.6", "6 workflows"], ["dev-kind", pill("off", "Offline"), "3 days ago", "0.1.5", "No workflows"]]))
 + sec("Priority", "When a workflow is allowed on several clusters, dagweave tries them in this order and uses the first that is connected.", `<ol class="rank" style="max-width:560px"><li><span class="no">1</span><span class="nm">prod-eks</span>${btn("Move up", { sm: 1, off: 1 })}${btn("Move down", { sm: 1 })}</li><li><span class="no">2</span><span class="nm">staging-gke</span>${btn("Move up", { sm: 1 })}${btn("Move down", { sm: 1 })}</li><li><span class="no">3</span><span class="nm">dev-kind</span><span class="tag bad">offline, skipped</span>${btn("Move up", { sm: 1 })}${btn("Move down", { sm: 1, off: 1 })}</li></ol><div class="foot2" style="max-width:560px">${dis("Save order", "Nothing changed yet.", { p: 1 })}</div>`)
 + sec("Data sources", "Databases and services that steps connect to. Credentials stay on the cluster.", dsTable)
 + sec("Your machines", "A machine you run steps on yourself, for developing. Only you can run there.", myMachines + `<p style="margin-top:var(--sp-4)"><a href="settings-connect--local.html">Run on this machine</a></p>`) });
P("clusters", { file: "settings-clusters--empty", chip: "none", desc: clDesc, body:
 `<div class="empty" style="margin:var(--sp-5) auto"><h3 style="margin:0;font-size:var(--fs-xl)">No cluster is connected</h3><p>Runs need a cluster to execute on. Connect one, or run on your own machine while you develop.</p><div class="acts"><a class="btn primary" href="settings-connect.html" style="text-decoration:none">Connect a cluster</a><a class="btn" href="settings-connect--local.html" style="text-decoration:none">Run on this machine</a></div></div>` + sec("Priority", "", `<p class="muted" style="margin:0">Nothing to rank yet. With two or more clusters you choose which one runs first.</p>`) + sec("Data sources", "", `<p class="muted" style="margin:0">None yet. Add data sources once a cluster is connected, so dagweave can check them from there.</p>`) });

// ---------- Live objects ----------
const vb = btn("View", { sm: 1 });
P("live-objects", { role: "editor", desc: "Things your runs created that are still live on a cluster, such as volumes and services. Visible to Editors and above.", body:
 `<div class="filters" style="align-items:flex-end"><div class="fld" style="margin:0"><label for="lk">Kind</label><select id="lk" style="width:160px"><option>All kinds</option></select></div><div class="fld" style="margin:0"><label for="lc">Cluster</label><select id="lc" style="width:160px"><option>All clusters</option></select></div><span class="stat">6 live objects</span></div>` + T("Live objects", [["Kind", "100px"], ["Name", "28%"], ["Cluster", "120px"], ["Created by", "auto"], ["Age", "90px"], ["", "80px"]], [
 ["PVC", "etl-scratch-4821", "prod-eks", "nightly-etl, run 4821", "9 hours", vb], ["PVC", "etl-scratch-4820", "prod-eks", "nightly-etl, run 4820", "1 day", vb], ["Service", "preview-api-pr-212", "staging-gke", "preview-deploy, run 902", "2 days", vb], ["ConfigMap", "orders-schema-2026-12-23", "prod-eks", "orders-to-warehouse, run 3310", "1 day", vb], ["Job", "backfill-orders-q3", "prod-eks", "backfill, run 2288", "14 days", vb], ["PVC", "model-cache", "staging-gke", "train-model, run 77", "31 days", vb]]) + `<p class="muted" style="margin-top:var(--sp-4)">To remove an object, open the run that created it. Deleting needs the Admin role.</p>` });

// ---------- Git ----------
const gitDesc = "The GitHub connection that lets workflows live in a repository.";
P("git", { role: "admin", desc: gitDesc, body:
 sec("Status", "", `<dl class="kv"><dt>Connection</dt><dd>${pill("", "Connected")}</dd><dt>GitHub App</dt><dd>dagweave-platform (App ID 412933)</dd><dt>Installed on</dt><dd>acme-platform organisation</dd><dt>Last webhook</dt><dd>3 minutes ago, delivered</dd></dl>`)
 + sec("Repositories", "Workflows from these repositories can be synced.", T("Repositories", [["Repository", "40%"], ["Branch", "120px"], ["Workflows", "110px"], ["", "auto"]], [["acme-platform/etl-workflows", "main", "9", btn("Remove", { sm: 1, d: 1 })], ["acme-platform/ml-pipelines", "main", "3", btn("Remove", { sm: 1, d: 1 })]]) + `<div class="bar2" style="margin-top:var(--sp-5)">${btn("Add repository")}</div><p class="muted">The App ID, private key and webhook secret are server settings, set by whoever runs this server. See <a href="#">the setup guide</a>.</p>`) });
P("git", { file: "settings-git--not-configured", role: "admin", desc: gitDesc, body:
 note("warn", "<b>Git is not set up on this server.</b><br>Three server settings are missing. A team Admin cannot change them; the person who runs this server does.") + gap + sec("What is missing", "", T("Missing settings", [["Setting", "34%"], ["State", "110px"], ["Set by", "auto"]], [["GitHub App ID", '<span class="tag bad">Missing</span>', "Server operator, in the server's environment"], ["GitHub App private key", '<span class="tag bad">Missing</span>', "Server operator, in the server's environment"], ["Webhook secret", '<span class="tag bad">Missing</span>', "Server operator, in the server's environment"]]))
 + sec("What you can do", "", `<p style="margin:0 0 var(--sp-4)">Send this to whoever runs the server: "Please set the GitHub App ID, private key and webhook secret for dagweave. The steps are in the setup guide."</p><div class="rowbtns">${btn("Copy message")}<a class="btn" href="#" style="text-decoration:none">Read the setup guide</a>${dis("Connect repository", "Needs the server settings above first.", { p: 1 })}</div>`) });

// ---------- Security ----------
P("security", { role: "admin", desc: "Protections for the whole team.", body: `<form class="form" onsubmit="return false">${sec("Access", "", chk("x1", "Require every member to sign in again after 7 days", true) + chk("x2", "Members can create API tokens", true, { note: "Editors and above. Tokens act with the creator's role." }) + chk("x3", "Allow anyone with the link to view a run", false, { note: "Off keeps run pages to signed-in members of this team." }))}
${sec("Network", "", fld("ip", "Allowed IP ranges", "", { ph: "203.0.113.0/24", h: "Leave empty to allow any address. Separate several ranges with commas." }))}
${sec("Audit retention", "", fld("ar", "Keep audit events for (days)", "180"))}
<div class="foot2">${saveOff("admin")}</div></form>` });

// ---------- API tokens ----------
const tokRows = [["ci-deploy", "Run and edit", "2026-11-02", "Today, 03:00", "Never"], ["grafana-readonly", "Read only", "2026-09-14", "Today, 12:10", "2027-03-14"], [ti("terraform-provider-platform-prod-eu-west-1-blue-green-pipeline-service-account"), "Run and edit", "2026-08-30", "11 days ago", "Never"]];
const tokTable = T("API tokens", [["Name", "32%"], ["Access", "110px"], ["Created", "105px"], ["Last used", "120px"], ["Expires", "105px"], ["", "auto"]], tokRows.map((r) => [...r, `<div class="rowbtns">${btn("Re-create", { sm: 1 })}${btn("Revoke", { sm: 1, d: 1 })}</div>`]));
const tokDesc = "Tokens let scripts and CI use the API as you. A token works with your role.";
P("tokens", { desc: tokDesc, body: `<div class="bar2">${btn("Create token", { p: 1 })}</div>` + tokTable });
P("tokens", { file: "settings-tokens--created", desc: tokDesc, body: `<div class="note" style="margin-bottom:var(--sp-5);flex-direction:column;border-color:rgba(26,127,55,.3);background:rgba(26,127,55,.06);color:var(--text)" role="status"><b>Token "release-bot" created. Copy it now.</b><span class="muted">It is shown only once. If you lose it, re-create it and update wherever it is used.</span><div class="urlbox" style="width:100%"><code>dwt_9f2c71e8a4b05d3c6e1f8a7b2c4d9e03</code>${btn("Copy", { p: 1 })}</div><div>${btn("I have copied it")}</div></div>` + tokTable });
P("tokens", { file: "settings-tokens--recreate", desc: tokDesc, body: `<div class="bar2">${btn("Create token", { p: 1 })}</div>` + tokTable, overlay: `<div class="scrim"><div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="rt" aria-describedby="rd"><h2 id="rt">Re-create "ci-deploy"?</h2><p id="rd">The old token stops working. Anything using it, such as a CI job, fails until you give it the new token. The new token is shown once.</p><div class="acts">${btn("Cancel")}${btn("Re-create token", { d: 1 })}</div></div></div>` });

// ---------- Audit ----------
const ev = [["2026-12-24 11:58:41 UTC", "11 minutes ago", "Jonas Weber", "role.change", "Marco Silva, Viewer to Editor"], ["2026-12-24 11:42:07 UTC", "27 minutes ago", "Dana Reyes", "workflow.update", "nightly-etl"], ["2026-12-24 10:15:30 UTC", "1 hour ago", "ci-deploy (token)", "workflow.update", "orders-to-warehouse"], ["2026-12-24 09:03:12 UTC", "3 hours ago", "Dana Reyes", "token.create", "grafana-readonly"], ["2026-12-23 17:20:55 UTC", "19 hours ago", "Jonas Weber", "cluster.remove", "dev-kind-old"], ["2026-12-23 16:02:09 UTC", "20 hours ago", EMAIL120, "invite.accept", "Platform, as Editor"], ["2026-12-23 09:47:18 UTC", "1 day ago", "Dana Reyes", "settings.update", "Server, public URL"]];
P("audit", { role: "admin", desc: "Who changed what, newest first.", body: `<div class="filters"><div class="seg" role="group" aria-label="Show"><button aria-pressed="true">Changes only</button><button aria-pressed="false">With reads</button></div><input aria-label="Filter by actor or object" placeholder="Filter by actor or object" class="search" style="width:240px"><span class="stat">Times are in UTC. Hover a time to see how long ago.</span></div>` + T("Audit log", [["When", "212px", "mut"], ["Actor", "26%"], ["Event", "160px"], ["Object", "auto"]], ev.map((e) => [`<span title="${e[1]}">${e[0]}</span>`, ti(e[2]), `<span class="mono">${e[3]}</span>`, ti(e[4])])) + `<p class="muted" style="margin-top:var(--sp-4)">Showing changes only. Reads, such as opening a run, are hidden. Choose With reads to include them. Events are kept 180 days.</p>` });

// ---------- Organisation ----------
P("organisation", { desc: "The account that groups your teams. Owners only.", body: `<form class="form" onsubmit="return false">${sec("Organisation", "", fld("on", "Name", "Acme Platform Engineering") + fld("ob", "Billing contact", "finance@example.test"))}
<div class="foot2" style="margin-top:0">${dis("Save", "Nothing changed yet.", { p: 1 })}</div></form>` + gap + sec("Teams in this organisation", "", T("Teams", [["Team", "40%"], ["Members", "100px"], ["Clusters", "100px"]], [["Platform", "5", "3"], ["Growth analytics", "9", "1"], ["Finance operations", "4", "1"]])) + sec("Delete organisation", "Removes every team, workflow and run. This cannot be undone.", dis("Delete organisation", "Remove the other teams first.", { d: 1 })) });

// ---------- Server ----------
P("server", { role: "admin", desc: "Settings for this dagweave server. Admins change these here; some also need the person who runs the server.", body: `<form class="form" onsubmit="return false">${sec("Address", "", fld("pu", "Public URL", "https://dagweave.platform.example.test", { h: "The address other people and clusters use to reach this server. Invite links and cluster commands are built from it. It cannot be localhost." }))}
${sec("Email", "", note("warn", "<b>Not set up.</b> Invites and alerts cannot be sent by email until an SMTP server is configured.") + gap + fld("sm", "SMTP server", "", { ph: "smtp.example.test:587" }) + fld("sf", "Send from", "", { ph: "dagweave@example.test" }))}
${sec("Slack", "", fld("sw", "Incoming webhook URL", "", { ph: "https://hooks.slack.test/services/..." }))}
${sec("This server", "", `<dl class="kv"><dt>Version</dt><dd>0.1.6</dd><dt>Sign-in</dt><dd>On, Google Workspace and password</dd><dt>Database</dt><dd>${pill("", "Connected")}</dd><dt>Setup</dt><dd>Complete. First Owner: Dana Reyes</dd></dl>`)}
<div class="foot2">${saveOff("admin")}</div></form>` });

// ---------- states ----------
frame("settings--forbidden", { role: "editor", pane: "none", title: "You need the Admin role", heading: "You need the Admin role", body: `<p style="margin:0 0 var(--sp-5);max-width:62ch">Security settings are for Admins and Owners. You are an Editor in Platform, so this page is not available to you.</p><p style="margin:0 0 var(--sp-5);max-width:62ch">Ask an Admin to change the setting, or to give you the Admin role. Admins in Platform: Dana Reyes and Jonas Weber.</p><div class="rowbtns"><a class="btn primary" href="settings-people.html" style="text-decoration:none">See who the Admins are in People</a><a class="btn" href="settings-notifications.html" style="text-decoration:none">Go to Notifications</a></div>` });
frame("settings--auth-off", { role: "none", pane: "clusters", desc: "Where runs execute.", body: note("info", "<b>This server has no sign-in.</b> With no accounts, the panes about people do not exist here: People, Groups, Sign-in, Notifications, Team, Organisation and Audit log. To get them, turn on sign-in in the server's setup. Everything below is open to anyone who can reach the server.") + gap + sec("Clusters", "", `<div class="bar2"><a class="btn primary" href="settings-connect.html" style="text-decoration:none">Connect a cluster</a></div>` + clusterTable([["prod-eks", pill("", "Connected"), "Just now", "0.1.6", "11 workflows"], ["dev-kind", pill("off", "Offline"), "3 days ago", "0.1.5", "No workflows"]])) });
const LU = { ...USERS.long, email: EMAIL120, team: TEAM60, role: "Admin" };
frame("settings--long-names", { role: "admin", user: LU, pane: "team", wf: WF80, desc: "The team you are working in, and the other teams you belong to.", body: sec("Team name", "", `<form class="form" onsubmit="return false">${fld("tn", "Name", TEAM60)}<div class="foot2" style="margin-top:0">${dis("Rename", "Nothing changed yet.", { p: 1 })}</div></form>`)
 + sec("Your teams", "", teamList([[TEAM60, true, "Admin"], ["Growth analytics", false, "Editor"]]))
 + sec("Admins", "", T("Admins", [["Member", "50%"], ["Role", "100px"], ["Token", "auto"]], [[`<div style="line-height:1.25"><b title="${esc(LU.name)}">${esc(LU.name)}</b><br><span class="muted" title="${esc(EMAIL120)}">${esc(EMAIL120)}</span></div>`, roleTag("Admin"), ti("terraform-provider-platform-prod-eu-west-1-blue-green-pipeline-service-account")]]))
 + sec("Cluster", "", T("Clusters", [["Cluster", "50%"], ["Status", "auto"]], [[ti("platform-prod-eu-west-1-blue-green-cluster-01"), pill("", "Connected")]])) });
const nDesc = "Alerts for this team's runs. Applies to you.";
frame("settings--loading", { role: "owner", pane: "notifications", busy: true, desc: nDesc, body: `<div role="status" class="reason" style="margin-bottom:var(--sp-5)"><span class="spin"></span>Loading Notifications...</div><div class="skelrow" aria-hidden="true"><span class="skel" style="width:60%;height:16px"></span><span class="skel" style="width:90%"></span><span class="skel" style="width:75%"></span><span class="skel" style="width:40%;height:28px;margin-top:12px"></span></div>` });
frame("settings--error", { role: "owner", pane: "notifications", desc: nDesc, body: `<div class="errbox" role="alert" style="flex-wrap:wrap"><div style="flex:1;min-width:220px"><b>Notifications did not load.</b><br>Your settings are unchanged. Try again, or go back to the workflow and return later.</div>${btn("Try again", { p: 1 })}<details style="flex-basis:100%"><summary>Details</summary><span class="mono">GET /api/settings/notifications, 502 Bad Gateway, request 7f3a91c2</span></details></div>` });

// ---------- Connect wizard ----------
const PUB = "https://dagweave.platform.example.test";
const CMD = "kubectl apply -f " + PUB + "/agent/install.yaml?token=dwt_c41f7a92e0b3";
const cdesc = "Connect a cluster so runs have somewhere to go.";
const cstep = (n, h, p, body, done) => `<li><span class="n${done ? " done" : ""}" aria-hidden="true">${done ? "&#10003;" : n}</span><div><h3>${h}</h3><p>${p}</p>${body || ""}</div></li>`;
const wizard = (st) => {
 const done = st === "connected";
 const name = fld("cn", "Name for this cluster", "prod", { h: "Shown in the header and when you pick where to run." });
 const cmd = `<div class="cmdrow"><pre class="cmd" aria-label="Connect command">${esc(CMD)}</pre>${btn(st === "waiting" ? "Copied" : "Copy", { p: st !== "waiting" })}</div><p class="faint" style="margin-top:var(--sp-3)">The token in this command is shown once and works for one cluster. <button class="btn ghost sm" type="button" style="color:var(--accent-text)">Create a new token</button></p>`;
 const stat = {
  idle: `<div class="status" role="status"><span class="spin"></span><span class="sp2">Waiting for prod to connect...</span></div>`,
  waiting: `<div class="status" role="status"><span class="spin"></span><span class="sp2"><b>Waiting for prod to connect...</b><br><span class="muted">Command copied. This page returns you to ${WF} on its own once the cluster is connected. Usually under a minute.</span></span></div>`,
  connected: `<div class="status ok" role="status"><span class="sp2"><b>prod is connected.</b><br><span class="muted">Taking you back to ${WF}. Run is ready.</span></span>${btn("Run " + WF, { p: 1 })}<a class="btn" href="workflow-editor.html" style="text-decoration:none">Return to ${WF}</a></div>`,
  timeout: `<div class="status bad" role="status"><span class="sp2"><b>prod has not connected after 5 minutes.</b><br><span class="muted">Check these three things, most likely first.</span></span>${btn("Keep waiting")}${btn("Create a new token")}</div><ul class="checks" style="margin-top:var(--sp-5)"><li><b>The cluster cannot reach this server</b><p>From the cluster, open ${PUB}/healthz. A cluster behind a firewall or on a private network needs outbound access to that address.</p></li><li><b>The token was already used</b><p>A token connects one cluster once. If you ran the command before, create a new token and copy the new command.</p></li><li><b>The agent is not running</b><p>Run kubectl get pods -n dagweave-system. The agent pod should be Running. If it is not, kubectl logs on that pod says why.</p></li></ul>`,
 }[st];
 return `<ol class="steps3">${cstep(1, "Name it", "Pick a name people will recognise.", name, done)}${cstep(2, "Run this command on the cluster", "Run it from a machine where kubectl points at the cluster you want to connect.", cmd, done)}${cstep(3, "Wait for it to connect", "This page checks for you. You do not need to press anything.", stat, done)}</ol>
<p style="margin:0"><a href="workflow-editor.html">Return to ${WF}</a> <span class="faint">(the token stays valid for 24 hours)</span></p>`;
};
const C = (file, o) => frame(file, { pane: "clusters", title: "Connect a cluster", heading: "Connect a cluster", desc: cdesc, role: "admin", ...o });
C("settings-connect", { body: wizard("idle"), chip: "none" });
C("settings-connect--waiting", { body: wizard("waiting"), chip: "none" });
C("settings-connect--connected", { body: wizard("connected"), chip: "one" });
C("settings-connect--timeout", { body: wizard("timeout"), chip: "none" });
C("settings-connect--recreate-token", { body: wizard("waiting"), chip: "none", overlay: `<div class="scrim"><div class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="ct" aria-describedby="cd"><h2 id="ct">Create a new token?</h2><p id="cd">The old token stops working. Clusters using it disconnect. Then copy the new command and run it.</p><div class="acts">${btn("Cancel")}${btn("Create new token", { d: 1 })}</div></div></div>` });
C("settings-connect--no-public-url", { chip: "none", body: note("warn", `<b>This server's public URL is not set.</b><br>The connect command needs an address the cluster can reach. The server has none, or only localhost, which a cluster cannot open. Admins set it in <a href="settings-server.html">Server</a>.`) + gap + `<div class="cards3" style="grid-template-columns:repeat(2,minmax(0,1fr));margin:0"><div class="card"><h3>Set the public URL</h3><p>You are an Admin, so you can set it here.</p><form onsubmit="return false">${fld("pu", "Public URL", "", { ph: "https://dagweave.example.test", h: "The address your cluster uses to reach this server. Not localhost." })}<div class="rowbtns">${btn("Save and continue", { p: 1 })}<span class="reason">The command appears once this is saved.</span></div></form></div><div class="card"><h3>Developing on this computer?</h3><p>Skip the cluster. Run steps on this machine instead. Only you can run there.</p><div><a class="btn" href="settings-connect--local.html" style="text-decoration:none">Run on this machine</a></div></div></div>` });
C("settings-connect--viewer", { role: "viewer", chip: "none", heading: "Ask an admin to connect a cluster", body: `<p style="max-width:62ch;margin:0 0 var(--sp-5)">Your role is Viewer, and connecting a cluster needs the Admin role. ${WF} cannot run until a cluster is connected.</p><p style="margin:0 0 var(--sp-3)"><b>Admins in Platform</b></p><ul style="margin:0 0 var(--sp-5);padding-left:18px"><li>Dana Reyes, dana@example.test</li><li>Jonas Weber, jonas@example.test</li></ul><div class="rowbtns">${dis("Connect a cluster", "Needs the Admin role. Your role is Viewer.", { p: 1 })}<a class="btn" href="workflow-editor.html" style="text-decoration:none">Return to ${WF}</a></div>` });
C("settings-connect--local", { role: "editor", heading: "Run on this machine", title: "Run on this machine", chip: "none", desc: "For developing. Steps run on your own computer, and only you can run there.", body: `<div class="note warn" style="margin-bottom:var(--sp-6)"><div><b>Sequence to be verified against the CLI before build.</b> The commands below are placeholders for the design review.</div></div><ol class="steps3">${cstep(1, "Create a token", "Shown once. Keep this page open.", `<div class="cmdrow"><pre class="cmd">&lt;token&gt;</pre>${btn("Copy")}</div>`)}${cstep(2, "Connect this machine", "Run in a terminal on this computer. The server URL is &lt;server-url&gt;.", `<div class="cmdrow"><pre class="cmd">dagweave connect &lt;token&gt;</pre>${btn("Copy")}</div>`)}${cstep(3, "Start listening", "Leave it running while you develop. Closing it stops runs on this machine.", `<div class="cmdrow"><pre class="cmd">dagweave listen</pre>${btn("Copy")}</div>`)}</ol><div class="status" role="status"><span class="spin"></span><span class="sp2">Waiting for this machine to connect...</span></div><p style="margin:var(--sp-5) 0 0"><a href="workflow-editor.html">Return to ${WF}</a></p>` });
console.log("done");
