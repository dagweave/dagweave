// E2E for a namespace in the team's order that can't take a run because it lacks a
// WorkflowTemplate: the app names the first one that can, and keeps the saved order.
import { test, expect, type Page } from "@playwright/test";
import { autosavedIR } from "./support/autosaved-draft";

const WHY = "a WorkflowTemplate this workflow needs isn't in this namespace";

function pickItem(page: Page, label: string) {
  return page.locator(".node-picker-name").filter({ hasText: new RegExp(`^${label}$`) });
}

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function addTrigger(page: Page, label: string) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await pickItem(page, label).click();
}

async function addContainer(page: Page) {
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

async function save(page: Page) {
  await page.locator(".name-input").fill(`first-${Date.now()}`);
  await expect(page.locator(".tb-save")).toContainText("Saved");
}

const ORDER = [
  { connectorId: "conn-a", argoInstanceId: "default", namespace: "team-a" },
  { connectorId: "conn-a", argoInstanceId: "default", namespace: "team-b" },
];

// The team's order is team-a then team-b. What can take the run is read on every request.
async function mockCluster(page: Page, state: { available: boolean[] }) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-a",
          name: "prod-cluster",
          status: "online",
          servedInstances: ORDER.map((t) => ({
            argoInstanceId: t.argoInstanceId,
            namespace: t.namespace,
            healthy: true,
            features: [{ name: "artifactUploads", enabled: true }],
          })),
        },
      ],
    });
  });
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({
      json: {
        clusters: ORDER.map((t, i) => ({
          ...t,
          connectorName: "prod-cluster",
          available: state.available[i],
          reason: state.available[i] ? undefined : "missing-template",
          rank: i + 1,
        })),
      },
    }),
  );
}

type Body = {
  connectorId?: string;
  namespace?: string;
  clusters?: unknown[];
  inputHandles?: Record<string, string>;
  test?: boolean;
};

async function mockRun(page: Page) {
  const sent: Body[] = [];
  await page.route("**/api/workflows/*/run", (route) => {
    sent.push(route.request().postDataJSON());
    return route.fulfill({ json: { runId: "run-first" } });
  });
  await page.route("**/api/runs/run-first/events", (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify({ id: "run-first", phase: "SUCCEEDED", progress: "1/1", nodes: [] })}\n\n`,
    }),
  );
  return sent;
}

async function openRunnable(page: Page, state: { available: boolean[] }) {
  await mockCluster(page, state);
  const sent = await mockRun(page);
  await openBlank(page);
  await addTrigger(page, "Manually");
  await addContainer(page);
  await save(page);
  return sent;
}

const where = (page: Page) => page.locator(".tb-where-name");
const chip = (page: Page) => page.locator(".tb-where");

test("first available: Run and the labels name the second namespace, and send the whole saved order", async ({ page }) => {
  const sent = await openRunnable(page, { available: [false, true] });
  await expect(where(page)).toHaveText("prod-cluster · team-b");
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].namespace).toBe("team-b");
  expect(sent[0].clusters).toEqual(ORDER);
});

test("first available: with nowhere to run, the chip does not call the one cluster online", async ({ page }) => {
  await openRunnable(page, { available: [false, false] });
  await expect(where(page)).toHaveText("no cluster yet");
  await expect(chip(page)).toHaveAttribute("aria-label", "Where this runs: no cluster yet");
  await expect(chip(page).locator(".tb-dot")).toHaveAttribute("data-health", "none");
});

test("first available: Run reads the listing again, and the button is busy while it does", async ({ page }) => {
  const state = { available: [true, true] };
  const sent = await openRunnable(page, state);
  await expect(where(page)).toHaveText("prod-cluster · team-a");

  state.available = [false, true];
  let release = () => {};
  const held = new Promise<void>((r) => (release = r));
  await page.route("**/api/workflows/*/clusters", async (route) => {
    await held;
    await route.fallback();
  });
  const run = page.locator(".tb-cta-main");
  await run.click();
  await expect(run).toHaveText("Starting…");
  await expect(run).toHaveAttribute("aria-busy", "true");
  await run.click({ force: true });
  release();
  await expect.poll(() => sent.length).toBe(1);
  await expect(run).toHaveText("Run");
  expect(sent.length).toBe(1);
  expect(sent[0].namespace).toBe("team-b");
});

test("first available: with no namespace available, Run sends the whole order for the server to hold", async ({ page }) => {
  const sent = await openRunnable(page, { available: [false, false] });
  await expect(where(page)).toHaveText("no cluster yet");
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].clusters).toEqual(ORDER);
});

test("first available: a listing that will not load falls back to the saved order", async ({ page }) => {
  const sent = await openRunnable(page, { available: [false, true] });
  await expect(where(page)).toHaveText("prod-cluster · team-b");
  await page.route("**/api/workflows/*/clusters", (route) => route.fulfill({ status: 500, json: { error: "no" } }));
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].namespace).toBe("team-a");
  expect(sent[0].clusters).toEqual(ORDER);
});

test("first available: a test run goes to the second namespace, and the panel says so", async ({ page }) => {
  const sent = await openRunnable(page, { available: [false, true] });
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel.locator(".trp-target")).toContainText("Runs on prod-cluster (namespace team-b)");
  await panel.getByRole("button", { name: "Run test" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].test).toBe(true);
  expect(sent[0].namespace).toBe("team-b");
  expect(sent[0].clusters).toEqual(ORDER);
});

test("first available: a run the server refused offers no Show step, also once a required field is emptied", async ({ page }) => {
  await openRunnable(page, { available: [true, true] });
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ status: 400, json: { error: "input is not wired" } }));
  await page.locator(".tb-cta-main").click();
  const banner = page.locator(".run-error-banner");
  const showStep = banner.getByRole("button", { name: "Show step" });
  await expect(banner).toContainText("input is not wired");
  await expect(showStep).toHaveCount(0);

  await page.locator(".react-flow__node").last().click();
  const refused = page.waitForResponse((r) => r.url().includes("/api/compile") && r.status() === 400);
  await page.locator("#sec-config #root_image").fill("");
  await refused;
  await expect(banner).toContainText("input is not wired");
  await expect(showStep).toHaveCount(0);

  // The workflow really was invalid at that point.
  await banner.getByRole("button", { name: "Dismiss" }).click();
  await expect(page.locator(".canvas-validity")).toBeVisible();
});

// A workflow that takes a file, served back from the app's own autosaved IR.
async function openWithFile(page: Page, state: { available: boolean[] }) {
  await mockCluster(page, state);
  await page.route(
    (url) => url.pathname === "/api/config",
    (route) => route.fulfill({ json: { authEnabled: false, runUploadRoute: true } }),
  );
  const uploads: string[] = [];
  await page.route("**/api/workflows/wf-art/inputs**", (route) => {
    uploads.push(route.request().postData() ?? "");
    return route.fulfill({ json: { handle: "h", filename: "seed.bin", expiresAt: "2099-01-01T00:00:00Z" } });
  });
  const sent = await mockRun(page);
  await openBlank(page);
  await addTrigger(page, "Manually");
  await addContainer(page);
  const ir = {
    ...(await autosavedIR(page)),
    workflowId: "wf-art",
    name: "reads-a-file",
    artifacts: [{ name: "input-data", source: { s3: { key: "seed/x.csv" } } }],
  };
  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) =>
      route.request().method() === "GET"
        ? route.fulfill({ json: [{ id: "wf-art", name: "reads-a-file" }] })
        : route.fulfill({ json: { id: "wf-art" } }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-art",
    (route) => route.fulfill({ json: ir }),
  );
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: "reads-a-file" }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue("reads-a-file");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  const dialog = page.locator(".attach-dialog");
  // Not UTF-8, so it goes to the cluster's store and not on the run request.
  await dialog.locator('input[type="file"]').setInputFiles({
    name: "seed.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from([0xff, 0xfe, 0x00, 0x41]),
  });
  return { dialog, sent, uploads };
}

test("first available: an attached file is uploaded to, and run on, the second namespace", async ({ page }) => {
  const { dialog, sent, uploads } = await openWithFile(page, { available: [false, true] });
  await expect(dialog.locator(".attach-where")).toContainText("Runs on prod-cluster · team-b");
  await dialog.getByRole("button", { name: "Run", exact: true }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(uploads).toHaveLength(1);
  expect(uploads[0]).toContain("team-b");
  expect(uploads[0]).not.toContain("team-a");
  expect(sent[0].namespace).toBe("team-b");
  expect(sent[0].clusters).toBeUndefined();
  expect(sent[0].inputHandles).toEqual({ "input-data": "h" });
});

test("first available: with no namespace available, nothing is uploaded and the dialog says why", async ({ page }) => {
  const { dialog, sent, uploads } = await openWithFile(page, { available: [false, false] });
  await dialog.getByRole("button", { name: "Run", exact: true }).click();
  await expect(dialog).toContainText(`prod-cluster · default · team-a: ${WHY}`);
  await expect(dialog).toContainText(`prod-cluster · default · team-b: ${WHY}`);
  expect(uploads).toHaveLength(0);
  expect(sent).toHaveLength(0);
});

test("first available: a test run with a file and nowhere to go uploads nothing and says why", async ({ page }) => {
  const { dialog, sent, uploads } = await openWithFile(page, { available: [false, false] });
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await page.locator(".tb-test").click();
  const panel = page.locator(".test-run-panel");
  await expect(panel.locator(".trp-target")).toContainText("Runs on the first cluster that can take it");
  await panel.getByRole("button", { name: "Run test" }).click();
  await dialog.locator('input[type="file"]').setInputFiles({
    name: "seed.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from([0xff, 0xfe, 0x00, 0x41]),
  });
  await dialog.getByRole("button", { name: "Run", exact: true }).click();
  await expect(dialog).toContainText(`team-b: ${WHY}`);
  expect(uploads).toHaveLength(0);
  expect(sent).toHaveLength(0);
});

test("first available: the cluster chip marks the cluster the run goes to", async ({ page }) => {
  const two = [
    { connectorId: "conn-a", connectorName: "prod-cluster", namespace: "argo", available: false, reason: "missing-template", rank: 1 },
    { connectorId: "conn-b", connectorName: "dr-cluster", namespace: "argo", available: true, rank: 2 },
  ];
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: two.map((c) => ({ id: c.connectorId, name: c.connectorName, status: "online", servedInstances: [] })),
    }),
  );
  await page.route("**/api/workflows/*/clusters", (route) => route.fulfill({ json: { clusters: two } }));
  await openBlank(page);
  await addTrigger(page, "Manually");
  await addContainer(page);
  await save(page);
  await expect(where(page)).toHaveText("dr-cluster");
  await chip(page).click();
  await expect(page.getByRole("menuitemradio", { name: "dr-cluster" })).toHaveAttribute("aria-checked", "true");
  await expect(page.getByRole("menuitemradio", { name: "prod-cluster" })).toHaveAttribute("aria-checked", "false");
});

// Two clusters: A serves team-a, which can't take the run, and team-b, which can. B serves argo.
const A1 = { connectorId: "conn-a", argoInstanceId: "default", namespace: "team-a" };
const A2 = { connectorId: "conn-a", argoInstanceId: "default", namespace: "team-b" };
const B = { connectorId: "conn-b", argoInstanceId: "default", namespace: "argo" };

async function openTwoClusters(page: Page, ranked: (typeof B)[], served = [A1, A2, B]) {
  const names: Record<string, string> = { "conn-a": "prod-cluster", "conn-b": "dr-cluster" };
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: Object.entries(names).map(([id, name]) => ({
        id,
        name,
        status: "online",
        servedInstances: served
          .filter((t) => t.connectorId === id)
          .map((t) => ({ argoInstanceId: t.argoInstanceId, namespace: t.namespace, healthy: true })),
      })),
    }),
  );
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({
      json: {
        clusters: [...new Set([A1, B, A2, ...ranked])].map((t) => ({
          ...t,
          connectorName: names[t.connectorId],
          available: t !== A1,
          reason: t === A1 ? "missing-template" : undefined,
          rank: ranked.indexOf(t) + 1,
        })),
      },
    }),
  );
  const sent = await mockRun(page);
  await openBlank(page);
  await addTrigger(page, "Manually");
  await addContainer(page);
  await save(page);
  return sent;
}

async function pickProdAndRun(page: Page, sent: Body[]) {
  await expect(where(page)).toHaveText("dr-cluster");
  await chip(page).click();
  await page.getByRole("menuitemradio", { name: "prod-cluster" }).click();
  await expect(where(page)).toHaveText("prod-cluster · team-b");
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].connectorId).toBe("conn-a");
  expect(sent[0].namespace).toBe("team-b");
  expect(sent[0].clusters).toEqual([A1, A2, B]);
}

test("first available: picking a cluster keeps the run on it when its first namespace is unavailable", async ({ page }) => {
  await pickProdAndRun(page, await openTwoClusters(page, [A1, B, A2]));
});

test("first available: picking a cluster outside the order offers every namespace it serves", async ({ page }) => {
  await pickProdAndRun(page, await openTwoClusters(page, [B]));
});

test("first available: picking a cluster whose ranked namespaces can't take the run adds one that can", async ({ page }) => {
  await pickProdAndRun(page, await openTwoClusters(page, [A1, B]));
});

test("first available: picking a cluster with many namespaces keeps the order within ten", async ({ page }) => {
  const more = Array.from({ length: 9 }, (_, i) => ({ ...A2, namespace: `team-${i}` }));
  const sent = await openTwoClusters(page, [B], [A1, A2, ...more, B]);
  await expect(where(page)).toHaveText("dr-cluster");
  await chip(page).click();
  await page.getByRole("menuitemradio", { name: "prod-cluster" }).click();
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].clusters).toEqual([A1, A2, ...more.slice(0, 7), B]);
});

test("first available: a cluster picked over a full order goes first, in a namespace that can take the run", async ({ page }) => {
  const full = Array.from({ length: 10 }, (_, i) => ({ ...B, namespace: `ns-${i}` }));
  const sent = await openTwoClusters(page, full, [A1, A2, ...full]);
  await expect(where(page)).toHaveText("dr-cluster · ns-0");
  await chip(page).click();
  await page.getByRole("menuitemradio", { name: "prod-cluster" }).click();
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].clusters).toEqual([A2, ...full.slice(0, 9)]);
});

test("first available: picking a cluster that lists no namespace puts in argo", async ({ page }) => {
  const sent = await openTwoClusters(page, [B], [B]);
  await expect(where(page)).toHaveText("dr-cluster");
  await chip(page).click();
  await page.getByRole("menuitemradio", { name: "prod-cluster" }).click();
  await page.locator(".tb-cta-main").click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].clusters).toEqual([{ connectorId: "conn-a", namespace: "argo" }, B]);
});

async function openCron(page: Page, state: { available: boolean[] }) {
  await mockCluster(page, state);
  const posts: Body[] = [];
  await page.route("**/api/workflows/*/deploy-schedule", (route) => {
    if (route.request().method() !== "POST") return route.fulfill({ json: { schedules: [] } });
    posts.push(route.request().postDataJSON());
    return route.fulfill({ json: { status: "deployed" } });
  });
  await openBlank(page);
  await addTrigger(page, "On a schedule");
  await page.locator(".trigger-panel .trigger-cron-input").fill("0 * * * *");
  await page.locator(".wf-trigger-node .wf-node-add").click();
  await pickItem(page, "Suspend").click();
  await save(page);
  return posts;
}

test("first available: Deploy schedule deploys to the second namespace", async ({ page }) => {
  const posts = await openCron(page, { available: [false, true] });
  await page.getByRole("button", { name: "Deploy schedule", exact: true }).click();
  await expect(page.locator(".status")).toContainText("Schedule deployed to prod-cluster, namespace team-b.");
  expect(posts.map((p) => p.namespace)).toEqual(["team-b"]);
});

test("first available: Deploy schedule with none available sends nothing and says why", async ({ page }) => {
  const posts = await openCron(page, { available: [false, false] });
  await page.getByRole("button", { name: "Deploy schedule", exact: true }).click();
  const banner = page.locator(".run-error-banner");
  await expect(banner).toContainText("Schedule not deployed");
  await expect(banner).toContainText(`team-a: ${WHY}`);
  await expect(banner).toContainText(`team-b: ${WHY}`);
  expect(posts).toHaveLength(0);
});

test("first available: a deploy that works after one that had nowhere to go clears the reason", async ({ page }) => {
  const state = { available: [false, false] };
  const posts = await openCron(page, state);
  const deploy = page.getByRole("button", { name: "Deploy schedule", exact: true });
  await deploy.click();
  await expect(page.locator(".run-error-banner")).toContainText("Schedule not deployed");
  state.available = [false, true];
  await deploy.click();
  await expect.poll(() => posts.length).toBe(1);
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
});

const SHOTS = process.env.SHOTS_DIR;

test("first available: the picker words why a namespace is skipped", async ({ page }) => {
  await openRunnable(page, { available: [false, true] });
  await chip(page).click();
  await page.getByRole("menuitem", { name: "Run order", exact: true }).click();
  const picker = page.locator(".modal.cluster-rank");
  await expect(picker.locator(".cluster-rank-row").first()).toContainText(`Unavailable: ${WHY}`);
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/picker-missing-template.png` });
});

async function openRunPage(page: Page, run: Record<string, unknown>) {
  await page.route("**/api/runs/run-x", (route) =>
    route.fulfill({ json: { id: "run-x", workflowId: "wf", connectorId: "conn-a", source: "manual", nodes: [], ...run } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-x?tab=overview");
  return page.locator(".rp");
}

const skipped = { name: "prod-cluster", namespace: "team-a", reason: "missing-template" };

test("first available: a waiting run's page words why each namespace can't take it", async ({ page }) => {
  const now = new Date().toISOString();
  const rp = await openRunPage(page, {
    phase: "QUEUED",
    createdAt: now,
    queueWait: { reason: "no-cluster", queuedAt: now, clusters: [skipped] },
  });
  await expect(rp.locator(".run-queue-wait")).toContainText(`prod-cluster (team-a) — ${WHY}`);
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/run-missing-template.png` });
});

test("first available: a run that skipped a namespace says why", async ({ page }) => {
  const rp = await openRunPage(page, {
    phase: "SUCCEEDED",
    startedAt: new Date().toISOString(),
    finishedAt: new Date().toISOString(),
    placement: { choice: 2, name: "prod-cluster", namespace: "team-b", skipped: [skipped] },
  });
  await expect(rp.locator(".run-placement")).toContainText(`prod-cluster (team-a) — ${WHY}`);
});
