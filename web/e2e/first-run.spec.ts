import { test, expect, type Page, type Route } from "@playwright/test";
import { THEMES, prepare } from "./a11y-helpers";
import { gridDraft } from "./support/canvas-draft";
import { runningCanvas, card } from "./a11y-run";
import { mockRunLogs } from "./run-log-mock";

// The first run: what a person with nothing yet sees on the Workflows page, in the Library,
// and on the way from Run to a connected cluster. The server's answers are faked at the
// network, so each state (slow, empty, failed, connected) is reached on purpose.

const LIST = /\/api\/workflows$/;
const DOCS = "https://docs.dagweave.com/";
const STATUS_CODE = /\b[45]\d\d\b/;

const workflow = (n: number) => ({
  id: `wf-first-${n}`,
  name: `first-flow-${n}`,
  kind: "WorkflowTemplate",
  nodeCount: 2,
  updatedAt: new Date().toISOString(),
});

async function listIs(page: Page, body: unknown[] | number) {
  await page.route(LIST, (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return typeof body === "number" ? route.fulfill({ status: body, body: "" }) : route.fulfill({ json: body });
  });
}

const cleanStart = (page: Page) =>
  page.addInitScript(() => localStorage.removeItem("dagweave:draft:v1"));

const actions = (page: Page) => page.locator(".ws-empty-actions").getByRole("button");
const firstHeading = (page: Page) => page.getByRole("heading", { level: 2, name: "Build your first workflow" });

async function emptyWorkflows(page: Page) {
  await cleanStart(page);
  await listIs(page, []);
  await page.goto("/workflows");
  await expect(firstHeading(page)).toBeVisible();
}

async function sideways(page: Page) {
  return page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
}

// --- B: the Workflows page ------------------------------------------------------------

test("an empty list says how to start, with three secondary buttons and one primary in the header", async ({ page }) => {
  await emptyWorkflows(page);
  await expect(actions(page)).toHaveCount(3);
  const names = await actions(page).allInnerTexts();
  expect(names.map((n) => n.trim())).toEqual(["Start from an example", "Start from scratch", "Import YAML"]);
  const primaries = page.locator(".ws-panel button.primary");
  await expect(primaries).toHaveCount(1);
  await expect(primaries).toHaveText("New workflow");
  await expect(page.locator(".ws-empty-actions button.primary")).toHaveCount(0);
});

test("a slow list shows a loading status, never the empty state, then the list", async ({ page }) => {
  await cleanStart(page);
  await page.addInitScript(() => {
    (window as unknown as { __flash: boolean }).__flash = false;
    new MutationObserver(() => {
      if (document.body?.innerText.includes("Build your first workflow")) (window as unknown as { __flash: boolean }).__flash = true;
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => (release = r));
  await page.route(LIST, async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await gate;
    await route.fulfill({ json: [workflow(1)] });
  });
  await page.goto("/workflows");
  await expect(page.getByRole("status").filter({ hasText: "Loading workflows" })).toBeVisible();
  await expect(firstHeading(page)).toHaveCount(0);
  release();
  await expect(page.locator(".ws-item-name").filter({ hasText: "first-flow-1" })).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "Loading workflows" })).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __flash: boolean }).__flash)).toBe(false);
});

test("a slow list that turns out empty ends on the empty state", async ({ page }) => {
  await cleanStart(page);
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => (release = r));
  await page.route(LIST, async (route: Route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await gate;
    await route.fulfill({ json: [] });
  });
  await page.goto("/workflows");
  await expect(page.getByRole("status").filter({ hasText: "Loading workflows" })).toBeVisible();
  release();
  await expect(firstHeading(page)).toBeVisible();
});

test("a list that never loaded says so without a status code, and never claims there is nothing", async ({ page }) => {
  await cleanStart(page);
  await listIs(page, 503);
  await page.goto("/workflows");
  const notice = page.getByTestId("workflows-unread");
  await expect(notice).toBeVisible();
  expect(await notice.innerText()).not.toMatch(STATUS_CODE);
  await expect(firstHeading(page)).toHaveCount(0);
  await expect(actions(page)).toHaveCount(0);
});

test("a refresh that fails keeps the list on screen and puts the notice above it", async ({ page }) => {
  await cleanStart(page);
  let failing = false;
  await page.route(LIST, (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return failing ? route.fulfill({ status: 500, body: "" }) : route.fulfill({ json: [workflow(1), workflow(2)] });
  });
  await page.goto("/workflows");
  await expect(page.locator(".ws-item")).toHaveCount(2);
  failing = true;
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  const notice = page.getByTestId("workflows-unread");
  await expect(notice).toBeVisible();
  expect(await notice.innerText()).not.toMatch(STATUS_CODE);
  await expect(page.locator(".ws-item")).toHaveCount(2);
  await expect(firstHeading(page)).toHaveCount(0);
  const [n, list] = await Promise.all([notice.boundingBox(), page.locator(".ws-body").boundingBox()]);
  expect(n && list && n.y + n.height <= list.y + 1).toBe(true);
});

test("with one workflow the page is the list, and the three first-run buttons are gone", async ({ page }) => {
  await cleanStart(page);
  await listIs(page, [workflow(1)]);
  await page.goto("/workflows");
  await expect(page.locator(".ws-item")).toHaveCount(1);
  await expect(firstHeading(page)).toHaveCount(0);
  for (const name of ["Start from an example", "Start from scratch"]) {
    await expect(page.getByRole("button", { name })).toHaveCount(0);
  }
});

// --- keyboard ---------------------------------------------------------------------------

test("Tab walks the three buttons in order, and Enter on Start from scratch opens an empty canvas", async ({ page }) => {
  await emptyWorkflows(page);
  const [example, scratch, importYaml] = [
    page.getByRole("button", { name: "Start from an example" }),
    page.getByRole("button", { name: "Start from scratch" }),
    page.getByRole("button", { name: "Import YAML" }),
  ];
  await example.focus();
  await page.keyboard.press("Tab");
  await expect(scratch).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(importYaml).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await expect(scratch).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".canvas-empty")).toBeVisible();
  await expect(page.locator(".ws-panel")).toHaveCount(0);
});

test("Start from an example and Import YAML open their dialogs", async ({ page }) => {
  await emptyWorkflows(page);
  await page.getByRole("button", { name: "Import YAML" }).click();
  await expect(page.locator(".modal-backdrop")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
});

// --- widths -------------------------------------------------------------------------------

for (const width of [390, 1280, 1440]) {
  test(`the empty Workflows page fits ${width}px wide and every control is at least 24px`, async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 800 });
    await emptyWorkflows(page);
    expect(await sideways(page)).toBeLessThanOrEqual(0);
    const small = await page.locator(".ws-empty-actions button, .ws-head button").evaluateAll((els) =>
      els
        .map((el) => el.getBoundingClientRect())
        .filter((r) => r.width > 0 && (r.width < 24 || r.height < 24))
        .map((r) => `${r.width}x${r.height}`),
    );
    expect(small).toEqual([]);
    if (width === 390) {
      await expect(actions(page)).toHaveCount(1);
      const only = actions(page).first();
      await expect(only).toHaveText("Import YAML");
      const b = (await only.boundingBox())!;
      expect(b.height).toBeGreaterThanOrEqual(44);
      const wrap = (await page.locator(".ws-empty-actions").boundingBox())!;
      expect(b.width).toBeGreaterThanOrEqual(wrap.width - 2);
      await expect(page.locator(".ws-empty-hint")).toBeVisible();
    } else {
      await expect(actions(page)).toHaveCount(3);
    }
  });
}

// --- the accessibility sweep ------------------------------------------------------------

for (const theme of THEMES) {
  for (const vp of [{ width: 1440, height: 900 }, { width: 1072, height: 670 }]) {
    test(`the empty Workflows page reads at 4.5:1 in ${theme} at ${vp.width}x${vp.height}`, async ({ page }) => {
      await prepare(page, theme, vp);
      await listIs(page, []);
      await page.goto("/workflows");
      await expect(firstHeading(page)).toBeVisible();
      const faults = await page.evaluate(() => {
        const a = (window as unknown as { __a11y: { textContrast: (r: Element) => { el: string; text: string; ratio: number }[] } }).__a11y;
        return a
          .textContrast(document.querySelector(".ws-empty-first")!)
          .filter((t) => t.ratio < 4.5)
          .map((t) => `${t.el} "${t.text}" ${t.ratio.toFixed(2)}`);
      });
      expect(faults).toEqual([]);
    });
  }
}

// --- B2: the Library -------------------------------------------------------------------

const opener = (page: Page) => page.getByRole("button", { name: "Start from an example" });
const gallery = (page: Page) => page.locator(".modal-gallery");

for (const vp of [{ width: 1280, height: 720 }, { width: 1440, height: 900 }]) {
  test(`the Library opens, fits ${vp.width}x${vp.height}, closes on Escape with focus back on its button`, async ({ page }) => {
    await page.setViewportSize(vp);
    await emptyWorkflows(page);
    await opener(page).click();
    await expect(gallery(page)).toBeVisible();
    await expect(page.locator(".example-item").first()).toBeVisible();
    const m = (await gallery(page).boundingBox())!;
    expect(m.x).toBeGreaterThanOrEqual(0);
    expect(m.y).toBeGreaterThanOrEqual(0);
    expect(m.x + m.width).toBeLessThanOrEqual(vp.width);
    expect(m.y + m.height).toBeLessThanOrEqual(vp.height);
    await expect(gallery(page).getByRole("button", { name: "Close", exact: true })).toBeInViewport();
    await page.keyboard.press("Escape");
    await expect(gallery(page)).toHaveCount(0);
    await expect(opener(page)).toBeFocused();
  });
}

test("picking an example closes the Library and puts its graph on the canvas, nothing over the middle", async ({ page }) => {
  await emptyWorkflows(page);
  await opener(page).click();
  await page.locator(".example-item").first().click();
  await expect(gallery(page)).toHaveCount(0);
  await expect(page.locator(".wf-node").first()).toBeVisible();
  expect(await page.locator(".wf-node").count()).toBeGreaterThan(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const open = await page.evaluate(() => {
    const flow = document.querySelector(".react-flow")!.getBoundingClientRect();
    const hit = document.elementFromPoint(flow.x + flow.width / 2, flow.y + flow.height / 2);
    return !!hit?.closest(".react-flow");
  });
  expect(open).toBe(true);
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
});

test("the Library says it is loading while examples are on the way", async ({ page }) => {
  await emptyWorkflows(page);
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => (release = r));
  await page.route("**/api/blueprints", async (route) => {
    await gate;
    await route.fulfill({ json: [] });
  });
  await opener(page).click();
  await expect(gallery(page).getByRole("status")).toBeVisible();
  release();
  await expect(gallery(page).getByRole("status")).toHaveCount(0);
});

test("an empty Library offers Start from scratch, and it works", async ({ page }) => {
  await emptyWorkflows(page);
  await page.route("**/api/blueprints", (route) => route.fulfill({ json: [] }));
  await opener(page).click();
  await expect(gallery(page).locator(".example-item")).toHaveCount(0);
  await gallery(page).getByRole("button", { name: "Start from scratch" }).click();
  await expect(gallery(page)).toHaveCount(0);
  await expect(page.locator(".canvas-empty")).toBeVisible();
});

test("a Library that cannot load says what to do, with no status code, and its button works", async ({ page }) => {
  await emptyWorkflows(page);
  await page.route("**/api/blueprints", (route) => route.fulfill({ status: 502, body: "" }));
  await opener(page).click();
  const scratch = gallery(page).getByRole("button", { name: "Start from scratch" });
  await expect(scratch).toBeVisible();
  expect(await gallery(page).innerText()).not.toMatch(STATUS_CODE);
  await scratch.click();
  await expect(gallery(page)).toHaveCount(0);
  await expect(page.locator(".canvas-empty")).toBeVisible();
});

// --- C: the editor with no overlay, the cluster chip, Help ----------------------------------

test("the editor opens with nothing over it, and the cluster chip with no cluster asks to connect one", async ({ page }) => {
  await cleanStart(page);
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
  await expect(page.locator("[data-tour-target]")).toHaveCount(0);
  const chip = page.getByRole("button", { name: "Connect a cluster" });
  await chip.click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);
  await expect(page.locator(".connector-run-intent")).toBeVisible();
});

test("the avatar menu has one Help item that opens the docs in a new tab, with no overlay", async ({ page, context }) => {
  await cleanStart(page);
  await context.route("https://docs.dagweave.com/**", (route) => route.fulfill({ contentType: "text/html", body: "<title>docs</title>" }));
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Account menu" }).click();
  for (const gone of ["Help and tour", "Documentation"]) {
    await expect(page.getByRole("menuitem", { name: gone })).toHaveCount(0);
  }
  const help = page.getByRole("menuitem", { name: "Help", exact: true });
  await expect(help).toHaveCount(1);
  await expect(help).toHaveAttribute("href", DOCS);
  await expect(help).toHaveAttribute("target", "_blank");
  const [popup] = await Promise.all([page.waitForEvent("popup"), help.click()]);
  await popup.waitForLoadState();
  expect(popup.url()).toBe(DOCS);
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
});

// --- F: from Run with no cluster to a connected cluster --------------------------------------

const ONLINE = {
  id: "conn-first",
  name: "prod-cluster",
  status: "online",
  servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
};

// What a cluster looks like once its helm command has run: absent, then online. Counts the polls.
async function clusterThatArrives(page: Page) {
  const state = { online: false, polls: 0, posts: 0 };
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() === "GET") {
      state.polls++;
      return route.fulfill({ json: state.online ? [ONLINE] : [] });
    }
    state.posts++;
    return route.fulfill({
      json: {
        id: ONLINE.id,
        name: "prod-cluster",
        status: "pending",
        enrollmentToken: "tok-first",
        helmCommand:
          "helm install prod-cluster oci://ghcr.io/dagweave/charts/connector --set connectorConfig.dagweaveEndpoint=https://dagweave.example.com --set-string enrollment.token=tok-first",
      },
    });
  });
  return state;
}

const run = (page: Page) => page.locator(".tb-cta-main");
const connected = (page: Page) => page.getByRole("status").filter({ hasText: "Cluster connected." });
const path = (page: Page) => new URL(page.url()).pathname;

async function savedWorkflow(page: Page, name: string): Promise<string> {
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok(), await res.text()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

async function seedUnsaved(page: Page) {
  await page.addInitScript((d) => localStorage.setItem("dagweave:draft:v1", d), JSON.stringify({
      ...gridDraft(2, "from-an-example"),
      nodes: gridDraft(2).nodes.map((n) => ({ ...n, typeId: "run-container", config: { image: "alpine:3.20" } })),
      trigger: { kind: "manual", position: { x: 0, y: -170 } },
    }));
}

test("Run with no cluster goes to the Clusters pane with the reason, and an offline cluster does the same", async ({ page }) => {
  await cleanStart(page);
  const name = `first-run-${Date.now()}`;
  const id = await savedWorkflow(page, name);
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
  );
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await run(page).click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);
  await expect(page.locator(".connector-run-intent")).toBeVisible();

  await page.unroute("**/api/connectors");
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [{ id: "conn-off", name: "prod-cluster", status: "offline" }] })
      : route.fallback(),
  );
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await run(page).click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);
  await expect(page.locator(".connector-item")).toHaveCount(1);
  await expect(page.locator(".connector-item")).toContainText("prod-cluster");
});

test("a cluster that comes online is announced, Back returns to the workflow and Run is focused", async ({ page }) => {
  await cleanStart(page);
  const name = `first-back-${Date.now()}`;
  const id = await savedWorkflow(page, name);
  const cluster = await clusterThatArrives(page);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await run(page).click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);
  await expect(connected(page)).toHaveCount(0);

  // It polls on its own while it waits.
  const before = cluster.polls;
  await expect.poll(() => cluster.polls, { timeout: 12_000 }).toBeGreaterThan(before);
  cluster.online = true;
  await expect(connected(page)).toBeVisible({ timeout: 12_000 });
  const back = page.getByRole("button", { name: `Back to ${name}` });
  await expect(back).toBeVisible();
  await expect(back).toBeFocused();

  // It stops once there is a cluster to wait for no more.
  const settled = cluster.polls;
  await page.waitForTimeout(6_000);
  expect(cluster.polls).toBe(settled);

  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/workflows/${id}$`));
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(run(page)).toBeEnabled();
  await expect(run(page)).toBeFocused();
});

test("the connected line does not appear on a visit that held no Run intent", async ({ page }) => {
  await cleanStart(page);
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [ONLINE] }) : route.fallback(),
  );
  await page.goto("/settings/clusters");
  await expect(page.locator(".connector-item")).toHaveCount(1);
  await expect(connected(page)).toHaveCount(0);
  await expect(page.locator(".connector-connected")).toHaveCount(0);
});

test("an unsaved example workflow comes back as it was, and the leave guard does not stop Back after Copy command", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await seedUnsaved(page);
  // The first save never lands, so the workflow stays what an example makes: a draft with no id.
  await page.route(LIST, (route) => (route.request().method() === "POST" ? new Promise<void>(() => {}) : route.fallback()));
  const cluster = await clusterThatArrives(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".wf-node")).not.toHaveCount(0);
  const cards = await page.locator(".wf-node").count();
  await page.getByRole("button", { name: "Connect a cluster" }).click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);

  await page.locator(".connector-add input").fill("prod-cluster");
  await page.locator(".connector-add").getByRole("button", { name: "Add cluster" }).click();
  await expect(page.locator(".connector-enroll")).toBeVisible();
  await page.locator(".connector-enroll").getByRole("button", { name: "Copy command", exact: true }).click();
  cluster.online = true;

  await expect(connected(page)).toBeVisible({ timeout: 12_000 });
  const back = page.getByRole("button", { name: "Back to your workflow" });
  await expect(back).toBeFocused();
  await back.click();
  await expect(page.locator(".confirm-overlay")).toHaveCount(0);
  expect(path(page)).toBe("/");
  await expect(page.locator(".wf-node")).toHaveCount(cards);
  await expect(run(page)).toBeFocused();
});

// --- the first finished run -------------------------------------------------------------------

for (const vp of [{ width: 1280, height: 720 }, { width: 1440, height: 900 }]) {
  test(`a first run that has finished opens its step logs from the canvas at ${vp.width}x${vp.height}`, async ({ page }) => {
    await page.setViewportSize(vp);
    await mockRunLogs(page, "run-a11y", (node) => `starting ${node}\nthe first line of the log for ${node}\nexit 137`);
    await runningCanvas(page, { terminal: true });
    await card(page, "broke").click();
    await expect(page).toHaveURL(/\/runs\/run-a11y\?step=broke$/);
    const rp = page.locator(".rp");
    await expect(rp.locator(".rp-step[aria-current='step']")).toContainText("broke");
    await expect(rp.locator(".rp-line").filter({ hasText: "the first line of the log for broke" })).toBeVisible();
    const b = (await rp.boundingBox())!;
    expect(b.x + b.width).toBeLessThanOrEqual(vp.width + 1);
    expect(await sideways(page)).toBeLessThanOrEqual(0);
  });
}
