import { test, expect, type Locator, type Page } from "@playwright/test";
import { openGitPopover } from "./support/canvas-banners";

// Each place a WorkflowTemplate shows up can open it to show its steps: the
// registry list, a step that calls one, and a templateRef inside an imported
// steps template.

async function publishTwoStepWft(page: Page): Promise<{ name: string; entrypoint: string }> {
  const res = await page.request.post("/api/templates/publish", {
    data: {
      name: `peek-${Date.now()}`,
      ir: {
        name: "peek",
        nodes: [
          { id: "fetch", typeId: "run-container", config: { image: "alpine:3.20" } },
          { id: "build", typeId: "run-container", config: { image: "alpine:3.20" } },
        ],
        edges: [],
      },
    },
  });
  expect(res.ok()).toBe(true);
  const { name } = (await res.json()) as { name: string };
  const body = (await (await page.request.get(`/api/templates/${name}`)).json()) as {
    entrypoint: string;
  };
  return { name, entrypoint: body.entrypoint };
}

async function save(page: Page, workflow: object): Promise<string> {
  const res = await page.request.post("/api/workflows", { data: workflow });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

// A saved WorkflowTemplate that shares the name sits in a folder, so the row to open is the one without.
async function openSaved(page: Page, workflow: object & { name: string }) {
  await save(page, workflow);
  await page.goto("/");
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  await page
    .locator(".ws-item")
    .filter({ hasText: workflow.name, hasNot: page.locator(".ws-item-tag") })
    .locator(".ws-item-open")
    .click();
  await expect(page.locator(".name-input")).toHaveValue(workflow.name);
}

// What an imported Argo Workflow that only names a WorkflowTemplate becomes.
async function refOnlyWorkflow(page: Page, name: string): Promise<{ name: string }> {
  const res = await page.request.post("/api/decompile", {
    headers: { "Content-Type": "text/plain", "X-Requested-With": "dagweave" },
    data: [
      "apiVersion: argoproj.io/v1alpha1",
      "kind: Workflow",
      "metadata:",
      `  name: ${name}`,
      "spec:",
      "  workflowTemplateRef:",
      `    name: ${name}`,
      "",
    ].join("\n"),
  });
  expect(res.ok()).toBe(true);
  return (await res.json()) as { name: string };
}

// WFT_SHOTS=<dir> saves a capture of the card and the modal for a person to look at.
async function shot(target: Page | Locator, name: string) {
  const dir = process.env.WFT_SHOTS;
  if (dir) await target.screenshot({ path: `${dir}/${name}.png`, animations: "disabled" });
}

function viewer(page: Page) {
  return page.getByRole("dialog", { name: /^WorkflowTemplate / });
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

test("a WorkflowTemplate in the registry list opens to show its steps", async ({ page }) => {
  const { name } = await publishTwoStepWft(page);
  await page.goto("/");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "WorkflowTemplates", exact: true }).click();
  await page
    .locator(".workspace-row")
    .filter({ hasText: name.replace(/-v\d+$/, "") })
    .getByRole("button", { name: "Open", exact: true })
    .click();

  await expect(viewer(page)).toContainText(name);
  await expect(viewer(page).locator(".wf-node")).toHaveCount(2);
  await expect(viewer(page).locator(".wf-node-delete").first()).toBeHidden();
});

test("a step that calls a WorkflowTemplate opens it read only", async ({ page }) => {
  const { name, entrypoint } = await publishTwoStepWft(page);
  await openSaved(page, {
    name: `calls-${Date.now()}`,
    nodes: [
      {
        id: "call",
        typeId: "catalog-ref",
        config: { wftName: name, template: entrypoint, params: {} },
      },
    ],
    edges: [],
  });

  const step = page.locator(".wf-node");
  await expect(step).toContainText("Calls a WorkflowTemplate");
  await step.getByRole("button", { name: "See its steps" }).click();

  await expect(viewer(page).locator(".wf-node")).toHaveCount(2);
  await expect(viewer(page)).toContainText("Read only.");
  await page.keyboard.press("Escape");
  await expect(viewer(page)).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(1);
});

test("a templateRef inside an imported steps template opens the WorkflowTemplate", async ({ page }) => {
  const { name, entrypoint } = await publishTwoStepWft(page);
  await openSaved(page, {
    name: `imported-${Date.now()}`,
    nodes: [
      {
        id: "main",
        typeId: "raw-template",
        raw: {
          name: "main",
          steps: [
            [
              { name: "build", templateRef: { name, template: entrypoint } },
              { name: "elsewhere", templateRef: { name: "nobody-has-this", template: "x" } },
            ],
          ],
        },
      },
    ],
    edges: [],
  });

  await page.locator(".wf-node").dblclick();
  const sub = page.locator(".subflow-modal");
  await sub.locator(".subflow-node").filter({ hasText: "build" }).click();
  await expect(sub.locator(".subflow-detail")).toContainText(name);
  await sub.getByRole("button", { name: `Open WorkflowTemplate ${name} →` }).click();
  await expect(viewer(page).locator(".wf-node")).toHaveCount(2);
  await page.keyboard.press("Escape");

  await page.locator(".wf-node").dblclick();
  await sub.locator(".subflow-node").filter({ hasText: "elsewhere" }).click();
  await sub.getByRole("button", { name: "Open WorkflowTemplate nobody-has-this →" }).click();
  await expect(viewer(page)).toContainText(
    "The WorkflowTemplate nobody-has-this lives on your cluster, and Dagweave doesn't have a copy of it",
  );
});

test("a Workflow named after a template Dagweave doesn't have says so instead of showing itself", async ({
  page,
}) => {
  const ir = await refOnlyWorkflow(page, `ci-env-provision-${Date.now()}`);
  await openSaved(page, ir);

  const step = page.locator(".wf-node");
  await expect(step).toHaveCount(1);
  await expect(step.getByRole("button", { name: "See its steps" })).toBeVisible();
  await expect(step).not.toContainText("↗");
  await shot(step, "wft-ref-node");
  await step.getByRole("button", { name: "See its steps" }).click();

  await expect(viewer(page)).toContainText(
    `The WorkflowTemplate ${ir.name} lives on your cluster, and Dagweave doesn't have a copy of it, so it can't show its steps.`,
  );
  await expect(viewer(page)).toContainText("use Import in the New workflow menu");
  await expect(viewer(page).locator(".wf-node")).toHaveCount(0);
  await expect(viewer(page).locator(".react-flow")).toHaveCount(0);
  await shot(page, "wft-not-in-dagweave-no-cluster");
});

test("with a cluster connected, a template Dagweave doesn't have offers Import from cluster", async ({
  page,
}) => {
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({
          json: [
            {
              id: "conn-ci",
              name: "ci",
              status: "online",
              servedInstances: [{ argoInstanceId: "argo", namespace: "ci", healthy: true }],
            },
          ],
        })
      : route.fallback(),
  );
  const ir = await refOnlyWorkflow(page, `ci-env-provision-${Date.now()}`);
  await openSaved(page, ir);

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await expect(viewer(page)).toContainText(`The WorkflowTemplate ${ir.name} lives on your cluster`);
  await expect(viewer(page)).toContainText("Import it from your cluster to see them here.");
  await shot(page, "wft-not-in-dagweave");
  await viewer(page).getByRole("button", { name: "Import from cluster" }).click();

  await expect(viewer(page)).toHaveCount(0);
  await expect(page.locator(".import-tabs").getByRole("button", { name: "From cluster" })).toHaveClass(
    /active/,
  );
});

test("a saved WorkflowTemplate by that name opens, not the Workflow calling it", async ({ page }) => {
  const ir = await refOnlyWorkflow(page, `provision-${Date.now()}`);
  await save(page, {
    name: ir.name,
    kind: "WorkflowTemplate",
    folder: "templates",
    nodes: [
      { id: "fetch", typeId: "run-container", config: { image: "alpine:3.20" } },
      { id: "build", typeId: "run-container", config: { image: "alpine:3.20" } },
    ],
    edges: [],
  });
  await openSaved(page, ir);

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await expect(viewer(page).locator(".wf-node")).toHaveCount(2);
  await expect(viewer(page).locator(".wf-node", { hasText: "fetch" })).toBeVisible();
  await expect(viewer(page)).not.toContainText("lives on your cluster");
});

test("a step calling the template already open says so rather than offering a dead button", async ({
  page,
}) => {
  const ir = await refOnlyWorkflow(page, `recurse-${Date.now()}`);
  await save(page, {
    name: ir.name,
    kind: "WorkflowTemplate",
    folder: "templates",
    nodes: [
      { id: "work", typeId: "run-container", config: { image: "alpine:3.20" } },
      { id: "again", typeId: "catalog-ref", config: { wftName: ir.name, template: "main", params: {} } },
    ],
    edges: [],
  });
  await openSaved(page, ir);

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  const again = viewer(page).locator(".wf-node", { hasText: "again" });
  await expect(again).toContainText(`Calls ${ir.name}, which is already open`);
  await expect(viewer(page).getByRole("button", { name: "See its steps" })).toHaveCount(0);
});

const BUILD_STEP = {
  id: "build",
  typeId: "run-container",
  config: { image: "golang:1.23", command: "make", args: ["build"] },
};

// A Workflow that calls a saved WorkflowTemplate of the same name, opened on the canvas.
async function callingSaved(page: Page): Promise<{ name: string; id: string }> {
  const ir = await refOnlyWorkflow(page, `settings-${Date.now()}`);
  const id = await save(page, {
    name: ir.name,
    kind: "WorkflowTemplate",
    folder: "templates",
    nodes: [BUILD_STEP],
    edges: [],
  });
  await openSaved(page, ir);
  return { name: ir.name, id };
}

function showing(page: Page, what: string) {
  return viewer(page).getByRole("group", { name: "What to show" }).getByRole("button", { name: what });
}

// Every step card inside the graph pane, drawn no bigger than full size.
async function graphFits(page: Page): Promise<boolean> {
  return viewer(page)
    .locator(".wft-view")
    .evaluate((pane) => {
      const box = pane.getBoundingClientRect();
      const cards = [...pane.querySelectorAll(".wf-node")].map((c) => c.getBoundingClientRect());
      const transform = pane.querySelector<HTMLElement>(".react-flow__viewport")?.style.transform ?? "";
      const zoom = Number(/scale\(([\d.]+)\)/.exec(transform)?.[1] ?? 0);
      return (
        cards.length > 0 &&
        zoom > 0 &&
        zoom <= 1 &&
        cards.every((c) => c.left >= box.left && c.right <= box.right && c.top >= box.top && c.bottom <= box.bottom)
      );
    });
}

test("selecting a step shows its settings, and none of them can be changed", async ({ page }) => {
  const { name } = await callingSaved(page);
  const writes: string[] = [];
  page.on("request", (r) => {
    if (r.method() !== "GET" && r.url().includes("/api/workflows")) writes.push(`${r.method()} ${r.url()}`);
  });

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await expect(viewer(page)).toContainText("Select a step to see its settings.");
  await viewer(page).locator(".wf-node", { hasText: "build" }).click();

  const settings = viewer(page).locator(".inspector");
  await expect(settings.getByRole("textbox", { name: /^Image\*?$/ })).toHaveValue("golang:1.23");
  await expect(settings.getByRole("textbox", { name: /^Command$/ })).toHaveValue("make");
  const values = await settings
    .locator(".insp-config input")
    .evaluateAll((els) => els.map((e) => (e as HTMLInputElement).value));
  expect(values).toContain("build");
  await expect.poll(() => graphFits(page)).toBe(true);
  await expect(viewer(page).locator(".wf-node-delete")).toBeHidden();
  await expect(viewer(page).locator(".wf-node-add")).toBeHidden();
  await expect(viewer(page).locator(".react-flow__minimap")).toHaveCount(0);
  await shot(page, "wft-step-settings");

  // Folded sections still open, so nothing is out of reach.
  await settings.getByRole("button", { name: "▸ Advanced", exact: true }).click();
  await expect(settings.locator(".insp-section-title", { hasText: "Resources" })).toBeVisible();
  const fields = settings.locator(".insp-config").locator("input, textarea, select");
  expect(await fields.count()).toBeGreaterThan(5);
  for (const f of await fields.all()) await expect(f).not.toBeEditable();

  await page.keyboard.press("Escape");
  await expect(viewer(page)).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue(name);
  expect(writes).toEqual([]);
});

test("a WorkflowTemplate with seven steps still fits beside a step's settings", async ({ page }) => {
  const ir = await refOnlyWorkflow(page, `seven-${Date.now()}`);
  const task = (name: string, depends?: string) =>
    [`          - name: ${name}`, "            template: step", ...(depends ? [`            depends: ${depends}`] : [])].join("\n");
  const decompiled = await page.request.post("/api/decompile", {
    headers: { "Content-Type": "text/plain", "X-Requested-With": "dagweave" },
    data: [
      "apiVersion: argoproj.io/v1alpha1",
      "kind: WorkflowTemplate",
      "metadata:",
      `  name: ${ir.name}`,
      "spec:",
      "  entrypoint: main",
      "  templates:",
      "    - name: main",
      "      dag:",
      "        tasks:",
      task("fetch"),
      task("lint", "fetch"),
      task("unit", "fetch"),
      task("build", "lint && unit"),
      task("scan", "build"),
      task("push", "build"),
      task("notify", "scan && push"),
      "    - name: step",
      "      container:",
      "        image: alpine:3.20",
      "        command: [echo]",
      "",
    ].join("\n"),
  });
  expect(decompiled.ok()).toBe(true);
  await save(page, { ...((await decompiled.json()) as object), folder: "templates" });
  await openSaved(page, ir);

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await expect(viewer(page).locator(".wf-node")).toHaveCount(7);
  await expect.poll(() => graphFits(page)).toBe(true);
  await viewer(page).locator(".wf-node", { hasText: "scan" }).click();
  await expect(viewer(page).locator(".inspector")).toBeVisible();
  await expect.poll(() => graphFits(page)).toBe(true);
  await shot(page, "wft-step-settings-7-steps");
});

test("on a narrow screen a step's settings sit under the graph", async ({ page }) => {
  await callingSaved(page);
  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await viewer(page).locator(".wf-node", { hasText: "build" }).click();
  await expect(viewer(page).locator(".inspector")).toBeVisible();

  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(async () => {
      const graph = await viewer(page).locator(".wft-view").boundingBox();
      const settings = await viewer(page).locator(".inspector").boundingBox();
      return !!graph && !!settings && settings.y >= graph.y + graph.height - 1 && settings.x + settings.width <= 390;
    })
    .toBe(true);
  expect(await viewer(page).evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await expect.poll(() => graphFits(page)).toBe(true);
  await shot(page, "wft-narrow");
});

test("the YAML view shows the manifest Dagweave generates for the WorkflowTemplate", async ({ page }) => {
  const { name } = await callingSaved(page);
  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await showing(page, "YAML").click();

  const manifest = viewer(page).locator(".cm-content");
  await expect(manifest).toContainText("kind: WorkflowTemplate");
  await expect(manifest).toContainText(`name: ${name}`);
  await expect(manifest).toContainText("golang:1.23");
  await expect(manifest).toHaveAttribute("contenteditable", "false");
  await expect(showing(page, "Changes from Git")).toHaveCount(0);
  await shot(page, "wft-yaml");
});

test("Open in editor puts the saved WorkflowTemplate on the canvas", async ({ page }) => {
  await callingSaved(page);
  await expect(page.locator(".wf-node")).toContainText("Calls a WorkflowTemplate");
  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await viewer(page).getByRole("button", { name: "Open in editor" }).click();

  await expect(viewer(page)).toHaveCount(0);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await expect(page.locator(".wf-node")).toContainText("build");
  await expect(page.locator(".wf-node")).not.toContainText("Calls a WorkflowTemplate");
});

test("a Git-linked WorkflowTemplate shows what a push would change, or that it matches", async ({ page }) => {
  const ir = await refOnlyWorkflow(page, `from-git-${Date.now()}`);
  const id = await save(page, {
    name: ir.name,
    kind: "WorkflowTemplate",
    folder: "templates",
    nodes: [BUILD_STEP],
    edges: [],
  });
  const stored = await (await page.request.get(`/api/workflows/${id}`)).json();
  const compiled = await page.request.post("/api/compile", { data: stored });
  expect(compiled.ok()).toBe(true);
  const { yaml } = (await compiled.json()) as { yaml: string };
  const sha = "c1f00dbabe0000000000000000000000000000";
  const link = {
    workflowId: id,
    repo: "acme/flows",
    ref: "main",
    path: "wft/build.yaml",
    sha,
    contentHash: "hash-at-c1",
    name: ir.name,
    kind: "WorkflowTemplate",
    state: "ok",
    syncedAt: new Date().toISOString(),
  };
  // Git's copy pins an older image, so one line differs.
  let inGit = yaml.replace("golang:1.23", "golang:1.22");
  expect(inGit).not.toBe(yaml);
  await page.route(`**/api/workflows/${id}/git`, (route) => route.fulfill({ json: link }));
  await page.route(`**/api/workflows/${id}/git/sync`, (route) => route.fulfill({ json: link }));
  await page.route(`**/api/workflows/${id}/git/file`, (route) =>
    route.fulfill({ json: { repo: link.repo, ref: link.ref, path: link.path, sha, content: inGit } }),
  );
  await openSaved(page, ir);

  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await showing(page, "Changes from Git").click();
  await expect(viewer(page)).toContainText("What a push from Dagweave would change in acme/flows · wft/build.yaml.");
  const diff = viewer(page).getByRole("region", { name: "Changes from Git" });
  await expect(diff.locator(".wft-diff-del")).toHaveCount(1);
  await expect(diff.locator(".wft-diff-del")).toContainText("golang:1.22");
  await expect(diff.locator(".wft-diff-add")).toHaveCount(1);
  await expect(diff.locator(".wft-diff-add")).toContainText("golang:1.23");
  // The diff scrolls, so Tab has to reach it.
  await viewer(page).getByRole("button", { name: "Close", exact: true }).focus();
  await page.keyboard.press("Tab");
  await expect(diff).toBeFocused();
  await shot(page, "wft-git-diff");

  // Git holds exactly what Dagweave would write.
  inGit = yaml;
  await page.keyboard.press("Escape");
  await page.locator(".wf-node").getByRole("button", { name: "See its steps" }).click();
  await showing(page, "Changes from Git").click();
  await expect(viewer(page)).toContainText("Matches Git at c1f00db.");
  await expect(viewer(page).getByRole("region", { name: "Changes from Git" })).toHaveCount(0);
  await shot(page, "wft-git-match");

  // Its edits go through the canvas's own Push to Git.
  await viewer(page).getByRole("button", { name: "Open in editor" }).click();
  await expect(await openGitPopover(page)).toContainText("acme/flows · wft/build.yaml");
});
