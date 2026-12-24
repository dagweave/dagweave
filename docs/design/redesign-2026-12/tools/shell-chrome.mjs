// Shared header and page shell for the shell-lane prototypes (L4 to L9). Pure string builders.
export const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;");
export const head = (title, css = "") => `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${esc(title)}, dagweave</title><link rel="stylesheet" href="app.css"><link rel="stylesheet" href="shell.css">${css ? "<style>" + css + "</style>" : ""}</head><body><a class="skip" href="#main">Skip to content</a>`;
export const foot = "</body></html>";

// chips: one definition per cluster state, used by the header, the popover specimens and the states sheet.
export const CHIPS = {
  one: { label: "prod-eks", dot: "", aria: "Cluster prod-eks, connected" },
  many: { label: "prod-eks", dot: "", aria: "Cluster prod-eks, connected. 3 clusters" },
  offline: { label: "prod-eks offline", dot: "off", cls: "attn", aria: "Cluster prod-eks is offline" },
  none: { label: "No cluster", dot: "none", cls: "cta", aria: "No cluster connected" },
  local: { label: "My machine", dot: "", aria: "Cluster My machine, connected" },
  loading: { label: "", dot: "load", aria: "Loading clusters" },
  error: { label: "Clusters unavailable", dot: "warn", cls: "attn", aria: "Clusters could not be loaded" },
  long: { label: "platform-prod-eu-west-1-blue-green-cluster-01", dot: "", aria: "Cluster platform-prod-eu-west-1-blue-green-cluster-01, connected" },
};
export const chipBtn = (key, open) => { const c = CHIPS[key]; return `<button class="chip chipbtn ${c.cls || ""}" type="button" aria-haspopup="dialog" aria-expanded="${open ? "true" : "false"}" aria-label="${esc(c.aria)}"><span class="d ${c.dot}"></span>${c.label ? '<span class="nm" title="' + esc(c.label) + '">' + esc(c.label) + "</span>" : ""}<span class="caret">&#9662;</span></button>`; };

export const chipPop = (key) => {
  const opt = (n, d, chk, extra = "") => `<div class="opt" role="menuitemradio" aria-checked="${chk}"><span class="d ${d}"></span><span class="nm">${n}</span>${extra}</div>`;
  const manage = '<div class="foot"><a href="settings-clusters.html">Manage clusters</a></div>';
  const bodies = {
    one: `<h4>Runs go to prod-eks</h4><p>Connected, last seen just now. This is the team's only cluster.</p>${opt("prod-eks", "", "true")}${manage}`,
    many: `<h4>Run on</h4><p>Your choice, kept for you. Triggers use the cluster set on each trigger.</p>${opt("prod-eks", "", "true")}${opt("staging-gke", "", "false")}${opt("dev-kind", "off", "false", '<span class="tag bad">offline</span>')}${opt("My machine", "", "false", '<span class="tag">yours only</span>')}${manage}`,
    offline: `<h4>prod-eks is offline</h4><p>Last seen 14 minutes ago. You can still edit and save. Run is paused until it reconnects, or pick another cluster.</p>${opt("prod-eks", "off", "true", '<span class="tag bad">offline</span>')}${opt("staging-gke", "", "false")}<div class="foot"><a href="settings-connect.html">Reconnect help</a><span class="spacer"></span><a href="settings-clusters.html">Manage clusters</a></div>`,
    none: `<h4>No cluster connected</h4><p>A workflow needs a cluster to run on. Connecting one takes one command.</p><div class="foot"><a class="btn primary" href="settings-connect.html">Connect a cluster</a></div>`,
    local: `<h4>Running on your machine</h4><p>Only you can run here, and only while the listener is running.</p>${opt("My machine", "", "true", '<span class="tag">yours only</span>')}${opt("prod-eks", "", "false")}${manage}`,
    loading: `<h4>Loading clusters</h4><span class="skel" style="width:70%;margin:8px 0"></span><span class="skel" style="width:50%"></span>`,
    error: `<h4 class="err">Clusters did not load</h4><p>Runs may still work. Try again, or open Clusters in Settings.</p><div class="foot"><button class="btn sm" type="button">Try again</button><span class="spacer"></span><details><summary class="faint">Details</summary><span class="mono faint">GET /api/clusters, 502, request 7f3a91</span></details></div>`,
  };
  return `<div class="pop" role="dialog" aria-label="Cluster">${bodies[key] || bodies.one}</div>`;
};

// user: null for auth off. role: owner|admin|editor|viewer
export const USERS = {
  owner: { name: "Dana Reyes", email: "dana@example.test", init: "DR", role: "Owner", team: "Platform" },
  editor: { name: "Marco Silva", email: "marco@example.test", init: "MS", role: "Editor", team: "Platform" },
  viewer: { name: "Priya Rao", email: "priya@example.test", init: "PR", role: "Viewer", team: "Platform" },
  long: { name: "Alexandria Montgomery-Featherstonehaugh", email: "alexandria.montgomery-featherstonehaugh@a-very-long-company-name.example.test", init: "AM", role: "Admin", team: "Data engineering platform and infrastructure operations" },
};
export const avatarMenu = (u, open, teams = 1) => {
  const label = u ? `Account, ${u.email}` : "Menu";
  const btn = `<button class="avatarbtn" type="button" aria-haspopup="menu" aria-expanded="${open ? "true" : "false"}" aria-label="${esc(label)}">${u ? u.init : "&#9776;"}</button>`;
  if (!open) return `<div class="wrap">${btn}</div>`;
  const who = u ? `<div class="who"><b title="${esc(u.name)}">${esc(u.name)}</b><span title="${esc(u.email)}">${esc(u.email)}</span><span>${u.role} of ${esc(u.team)}</span></div>` : `<div class="who"><b>Local instance</b><span>No sign-in on this server</span></div>`;
  const team = u ? `<div class="lbl">Team</div><a role="menuitem" href="settings-team.html"><span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(u.team)}</span>${teams > 1 ? '<span class="k">Switch &#9656;</span>' : ""}</a><hr>` : "";
  return `<div class="wrap">${btn}<div class="menu" role="menu" aria-label="Account">${who}${team}
<a role="menuitem" href="settings-notifications.html">Settings</a><a role="menuitem" href="help.html">Help and tour</a><a role="menuitem" href="#">Documentation <span class="k">&#8599;</span></a><hr>
<div class="lbl">Theme</div><div class="seg" role="group" aria-label="Theme"><button aria-pressed="false">Light</button><button aria-pressed="false">Dark</button><button aria-pressed="true">System</button></div>${u ? '<hr><button role="menuitem" type="button">Sign out</button>' : ""}</div></div>`;
};

// o: {cur: wf|runs|triggers|settings|none, chip, chipOpen, user, avatarOpen, failed (number|null while loading), teams, navOpen}
export const header = (o = {}) => {
  const f = o.failed;
  const failed = f ? `<span class="nf"><a href="runs-list.html?status=failed" aria-label="${f} failed runs, show them">${f > 99 ? "99+" : f}</a></span>` : "";
  const cur = (k) => (o.cur === k ? 'aria-current="page"' : "");
  const user = o.user === undefined ? USERS.owner : o.user;
  return `<header class="gh"><a class="logo" href="workflows-home.html"><i></i>dagweave</a>
<nav class="nav" aria-label="Main"><a href="workflows-home.html" ${cur("wf")}>Workflows</a><a href="runs-list.html" ${cur("runs")} class="${f ? "has-badge" : ""}">Runs</a>${failed}<a href="triggers.html" ${cur("triggers")}>Triggers</a></nav>
<span class="sp"></span>
<button class="btn sm navtoggle" type="button" aria-expanded="${o.navOpen ? "true" : "false"}" aria-controls="mpanel">Menu</button>
<div class="wrap">${chipBtn(o.chip || "one", o.chipOpen)}${o.chipOpen ? chipPop(o.chip || "one") : ""}</div>
${avatarMenu(user, o.avatarOpen, o.teams || 1)}
${o.navOpen ? '<div class="mpanel" id="mpanel"><a href="workflows-home.html">Workflows</a><a href="runs-list.html">Runs' + (f ? " (" + f + " failed)" : "") + '</a><a href="triggers.html">Triggers</a><div class="row"><span class="chip"><span class="d"></span>prod-eks</span><span class="faint">cluster</span></div><a href="settings-notifications.html">Settings</a></div>' : ""}</header>`;
};
export const page = (title, o, inner, css = "") => head(title, css) + header(o) + `<main class="page" id="main">${inner}</main>` + foot;
