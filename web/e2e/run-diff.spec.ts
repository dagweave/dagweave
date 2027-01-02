import { test, expect, type Page } from "@playwright/test";

// E2E for "what changed since the last successful run". Three answers stay apart on
// screen: here is what moved, nothing we can compare moved, and we could not
// tell. dagweave keeps the manifest each run was submitted with, so the third
// answer is usually absent entirely, and its absence is part of the contract.

// The one caveat that survives, for a run dispatched before manifests were kept.
const LEGACY_CAVEAT =
  "container images and the pod spec, because the earlier run is too old to compare";

async function openRun(page: Page, runId: string, diff: unknown) {
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [],
      },
    }),
  );
  await page.route(`**/api/runs/${runId}/diff`, (route) => route.fulfill({ json: diff }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${runId}?tab=changes`);
  await expect(page.locator(".rp").getByRole("heading", { name: /^Run / })).toBeAttached();
}

test("a change lists what moved, with the old value beside the new one", async ({ page }) => {
  await openRun(page, "diff-changed", {
    previousRunId: "older-run",
    previousAt: new Date(Date.now() - 86400000).toISOString(),
    compared: [
      "parameters",
      "where it ran",
      "resource requests and limits",
      "container images",
      "the pod spec",
    ],
    changes: [
      { kind: "requests", name: "load-dimensions memory", from: "8Gi", to: "4Gi" },
      { kind: "param", name: "region", from: "", to: "eu-west-1" },
    ],
    unknown: [],
  });

  const rows = page.locator(".run-diff-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.first()).toContainText("load-dimensions memory");
  await expect(rows.first().locator(".run-diff-to")).toHaveText("4Gi");
  await expect(rows.first().locator(".run-diff-from")).toHaveText("was 8Gi");
  // A parameter that did not exist before reads as added, not as an empty value.
  await expect(rows.nth(1).locator(".run-diff-from")).toHaveText("added");
});

// The question the stored manifest answers, rendered.
test("a new image tag reads as a step changing image", async ({ page }) => {
  await openRun(page, "diff-image", {
    previousRunId: "older-run",
    previousAt: new Date(Date.now() - 86400000).toISOString(),
    compared: ["parameters", "where it ran", "container images", "the pod spec"],
    changes: [
      { kind: "image", name: "transform", from: "acme/etl:1.4.0", to: "acme/etl:1.5.0" },
    ],
    unknown: [],
  });

  const row = page.locator(".run-diff-row").first();
  await expect(row.locator(".run-diff-kind")).toHaveText("image");
  await expect(row.locator(".run-diff-name")).toHaveText("transform");
  await expect(row.locator(".run-diff-to")).toHaveText("acme/etl:1.5.0");
  await expect(row.locator(".run-diff-from")).toHaveText("was acme/etl:1.4.0");
  await expect(page.locator(".run-diff-unknown")).toHaveCount(0);
});

// Absent, not reworded: two runs that kept their manifest leave nothing uncompared.
test("nothing changed says what it compared, and claims nothing it could not", async ({
  page,
}) => {
  await openRun(page, "diff-clean", {
    previousRunId: "older-run",
    previousAt: new Date(Date.now() - 86400000).toISOString(),
    compared: [
      "parameters",
      "where it ran",
      "resource requests and limits",
      "container images",
    ],
    changes: [],
    unknown: [],
  });

  await expect(page.locator(".run-diff-row")).toHaveCount(0);
  const body = page.locator(".rp");
  await expect(body).toContainText(
    /No change in parameters, where it ran, resource requests and limits and container images/,
  );
  await expect(page.locator(".run-diff-unknown")).toHaveCount(0);
});

test("a run with nothing behind it says there is nothing to compare with", async ({
  page,
}) => {
  // Registered before the goto, so the absence below is read after the answer lands.
  const answered = page.waitForResponse((r) => r.url().includes("/diff"));
  await openRun(page, "diff-unknown", {
    compared: [],
    changes: [],
    unknown: [],
  });
  await answered;

  const body = page.locator(".rp");
  await expect(body).toContainText("No earlier successful run to compare with.");
  await expect(body).not.toContainText("No change in");
});

// The shape a bad stub sent while the scale bench was being built: no arrays at all.
test("a diff body with none of its arrays renders instead of throwing", async ({ page }) => {
  await openRun(page, "diff-no-arrays", { previousRunId: "older-run" });

  const body = page.locator(".rp");
  await expect(body).toContainText("Changes since the last successful run");
  // The run view itself, not the boundary standing in for it.
  await expect(body).not.toContainText("couldn't be shown");
  await expect(page.locator(".name-input")).toBeVisible();
});

test("a run predating stored manifests names only that as uncompared", async ({ page }) => {
  await openRun(page, "diff-partial", {
    previousRunId: "older-run",
    previousAt: new Date(Date.now() - 86400000).toISOString(),
    compared: ["parameters", "where it ran"],
    changes: [],
    unknown: [LEGACY_CAVEAT],
  });

  const body = page.locator(".rp");
  await expect(body).toContainText(/No change in parameters and where it ran/);
  const caveat = page.locator(".run-diff-unknown");
  await expect(caveat).toContainText("Not compared");
  await expect(caveat).toContainText("the earlier run is too old to compare");
});

// "The last successful run was" links to the run it compared against.
test("the last successful run is named and opens", async ({ page }) => {
  await page.route("**/api/runs/older-run", (route) =>
    route.fulfill({ json: { id: "older-run", workflowId: "wf", connectorId: "c1", phase: "FAILED", nodes: [] } }),
  );
  await page.route("**/api/runs/older-run/diff", (route) => route.fulfill({ json: { compared: [], changes: [], unknown: [] } }));
  await openRun(page, "diff-linked", {
    previousRunId: "older-run",
    previousAt: new Date(Date.now() - 86400000).toISOString(),
    compared: ["parameters"],
    changes: [],
    unknown: [],
  });

  const previous = page.locator(".run-diff-previous");
  await expect(previous).toContainText("The last successful run was #older-ru");
  await previous.getByRole("button", { name: "#older-ru" }).click();
  await expect(page).toHaveURL(/\/runs\/older-run$/);
  await expect(page.locator(".rp-crumb")).toContainText("older-ru");
});

test("the changed steps are named", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const long = "load-dimensions-".repeat(6);
  await openRun(page, "diff-steps", {
    previousRunId: "older-run",
    compared: ["the workflow definition"],
    changes: [
      {
        kind: "definition",
        name: "workflow definition",
        from: "aaa",
        to: "bbb",
        before: "a: 1\n",
        after: "a: 2\n",
        steps: [
          { name: "cleanup", change: "removed" },
          { name: long, change: "changed" },
          { name: "notify", change: "added" },
          { name: "transform", change: "changed" },
        ],
      },
    ],
    unknown: [],
  });

  const steps = page.locator(".run-diff-steps");
  await expect(steps).toHaveText([`Changed: ${long}, transform`, "Added: notify", "Removed: cleanup"]);
  expect(await steps.first().evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
});
