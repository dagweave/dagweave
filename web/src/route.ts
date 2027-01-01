// Pages with a path of their own. Each path serves the same editor (web/app),
// which stays mounted and reads the path back, so a refresh or a shared link
// opens the page and not just the canvas.
export type Route =
  | { page: "editor" }
  // phase and connector narrow the list, so a count elsewhere can link to what it counted.
  // workflow narrows the list to one workflow's runs; group "workflow" shows the by-workflow view.
  | { page: "runs"; phase?: string; connector?: string; workflow?: string; group?: string; range?: string; namespace?: string; name?: string; test?: string; q?: string; day?: string }
  // step opens the run on one of its steps; /runs/<id>?node=<id> is read the same way.
  // tab is one of the run page's sections (?tab=changes); absent is the log.
  | { page: "run"; runId: string; step?: string; tab?: string }
  // workflow opens the team's triggers filtered to that workflow's; trigger opens that one's side panel.
  | { page: "triggers"; workflow?: string; trigger?: string }
  | { page: "analysis" }
  // Opens that workflow in the editor, for a link from a run, an email or a check.
  | { page: "workflow"; workflowId: string }
  | { page: "settings"; pane?: string }
// The list of workflows, the app's home. history opens one workflow's edits on it.
| { page: "workflows"; history?: string };

// The Clusters page is a settings pane in the URL and its own panel on screen.
export const CLUSTERS_PANE = "clusters";
// Live cluster objects: /settings/clusters/live.
export const LIVE_PANE = "clusters/live";

export function parseRoute(pathname: string, search = ""): Route {
  const parts = pathname.split("/").filter(Boolean).map(decodeURIComponent);
  const [head, arg, extra] = parts;
  const q = new URLSearchParams(search);
  if (head === "runs" && extra === undefined) {
    if (arg) return { page: "run", runId: arg, step: q.get("node") ?? q.get("step") ?? undefined, tab: q.get("tab") ?? undefined };
    return {
      page: "runs",
      phase: q.get("phase") ?? undefined,
      connector: q.get("connector") ?? undefined,
      workflow: q.get("workflow") ?? undefined,
      group: q.get("group") ?? undefined,
      range: q.get("range") ?? undefined,
      namespace: q.get("namespace") ?? undefined,
      name: q.get("name") ?? undefined,
      test: q.get("test") ?? undefined,
      q: q.get("q") ?? undefined,
      day: q.get("day") ?? undefined,
    };
  }
  if (head === "analysis" && arg === undefined) return { page: "analysis" };
  if (head === "triggers" && arg === undefined) return { page: "triggers", workflow: q.get("workflow") ?? undefined, trigger: q.get("trigger") ?? undefined };
  // Live objects moved under Settings, Clusters; the old path still opens them.
  if (head === "resources" && arg === undefined) return { page: "settings", pane: LIVE_PANE };
  if (head === "workflows" && arg === undefined) return { page: "workflows", history: q.get("history") ?? undefined };
  if (head === "workflows" && arg && extra === undefined) return { page: "workflow", workflowId: arg };
  if (head === "settings" && extra === undefined) return { page: "settings", pane: arg };
  if (head === "settings" && arg === CLUSTERS_PANE && extra === "live" && parts.length === 3) return { page: "settings", pane: LIVE_PANE };
  return { page: "editor" };
}

export function routePath(r: Route): string {
  switch (r.page) {
    case "runs": {
      const q = new URLSearchParams();
      if (r.phase) q.set("phase", r.phase);
      if (r.connector) q.set("connector", r.connector);
      if (r.workflow) q.set("workflow", r.workflow);
      if (r.group) q.set("group", r.group);
      if (r.range) q.set("range", r.range);
      if (r.namespace) q.set("namespace", r.namespace);
      if (r.name) q.set("name", r.name);
      if (r.test) q.set("test", r.test);
      if (r.q) q.set("q", r.q);
      if (r.day) q.set("day", r.day);
      const qs = q.toString();
      return qs ? `/runs?${qs}` : "/runs";
    }
    case "run":
    {
      const q = new URLSearchParams();
      if (r.step) q.set("step", r.step);
      if (r.tab) q.set("tab", r.tab);
      const qs = q.toString();
      return `/runs/${encodeURIComponent(r.runId)}${qs ? `?${qs}` : ""}`;
    }
    case "triggers": {
      const q = new URLSearchParams();
      if (r.workflow) q.set("workflow", r.workflow);
      if (r.trigger) q.set("trigger", r.trigger);
      const qs = q.toString();
      return qs ? `/triggers?${qs}` : "/triggers";
    }
    case "analysis":
      return "/analysis";
    case "workflows":
      return r.history ? `/workflows?history=${encodeURIComponent(r.history)}` : "/workflows";
    case "workflow":
      return `/workflows/${encodeURIComponent(r.workflowId)}`;
    case "settings":
      return r.pane ? `/settings/${r.pane.split("/").map(encodeURIComponent).join("/")}` : "/settings";
    default:
      return "/";
  }
}
