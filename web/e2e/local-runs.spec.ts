import { expect, test, type Page } from "@playwright/test";

// Runs from Dagweave Local on somebody's own machine. The server decides who sees
// one; these pin what the screen says about it: the Local badge and the machine's
// name, the owner's Share with team action, and the line where the step logs
// would be, since Dagweave keeps no copy of a local run's logs.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();
const started = new Date(Date.now() - 60000).toISOString();
const finished = new Date(Date.now() - 56000).toISOString();

function adopted(over: Record<string, unknown>) {
  return {
    id: "r",
    workflowId: "",
    connectorId: "c",
    phase: "SUCCEEDED",
    message: "",
    adopted: true,
    argoNamespace: "default",
    argoName: "hello-x1",
    startedAt: started,
    finishedAt: finished,
    createdAt: started,
    ...over,
  };
}

async function onboarded(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
}

test("the Runs panel badges a machine's runs apart from the cluster's", async ({ page }) => {
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows: [] } }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => route.fulfill({ json: [] }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs/adopted",
    (route) =>
      route.fulfill({
        json: [
          adopted({ id: "mine1111", local: { machine: "tims-mbp", mine: true } }),
          adopted({
            id: "team2222",
            argoName: "etl-7f",
            local: { machine: "joes-laptop", mine: false, sharedAt: started },
          }),
          adopted({ id: "clus3333", argoNamespace: "data", argoName: "nightly-abc" }),
        ],
      }),
  );
  await onboarded(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".tb-runs").click();

  const local = page.locator(".exec-local-runs");
  await expect(local.locator(".exec-eyebrow")).toHaveText("Dagweave Local");
  await expect(local).toContainText("Only you can see yours until you share them");
  const rows = local.locator(".exec-row-global");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0).locator(".src-local")).toHaveText("Local");
  await expect(rows.nth(0).locator(".local-run-machine")).toHaveText("tims-mbp");
  await expect(rows.nth(1).locator(".local-run-machine")).toHaveText("joes-laptop");

  // The cluster's run keeps its own section and its own words.
  const cluster = page.locator(".exec-health", { hasText: "Not started from Dagweave" });
  const clusterRow = cluster.locator(".exec-row-global", { hasText: "data/nightly-abc" });
  await expect(clusterRow).toContainText("Adopted");
  await expect(clusterRow.locator(".src-local")).toHaveCount(0);
});

test("the owner shares a local run with the team, and can take it back", async ({ page }) => {
  const id = "local-run";
  let sharedAt: string | undefined;
  const calls: string[] = [];
  await page.route(`**/api/runs/${id}`, (route) =>
    route.fulfill({
      json: {
        ...adopted({ id }),
        nodes: [{ id: "hello-x1-1", name: "say-hello", phase: "SUCCEEDED" }],
        local: { machine: "tims-mbp", mine: true, sharedAt },
      },
    }),
  );
  await page.route(`**/api/runs/${id}/share`, (route) => {
    const method = route.request().method();
    calls.push(method);
    sharedAt = method === "POST" ? new Date().toISOString() : undefined;
    return route.fulfill({ json: { machine: "tims-mbp", mine: true, sharedAt } });
  });
  let logFetches = 0;
  await page.route(`**/api/runs/${id}/nodes/**`, (route) => {
    logFetches++;
    return route.fulfill({
      json: { kind: "offline", nodeId: "hello-x1-1", message: "Logs for local runs are read from tims-mbp while it's online." },
    });
  });
  await onboarded(page);
  await page.goto(`/runs/${id}`);

  const dialog = page.locator(".modal.code");
  await expect(dialog.locator(".code-header .src-local")).toHaveText("LOCAL");
  await expect(dialog.locator(".code-header .local-run-machine")).toHaveText("tims-mbp");
  // It is a local run, so the cluster's ADOPTED badge would say the wrong thing.
  await expect(dialog.locator(".code-header")).not.toContainText("ADOPTED");

  await dialog.getByRole("button", { name: "Share with team" }).click();
  await expect(dialog.getByRole("button", { name: "Stop sharing" })).toBeVisible();
  await expect(dialog.locator(".code-header .local-run-shared")).toHaveText("Shared");

  await dialog.getByRole("button", { name: "Stop sharing" }).click();
  await expect(dialog.getByRole("button", { name: "Share with team" })).toBeVisible();
  await expect(dialog.locator(".code-header .local-run-shared")).toHaveCount(0);
  expect(calls).toEqual(["POST", "DELETE"]);

  // The step's logs are on the machine, so an offline machine says where they are.
  await dialog.locator(".rtl-row", { hasText: "say-hello" }).click();
  await expect(dialog.locator(".local-run-logs")).toHaveText(
    "Logs for local runs are read from tims-mbp while it's online.",
  );
  expect(logFetches).toBeGreaterThan(0);
});

test("a teammate's shared run offers no share action", async ({ page }) => {
  const id = "shared-run";
  await page.route(`**/api/runs/${id}`, (route) =>
    route.fulfill({
      json: {
        ...adopted({ id }),
        nodes: [],
        local: { machine: "joes-laptop", mine: false, sharedAt: started },
      },
    }),
  );
  await onboarded(page);
  await page.goto(`/runs/${id}`);

  const dialog = page.locator(".modal.code");
  await expect(dialog.locator(".code-header .local-run-machine")).toHaveText("joes-laptop");
  await expect(dialog.getByRole("button", { name: /share/i })).toHaveCount(0);
});
