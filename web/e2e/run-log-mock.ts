import type { Page } from "@playwright/test";
import { levelOf } from "../src/logReader";

// Answers both log endpoints of a run page from one text per step, the way the server does:
// /logs is the tail, /log-range is a window with hits, first error and slices over the whole log.
// The server's own rules are tested in api/log_range_test.go.

export type LogRequest = { from?: number; limit?: number; tail?: number; q?: string; open?: string };

export function rangeBody(nodeId: string, text: string, p: LogRequest) {
  const lines = text === "" ? [] : text.split("\n");
  const total = lines.length;
  const levels = lines.map((l) => levelOf(l));
  const err = levels.indexOf("error");
  const lastErr = levels.lastIndexOf("error");
  let limit = Math.min(p.limit ?? 500, 5000);
  let from = p.from ?? 1;
  if (p.tail) {
    limit = Math.min(p.tail, 5000);
    from = total - limit + 1;
  } else if (p.open === "error" && err >= 0) {
    from = err + 1 - 100;
  }
  from = Math.min(Math.max(1, from), total + 1);
  const hits: number[] = [];
  if (p.q) {
    const q = p.q.toLowerCase();
    lines.forEach((l, i) => {
      if (l.toLowerCase().includes(q)) hits.push(i + 1);
    });
  }
  const n = Math.min(200, total);
  const slices = Array.from({ length: n }, () => 0);
  levels.forEach((lv, i) => {
    if (lv === "error") slices[Math.floor((i * n) / total)] |= 1;
    else if (lv === "warn") slices[Math.floor((i * n) / total)] |= 2;
  });
  return {
    kind: "content",
    nodeId,
    content: lines.slice(from - 1, from - 1 + limit).join("\n"),
    total,
    first: from,
    hits,
    hitsTotal: hits.length,
    firstError: err >= 0 ? { line: err + 1, summary: lines[err] } : undefined,
    lastError: lastErr >= 0 ? { line: lastErr + 1, summary: lines[lastErr] } : undefined,
    slices,
  };
}

// logFor gives the whole text of a step. Every range request is recorded in seen.
export async function mockRunLogs(page: Page, runId: string, logFor: (nodeId: string) => string) {
  const seen: LogRequest[] = [];
  await page.route("**/api/runs/" + runId + "/nodes/*/logs**", (route) => {
    const node = route.request().url().split("/nodes/")[1].split("/")[0];
    return route.fulfill({ json: { kind: "content", nodeId: node, content: logFor(node) } });
  });
  await page.route("**/api/runs/" + runId + "/nodes/*/log-range**", (route) => {
    const url = new URL(route.request().url());
    const node = url.pathname.split("/nodes/")[1].split("/")[0];
    const num = (k: string) => (url.searchParams.has(k) ? Number(url.searchParams.get(k)) : undefined);
    const p: LogRequest = {
      from: num("from"),
      limit: num("limit"),
      tail: num("tail"),
      q: url.searchParams.get("q") ?? undefined,
      open: url.searchParams.get("open") ?? undefined,
    };
    seen.push(p);
    return route.fulfill({ json: rangeBody(node, logFor(node), p) });
  });
  return seen;
}
