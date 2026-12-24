import { expect, test, type Page } from "@playwright/test";
import { openGitPopover } from "./support/canvas-banners";

// What a linked workflow offers when Git and the canvas disagree. The
// GitHub side is mocked; the workflow is a real one on the test server.

const HASH = "hash-at-c1";

type Link = Record<string, unknown>;

function linkFor(id: string, extra: Link = {}): Link {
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
    ...extra,
  };
}

// Opens a saved workflow whose link answers with whatever link() returns at the time.
async function openLinked(page: Page, link: (id: string) => Link) {
  const name = `linked-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  const { id } = (await res.json()) as { id: string };
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: link(id) }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: link(id) }));
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  return { id, name };
}

test("an unreadable file says a push replaces it, and the push goes through", async ({ page }) => {
  const { id } = await openLinked(page, (id) => linkFor(id, { state: "unreadable", error: "yaml: line 2: did not find expected node content." }));
  await expect(await openGitPopover(page)).toContainText("Push to replace it.");
  await page.route(`**/api/workflows/${id}/publish`, (route) => route.fulfill({ json: { url: "https://github.com/acme/flows/pull/8" } }));
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByRole("button", { name: "Open pull request" }).click();
  await expect(modal).toContainText("Pull request opened");
});

test("a changed file offers a copy of your YAML, a reload, and the pull request anyway", async ({ page }) => {
  let current: Link | null = null;
  const { id, name } = await openLinked(page, (id) => current ?? linkFor(id));
  await page.locator(".name-input").fill(`${name} edited`);
  await expect(await openGitPopover(page)).toContainText("not in Git yet");

  const bodies: Record<string, unknown>[] = [];
  await page.route(`**/api/workflows/${id}/publish`, async (route) => {
    const body = route.request().postDataJSON() as Record<string, unknown>;
    bodies.push(body);
    if (!body.overwrite) {
      current = linkFor(id, { contentHash: "hash-at-c2", sha: "c2c2c2c2c2" });
      await route.fulfill({ status: 409, json: { error: "The file changed in Git since you opened it.", code: "git_changed" } });
      return;
    }
    await route.fulfill({ json: { url: "https://github.com/acme/flows/pull/9" } });
  });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByRole("button", { name: "Open pull request" }).click();

  const changed = modal.locator(".git-changed");
  await expect(changed).toContainText("keep a copy first");
  await expect(changed.getByRole("button", { name: "Copy my YAML" })).toBeVisible();
  await expect(changed.getByRole("button", { name: "Download my YAML" })).toBeVisible();
  await expect(changed.getByRole("button", { name: "Reload from Git" })).toBeVisible();
  // The newer file shows at once and not at the next poll.
  await expect(page.getByTestId("git-link-chip")).toHaveAttribute("data-git-state", "conflict");

  await changed.getByRole("button", { name: "Open the pull request anyway" }).click();
  await expect(modal).toContainText("Pull request opened");
  expect(bodies.map((b) => b.overwrite ?? false)).toEqual([false, true]);
});

test("after a pull request the chip links it, and See changes shows the edit", async ({ page }) => {
  let current: Link | null = null;
  const { id, name } = await openLinked(page, (id) => current ?? linkFor(id));
  await page.route(`**/api/workflows/${id}/git/file`, (route) =>
    route.fulfill({
      json: {
        repo: "acme/flows",
        ref: "main",
        path: "wft/notify.yaml",
        sha: "c1f00dbabe0000000000000000000000000000",
        content: `apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: ${name}\n`,
      },
    }),
  );
  await page.locator(".name-input").fill(`${name} renamed`);

  await (await openGitPopover(page)).getByRole("button", { name: "See changes" }).click();
  const diff = page.locator(".modal.git-changes");
  await expect(diff).toContainText("Lines marked - are in Git at c1f00db.");
  await expect(diff.locator(".wft-diff-del", { hasText: name }).first()).toBeVisible();
  await expect(diff.locator(".wft-diff-add", { hasText: "renamed" }).first()).toBeVisible();
  await diff.getByRole("button", { name: "Close" }).click();

  const PR = "https://github.com/acme/flows/pull/10";
  await page.route(`**/api/workflows/${id}/publish`, async (route) => {
    current = linkFor(id, { pullRequest: PR, pullRequestHash: HASH });
    await route.fulfill({ json: { url: PR } });
  });
  await (await openGitPopover(page)).getByRole("button", { name: "Push to Git" }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByRole("button", { name: "Open pull request" }).click();
  await expect(modal).toContainText("Pull request opened");
  await modal.getByRole("button", { name: "Close" }).click();

  await expect((await openGitPopover(page)).getByTestId("git-link-pr")).toContainText(PR);
  await expect(await openGitPopover(page)).toContainText("Your changes are in that pull request.");
  await expect(await openGitPopover(page)).not.toContainText("aren't in Git yet");

  // Pushing again is off, and says why.
  const pop = await openGitPopover(page);
  await expect(pop.getByRole("button", { name: "Push to Git" })).toHaveAttribute("aria-disabled", "true");
  await expect(pop).toContainText("already in the pull request");
});

test("a push can link the workflow to the file it wrote", async ({ page }) => {
  const name = `unlinked-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  await page.route("**/api/git/repos", (route) =>
    route.fulfill({ json: { repos: [{ owner: "acme", name: "flows", fullName: "acme/flows", defaultBranch: "main" }], unreachable: [] } }),
  );
  await page.route("**/api/git/status", (route) => route.fulfill({ json: { configured: true, claimable: true, accounts: ["acme"] } }));
  await page.route(`**/api/workflows/${id}/publish`, (route) =>
    route.fulfill({ json: { url: "https://github.com/acme/flows/commit/abc" } }),
  );
  let linkBody: Record<string, unknown> | null = null;
  let linked = false;
  await page.route(`**/api/workflows/${id}/git`, async (route) => {
    if (route.request().method() === "PUT") {
      linkBody = route.request().postDataJSON() as Record<string, unknown>;
      linked = true;
      await route.fulfill({ json: linkFor(id, { path: "argo/x.yaml" }) });
      return;
    }
    if (!linked) return route.fulfill({ status: 404, json: { error: "This workflow isn't linked to Git." } });
    await route.fulfill({ json: linkFor(id, { path: "argo/x.yaml" }) });
  });
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: linkFor(id, { path: "argo/x.yaml" }) }));

  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);

  await page.getByRole("button", { name: "More actions" }).click();
  await page.locator(".tb-cta .tb-dropdown").getByRole("menuitem", { name: "Push to Git", exact: true }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByLabel("Path").fill("argo/x.yaml");
  await modal.getByLabel("Mode").selectOption("commit");
  await modal.getByLabel("Layout").selectOption("single");
  await modal.getByLabel("Keep this workflow linked to the file").check();
  await modal.getByRole("button", { name: "Commit to main" }).click();

  await expect(await openGitPopover(page)).toContainText("acme/flows · argo/x.yaml");
  expect(linkBody).toEqual({ repo: "acme/flows", ref: "main", path: "argo/x.yaml" });
});

test("a linked workflow's menu offers to open it for a rename instead of a Rename that always fails", async ({ page }) => {
  const name = `rename-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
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
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: linkFor(id) }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: linkFor(id) }));
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.getByPlaceholder("Search workflows by name…").fill(name);
  const row = page.locator(".ws-item").filter({ hasText: name });
  await row.getByRole("button", { name: "Actions" }).click();
  const menu = page.locator(".ws-menu");
  await expect(menu.getByRole("menuitem", { name: "Rename", exact: true })).toHaveCount(0);
  await menu.getByRole("menuitem", { name: "Open to rename (goes to Git)" }).click();
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.getByTestId("git-link")).toBeVisible();
});

test("Push to Git on a canvas that isn't saved yet says why it's off", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "More actions" }).click();
  const menu = page.locator(".tb-cta .tb-dropdown");
  await expect(menu.getByRole("menuitem", { name: "Push to Git", exact: true })).toBeDisabled();
  await expect(menu).toContainText("Push to Git needs a saved workflow.");
});
