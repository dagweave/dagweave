import { test, expect, type Page } from "@playwright/test";
import { openSection } from "./support/inspector";

// The one vendored catalog item the Go server serves at /api/catalog today. Its
// label + config fields are asserted end-to-end below.
const SLACK_LABEL = "Post a message to Slack";

// Open the app on a clean slate: onboarding dismissed, no restored draft, confirms
// auto-accepted. Mirrors app.spec.ts's helper (kept local so this spec stands
// alone).
async function openBlank(page: Page) {
  page.on("dialog", (d) => {
    if (d.type() !== "prompt") void d.accept();
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// Target a picker row by its exact label (the name span), matching app.spec.ts.
function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

type CatalogItem = {
  typeId: string;
  label: string;
  version?: string;
  configSchema?: {
    required?: string[];
    properties?: Record<string, { title?: string } | undefined>;
  };
};

// The served listing, matched by the same label the picker row carries, so the
// schema asserted against is the one the app rendered the form from.
async function catalogItem(page: Page, label: string): Promise<CatalogItem> {
  const items = (await (
    await page.request.get("/api/catalog")
  ).json()) as CatalogItem[];
  const item = items.find((i) => i.label === label);
  expect(item, `${label} missing from /api/catalog`).toBeTruthy();
  return item!;
}

// Which params the item makes mandatory, read off its own schema: a catalog
// release is free to rename them, and pinning the names here would outlive it.
function requiredParams(item: CatalogItem): { name: string; title: string }[] {
  const schema = item.configSchema ?? {};
  return (schema.required ?? []).map((name) => ({
    name,
    title: schema.properties?.[name]?.title ?? name,
  }));
}

// Type a value into every required param, in the Inspector form bound to config.params.
async function fillRequired(page: Page, item: CatalogItem) {
  const config = page.locator(".insp-config");
  await expect(config).toBeVisible();
  for (const param of requiredParams(item)) {
    await config.locator(`[id="root_${param.name}"]`).fill(`e2e-${param.name}`);
  }
}

// A catalog item with required params asks for them before it lands, as a core step does.
async function addThroughDialog(page: Page, item: CatalogItem) {
  const dialog = page.locator(".modal.node-config");
  await expect(dialog.getByRole("heading", { name: `Configure ${item.label}` })).toBeVisible();
  for (const param of requiredParams(item)) {
    await dialog.locator(`[id="root_${param.name}"]`).fill(`e2e-${param.name}`);
  }
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(dialog).toHaveCount(0);
}

test("catalog items appear as a Catalog picker group and drop a catalog-ref node with the item's config form", async ({
  page,
}) => {
  await openBlank(page);

  // Open the start picker and find the Catalog group + the Slack item with its
  // version badge.
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  const picker = page.locator(".node-picker");
  await expect(picker).toBeVisible();
  await expect(picker.locator(".node-picker-group")).toContainText(["Catalog"]);
  const slackRow = picker
    .locator(".node-picker-item")
    .filter({ hasText: SLACK_LABEL });
  await expect(slackRow).toBeVisible();
  // Read the version off the API, not a literal: bumping catalog/PINNED_SHA moves it.
  const items = await (await page.request.get("/api/catalog")).json();
  const slack = items.find((i: { typeId: string }) => i.typeId === "slack-post-message");
  expect(slack, "slack-post-message missing from /api/catalog").toBeTruthy();
  await expect(slackRow.locator(".node-picker-badge")).toHaveText(`v${slack.version}`);

  // Pick it: a catalog-ref node lands on the canvas, labelled with the item and
  // subtitled "catalog-ref" (it is not a registry node type).
  await pickItem(page, SLACK_LABEL).click();
  await addThroughDialog(page, await catalogItem(page, SLACK_LABEL));
  const node = page.locator(".wf-node");
  await expect(node).toHaveCount(1);
  await expect(node.locator(".wf-node-name")).toHaveText(SLACK_LABEL);
  await expect(node.locator(".wf-node-type")).toContainText("catalog-ref");

  // Select it to open the Inspector: the item's configSchema renders (channel +
  // message params), and the catalog meta shows the item version.
  await node.click();
  const config = page.locator(".insp-config");
  await expect(config).toBeVisible();
  await expect(config.locator(".insp-catalog-meta")).toContainText(`v${slack.version}`);
  await expect(config).toContainText("Channel");
  await expect(config).toContainText("Message");

  // The params bind to config.params: typing a channel keeps the node a single
  // catalog-ref node (no crash, no duplicate), and the value round-trips into the
  // rendered field.
  const channel = config.locator("#root_channel");
  await expect(channel).toBeVisible();
  await channel.fill("#alerts");
  await expect(channel).toHaveValue("#alerts");
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // The Info tab surfaces the item's description (resolved from the catalog, not
  // the registry).
  await openSection(page, /^About this step$/);
  await expect(page.locator(".node-info")).toContainText("Slack channel");
});

// One node, no edges, saved and runnable: the canvas a user can build, driven and not read off the predicates. Every count here matters: with a second node or one edge this is no longer the shape that compiles to a bundle with no children, so a minimum node count on the autosave, an edge requirement beside it, or a graph predicate in runDisabledReason each takes the bug out of reach and turns one of these red.
test("a canvas whose only node came from the catalog saves itself and runs", async ({
  page,
}) => {
  const wfName = `catalog-only-${Date.now()}`;
  const runId = "run-catalog-only";

  // Without somewhere to run, the CTA opens the connect-a-cluster flow instead of dispatching.
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return route.fulfill({
      json: [
        {
          id: "conn-catalog",
          name: "prod-cluster",
          status: "online",
          servedInstances: [
            { argoInstanceId: "default", namespace: "argo", healthy: true },
          ],
        },
      ],
    });
  });

  await openBlank(page);
  await page.locator(".name-input").fill(wfName);

  // The empty card's start picker is the app's only way onto a blank canvas, and it carries the Catalog group.
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, SLACK_LABEL).click();
  await addThroughDialog(page, await catalogItem(page, SLACK_LABEL));

  // Counted over every node kind, so a trigger placed beside it fails here.
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await expect(page.locator(".wf-node-type")).toContainText("catalog-ref");
  await expect(page.locator(".react-flow__edge")).toHaveCount(0);

  // Required params get typed in, since the pre-run check holds a catalog node to its item's schema.
  await page.locator(".wf-node").click();
  await fillRequired(page, await catalogItem(page, SLACK_LABEL));

  // An id gets minted off that alone: no trigger, no second step, no edge.
  await expect(page.locator(".tb-save")).toContainText("Saved");

  // Read back over the API the editor saved through: the stored row is the input the compiler and the GC each see.
  const list = (await (await page.request.get("/api/workflows")).json()) as {
    id: string;
    name: string;
  }[];
  const mine = list.filter((w) => w.name === wfName);
  expect(mine, "autosave never created the workflow").toHaveLength(1);
  const wfId = mine[0].id;
  const ir = (await (
    await page.request.get(`/api/workflows/${wfId}`)
  ).json()) as {
    nodes: { typeId: string; config?: { itemId?: string } }[];
    edges?: unknown[];
    trigger?: unknown;
  };
  expect(ir.nodes).toHaveLength(1);
  expect(ir.nodes[0].typeId).toBe("catalog-ref");
  expect(ir.nodes[0].config?.itemId).toBe("slack-post-message");
  expect(ir.edges ?? []).toHaveLength(0);
  expect(ir.trigger ?? null, "a trigger is a second node on the canvas").toBeNull();

  // Nothing in the run gate counts nodes or edges, so Run is live on this canvas.
  const runBtn = page.locator(".tb-cta-main");
  await expect(runBtn).toHaveText("Run");
  await expect(runBtn).toBeEnabled();

  // The test checks that the click reaches a dispatch, which needs no cluster to receive it.
  let ranWorkflowId = "";
  await page.route("**/api/workflows/*/run", (route) => {
    ranWorkflowId = new URL(route.request().url()).pathname.split("/")[3] ?? "";
    return route.fulfill({ json: { runId } });
  });
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body:
        `event: run\ndata: ${JSON.stringify({
          id: runId,
          phase: "SUCCEEDED",
          progress: "1/1",
          nodes: [],
        })}\n\n`,
    }),
  );

  await runBtn.click();

  // The run left against the minted id, no validity banner in the way, and the canvas that submitted is still the bare one.
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
  expect(ranWorkflowId).toBe(wfId);
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await expect(page.locator(".react-flow__edge")).toHaveCount(0);
});

// Look a catalog node up in the registry map alone and the whole Catalog group is exempt from this gate.
test("a catalog node with its required params empty is blocked from running until they are filled", async ({
  page,
}) => {
  const wfName = `catalog-required-${Date.now()}`;
  const runId = "run-catalog-required";

  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return route.fulfill({
      json: [
        {
          id: "conn-required",
          name: "prod-cluster",
          status: "online",
          servedInstances: [
            { argoInstanceId: "default", namespace: "argo", healthy: true },
          ],
        },
      ],
    });
  });

  let dispatched = 0;
  await page.route("**/api/workflows/*/run", (route) => {
    dispatched += 1;
    return route.fulfill({ json: { runId } });
  });
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body:
        `event: run\ndata: ${JSON.stringify({
          id: runId,
          phase: "SUCCEEDED",
          progress: "1/1",
          nodes: [],
        })}\n\n`,
    }),
  );

  await openBlank(page);
  await page.locator(".name-input").fill(wfName);
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, SLACK_LABEL).click();

  const item = await catalogItem(page, SLACK_LABEL);
  const required = requiredParams(item);
  expect(required.length, `${SLACK_LABEL} declares no required params`).toBeGreaterThan(0);
  await addThroughDialog(page, item);

  // The dialog fills them on the way in, so an edit is how one ends up empty.
  await page.locator(".wf-node").click();
  await page.locator(".insp-config").locator(`[id="root_${required[0].name}"]`).fill("");
  await page.locator(".react-flow__pane").click();

  // The standing marker, up before Run is ever pressed and without the author asking.
  await expect(page.locator(".canvas-validity")).toBeVisible();

  // Run is live otherwise: an id is minted and no graph predicate stands in the way.
  await expect(page.locator(".tb-save")).toContainText("Saved");
  const runBtn = page.locator(".tb-cta-main");
  await expect(runBtn).toHaveText("Run");
  await expect(runBtn).toBeEnabled();
  await runBtn.click();

  // Named by step and by field, off the item's own schema and not a string in this file.
  await expect(page.locator(".run-error-banner")).toContainText(
    `Add ${required[0].title.toLowerCase()} to the "${item.label}" step`,
  );
  expect(dispatched, "an empty required param reached a dispatch").toBe(0);
  await expect(page.locator(".canvas-run-rail")).toHaveCount(0);

  // Filling them retracts the block on its own, and the same click dispatches.
  await page.locator(".wf-node").click();
  await fillRequired(page, item);
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
  await expect(page.locator(".canvas-validity")).toHaveCount(0);

  await expect(page.locator(".tb-save")).toContainText("Saved");
  await runBtn.click();
  await expect(page.locator(".canvas-run-rail")).toBeVisible();
  expect(dispatched).toBe(1);
});

// A catalogue step shows the outputs of its template as ports, so a later step can be wired from one.
test("a catalog step that declares outputs shows them as output ports", async ({ page }) => {
  await openBlank(page);
  const items = (await (await page.request.get("/api/catalog")).json()) as (CatalogItem & {
    ports: { outputs: { name: string }[] };
  })[];
  const bump = items.find((i) => i.typeId === "semver-bump");
  expect(bump, "semver-bump missing from /api/catalog").toBeTruthy();
  expect(bump!.ports.outputs.map((p) => p.name)).toEqual(["next-version"]);

  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await pickItem(page, bump!.label).click();
  if (requiredParams(bump!).length > 0) await addThroughDialog(page, bump!);
  const node = page.locator(".wf-node");
  await expect(node).toHaveCount(1);
  await expect(node.locator(".wf-port-label")).toHaveText(["next-version"]);
});
