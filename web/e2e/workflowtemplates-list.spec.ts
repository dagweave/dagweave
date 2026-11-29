import { test, expect, type Page } from "@playwright/test";

// The WorkflowTemplates list: who uses each one, every version, and moving the
// users to the newest published version.

async function publish(page: Page, base: string, source: string): Promise<{ name: string; entrypoint: string }> {
  const res = await page.request.post("/api/templates/publish", {
    data: {
      name: base,
      ir: { name: base, nodes: [{ id: "s1", typeId: "run-script", config: { language: "bash", source } }], edges: [] },
    },
  });
  expect(res.ok()).toBe(true);
  const { name } = (await res.json()) as { name: string };
  const body = (await (await page.request.get(`/api/templates/${name}`)).json()) as { entrypoint: string };
  return { name, entrypoint: body.entrypoint };
}

async function saveCaller(page: Page, name: string, wft: { name: string; entrypoint: string }): Promise<string> {
  const res = await page.request.post("/api/workflows", {
    data: {
      name,
      nodes: [{ id: "call", typeId: "catalog-ref", config: { wftName: wft.name, template: wft.entrypoint, params: {} } }],
      edges: [],
    },
  });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

async function openList(page: Page) {
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "WorkflowTemplates", exact: true }).click();
  await expect(page.locator(".modal.workspace")).toBeVisible();
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

test("Update moves the workflows that use a WorkflowTemplate to its newest version", async ({ page }) => {
  const base = `greeter-${Date.now()}`;
  const v1 = await publish(page, base, "echo hi");
  const id = await saveCaller(page, `calls-${base}`, v1);
  const v2 = await publish(page, base, "echo bye");

  await openList(page);
  const row = page.locator(".workspace-row").filter({ hasText: base });
  await expect(row).toContainText("used by 1 workflow");
  await row.getByRole("button", { name: "Update 1 workflow to v2" }).click();
  // Nobody is left behind, so there is nothing more to offer. The button reads
  // Upgrading until the last save lands, so wait that out too.
  await expect(row.getByRole("button", { name: /Update|Upgrading/ })).toHaveCount(0);

  const saved = (await (await page.request.get(`/api/workflows/${id}`)).json()) as {
    nodes: { config: { wftName: string } }[];
  };
  expect(saved.nodes[0].config.wftName).toBe(v2.name);
  await expect(row).toContainText("used by 1 workflow");
});

test("a workflow that comes from Git is skipped with a note, and the rest still move", async ({ page }) => {
  const base = `linked-${Date.now()}`;
  const v1 = await publish(page, base, "echo hi");
  const fromGit = await saveCaller(page, `git-${base}`, v1);
  const local = await saveCaller(page, `local-${base}`, v1);
  await publish(page, base, "echo bye");

  await page.route(`**/api/workflows/${fromGit}/upgrade`, (route) =>
    route.fulfill({ status: 409, json: { error: "This workflow comes from Git.", code: "git_linked" } }),
  );
  await openList(page);
  const row = page.locator(".workspace-row").filter({ hasText: base });
  await row.getByRole("button", { name: "Update 2 workflows to v2" }).click();
  await expect(page.locator(".modal.workspace")).toContainText("One workflow comes from Git");

  const moved = (await (await page.request.get(`/api/workflows/${local}`)).json()) as {
    nodes: { config: { wftName: string } }[];
  };
  expect(moved.nodes[0].config.wftName).toBe(`${base}-v2`);
});

test("a row opens to list the workflows that use it and every version", async ({ page }) => {
  const base = `lister-${Date.now()}`;
  const v1 = await publish(page, base, "echo hi");
  await saveCaller(page, `caller-${base}`, v1);
  await publish(page, base, "echo bye");

  await openList(page);
  const row = page.locator(".workspace-row").filter({ hasText: base });
  await row.getByRole("button", { name: /2 versions, latest v2/ }).click();
  const detail = row.locator(".workspace-detail");
  await expect(detail.locator(".workspace-version")).toHaveText(["v2 · published", "v1 · published"]);
  await expect(detail.getByRole("button", { name: "Open" })).toHaveCount(2);

  await detail.getByRole("button", { name: `caller-${base}` }).click();
  await expect(page.locator(".modal.workspace")).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue(`caller-${base}`);
});

test("another team's template says whose it is and offers no publish button", async ({ page }) => {
  await page.route("**/api/teams", (route) =>
    route.fulfill({
      json: {
        teams: [{ id: "acme", name: "Acme Platform", role: "editor", personal: false }],
        activeTeamId: "mine",
      },
    }),
  );
  await page.route("**/api/templates", async (route) => {
    const real = (await (await route.fetch()).json()) as object[];
    await route.fulfill({
      json: [
        ...real,
        {
          base: "acme-backup",
          versions: [{ name: "acme-backup-v1", base: "acme-backup", version: 1, contentHash: "h", vetted: false, published: true }],
          usedBy: [],
          owner: "acme",
          shared: true,
        },
      ],
    });
  });
  await openList(page);
  const row = page.locator(".workspace-row").filter({ hasText: "acme-backup" });
  await expect(row).toContainText("Shared by Acme Platform");
  await expect(row.getByRole("button", { name: /publish/i })).toHaveCount(0);
  await expect(row.getByRole("button", { name: "Open", exact: true })).toBeVisible();
});

test("a step shows which version it calls and moves to the newest with one click", async ({ page }) => {
  const base = `pinned-${Date.now()}`;
  const v1 = await publish(page, base, "echo hi");
  const id = await saveCaller(page, `pinned-caller-${base}`, v1);
  const v2 = await publish(page, base, "echo bye");

  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: `pinned-caller-${base}` }).locator(".ws-item-open").click();

  const step = page.locator(".wf-node");
  await expect(step.locator(".wf-node-type")).toHaveText("WorkflowTemplate v1");
  await step.click();
  await page.locator("aside .tabs").getByRole("button", { name: "Info" }).click();
  const info = page.getByTestId("wft-version");
  await expect(info).toContainText("v1 · v2 is the latest");
  await info.getByRole("button", { name: "Use v2" }).click();

  await expect(step.locator(".wf-node-type")).toHaveText("WorkflowTemplate v2");
  await expect(info).toContainText("v2 · the latest");
  await expect
    .poll(async () => {
      const wf = (await (await page.request.get(`/api/workflows/${id}`)).json()) as {
        nodes: { config: { wftName: string } }[];
      };
      return wf.nodes[0].config.wftName;
    })
    .toBe(v2.name);
});
