import { test, expect, type Page } from "@playwright/test";

// What one run frame costs the editor canvas. If the overlay rode in a React
// context value, replacing it would wake every card on the canvas: a frame that
// moved one step would redraw all of them.
//
// The instrument is V8's precise coverage, which counts function entries exactly and
// needs nothing planted in the app. Both arms run the same frames over the same
// canvas, so the difference is the change and not the harness.
// Run it with `make scale`. It is not in the e2e gate.

const SIZES = [100, 400];

function draft(n: number) {
  const nodes = [];
  const edges = [];
  for (let i = 0; i < n; i++) {
    nodes.push({
      id: `n${i}`,
      typeId: "run-container",
      config: { image: `alpine:${i}`, workingDir: "/work" },
      position: { x: (i % 10) * 320, y: Math.floor(i / 10) * 180 },
    });
    if (i > 0) {
      edges.push({
        id: `e${i}`,
        kind: "control",
        from: { nodeId: `n${i - 1}`, port: "run-after" },
        to: { nodeId: `n${i}`, port: "run-after" },
      });
    }
  }
  return {
    workflowId: "",
    name: "canvas-render-bench",
    trigger: { kind: "manual", position: { x: 0, y: -180 } },
    params: [],
    nodes,
    edges,
  };
}

// Every function entry V8 recorded since the last call, which also resets it.
async function entries(cdp: Awaited<ReturnType<Page["context"]>["newCDPSession"]>) {
  const cov = await cdp.send("Profiler.takePreciseCoverage");
  let total = 0;
  for (const s of cov.result) {
    for (const f of s.functions) {
      for (const r of f.ranges) total += r.count;
    }
  }
  return total;
}

for (const n of SIZES) {
  test(`a run frame over ${n} authored cards`, async ({ page }) => {
    const runId = "run-bench";
    const startedAt = new Date(Date.now() - 30_000).toISOString();
    const frame = (moved: number) => ({
      id: runId,
      workflowId: "",
      connectorId: "",
      phase: "RUNNING",
      progress: `${moved}/${n} steps`,
      startedAt,
      nodes: [
        { id: "n0", name: "n0", phase: moved ? "SUCCEEDED" : "RUNNING", startedAt },
        { id: "n1", name: "n1", phase: moved ? "RUNNING" : "PENDING", startedAt },
      ],
    });

    await page.route("**/api/connectors", async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      await route.fulfill({
        json: [
          {
            id: "conn-bench",
            name: "prod-cluster",
            status: "online",
            servedInstances: [
              { argoInstanceId: "default", namespace: "argo", healthy: true },
            ],
          },
        ],
      });
    });
    await page.route("**/api/workflows/*/run", (route) =>
      route.fulfill({ json: { runId } }),
    );
    // The stream ends non-terminal, so the two reports land seconds apart on the poll.
    await page.route(`**/api/runs/${runId}/events`, (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: `event: run\ndata: ${JSON.stringify(frame(0))}\n\n`,
      }),
    );
    // The first four polls repeat what the stream sent, so they change nothing.
    let polls = 0;
    await page.route(`**/api/runs/${runId}`, (route) =>
      route.fulfill({ json: frame(polls++ < 4 ? 0 : 2) }),
    );

    await page.addInitScript((d) => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.setItem("dagweave:draft:v1", JSON.stringify(d));
    }, draft(n));

    await page.goto("/");
    await expect(page.locator(".name-input")).toBeVisible();
    await expect(page.locator(".tb-save")).toContainText("Saved", { timeout: 60_000 });
    const drawn = await page.locator(".react-flow__node").count();

    const rail = page.locator(".canvas-run-rail");
    await page.getByRole("button", { name: "Run", exact: true }).click();
    await expect(rail).toContainText(`0/${n} steps`);

    const cdp = await page.context().newCDPSession(page);
    await cdp.send("Profiler.enable");
    await cdp.send("Profiler.startPreciseCoverage", { callCount: true, detailed: false });

    await expect.poll(() => polls, { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
    const p0 = polls;
    await entries(cdp);
    await expect.poll(() => polls, { timeout: 30_000 }).toBeGreaterThanOrEqual(4);
    const repeat = await entries(cdp);
    const repeats = polls - p0;

    await expect(rail).toContainText(`2/${n} steps`, { timeout: 30_000 });
    const moved = await entries(cdp);

    const dom = await page.evaluate(() => document.querySelectorAll("*").length);
    console.log(
      `canvas ${n} authored, ${drawn} cards drawn, ${dom} DOM elements: the frame that moved two steps ran ${moved} function entries, and ${repeats} frames that changed nothing ran ${Math.round(repeat / repeats)} each`,
    );
    expect(moved).toBeGreaterThan(0);
  });
}
