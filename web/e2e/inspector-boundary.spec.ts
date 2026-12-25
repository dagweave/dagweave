import { test, expect, type Page } from "@playwright/test";
import { openSection } from "./support/inspector";

// The one boundary panel-boundary.spec.ts cannot reach. That file makes a
// panel throw by route-mocking the reply it renders; the inspector renders from
// the selected node, not a fetch. It also renders the node's type, and
// the type list is a fetch. description is the only field of a type this pane
// alone reads (label goes on the canvas card, and both feed the node picker's
// rows, so every route in through the picker throws there first and
// hides this pane behind the picker's own fallback). So the step arrives the way
// a reload delivers one, out of the autosaved draft, and the picker never opens.

const POISONED = "run-container";

async function openWithPoisonedType(page: Page) {
  // An object where a string was promised: React refuses to render it, no guard involved.
  await page.route("**/api/node-types", async (route) => {
    const types = (await (await route.fetch()).json()) as Record<
      string,
      unknown
    >[];
    for (const t of types) if (t.typeId === POISONED) t.description = {};
    await route.fulfill({ json: types });
  });
  await page.addInitScript((typeId: string) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.setItem(
      "dagweave:draft:v1",
      JSON.stringify({
        workflowId: "",
        name: "inspector boundary",
        trigger: { kind: "manual", position: { x: 0, y: -180 } },
        params: [],
        nodes: [
          {
            id: "n1",
            typeId,
            config: { image: "alpine:3.20" },
            position: { x: 0, y: 0 },
          },
        ],
        edges: [],
      }),
    );
  }, POISONED);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// The description sits on the Info tab, so this lands on a pane that worked a click ago.
async function throwInspector(page: Page) {
  await page.locator(".wf-node").first().click();
  await openSection(page, /^About this step$/);
}

test("the inspector's own fallback names the pane, and the canvas beside it stands", async ({
  page,
}) => {
  await openWithPoisonedType(page);
  await throwInspector(page);

  await expect(page.locator("aside.inspector .modal-error")).toContainText(
    "The inspector couldn't be shown. The rest of the editor still works.",
  );

  // What "unaffected" has to mean: top bar, canvas, and the step whose type did this.
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".canvas-wrap .react-flow")).toBeVisible();
  await expect(page.locator(".wf-node")).toHaveCount(1);
});

test("nothing closes the inspector, so its Close drops the selection and mounts a live pane", async ({
  page,
}) => {
  await openWithPoisonedType(page);
  await throwInspector(page);

  const pane = page.locator("aside.inspector");
  await pane.getByRole("button", { name: "Close" }).click();
  await expect(pane.locator(".modal-error")).toHaveCount(0);
  // Nothing selected, so the live pane is back on the workflow's own settings.
  await expect(
    page.getByRole("button", { name: "Workflow", exact: true }),
  ).toBeVisible();

  // Recovered, not emptied: it takes a selection again, on the Config tab.
  await page.locator(".wf-node").first().click();
  await expect(pane.locator(".modal-error")).toHaveCount(0);
  await expect(pane.locator(".insp-head .tabs button.active")).toHaveText(
    "Step",
  );
});
