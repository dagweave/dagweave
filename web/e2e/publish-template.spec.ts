import { test, expect, type Page } from "@playwright/test";

// The name typed into the publish prompt; its sanitized form is the picker label.
const TEMPLATE_NAME = "e2e my template";
const TEMPLATE_BASE = "e2e-my-template";
const CLUSTER_NAME = "e2e cluster lib";
const CLUSTER_BASE = "e2e-cluster-lib";

// Open the app on a clean slate. The publish name is asked for by the app's own
// prompt panel, which the test fills in where it publishes.
async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

test("publish a canvas as a reusable template, then reference it from My Templates with its WFT in the node YAML tab", async ({
  page,
}) => {
  await openBlank(page);

  // Build a one-step WorkflowTemplate: a config-free Suspend node compiles to a
  // plain WorkflowTemplate, the referenceable artifact.
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // Publish via Workflow menu -> "Publish as template", leaving the first choice
  // so the template stays with the publisher's team.
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .getByRole("menuitem", { name: "Publish as WorkflowTemplate", exact: true })
    .click();
  const publish = page.locator(".confirm-dialog");
  // Each choice says who sees it; the marketplace one names the team alone, not the whole deployment.
  await expect(publish.getByRole("radio", { name: /^Only / })).toBeChecked();
  await expect(publish.locator(".confirm-choices")).toContainText("but only to members of");
  await publish.locator(".confirm-field").fill(TEMPLATE_NAME);
  await publish.getByRole("button", { name: "Publish", exact: true }).click();
  await expect(publish).toHaveCount(0);
  await expect(page.locator(".status")).toContainText("Published");

  // Add a step after the Suspend node to reopen the picker: it carries a
  // "My Templates" group with our published template.
  const suspend = page.locator(".wf-node").first();
  await suspend.click();
  await suspend.locator(".wf-node-add").click();
  const picker = page.locator(".node-picker");
  await expect(picker).toBeVisible();
  await expect(
    picker.locator(".node-picker-group", { hasText: "My WorkflowTemplates" }),
  ).toBeVisible();
  const mine = pickItem(page, TEMPLATE_BASE);
  await expect(mine).toBeVisible();

  // Pick it: a catalog-ref node referencing the user WFT lands on the canvas,
  // labelled with the template base and subtitled with the version it calls.
  await mine.click();
  await expect(page.locator(".wf-node")).toHaveCount(2);
  const refNode = page.locator(".wf-node").last();
  await expect(refNode.locator(".wf-node-name")).toHaveText(TEMPLATE_BASE);
  await expect(refNode.locator(".wf-node-type")).toHaveText(/^WorkflowTemplate v\d+$/);

  // The node's YAML tab shows the referenced user WFT verbatim (not a bare
  // templateRef): a full WorkflowTemplate manifest.
  await refNode.click();
  const panel = page.locator("aside .tabs");
  await expect(panel).toBeVisible();
  await panel.getByRole("button", { name: "YAML" }).click();
  const shown = page.locator(".yaml-preview .cm-content");
  await expect(shown).toBeVisible();
  await expect(shown).toContainText("kind: WorkflowTemplate");
});

// A reference node has no scope control, so publishing or referencing at the wrong scope dead-ends the run.
test("a cluster template publishes as one and is referenced cluster-scoped", async ({
  page,
}) => {
  await openBlank(page);

  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);

  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflow settings", exact: true })
    .click();
  const output = page.locator("#sec-output");
  await expect(output).toBeVisible();
  await output.locator("select").first().selectOption("ClusterWorkflowTemplate");

  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .getByRole("menuitem", { name: "Publish as WorkflowTemplate", exact: true })
    .click();
  const publish = page.locator(".confirm-dialog");
  await publish.locator(".confirm-field").fill(CLUSTER_NAME);
  await publish.getByRole("button", { name: "Publish", exact: true }).click();
  await expect(publish).toHaveCount(0);
  await expect(page.locator(".status")).toContainText("Published");

  // Start over, so what follows references the published template and does not edit it.
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.getByRole("menuitem", { name: "New", exact: true }).click();
  const confirm = page.locator(".confirm-dialog");
  await confirm.getByRole("button", { name: "Start new", exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(0);

  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await pickItem(page, CLUSTER_BASE).click();
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // The registry kept the cluster kind, so the node's YAML tab shows it.
  await page.locator(".wf-node").first().click();
  const panel = page.locator("aside .tabs");
  await expect(panel).toBeVisible();
  await panel.getByRole("button", { name: "YAML" }).click();
  const shown = page.locator(".yaml-preview .cm-content");
  await expect(shown).toBeVisible();
  await expect(shown).toContainText("kind: ClusterWorkflowTemplate");

  // And the compiled reference resolves it at cluster scope, which is what the apply keys on.
  await page.getByRole("button", { name: "More actions" }).click();
  await page.getByRole("menuitem", { name: "Get YAML", exact: true }).click();
  const drawer = page.locator(".yaml-drawer");
  await expect(drawer).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(() => {
        type Host = Element & {
          cmTile?: { root?: { view?: { state: { doc: { toString(): string } } } } };
        };
        const el = document.querySelector(
          ".yaml-drawer .cm-content",
        ) as Host | null;
        return el?.cmTile?.root?.view?.state.doc.toString() ?? "";
      }),
    )
    .toContain("clusterScope: true");
});

test("a template can be published for the team's members in their other teams", async ({ page }) => {
  await page.route("**/api/teams", (route) =>
    route.fulfill({
      json: {
        activeTeamId: "acme",
        teams: [
          { id: "me", name: "Me", role: "owner", personal: true },
          { id: "acme", name: "Acme", role: "owner", personal: false },
        ],
      },
    }),
  );
  let sent: { visibility?: string } | null = null;
  await page.route("**/api/templates/publish", async (route) => {
    sent = route.request().postDataJSON() as { visibility?: string };
    await route.fulfill({ json: { name: "shared-thing-v1", base: "shared-thing", version: 1 } });
  });
  await openBlank(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await pickItem(page, "Suspend").click();
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.getByRole("menuitem", { name: "Publish as WorkflowTemplate", exact: true }).click();
  const publish = page.locator(".confirm-dialog");
  await expect(publish.getByRole("radio", { name: /^Only Acme/ })).toBeChecked();
  await publish.getByRole("radio", { name: /Acme's members, in their other teams too/ }).check();
  await publish.locator(".confirm-field").fill("shared thing");
  await publish.getByRole("button", { name: "Publish", exact: true }).click();
  await expect(page.locator(".status")).toContainText("Members of Acme can use it from their other teams too.");
  expect(sent).toMatchObject({ visibility: "team" });
});
