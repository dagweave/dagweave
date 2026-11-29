import { test, expect, type Page, type Route } from "@playwright/test";

// The Resources page: the live WorkflowTemplates, ClusterWorkflowTemplates and
// CronWorkflows on a cluster, each openable as YAML, with edit, delete, suspend and
// resume, and a catalogue item installed onto the picked target. The server is mocked,
// so this pins the wiring and what a refusal looks like.
// RESOURCE_SHOTS=<dir> saves each screen in light and dark for a person to look at.

async function shot(page: Page, name: string) {
  const dir = process.env.RESOURCE_SHOTS;
  if (!dir) return;
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect(page.locator("html")).toHaveAttribute("data-theme", scheme);
    await page.screenshot({ path: `${dir}/${name}-${scheme}.png` });
  }
  await page.emulateMedia({ colorScheme: "light" });
}

type Row = { kind: string; name: string; namespace?: string; schedule?: string; suspended?: boolean };
type Call = { method: string; path: string; body: Record<string, unknown> };

const TEMPLATE_YAML = "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: etl\nspec:\n  entrypoint: main\n";

async function mockResources(page: Page, opts: { refuseWrites?: boolean; clusterTemplates?: boolean } = {}) {
  const calls: Call[] = [];
  let rows: Row[] = [
    { kind: "WorkflowTemplate", name: "etl", namespace: "argo" },
    { kind: "CronWorkflow", name: "nightly", namespace: "argo", schedule: "0 2 * * *", suspended: false },
  ];
  if (opts.clusterTemplates) rows.push({ kind: "ClusterWorkflowTemplate", name: "shared-steps" });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route("**/api/connectors", (route) =>
    route.request().method() !== "GET"
      ? route.fallback()
      : route.fulfill({
          json: [
            {
              id: "conn-a",
              name: "k3d-demo",
              status: "online",
              servedInstances: [{ argoInstanceId: "argo-a", namespace: "argo", healthy: true }],
            },
          ],
        }),
  );
  await page.route("**/api/cluster/resources**", async (route: Route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    const method = req.method();
    const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
    if (method !== "POST" || path !== "/api/cluster/resources") calls.push({ method, path, body });
    if (method === "POST" && path === "/api/cluster/resources")
      return route.fulfill({
        json: { items: rows, truncated: false, clusterTemplatesListed: rows.some((r) => r.kind === "ClusterWorkflowTemplate") },
      });
    if (path === "/api/cluster/resources/get")
      return route.fulfill({ json: { kind: body.kind, name: body.name, yaml: TEMPLATE_YAML } });
    if (opts.refuseWrites)
      return route.fulfill({ status: 403, json: { error: "Your role can't change resources on this cluster." } });
    if (method === "DELETE") rows = rows.filter((r) => r.name !== body.name);
    if (path === "/api/cluster/resources/suspend") rows = rows.map((r) => (r.name === body.name ? { ...r, suspended: body.suspend as boolean } : r));
    return route.fulfill({ status: 204, body: "" });
  });
  return calls;
}

async function openResources(page: Page) {
  await page.goto("/resources");
  await expect(page.getByRole("dialog", { name: "Resources" })).toBeVisible();
}

test("lists templates and cron workflows, and opens a template as YAML", async ({ page }) => {
  await mockResources(page, { clusterTemplates: true });
  await openResources(page);
  const dialog = page.getByRole("dialog", { name: "Resources" });
  await expect(dialog.getByText("etl")).toBeVisible();
  await expect(dialog.getByText("shared-steps")).toBeVisible();
  await expect(dialog.getByText("0 2 * * *")).toBeVisible();
  await shot(page, "resources-list");

  await dialog.getByRole("button", { name: "View YAML" }).first().click();
  await expect(dialog.getByLabel("YAML of etl")).toHaveValue(/kind: WorkflowTemplate/);
  await shot(page, "resources-yaml");
});

test("saving an edited template sends the YAML to the cluster", async ({ page }) => {
  const calls = await mockResources(page);
  await openResources(page);
  const dialog = page.getByRole("dialog", { name: "Resources" });
  await dialog.getByRole("button", { name: "View YAML" }).first().click();
  const box = dialog.getByLabel("YAML of etl");
  await box.fill(TEMPLATE_YAML + "  arguments: {}\n");
  await dialog.getByRole("button", { name: "Save to cluster" }).click();
  await expect(dialog.getByText("Saved etl.")).toBeVisible();
  const put = calls.find((c) => c.method === "PUT");
  expect(put?.body).toMatchObject({ kind: "WorkflowTemplate", name: "etl", namespace: "argo" });
  expect(String(put?.body.yaml)).toContain("arguments: {}");
});

test("a cron workflow suspends and resumes, and a template is deleted after a confirm", async ({ page }) => {
  const calls = await mockResources(page);
  await openResources(page);
  const dialog = page.getByRole("dialog", { name: "Resources" });
  await dialog.getByRole("button", { name: "Suspend" }).click();
  await expect(dialog.getByText("Suspended", { exact: true })).toBeVisible();
  expect(calls.find((c) => c.path.endsWith("/suspend"))?.body).toMatchObject({ name: "nightly", suspend: true });
  await shot(page, "resources-suspended");
  await dialog.getByRole("button", { name: "Resume" }).click();
  await expect(dialog.getByText("Active", { exact: true })).toBeVisible();

  await dialog.getByRole("button", { name: "Delete" }).first().click();
  const confirm = page.getByRole("alertdialog", { name: "Delete etl?" });
  await expect(confirm).toBeVisible();
  await shot(page, "resources-delete-confirm");
  await confirm.getByRole("button", { name: "Delete" }).click();
  await expect(dialog.getByText("Deleted etl.")).toBeVisible();
  expect(calls.find((c) => c.method === "DELETE")?.body).toMatchObject({ kind: "WorkflowTemplate", name: "etl" });
});

test("a refused change shows the server's reason and changes nothing", async ({ page }) => {
  await mockResources(page, { refuseWrites: true });
  await openResources(page);
  const dialog = page.getByRole("dialog", { name: "Resources" });
  await dialog.getByRole("button", { name: "Suspend" }).click();
  await expect(dialog.getByText("Your role can't change resources on this cluster.")).toBeVisible();
  await expect(dialog.getByText("Active", { exact: true })).toBeVisible();
  await shot(page, "resources-refused");
});

test("an older connector's missing cluster-wide templates are said, not hidden", async ({ page }) => {
  await mockResources(page);
  await openResources(page);
  await expect(page.getByText("Older connectors don't list cluster-wide templates.")).toBeVisible();
});

test("installs a catalogue item onto the picked cluster and namespace", async ({ page }) => {
  await mockResources(page);
  const installs: { path: string; body: Record<string, unknown> }[] = [];
  await page.route("**/api/catalog**", (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (req.method() === "GET" && path === "/api/catalog")
      return route.fulfill({
        json: [{ typeId: "argocd-sync", label: "Argo CD sync", version: "1.0.0", ports: { inputs: [], outputs: [] }, configSchema: {} }],
      });
    if (req.method() === "POST" && path.endsWith("/install")) {
      installs.push({ path, body: req.postDataJSON() });
      return route.fulfill({ json: { name: "argocd-sync" } });
    }
    return route.fallback();
  });
  await openResources(page);
  const dialog = page.getByRole("dialog", { name: "Resources" });
  const install = dialog.getByRole("button", { name: "Install", exact: true });
  await expect(install).toBeDisabled();
  await dialog.getByRole("combobox", { name: "Install from the catalogue" }).selectOption("argocd-sync");
  await install.click();
  await expect(dialog.getByText("Installed Argo CD sync in argo.")).toBeVisible();
  expect(installs).toEqual([{ path: "/api/catalog/argocd-sync/install", body: { connectorId: "conn-a", argoInstanceId: "argo-a", namespace: "argo" } }]);
  await shot(page, "resources-catalogue-install");
});
