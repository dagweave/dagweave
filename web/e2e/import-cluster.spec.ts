import { test, expect, type Page } from "@playwright/test";

// E2E for the Import modal's "From cluster" tab. The cluster tab renders
// only for a connector reporting a served namespace, so it needs a mocked one.
//
// The clip warning is the only thing that says the listing in front of you is
// not the whole namespace, and the bound behind it is a whole-enumeration budget.

type Target = { argoInstanceId: string; namespace: string };

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function mockTargets(page: Page, served: Target[]) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-a",
          name: "prod-cluster",
          status: "online",
          servedInstances: served.map((s) => ({ ...s, healthy: true })),
        },
      ],
    });
  });
  // Keeps the GitHub tab out of the way instead of leaving a real lookup in flight.
  await page.route("**/api/git/repos", (route) =>
    route.fulfill({ json: { repos: [], unreachable: [] } }),
  );
}

// The server always scores a listing, so the mock does too. The default is
// read-only and not full because that is what most of a real namespace
// comes back as, so a spec that never says otherwise still sees the real shape.
function resources(names: string[], fidelity: object = readOnlyOneOfOne) {
  return names.map((name) => ({
    kind: "WorkflowTemplate",
    name,
    namespace: "argo",
    fidelity,
  }));
}

const readOnlyOneOfOne = {
  grade: "read-only",
  templates: 1,
  readOnlyTemplates: ["main"],
};

// Everything up to the cluster tab being open, so a test can spend itself on what it says.
async function openClusterTab(page: Page) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Import", exact: true })
    .click();
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  await modal.getByRole("button", { name: "From cluster" }).click();
  return modal;
}

test("a truncated listing says the names below are not all of the namespace", async ({
  page,
}) => {
  await mockTargets(page, [{ argoInstanceId: "default", namespace: "argo" }]);
  await page.route("**/api/cluster/list", (route) =>
    route.fulfill({
      json: { items: resources(["build", "deploy"]), truncated: true },
    }),
  );
  await openBlank(page);
  const modal = await openClusterTab(page);

  await modal.getByRole("button", { name: "List resources" }).click();
  await expect(modal.locator(".import-cluster-clipped")).toContainText(
    "you're seeing 2 definitions.",
  );
});

test("select all sends every listed name to the import", async ({ page }) => {
  const names = ["build", "deploy", "nightly"];
  await mockTargets(page, [{ argoInstanceId: "default", namespace: "argo" }]);
  await page.route("**/api/cluster/list", (route) =>
    route.fulfill({ json: { items: resources(names), truncated: false } }),
  );
  const sent: { names?: string[] } = {};
  await page.route("**/api/cluster/import", (route) => {
    sent.names = route.request().postDataJSON().names;
    return route.fulfill({
      json: {
        imported: names.length,
        results: names.map((name) => ({ status: "created", name })),
      },
    });
  });
  await openBlank(page);
  const modal = await openClusterTab(page);

  await modal.getByRole("button", { name: "List resources" }).click();
  const boxes = modal.locator(".import-cluster-list ul input[type=checkbox]");
  await expect(boxes).toHaveCount(names.length);
  // A listing that fits shows no warning, or the warning says nothing when it appears.
  await expect(modal.locator(".import-cluster-clipped")).toHaveCount(0);

  await modal.getByRole("checkbox", { name: "Select all / none" }).check();
  for (const box of await boxes.all()) await expect(box).toBeChecked();

  await modal.getByRole("button", { name: "Import selected" }).click();
  await expect(modal.locator(".import-results-head")).toContainText(
    "Imported 3 of 3",
  );
  expect(sent.names).toEqual(names);
});

test("switching target drops the selection made against the other namespace", async ({
  page,
}) => {
  await mockTargets(page, [
    { argoInstanceId: "default", namespace: "argo" },
    { argoInstanceId: "default", namespace: "team-b" },
  ]);
  await page.route("**/api/cluster/list", (route) =>
    route.fulfill({
      json: { items: resources(["build", "deploy"]), truncated: false },
    }),
  );
  await openBlank(page);
  const modal = await openClusterTab(page);

  await modal.getByRole("button", { name: "List resources" }).click();
  await modal.getByRole("checkbox", { name: "Select all / none" }).check();
  await expect(
    modal.getByRole("button", { name: "Import selected" }),
  ).toBeEnabled();

  // A selection that rode along would import argo's names out of team-b.
  await modal.getByLabel("Cluster and namespace").selectOption({ index: 1 });
  await expect(modal.locator(".import-cluster-list")).toHaveCount(0);
  await expect(
    modal.getByRole("button", { name: "Import selected" }),
  ).toBeDisabled();
});

// The migration question is "what happens to the ones I already have", and the
// answer has to be on screen before anything is ticked. A namespace where one
// definition drops a field and the rest only lose editability is the mixed case
// a real cluster gives you, and the two must not read the same.
test("the picker says what each definition costs before any of it is imported", async ({
  page,
}) => {
  await mockTargets(page, [{ argoInstanceId: "default", namespace: "argo" }]);
  await page.route("**/api/cluster/list", (route) =>
    route.fulfill({
      json: {
        truncated: false,
        items: [
          ...resources(["hello"], { grade: "full", templates: 1 }),
          ...resources(["git-clone"]),
          ...resources(["slack-approval"], {
            grade: "lossy",
            templates: 3,
            lostPaths: ["spec.templates[].inputs.parameters[].default"],
            refusal: "failed to resolve {{inputs.parameters.channel}}",
          }),
        ],
      },
    }),
  );
  await openBlank(page);
  const modal = await openClusterTab(page);
  await modal.getByRole("button", { name: "List resources" }).click();

  const rows = modal.locator(".import-cluster-list ul li");
  await expect(rows.nth(0).locator(".import-fidelity")).toHaveText("editable");
  await expect(rows.nth(1).locator(".import-fidelity")).toHaveText("read-only");
  await expect(rows.nth(2).locator(".import-fidelity")).toHaveText(
    "loses fields",
  );

  // Read-only has to say the workflow still runs, or it reads as a failure.
  await expect(rows.nth(1).locator(".import-fidelity-detail")).toContainText(
    "Runs exactly as it does now",
  );
  // A dropped field has to name itself and the consequence.
  await expect(rows.nth(2).locator(".import-fidelity-detail")).toContainText(
    "spec.templates[].inputs.parameters[].default",
  );
  await expect(rows.nth(2).locator(".import-fidelity-detail")).toContainText(
    "failed to resolve",
  );
  // A clean import shows a badge and nothing to explain.
  await expect(rows.nth(0).locator(".import-fidelity-detail")).toHaveCount(0);

  await expect(modal.locator(".import-fidelity-tally")).toContainText(
    "1 come in fully editable, 1 read-only",
  );
});
