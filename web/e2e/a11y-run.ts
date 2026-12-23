import { expect, type Page } from "@playwright/test";

// A run that is seen running: every phase a card can wear, plus one step the run has
// not reached (the "waiting" card). The run backend is faked the way
// canvas-node-redraw.spec.ts fakes it: the workflow is seeded as a draft, the connector
// is online, Run answers with a run id, and the stream and the poll both report the
// same frame.

export const RUN_STEPS = ["done", "broke", "going", "queued", "errored", "later"] as const;
const PHASES: Record<string, string | undefined> = {
  done: "SUCCEEDED",
  broke: "FAILED",
  going: "RUNNING",
  queued: "PENDING",
  errored: "ERROR",
  later: undefined, // not in the run: the card reads as waiting
};

export async function runningCanvas(page: Page, opts: { terminal?: boolean } = {}) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-a",
          name: "prod-cluster",
          status: "online",
          servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
        },
      ],
    });
  });
  await page.addInitScript((steps: readonly string[]) => {
    const nodes = steps.map((id, i) => ({
      id,
      name: id,
      typeId: "run-container",
      config: { image: "alpine:3", workingDir: "/work" },
      position: { x: (i % 3) * 300, y: Math.floor(i / 3) * 170 },
    }));
    const edges = steps.slice(1).map((id, i) => ({
      id: "e" + i,
      kind: "control",
      from: { nodeId: steps[i], port: "run-after" },
      to: { nodeId: id, port: "run-after" },
    }));
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "",
        name: "a11y run",
        trigger: { kind: "manual", position: { x: 0, y: -170 } },
        params: [],
        nodes,
        edges,
      }),
    );
  }, RUN_STEPS);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".tb-save")).toContainText("Saved", { timeout: 60_000 });

  const runId = "run-a11y";
  const startedAt = new Date(Date.now() - 30_000).toISOString();
  const run = {
    id: runId,
    workflowId: "",
    connectorId: "conn-a",
    phase: opts.terminal ? "FAILED" : "RUNNING",
    progress: "1/6",
    startedAt,
    ...(opts.terminal
      ? { finishedAt: new Date().toISOString(), rootCauseNode: "broke", rootCauseMessage: "exit 137 (OOMKilled)" }
      : {}),
    nodes: RUN_STEPS.filter((id) => PHASES[id]).map((id) => ({
      id,
      name: id,
      phase: PHASES[id],
      message: PHASES[id] === "FAILED" ? "exit 137 (OOMKilled)" : PHASES[id] === "ERROR" ? "image pull error" : undefined,
      startedAt,
    })),
  };
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify(run)}\n\n`,
    }),
  );
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: run }));
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
  await expect(page.locator('.wf-node[data-run-phase="FAILED"]')).toHaveCount(1);
  // Phase tints fade in over a transition; measure colours only once it has landed.
  await page.evaluate(() =>
    Promise.all(document.getAnimations().filter((a) => a instanceof CSSTransition).map((a) => a.finished)),
  );
}

export const card = (page: Page, id: string) =>
  page.locator(`.react-flow__node[data-id="${id}"] .wf-node`);
