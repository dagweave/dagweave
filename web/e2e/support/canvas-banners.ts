import { expect, type Page } from "@playwright/test";

// Shared by the banner and canvas specs: a Git-linked workflow, a mocked run and the stacking check.

export const HASH = "hash-at-c1";

export function linkFor(id: string, extra: Record<string, unknown> = {}) {
  return {
    workflowId: id,
    repo: "acme/flows",
    ref: "main",
    path: "wft/notify.yaml",
    sha: "c1f00dbabe0000000000000000000000000000",
    contentHash: HASH,
    name: "notify",
    kind: "WorkflowTemplate",
    state: "ok",
    syncedAt: new Date().toISOString(),
    ...extra,
  };
}

export async function mockOnlineConnector(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: [
          {
            id: "conn-d",
            name: "prod-cluster",
            status: "online",
            servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
          },
        ],
      });
    } else {
      await route.fallback();
    }
  });
}

// extra is read on every answer, so a test changes the link by changing it.
export async function openLinked(
  page: Page,
  config: Record<string, unknown> = { image: "alpine:3.20" },
  extra: Record<string, unknown> = {},
  existing?: { id: string; name: string },
) {
  let { id, name } = existing ?? { id: "", name: `banners-${Date.now()}` };
  if (!existing) {
    const res = await page.request.post("/api/workflows", {
      data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config }], edges: [] },
    });
    expect(res.ok()).toBe(true);
    id = ((await res.json()) as { id: string }).id;
  }
  await mockOnlineConnector(page);
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: linkFor(id, extra) }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: linkFor(id, extra) }));
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.getByTestId("git-link")).toBeVisible();
  return { id, name };
}

export async function startRun(page: Page, id: string, phase: "RUNNING" | "SUCCEEDED" | "FAILED") {
  const runId = `run-banners-${phase}`;
  const started = new Date(Date.now() - 41_000).toISOString();
  const failed = phase === "FAILED";
  const frame = {
    id: runId,
    workflowId: "",
    connectorId: "",
    phase,
    progress: phase === "RUNNING" ? "0/1" : "1/1",
    startedAt: started,
    ...(phase === "RUNNING" ? {} : { finishedAt: new Date().toISOString() }),
    ...(failed ? { rootCauseNode: "n1", rootCauseMessage: "exit code 1: the image could not be pulled" } : {}),
    nodes: [{ id: "n1", name: "n1", phase: phase === "RUNNING" ? "RUNNING" : phase, startedAt: started }],
  };
  await page.route(`**/api/workflows/${id}/run`, (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify(frame)}\n\n`,
    }),
  );
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: frame }));
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
}

// Every banner over the canvas, as boxes: none overlaps another, and each sits wholly inside the canvas.
export async function expectStacked(page: Page, selectors: string[]) {
  const wrap = await page.locator(".canvas-wrap").boundingBox();
  expect(wrap).not.toBeNull();
  const boxes = [];
  for (const sel of selectors) {
    const loc = page.locator(sel).first();
    await expect(loc).toBeVisible();
    const box = await loc.boundingBox();
    expect(box, sel).not.toBeNull();
    const b = box!;
    expect(b.x, sel + " left").toBeGreaterThanOrEqual(wrap!.x - 0.5);
    expect(b.y, sel + " top").toBeGreaterThanOrEqual(wrap!.y - 0.5);
    expect(b.x + b.width, sel + " right").toBeLessThanOrEqual(wrap!.x + wrap!.width + 0.5);
    expect(b.y + b.height, sel + " bottom").toBeLessThanOrEqual(wrap!.y + wrap!.height + 0.5);
    boxes.push({ sel, b });
  }
  for (let i = 0; i < boxes.length; i++) {
    for (let j = i + 1; j < boxes.length; j++) {
      const a = boxes[i].b;
      const c = boxes[j].b;
      const overlap = a.x < c.x + c.width && c.x < a.x + a.width && a.y < c.y + c.height && c.y < a.y + a.height;
      expect(overlap, `${boxes[i].sel} overlaps ${boxes[j].sel}: ${JSON.stringify(boxes)}`).toBe(false);
    }
  }
}

// The Git chip's popover, opened if it is closed. Focus leaving the chip closes it, so a test that
// typed elsewhere calls this again.
export async function openGitPopover(page: Page) {
  const chip = page.getByTestId("git-link-chip");
  if ((await chip.getAttribute("aria-expanded")) !== "true") await chip.click();
  const pop = page.getByRole("dialog", { name: "Git status" });
  await expect(pop).toBeVisible();
  return pop;
}

export const GIT = '[data-testid="git-link"]';

// The Git chip is in the header, above the canvas, so what stacks over the canvas must also stay clear of it.
export async function expectStackedUnderChip(page: Page, selectors: string[]) {
  await expectStacked(page, selectors);
  const chip = await page.locator(GIT).boundingBox();
  expect(chip).not.toBeNull();
  const wrap = (await page.locator(".canvas-wrap").boundingBox())!;
  expect(chip!.y + chip!.height, "the chip is above the canvas").toBeLessThanOrEqual(wrap.y + 0.5);
  for (const sel of selectors) {
    const b = (await page.locator(sel).first().boundingBox())!;
    const overlap = chip!.x < b.x + b.width && b.x < chip!.x + chip!.width && chip!.y < b.y + b.height && b.y < chip!.y + chip!.height;
    expect(overlap, `the chip overlaps ${sel}`).toBe(false);
  }
}
export const RAIL = ".canvas-run-rail";
