import { test, expect, type Page } from "@playwright/test";

// The Changes tab behind "Compare with last success".

async function openChanges(page: Page, diff: () => { status?: number; json: unknown }) {
  await page.route("**/api/runs/r1", (route) =>
    route.fulfill({ json: { id: "r1", workflowId: "wf", connectorId: "c1", phase: "FAILED", nodes: [] } }),
  );
  await page.route("**/api/runs/r1/diff", (route) => route.fulfill(diff()));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/r1?tab=changes");
}

const CHANGED = {
  previousRunId: "older-run",
  compared: ["parameters", "the workflow definition"],
  changes: [
    { kind: "param", name: "inject-fault", from: "none", to: "fail" },
    {
      kind: "definition",
      name: "workflow definition",
      from: "608598f0dcaf",
      to: "c51d7e482dd3",
      before: "templates:\n- name: main\n  script:\n    source: echo hello\n",
      after: "templates:\n- name: main\n  script:\n    source: exit 1\n",
    },
  ],
  unknown: [],
};

test("a changed definition shows the lines that moved, not two hashes", async ({ page }) => {
  await openChanges(page, () => ({ json: CHANGED }));
  const def = page.locator(".run-diff-definition");
  await expect(def.locator(".wft-diff-del")).toContainText("echo hello");
  await expect(def.locator(".wft-diff-del .wft-diff-op")).toHaveText("-");
  await expect(def.locator(".wft-diff-add")).toContainText("exit 1");
  await expect(page.getByText("608598f0dcaf")).toHaveCount(0);
});

test("a definition that was not kept says so", async ({ page }) => {
  await openChanges(page, () => ({
    json: { ...CHANGED, changes: [{ kind: "definition", name: "workflow definition", from: "a", to: "b" }] },
  }));
  await expect(page.getByText("The earlier definition is no longer stored.")).toBeVisible();
});

test("an edit that left the steps alone says so", async ({ page }) => {
  const same = { ...CHANGED.changes[1], after: CHANGED.changes[1].before };
  await openChanges(page, () => ({ json: { ...CHANGED, changes: [same] } }));
  await expect(page.getByText("Its steps are the same. Only its layout or settings changed.")).toBeVisible();
});

test("on a phone the old and new values of a parameter are both readable", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openChanges(page, () => ({ json: CHANGED }));
  const row = page.locator(".run-diff-row").first();
  for (const cell of [".run-diff-name", ".run-diff-to", ".run-diff-from"]) {
    await expect(row.locator(cell)).toBeVisible();
    const { shown, full } = await row.locator(cell).evaluate((el) => ({ shown: el.clientWidth, full: el.scrollWidth }));
    expect(shown).toBeGreaterThanOrEqual(full);
    expect(shown).toBeGreaterThan(0);
  }
});

test("nothing to compare with is said, not left blank", async ({ page }) => {
  await openChanges(page, () => ({ json: { compared: [], changes: [], unknown: [] } }));
  await expect(page.getByText("No earlier successful run to compare with.")).toBeVisible();
});

test("a comparison that fails offers another try", async ({ page }) => {
  let down = true;
  await openChanges(page, () => (down ? { status: 503, json: { error: "down" } } : { json: CHANGED }));
  await expect(page.getByText("Couldn't compare with the last successful run.")).toBeVisible();
  down = false;
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(page.locator(".run-diff-definition")).toBeVisible();
});

test("two Script steps added with + pass no files", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  const add = async (open: () => Promise<void>, name: string) => {
    await open();
    await page.locator(".node-picker-name").filter({ hasText: /^Script$/ }).click();
    const dialog = page.locator(".node-config");
    await dialog.getByRole("textbox", { name: "Step name" }).fill(name);
    await dialog.locator("#root_source").fill("echo " + name);
    await dialog.getByRole("button", { name: "Add step" }).click();
    await expect(page.locator(".wf-node").filter({ hasText: name })).toBeVisible();
  };
  await add(() => page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click(), "first");
  await add(async () => {
    const first = page.locator(".react-flow__node").filter({ hasText: "first" });
    await first.click();
    await first.locator(".wf-node-add").click();
  }, "second");

  // Its settings accept the step as it is, and an edit there keeps it passing no files.
  await page.locator(".react-flow__node").filter({ hasText: "second" }).click();
  const settings = page.locator("aside.inspector");
  const language = settings.getByRole("combobox", { name: "Language" });
  await language.selectOption({ label: "python" });
  await expect(language.locator("option:checked")).toHaveText("python");
  await expect(settings.locator(".rjsf-errors")).toHaveCount(0);

  await expect(page).toHaveURL(/\/workflows\/[^/]+$/);
  const url = `/api/workflows/${page.url().split("/").pop()}`;
  await expect.poll(async () => (await (await page.request.get(url)).json()).nodes[1]?.config.language).toBe("python");
  const res = await page.request.post("/api/compile", { data: await (await page.request.get(url)).json() });
  const { yaml } = (await res.json()) as { yaml: string };
  expect(yaml).toContain("echo second");
  expect(yaml).not.toContain("artifacts");
  expect(yaml).not.toContain("/work");
});

const tokenRun = {
  id: "aaaa1111bbbb2222cccc3333dddd4444",
  workflowId: "wf",
  workflowName: "nightly-etl",
  connectorId: "c1",
  phase: "SUCCEEDED",
  source: "manual",
  actorEmail: "admin@example.com",
  actorToken: "n2-recheck-ci-deploys-from-the-release-pipeline",
  startedAt: new Date(Date.now() - 720000).toISOString(),
  finishedAt: new Date(Date.now() - 660000).toISOString(),
};

for (const size of [
  { width: 1366, height: 768 },
  { width: 1920, height: 1080 },
  { width: 390, height: 844 },
]) {
  test(`Started by names the whole token at ${size.width}`, async ({ page }) => {
    await page.setViewportSize(size);
    await page.route("**/api/runs?*", (route) => route.fulfill({ json: [tokenRun] }));
    await page.route("**/api/runs", (route) => route.fulfill({ json: [tokenRun] }));
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/runs");
    const by = page.locator(".exec-row .runs-col-by");
    await expect(by).toContainText("admin@example.com");
    await expect(by.locator(".runs-token")).toHaveText("token " + tokenRun.actorToken);
    const { shown, full } = await by.evaluate((el) => ({ shown: el.clientWidth, full: el.scrollWidth }));
    expect(full).toBeLessThanOrEqual(shown);
    const token = (await by.locator(".runs-token").boundingBox())!;
    expect(token.x + token.width).toBeLessThanOrEqual(size.width);
  });
}

test("the failed-count badge has no underline through its number", async ({ page }) => {
  await page.route("**/api/metrics/workflows*", (route) =>
    route.fulfill({
      json: { since: new Date().toISOString(), workflows: [{ workflowId: "wf", total: 3, failed: 3, errored: 0, recentFailed: 3, recentTerminal: 3 }] },
    }),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  const badge = page.locator("a.tb-runs-badge");
  await badge.hover();
  await expect(badge).toHaveCSS("text-decoration-line", "none");
});
