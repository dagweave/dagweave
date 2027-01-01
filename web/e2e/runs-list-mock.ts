import type { Page } from "@playwright/test";

// The Runs list with its API mocked, for the specs that read it.

export const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();

export const run = (id: string, over: Record<string, unknown> = {}) => ({
  id: id.padEnd(32, "0"),
  workflowId: "wf-etl",
  workflowName: "nightly-etl",
  connectorId: "c1",
  phase: "SUCCEEDED",
  source: "manual",
  actorEmail: "dana@example.com",
  canRun: true,
  startedAt: ago(720),
  finishedAt: ago(660),
  ...over,
});

export const health = (workflowId: string, over: Record<string, unknown> = {}) => ({
  workflowId,
  workflowName: "nightly-etl",
  total: 3,
  succeeded: 3,
  failed: 0,
  errored: 0,
  running: 0,
  needsApproval: 0,
  queued: 0,
  runtimeP50Sec: 1,
  runtimeP95Sec: 1,
  runtimeSamples: 3,
  failedRuntimeP50Sec: 0,
  failedRuntimeSamples: 0,
  recentTerminal: 0,
  recentFailed: 0,
  priorTerminal: 0,
  priorFailed: 0,
  ...over,
});

// Every list request is kept, so a test can read what the page asked for.
export async function mock(page: Page, opts: { runs?: unknown[]; workflows?: unknown[] } = {}) {
  const asked: URL[] = [];
  await page.route(
    (u) => u.pathname.startsWith("/api/"),
    (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/runs" || url.pathname === "/api/runs/adopted") asked.push(url);
      if (url.pathname === "/api/runs") return route.fulfill({ json: opts.runs ?? [run("aaaa1111")] });
      if (url.pathname === "/api/runs/adopted") return route.fulfill({ json: [] });
      if (url.pathname === "/api/metrics/workflows")
        return route.fulfill({
          json: { since: ago(30 * 86400), days: 30, bucketSeconds: 86400, workflows: opts.workflows ?? [health("wf-etl")] },
        });
      return route.fallback();
    },
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  return asked;
}
