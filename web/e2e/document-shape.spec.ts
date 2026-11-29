import { test, expect, type Page } from "@playwright/test";

// The document shape at the fetch. A boundary catches what its children throw
// and never what its own parent's render throws, and App reads the loaded document
// itself: a useMemo calls availableOutputs on it, the live-compile effect calls
// toIR, and both trim strings the document only promised. So a node carrying
// name: {} would unwind to Next's root with every boundary intact. The fix is
// where the document arrives, not where it is read (withDiffArrays does the same
// at the fetch).

const TYPE = "git-checkout";
// Minted-looking, so a card falls through to its type's label and not its id.
const MINTED = "node_m1a2b3_1";
const URL = "https://example.com/r.git";

// Next types the apostrophe, so a straight one matches nothing and passes anyway.
function nextsErrorPage(page: Page) {
  return page.getByRole("heading", { name: /This page couldn.t load/ });
}

async function openWith(page: Page, draft: unknown) {
  await openWithRaw(page, JSON.stringify(draft));
}

// Takes the bytes as written, so a draft that is not JSON at all can be delivered.
async function openWithRaw(page: Page, draft: string) {
  await page.addInitScript((d: string) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.setItem("dagweave:draft:v1", d);
  }, draft);
  await page.goto("/");
}

// A bad field delivered the way a draft is: hand-editable localStorage.
test("a node whose name is an object draws instead of blanking the page", async ({
  page,
}) => {
  await openWith(page, {
    workflowId: "",
    name: "document shape",
    params: [],
    nodes: [
      {
        id: MINTED,
        typeId: TYPE,
        config: { url: URL },
        position: { x: 0, y: 0 },
        name: {},
      },
    ],
    edges: [],
  });

  await expect(page.locator(".name-input")).toHaveValue("document shape");
  await expect(nextsErrorPage(page)).toHaveCount(0);
  // The step is still there and still drawn; only the unusable name went.
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await expect(page.locator(".wf-node-name")).toHaveText("Git checkout");
});

// Each of these is the same shape at a different reader: trimmed, mapped, walked.
test("the same wrong shape in every other place a document can put it", async ({
  page,
}) => {
  await openWith(page, {
    workflowId: "",
    name: "every other place",
    // cleanSettings trims this one, one screen away from any node field.
    settings: { namespace: {}, imagePullSecrets: "not-a-list", labels: 7 },
    params: 3,
    nodes: [
      {
        id: MINTED,
        typeId: TYPE,
        config: { url: URL },
        position: { x: 0, y: 0 },
        when: 5,
        withItems: "abc",
        withSequence: { count: [] },
        advanced: { retryPolicy: {}, containerClaims: "one", env: [{ name: {} }] },
      },
      // A node with no position at all: toIR reads .x off it with no guard.
      { id: "node_m1a2b3_2", typeId: TYPE, config: { url: URL } },
    ],
    edges: { id: "e1" },
  });

  await expect(page.locator(".name-input")).toHaveValue("every other place");
  await expect(nextsErrorPage(page)).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(2);
});

// The quieter half: coercion makes the throw unlikely, not gone, and under it the draft went without a word.
test("a draft that will not load says so, and is kept", async ({ page }) => {
  const truncated = '{"name":"half a workflow","nodes":[{"id":"n1"';
  await openWithRaw(page, truncated);

  await expect(page.locator(".draft-error-body strong")).toHaveText(
    "Couldn't reopen your last draft",
  );
  await expect(nextsErrorPage(page)).toHaveCount(0);
  // Held clear of the autosave that overwrites the live key a moment later.
  await expect
    .poll(() =>
      page.evaluate(() => localStorage.getItem("dagweave:draft:unrestorable:v1")),
    )
    .toBe(truncated);

  // The two things a person can do about it without devtools.
  const banner = page.locator(".draft-error-banner");
  await expect(banner).not.toContainText("dagweave:draft");
  const download = page.waitForEvent("download");
  await banner.getByRole("button", { name: "Download draft" }).click();
  expect((await download).suggestedFilename()).toBe("dagweave-draft.json");
  await banner.getByRole("button", { name: "Try opening it again" }).click();
  await expect(banner).toBeVisible();
});

const POISONED_ID = "wf-poisoned";

// No write path validates the IR it persists, so a GET hands back whatever was PUT.
test("a saved workflow the store never checked loads instead of blanking", async ({
  page,
}) => {
  await page.route("**/api/workflows", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({ json: [{ id: POISONED_ID, name: "poisoned" }] });
  });
  await page.route(`**/api/workflows/${POISONED_ID}`, (route) =>
    route.fulfill({
      json: {
        workflowId: "",
        name: "a poisoned workflow",
        params: [],
        nodes: [
          {
            id: MINTED,
            typeId: TYPE,
            config: { url: URL },
            position: { x: 0, y: 0 },
            name: {},
          },
        ],
        edges: [],
      },
    }),
  );
  // The draft this recovers from is drawable; the poison is behind the fetch.
  await openWith(page, {
    workflowId: "",
    name: "drawable",
    params: [],
    nodes: [
      { id: MINTED, typeId: TYPE, config: { url: URL }, position: { x: 0, y: 0 } },
    ],
    edges: [],
  });
  await expect(page.locator(".wf-node")).toHaveCount(1);

  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  await page
    .locator(".ws-item")
    .filter({ hasText: "poisoned" })
    .locator(".ws-item-open")
    .click();

  await expect(page.locator(".name-input")).toHaveValue("a poisoned workflow");
  await expect(nextsErrorPage(page)).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(1);
});
