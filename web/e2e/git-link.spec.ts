import { expect, test, type Page } from "@playwright/test";
import { openGitPopover } from "./support/canvas-banners";

// A workflow linked to a file in Git.
// The canvas says where it comes from, never saves it, and sends an edit back to
// that file with the version it was made on. The GitHub side is mocked; the
// workflow itself is a real one on the test server.

const HASH = "hash-at-c1";

function linkFor(id: string) {
  return {
    workflowId: id,
    repo: "acme/flows",
    ref: "main",
    path: "wft/notify.yaml",
    sha: "c1f00dbabe0000000000000000000000000000",
    contentHash: HASH,
    name: "notify",
    kind: "WorkflowTemplate",
    state: "ok",
    syncedAt: new Date().toISOString(),
  };
}

async function openLinked(page: Page, name: string) {
  const doc = {
    name,
    kind: "WorkflowTemplate",
    nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }],
    edges: [],
  };
  const res = await page.request.post("/api/workflows", { data: doc });
  expect(res.ok()).toBe(true);
  const { id } = (await res.json()) as { id: string };

  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: linkFor(id) }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: linkFor(id) }));

  // The server marks linked rows; this one's link is mocked, so its row is too.
  await page.route(
    (url) => url.pathname === "/api/workflows",
    async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const real = await route.fetch();
      const rows = ((await real.json()) as { id: string }[]).map((w) =>
        w.id === id ? { ...w, git: { repo: "acme/flows", path: "wft/notify.yaml", ref: "main" } } : w,
      );
      await route.fulfill({ response: real, json: rows });
    },
  );

  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  const row = page.locator(".ws-item").filter({ hasText: name }).filter({ has: page.getByTestId("ws-item-git") });
  await expect(row.getByTestId("ws-item-git")).toHaveAttribute("title", "From Git: acme/flows · wft/notify.yaml on main");
  await row.locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  return id;
}

test("a linked workflow shows its file and sends edits to Git instead of saving", async ({ page }) => {
  const name = `linked-${Date.now()}`;
  const id = await openLinked(page, name);

  await expect(page.getByTestId("git-link-chip")).toContainText("acme/flows · main");
  await expect(await openGitPopover(page)).toContainText("acme/flows · wft/notify.yaml");
  await expect(await openGitPopover(page)).toContainText("main at c1f00db");

  const puts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "PUT" && r.url().includes(`/api/workflows/${id}`)) puts.push(r.url());
  });
  await page.locator(".name-input").fill(`${name} edited`);
  await expect(await openGitPopover(page)).toContainText("not in Git yet");
  expect(puts).toEqual([]);

  let sent: Record<string, unknown> | null = null;
  await page.route(`**/api/workflows/${id}/publish`, async (route) => {
    sent = route.request().postDataJSON() as Record<string, unknown>;
    await route.fulfill({ json: { url: "https://github.com/acme/flows/pull/7" } });
  });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await expect(modal).toContainText("wft/notify.yaml");
  await modal.getByRole("button", { name: "Open pull request" }).click();
  await expect(modal).toContainText("Pull request opened");

  expect(sent).not.toBeNull();
  const body = sent as unknown as { path: string; branch: string; contentHash: string; ir: { name: string } };
  expect(body.path).toBe("wft/notify.yaml");
  expect(body.branch).toBe("main");
  expect(body.contentHash).toBe(HASH);
  expect(body.ir.name).toBe(`${name} edited`);
  expect(puts).toEqual([]);
});

// The draft a reload restores doesn't carry the link, so the restore has to ask for it.
test("a reload keeps a linked workflow linked, and its edits still go to Git", async ({ page }) => {
  const name = `linked-reload-${Date.now()}`;
  const id = await openLinked(page, name);
  await expect(page.getByTestId("git-link")).toBeVisible();
  await expect
    .poll(() => page.evaluate(() => JSON.parse(localStorage.getItem("dagweave:draft:v1") ?? "{}").workflowId))
    .toBe(id);

  await page.reload();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(await openGitPopover(page)).toContainText("acme/flows · wft/notify.yaml");

  const puts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "PUT" && r.url().includes(`/api/workflows/${id}`)) puts.push(r.url());
  });
  await page.locator(".name-input").fill(`${name} edited`);
  await expect(await openGitPopover(page)).toContainText("not in Git yet");
  await expect(page.getByTestId("save-conflict")).toHaveCount(0);

  let sent: { contentHash?: string; ir?: { name: string } } | null = null;
  await page.route(`**/api/workflows/${id}/publish`, async (route) => {
    sent = route.request().postDataJSON() as typeof sent;
    await route.fulfill({ json: { url: "https://github.com/acme/flows/pull/8" } });
  });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByRole("button", { name: "Open pull request" }).click();
  await expect(modal).toContainText("Pull request opened");
  expect(sent).not.toBeNull();
  const body = sent as unknown as { contentHash: string; ir: { name: string } };
  expect(body.contentHash).toBe(HASH);
  expect(body.ir.name).toBe(`${name} edited`);
  expect(puts).toEqual([]);
});

// A save refused because Git owns the file means the canvas missed the link, not that someone else saved.
test("a save refused as git_linked shows the link instead of a conflict", async ({ page }) => {
  const name = `linked-late-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.getByTestId("git-link-chip")).toHaveAttribute("data-git-state", "none");

  // Linked somewhere else since it opened.
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: linkFor(id) }));
  await page.route(`**/api/workflows/${id}`, (route) =>
    route.request().method() === "PUT"
      ? route.fulfill({
          status: 409,
          json: { error: "This workflow comes from Git, so it can't be changed here. Push your change to Git instead.", code: "git_linked" },
        })
      : route.fallback(),
  );
  await page.locator(".name-input").fill(`${name} edited`);

  await expect(await openGitPopover(page)).toContainText("not in Git yet");
  await expect(page.getByTestId("save-conflict")).toHaveCount(0);
});

test("a run records its commit and draws in the shape it ran", async ({ page }) => {
  const RUN = "git-shape-run";
  await page.route(`**/api/runs/${RUN}`, (route) =>
    route.fulfill({
      json: {
        id: RUN,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        git: { repo: "acme/flows", ref: "main", path: "wft/release.yaml", sha: "abc1234ffff" },
        nodes: [
          { id: "root", name: "run-1", phase: "SUCCEEDED", type: "DAG", children: ["build"] },
          { id: "build", name: "run-1.build", phase: "SUCCEEDED", parentId: "root", type: "Pod", children: ["notify"] },
          {
            id: "notify",
            name: "run-1.notify",
            phase: "SUCCEEDED",
            parentId: "root",
            type: "DAG",
            templateRef: { name: "notify", template: "main" },
            children: ["send"],
          },
          { id: "send", name: "run-1.notify.send", phase: "SUCCEEDED", parentId: "notify", type: "Pod" },
        ],
      },
    }),
  );
  await page.route(`**/api/runs/${RUN}/nodes/**`, (route) =>
    route.fulfill({ json: { kind: "content", nodeId: "build", content: "" } }),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(`/runs/${RUN}?tab=overview`);
  const dialog = page.locator(".rp");

  await expect(dialog.getByTestId("run-git")).toContainText("Git abc1234 of wft/release.yaml on main");
  const graph = dialog.getByTestId("run-graph");
  const cols = graph.locator(".run-graph-scope").first().locator(":scope > .run-graph-cols > .run-graph-col");
  await expect(cols).toHaveCount(2);
  await expect(cols.nth(0)).toContainText("build");
  await expect(cols.nth(1)).toContainText("notify");
  // The step that calls a WorkflowTemplate opens to show its own steps.
  await expect(graph).not.toContainText("send");
  await graph.getByRole("button", { name: /notify ▸/ }).click();
  await expect(graph.locator(".run-graph-inner")).toContainText("send");
});

test("closing a linked workflow called Untitled workflow never offers a name; edits get the usual confirm", async ({ page }) => {
  await openLinked(page, "Untitled workflow");
  const nameDialog = page.getByRole("dialog", { name: "Name this workflow" });
  // The file's name is not ours to change, so an unedited close just leaves.
  await page.locator(".tb-crumb").click();
  await expect(nameDialog).toHaveCount(0);
  await expect(page).toHaveURL(/\/workflows$/);

  await page.locator(".ws-item").filter({ has: page.getByTestId("ws-item-git") }).locator(".ws-item-open").click();
  await expect(page.getByTestId("git-link-chip")).toBeVisible();
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await page.locator(".name-input").fill("Untitled workflow edited");
  await expect(await openGitPopover(page)).toContainText("not in Git yet");
  await page.keyboard.press("Escape");
  await page.locator(".tb-crumb").click();
  await expect(page.getByRole("alertdialog", { name: "Close without saving?" })).toBeVisible();
  await expect(nameDialog).toHaveCount(0);
});
