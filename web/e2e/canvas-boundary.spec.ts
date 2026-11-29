import { test, expect, type Page } from "@playwright/test";

// The canvas boundary. ReactFlow and its cards sit inside it, so one node the
// renderer cannot draw does not unwind to Next's root and replace the editor with
// "This page couldn't load". The canvas has no Close, so its fallback hands the
// workflow back as YAML: it is still in App's state and a dead canvas only takes
// away seeing it. The top bar stays outside this boundary, and it still carries
// rename, save and every modal meanwhile.

const POISONED = "run-container";
const DRAWABLE = "git-checkout";
// Minted-looking ids, so a card falls through to its type's label for its title.
const MINTED = "node_m1a2b3_1";

const brokenDraft = {
  workflowId: "",
  name: "canvas boundary",
  trigger: { kind: "manual", position: { x: 0, y: -180 } },
  params: [],
  nodes: [
    {
      id: MINTED,
      typeId: POISONED,
      config: { image: "alpine:3.20" },
      position: { x: 0, y: 0 },
    },
  ],
  edges: [],
};

// An object where a string was promised: React refuses to render it, no guard involved.
async function poisonOneType(page: Page) {
  await page.route("**/api/node-types", async (route) => {
    const types = (await (await route.fetch()).json()) as Record<
      string,
      unknown
    >[];
    for (const t of types) if (t.typeId === POISONED) t.label = {};
    await route.fulfill({ json: types });
  });
}

async function openWithPoisonedType(page: Page) {
  await poisonOneType(page);
  await page.addInitScript((draft: string) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.setItem("dagweave:draft:v1", draft);
  }, JSON.stringify(brokenDraft));
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

test("a node the canvas cannot draw takes the canvas and nothing else", async ({
  page,
}) => {
  await openWithPoisonedType(page);

  // Which surface went, and the first thing a reader in front of a blank canvas asks.
  const fallback = page.locator(".canvas-wrap .canvas-empty-card");
  await expect(fallback.locator(".modal-error")).toContainText(
    "Something went wrong drawing it. Your workflow is safe, and the toolbar still works.",
  );
  await expect(page.locator(".react-flow")).toHaveCount(0);

  // The top bar is outside this boundary by design, and it still holds the workflow.
  await expect(page.locator(".name-input")).toHaveValue("canvas boundary");
  await expect(page.locator("aside.inspector")).toBeVisible();
  await expect(page.locator("aside.inspector .modal-error")).toHaveCount(0);
});

test("the fallback hands back the workflow the canvas could not draw", async ({
  page,
}) => {
  await openWithPoisonedType(page);

  await page
    .locator(".canvas-wrap .canvas-empty-card")
    .getByRole("button", { name: "Get YAML" })
    .click();

  // The drawer compiles App's state, not the canvas, so the undrawable step is copyable.
  const drawer = page.locator("aside.yaml-drawer");
  await expect(drawer).toBeVisible();
  await expect(drawer).toContainText("alpine:3.20");
});

const CLEAN_ID = "wf-clean";

// The draft is what kills the canvas, so the saved workflow this recovers onto is drawable.
async function openWithASavedWorkflow(page: Page) {
  await page.route("**/api/workflows", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({ json: [{ id: CLEAN_ID, name: "drawable" }] });
  });
  await page.route(`**/api/workflows/${CLEAN_ID}`, (route) =>
    route.fulfill({
      json: {
        workflowId: "",
        name: "a drawable workflow",
        params: [],
        nodes: [
          {
            id: MINTED,
            typeId: DRAWABLE,
            config: { url: "https://example.com/r.git" },
            position: { x: 0, y: 0 },
          },
        ],
        edges: [],
      },
    }),
  );
  await openWithPoisonedType(page);
}

// A latched boundary stays latched until it is re-keyed, and the canvas's key is the workflow.
test("a canvas that threw on one workflow draws the next one", async ({
  page,
}) => {
  await openWithASavedWorkflow(page);
  await expect(
    page.locator(".canvas-wrap .canvas-empty-card .modal-error"),
  ).toBeVisible();

  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  await page
    .locator(".ws-item")
    .filter({ hasText: "drawable" })
    .locator(".ws-item-open")
    .click();

  await expect(page.locator(".canvas-wrap .canvas-empty-card")).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(1);
});
