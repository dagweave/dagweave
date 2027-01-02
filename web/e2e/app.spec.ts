import { test, expect, type Page } from "@playwright/test";
import { secOpen, openSection, openWorkflowAdvanced } from "./support/inspector";

import { openHeaderItem } from "./support/header";

// Open the app on a clean slate: onboarding dismissed, no restored draft. Confirms
// and prompts are the app's own panels, so each test answers its own.
async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// The standing top-bar buttons moved into a quiet "workflow" menu (New,
// Workflows, Import, Templates, Library) and a settings gear (Workflow
// settings, Connectors, Triggers, Run history). These open the menu, then the item.
async function wfMenu(page: Page, label: string) {
  await openHeaderItem(page, label);
}
async function gearMenu(page: Page, label: string) {
  await openHeaderItem(page, label);
}
// The redesigned Workflows workspace hangs each row's actions off a kebab menu.
// Open the row's "Actions" menu, then click one of its items (Rename, Duplicate,
// Move to folder, Add label, Runs, Delete, Open).
async function rowAction(page: Page, rowText: string, action: string) {
  const row = page.locator(".ws-item").filter({ hasText: rowText });
  await row.getByRole("button", { name: "Actions" }).click();
  await page.getByRole("menu").getByRole("menuitem", { name: action, exact: true }).click();
}
// The app's own confirm panel, which replaced window.confirm. Its go button
// carries the verb ("Delete", "Start new"), so nothing runs until it is clicked.
async function answerConfirm(page: Page, action: string) {
  const panel = page.locator(".confirm-dialog");
  await panel.getByRole("button", { name: action, exact: true }).click();
  await expect(panel).toHaveCount(0);
}
// Same panel in its window.prompt shape: a labelled field, then the go button.
async function answerPrompt(page: Page, value: string, action: string) {
  const panel = page.locator(".confirm-dialog");
  await panel.locator(".confirm-field").fill(value);
  await panel.getByRole("button", { name: action, exact: true }).click();
  await expect(panel).toHaveCount(0);
}
// Run is always the primary CTA; YAML is its own button beside it and opens the read-only slide-out.
async function openYaml(page: Page) {
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  const drawer = page.locator(".yaml-drawer");
  await expect(drawer).toBeVisible();
  return drawer;
}

// CodeMirror leaves off-screen lines out of the DOM, so read the document itself.
async function yamlDoc(page: Page, scope = ".yaml-drawer"): Promise<string> {
  return page.evaluate((sel) => {
    type Host = Element & {
      cmTile?: { root?: { view?: { state: { doc: { toString(): string } } } } };
    };
    const el = document.querySelector(`${sel} .cm-content`) as Host | null;
    return el?.cmTile?.root?.view?.state.doc.toString() ?? "";
  }, scope);
}
// Autosave replaced the Save button; the indicator beside the name confirms the
// workflow persisted to the workspace.
async function waitSaved(page: Page) {
  await expect(page.locator(".tb-save")).toContainText("Saved");
}

// Paste a manifest into the Import modal's canvas mode. The modal closes only
// once the decompile has landed on the canvas, so waiting it out is the signal.
async function importToCanvas(page: Page, yaml: string) {
  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

// Load a bundled upstream example by a distinctive substring of its curated
// title. Several titles collide as substrings (e.g. "Sidecar" vs "Nginx
// Sidecar", "Mutex (Template)" vs "DB Mutex (Template)"), so pass exact=true
// with the full title to match verbatim. The corpus is a test fixture, not a
// gallery, so it arrives the way a user's own YAML does: pasted.
async function loadExample(page: Page, match: string, exact = false) {
  const yaml = await page.evaluate(
    async (want: { match: string; exact: boolean }) => {
      const res = await fetch("/api/examples");
      const list = (await res.json()) as { name: string; yaml: string }[];
      const q = want.match.toLowerCase();
      const hit = list.find((e) =>
        want.exact ? e.name.toLowerCase() === q : e.name.toLowerCase().includes(q),
      );
      return hit ? hit.yaml : null;
    },
    { match, exact },
  );
  if (!yaml) throw new Error(`no example matching "${match}"`);
  await importToCanvas(page, yaml);
}

// startTrigger picks a trigger from the empty-canvas start affordance, which is
// the trigger-first replacement for dragging from the old palette wall.
async function startTrigger(page: Page, label: string) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, label).click();
}

// pickItem targets a picker row by its exact label. Core labels are short
// Argo type names (Container, Script, ...) and some are substrings of others
// (Container vs ContainerSet), so match the label span on an anchored regex;
// clicking it bubbles to the row button.
function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

// pickerRow is pickItem widened to the whole row button, so a test can count how
// many rows carry a label and read the version badge that marks a catalog copy.
// The label span alone gives neither.
function pickerRow(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-item")
    .filter({ has: page.locator(".node-picker-name", { hasText: new RegExp(`^${escaped}$`) }) });
}

// addStep opens the "+" step picker on the last node (hovering first so the
// hover-revealed "+" is clickable on step nodes) and picks a step by label.
async function addStep(page: Page, label: string) {
  const last = page.locator(".react-flow__node").last();
  // Select the node first so its "+" is revealed (step nodes show it on hover or
  // selection; the trigger always shows it).
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, label).click();
}

// addRunContainer builds a run-container step via the trigger-first flow: place a
// manual trigger if the canvas is still empty, then add a run-container after the
// last node and fill its config. args bake into the template body (image does
// not), so distinct args mint distinct WorkflowTemplate versions.
async function addRunContainer(
  page: Page,
  opts: { image?: string; args?: string[] } = {},
) {
  const { image = "alpine:3.20", args = [] } = opts;
  if ((await page.locator(".wf-trigger-node").count()) === 0) {
    await startTrigger(page, "Manually");
    await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  }
  await addStep(page, "Container");
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill(image);
  for (let i = 0; i < args.length; i++) {
    await dialog.locator("#root_args__add").click();
    await dialog.locator(`#root_args_${i}`).fill(args[i]);
  }
  await dialog.getByRole("button", { name: "Add step" }).click();
}

test("an empty canvas offers both a trigger and a step start, not a palette wall", async ({ page }) => {
  await openBlank(page);
  const empty = page.locator(".canvas-empty");
  // A trigger is optional: both paths are offered from the blank canvas.
  await expect(empty.getByRole("button", { name: "Add a trigger" })).toBeVisible();
  await expect(empty.getByRole("button", { name: "Add a step" })).toBeVisible();
  // The palette wall is retired as the primary add mechanism.
  await expect(page.locator(".palette")).toHaveCount(0);
});

test("each empty-canvas button opens a picker holding only its own kind", async ({ page }) => {
  await openBlank(page);
  const empty = page.locator(".canvas-empty");
  const picker = page.locator(".node-picker");
  const groups = picker.locator(".node-picker-group");

  await empty.getByRole("button", { name: "Add a trigger" }).click();
  await expect(picker.getByRole("heading", { name: "Add a trigger" })).toBeVisible();
  await expect(picker.getByPlaceholder(/Search triggers/)).toBeVisible();
  await expect(groups).toHaveText(["Triggers"]);
  await expect(pickItem(page, "On a schedule")).toBeVisible();
  await expect(pickItem(page, "Container")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(picker).toHaveCount(0);

  await empty.getByRole("button", { name: "Add a step" }).click();
  await expect(picker.getByRole("heading", { name: "Add a step" })).toBeVisible();
  await expect(picker.getByPlaceholder(/Search steps/)).toBeVisible();
  await expect(groups.first()).toHaveText("Core");
  await expect(pickItem(page, "Container")).toBeVisible();
  await expect(picker.locator(".node-picker-group", { hasText: "Triggers" })).toHaveCount(0);
  await expect(pickItem(page, "On a schedule")).toHaveCount(0);
});

test("the step picker lists the seven Argo leaf types as Core, has no Custom group, and offers each git block exactly once", async ({ page }) => {
  await openBlank(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  const picker = page.locator(".node-picker");
  await expect(picker).toBeVisible();
  // Core = the seven native Argo leaf template types.
  for (const label of ["Container", "Script", "Resource", "HTTP", "Suspend", "ContainerSet", "Plugin"]) {
    await expect(pickItem(page, label)).toBeVisible();
  }
  for (const label of ["Git checkout", "Git commit & push"]) {
    // One row, the Core blueprint: no version badge, and the only copy with ports.
    const rows = pickerRow(page, label);
    await expect(rows).toHaveCount(1);
    await expect(rows.locator(".node-picker-badge")).toHaveCount(0);
  }
  await expect(picker.locator(".node-picker-group", { hasText: "Catalog" })).toBeVisible();
  // Built-in groups are Core / Catalog, in that order, with no Custom.
  // Dynamic user groups ("My Templates" / "Team Templates") only surface when the
  // backing DB has published templates and always trail the built-ins, so assert
  // the leading two rather than exact equality of the whole list.
  const groups = picker.locator(".node-picker-group");
  await expect(groups.nth(0)).toHaveText("Core");
  await expect(groups.nth(1)).toHaveText("Catalog");
  await expect(picker.locator(".node-picker-group", { hasText: "Custom" })).toHaveCount(0);
});

test("starting from a step (no trigger) compiles to a plain WorkflowTemplate", async ({ page }) => {
  await openBlank(page);
  // Jump straight to a step from the empty canvas, never adding a trigger.
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await expect(page.locator(".wf-trigger-node")).toHaveCount(0);
  // A no-trigger workflow compiles to a plain WorkflowTemplate, exactly as before.
  const code = await openYaml(page);
  await expect(code).toContainText("kind: WorkflowTemplate");
  await expect(code).not.toContainText("kind: CronWorkflow");
  await page.locator(".yaml-drawer-close").click();
});

test("the Triggers page is reachable on a fresh workflow (no save-first gate)", async ({ page }) => {
  await openBlank(page);
  // The Triggers tab opens with no saved workflow.
  await gearMenu(page, "Triggers");
  await expect(page.getByRole("heading", { level: 1, name: "Triggers" })).toBeVisible();
});

test("the Audit log gear item is hidden when not signed in", async ({ page }) => {
  // The audit route is unmounted with auth off, so the item is auth-gated on the
  // client (shown only when a user is present). With auth off (the e2e default)
  // the gear menu shows its standing items but not Audit log. Run history is the
  // first-class "Runs" button, not in this menu.
  await openBlank(page);
  // Runs is a standing top-bar button, not a gear item.
  await expect(page.locator(".tb-runs")).toBeVisible();
  await page.getByRole("button", { name: "Account menu" }).click();
  const menu = page.locator(".tb-dropdown");
  await expect(menu.getByRole("menuitem", { name: "Team settings" })).toHaveCount(0);
  await expect(menu.getByRole("menuitem", { name: "Settings" })).toBeVisible();
  await expect(menu.getByRole("menuitem", { name: "Audit log" })).toHaveCount(0);
});

test("a step can be added after the trigger via the picker", async ({ page }) => {
  await openBlank(page);
  await addRunContainer(page);
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  await expect(page.locator(".wf-node")).toHaveCount(1);
});

test("picking On a schedule places a trigger node and compiles to a CronWorkflow", async ({ page }) => {
  await openBlank(page);
  await startTrigger(page, "On a schedule");
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  // The trigger is auto-selected; its config panel takes the schedule.
  const panel = page.locator(".trigger-panel");
  await expect(panel).toBeVisible();
  await panel.locator(".trigger-cron-input").fill("0 * * * *");
  // A config-free step (approval) gives the CronWorkflow a task to run.
  await page.locator(".wf-trigger-node .wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
  // The live-compiled manifest is a CronWorkflow carrying the schedule. Argo v4
  // dropped the singular spec.schedule for the schedules[] list, so a lone cron
  // expression compiles under `schedules:` (see compiler/compile.go).
  const code = await openYaml(page);
  await expect(code).toContainText("kind: CronWorkflow");
  await expect(code).toContainText("schedules:");
  await expect(code).toContainText("0 * * * *");
  await page.locator(".yaml-drawer-close").click();
});

test("a CronWorkflow canvas swaps the primary CTA to Deploy schedule", async ({ page }) => {
  await openBlank(page);
  // Picking "On a schedule" makes the canvas a CronWorkflow (kind CronWorkflow).
  await startTrigger(page, "On a schedule");
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  await page.locator(".trigger-panel .trigger-cron-input").fill("0 * * * *");
  // A config-free step gives the CronWorkflow a task, so it compiles + saves.
  await page.locator(".wf-trigger-node .wf-node-add").click();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // The primary CTA is Deploy schedule (Run's cron-doc analogue), with one-shot
  // Run beside it.
  await expect(
    page.getByRole("button", { name: "Deploy schedule", exact: true }),
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "Run", exact: true })).toBeVisible();
});

// Deploying a schedule says where it deployed and can be taken back, and a
// refusal for the schedule's own cadence is not reworded as the month's limit.
test("a deployed schedule says where it is, can be taken back, and a refusal says why", async ({ page }) => {
  await mockOnlineConnector(page);
  await page.route("**/api/workflows/*/clusters", (route) => route.fulfill({ json: { clusters: [] } }));
  const deployment = {
    connectorId: "conn-d",
    connectorName: "prod-cluster",
    namespace: "argo",
    name: "every-hour",
    schedules: ["0 * * * *"],
    runsPerMonth: 720,
    installedAt: new Date().toISOString(),
  };
  let posts = 0;
  let deployed = false;
  let removed = false;
  await page.route("**/api/workflows/*/deploy-schedule", (route) => {
    const method = route.request().method();
    if (method === "POST") {
      posts += 1;
      if (posts === 1) {
        return route.fulfill({
          status: 500,
          json: { error: "the cluster would not take the schedule" },
        });
      }
      deployed = true;
      return route.fulfill({ json: { status: "deployed" } });
    }
    if (method === "DELETE") {
      removed = true;
      deployed = false;
      return route.fulfill({ json: { schedules: [{ ...deployment, outcome: "removed" }] } });
    }
    return route.fulfill({ json: { schedules: deployed ? [deployment] : [] } });
  });

  await openBlank(page);
  await startTrigger(page, "On a schedule");
  await page.locator(".trigger-panel .trigger-cron-input").fill("0 * * * *");
  await page.locator(".wf-trigger-node .wf-node-add").click();
  await pickItem(page, "Suspend").click();
  await waitSaved(page);

  const deploy = page.getByRole("button", { name: "Deploy schedule", exact: true });
  await deploy.click();
  const status = page.locator(".status");
  await expect(status).toContainText("the cluster would not take the schedule");
  await expect(status).not.toContainText("limit for this month");

  await deploy.click();
  await expect(status).toContainText("Schedule deployed to prod-cluster, namespace argo.");
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(page.locator(".tb-deployed")).toHaveText("Deployed to prod-cluster (argo)");
  await page.getByRole("menuitem", { name: "Remove schedule" }).click();
  await answerConfirm(page, "Remove schedule");
  await expect(status).toContainText("Schedule removed from prod-cluster (argo).");
  expect(removed).toBe(true);

  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Remove schedule" })).toHaveCount(0);
  await page.keyboard.press("Escape");
});

// A minted vN is a WorkflowTemplate version and no pin can quote one.
test("minted WorkflowTemplate versions are history on the Info tab, and nothing offers them as a pin", async ({ page }) => {
  await openBlank(page);
  // Two run-container nodes with different args have different template bodies,
  // so a registry compile mints run-container-v1 and run-container-v2.
  await addRunContainer(page, { image: "alpine:1", args: ["one"] });
  await addRunContainer(page, { image: "alpine:2", args: ["two"] });
  await expect(page.locator(".wf-node")).toHaveCount(2);

  // The Split into templates view (in the full editor, reached
  // from the YAML slide-out) runs a registry compile, minting the versions and
  // refreshing node types.
  await openYaml(page);
  await page.locator(".yaml-drawer-editor").click();
  const code = page.locator(".modal.code");
  await expect(code).toBeVisible();
  await code.getByRole("button", { name: "Split into WorkflowTemplates (read-only)" }).click();
  await expect(code).toContainText("kind: WorkflowTemplate");
  await code.getByRole("button", { name: "Close" }).click();

  // Target a step node (.wf-node) so the click doesn't land on the entry trigger.
  await page.locator(".wf-node").first().click();
  await openSection(page, /^About this step$/);
  const info = page.locator(".node-info");
  // Nothing to pick from, then both minted versions listed as the export record they are.
  await expect(info.locator(".node-info-published")).toBeVisible();
  await expect(page.locator("#node-version")).toHaveCount(0);
  await expect(info.locator("select")).toHaveCount(0);
  await expect(info.locator(".node-info-published")).toContainText("v1, v2");
  // The other namespace, named apart from it: this is what a pin quotes.
  await expect(info.locator(".node-info-version")).toContainText("v1.0.0");
  await expect(page.locator(".wf-node-version")).toHaveCount(0);

  // The claim the badge assertion never made: the tab leaves no node the compiler refuses.
  await openSection(page, /^YAML$/);
  const compiled = page.locator(".yaml-preview .cm-content");
  // Named after the step's label, where the split view keeps the step type's name.
  await expect(compiled).toContainText("name: container");
  await expect(compiled).toContainText("container:");
  await expect(page.locator(".yaml-error")).toHaveCount(0);

  // The workspace still lists the published template with both its versions.
  await wfMenu(page, "WorkflowTemplates");
  const ws = page.locator(".modal.workspace");
  await expect(ws).toContainText("run-container");
  await expect(ws).toContainText("2 versions");
});

// The pin that does compile, written into a saved document as an API caller writes it.
test("a node pinned to a node type version shows the badge and still compiles", async ({ page }) => {
  const tag = `pinned-${Date.now()}`;
  const created = await page.request.post("/api/workflows", {
    data: {
      name: tag,
      nodes: [
        {
          id: "n1",
          typeId: "run-container",
          nodeVersion: "1.0.0",
          config: { image: "alpine:3.20" },
        },
      ],
      edges: [],
    },
  });
  expect(created.ok()).toBe(true);

  await openBlank(page);
  await wfMenu(page, "Workflows");
  await page.locator(".ws-item").filter({ hasText: tag }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(tag);

  const badge = page.locator(".wf-node-version");
  await expect(badge).toHaveText("v1.0.0");
  await expect(badge).toHaveAttribute("title", "Pinned to step type version 1.0.0");

  await page.locator(".wf-node").first().click();
  await openSection(page, /^YAML$/);
  const compiled = page.locator(".yaml-preview .cm-content");
  // A document written without a label names its template after the step's id.
  await expect(compiled).toContainText("name: n1");
  await expect(compiled).toContainText("container:");
  await expect(page.locator(".yaml-error")).toHaveCount(0);
});

test("the Templates workspace opens and closes", async ({ page }) => {
  await openBlank(page);
  await wfMenu(page, "WorkflowTemplates");
  const modal = page.locator(".modal.workspace");
  await expect(modal).toBeVisible();
  await expect(modal).toContainText("Templates");
  // Either the empty state or a list of published templates renders (the store
  // is shared across the run, so don't assume it's empty here).
  await expect(
    modal.locator(".empty, .workspace-list").first(),
  ).toBeVisible();
  await modal.getByRole("button", { name: "Close" }).click();
  await expect(modal).toHaveCount(0);
});

test("New button clears the canvas", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  await expect(page.locator(".react-flow__node")).toHaveCount(1);

  await wfMenu(page, "New");
  // The canvas is not cleared until the confirm panel is answered.
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await answerConfirm(page, "Start new");

  await expect(page.locator(".react-flow__node")).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue("Untitled workflow");
});

test("Run is always the primary action; YAML sits beside it", async ({ page }) => {
  await openBlank(page);
  // Run is the app's core verb, so it is always the visible primary CTA (with no
  // connector, clicking it opens the connect-to-run flow).
  await expect(page.getByRole("button", { name: "Run", exact: true })).toBeVisible();
  // YAML is its own button beside Run, and there is no caret.
  await expect(page.getByRole("button", { name: "YAML", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "More actions" })).toHaveCount(0);
  // The old standing peers are gone from the top bar.
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "View YAML" })).toHaveCount(0);
});

test("a disabled Run says why it's off, then enables once the workflow saves", async ({ page }) => {
  await openBlank(page);
  // Empty, unsaved canvas: Run has no workflow to run yet, so it is disabled, but
  // it must say so on the button and not sit silently dead.
  // On an empty canvas the reason is the step, not the save: autosave refuses a
  // root with no nodes, so "save first" would name something the reader cannot do.
  const run = page.locator(".tb-cta-main");
  // The reason is a visible line tied to the button with aria-describedby (a title
  // never shows on touch or keyboard), so it is read off that line on focus.
  await expect(run).toHaveAttribute("aria-disabled", "true");
  await run.focus();
  await expect(page.locator("#run-gate-reason")).toHaveText("Add a step to run this");
  // Test shares the same gate and the same reason.
  const testBtn = page.locator(".tb-test");
  await expect(testBtn).toHaveAttribute("aria-disabled", "true");
  await testBtn.focus();
  await expect(page.locator("#run-gate-reason")).toHaveText("Add a step to run this");

  // Build + name a workflow; once autosave mints an id both enable and drop the
  // explanation (nothing is blocking the run any more).
  await addRunContainer(page);
  await page.locator(".name-input").fill(`fix1-${Date.now()}`);
  await waitSaved(page);
  await expect(run).toBeEnabled();
  expect(await run.getAttribute("aria-describedby")).toBeNull();
  await expect(testBtn).toBeEnabled();
});

test("a step missing a required field blocks Run and names the offending step (finding 3)", async ({ page }) => {
  await openBlank(page);
  // A structurally fine container step whose image the author later clears: the
  // schema-required-field check names the step at once, and the server's compile
  // error for the empty image arrives after it.
  await addRunContainer(page, { image: "alpine:3.20" });
  await page.locator(".name-input").fill(`fix3-${Date.now()}`);
  await waitSaved(page);
  const run = page.locator(".tb-cta-main");
  await expect(run).toBeEnabled();
  // A complete workflow shows no validity marker.
  await expect(page.locator(".canvas-validity")).toHaveCount(0);

  // Hold compiles so the checks up to the release run before any compile error.
  let releaseCompile!: () => void;
  const compileHeld = new Promise<void>((resolve) => (releaseCompile = resolve));
  await page.route("**/api/compile**", async (route) => {
    await compileHeld;
    await route.continue();
  });

  // Clear the required image via the Inspector config form.
  await page.locator(".react-flow__node").last().click();
  const cfg = page.locator("#sec-config");
  await expect(cfg).toBeVisible();
  await cfg.locator("#root_image").fill("");

  // The inline validity pill flags the workflow as broken.
  const pill = page.locator(".canvas-validity");
  await expect(pill).toBeVisible();
  await expect(pill).toContainText("This workflow has an error");

  // Asking about the error explains it without claiming a run was tried.
  await pill.click();
  await expect(page.locator(".run-error-banner strong")).toHaveText("What needs fixing");
  await expect(page.locator(".wf-node.wf-node-blocked")).toHaveCount(1);

  // Run is blocked BEFORE any connector prompt, and the banner names the step +
  // field instead of a connect-cluster modal.
  await run.click();
  const banner = page.locator(".run-error-banner");
  await expect(banner).toBeVisible();
  await expect(banner.locator("strong")).toHaveText("Can't run this workflow yet");
  await expect(banner.locator(".run-error-msg")).toContainText("Add image to the");
  // No connect-cluster modal opened: validation short-circuited before it.
  await expect(page.locator(".modal")).toHaveCount(0);

  // The error also lands on the offending node's card, not only in the top
  // banner, so on a big canvas the broken step is obvious without hunting for the
  // step the banner named.
  const blockedNode = page.locator(".wf-node.wf-node-blocked");
  await expect(blockedNode).toHaveCount(1);
  await expect(blockedNode.locator(".wf-node-error")).toContainText("Add image");

  // The compile error arrives: the step stays marked, also after Run is clicked
  // again. The banner showing the server's message proves the page has it.
  releaseCompile();
  await expect(async () => {
    await run.click();
    await expect(banner.locator(".run-error-msg")).toContainText("image is required", { timeout: 1000 });
  }).toPass();
  await expect(blockedNode).toHaveCount(1);
  await expect(blockedNode.locator(".wf-node-error")).toContainText("Add image");

  // The banner still offers the way to the step, and it selects it and pans there.
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  await expect(page.locator(".react-flow__node.selected")).toHaveCount(0);
  const pane = (await page.locator(".react-flow__pane").boundingBox())!;
  await page.mouse.move(pane.x + 12, pane.y + pane.height - 12);
  await page.mouse.down();
  await page.mouse.move(pane.x + 12, pane.y + pane.height - 3012, { steps: 5 });
  await page.mouse.up();
  await expect(blockedNode).not.toBeInViewport();
  await banner.getByRole("button", { name: "Show step" }).click();
  await expect(blockedNode).toBeInViewport();
  await expect(page.locator(".react-flow__node.selected .wf-node-blocked")).toHaveCount(1);

  // Filling the image back in clears the validity error: the pill and the
  // validity-origin banner both retract on their own, with no manual dismiss
  // needed. The node-card badge retracts with them.
  await cfg.locator("#root_image").fill("alpine:3.20");
  await expect(page.locator(".canvas-validity")).toHaveCount(0);
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
  await expect(page.locator(".wf-node.wf-node-blocked")).toHaveCount(0);
});

test("refilling a required field auto-clears BOTH the validity pill and the run-error banner (punch-list-5 Fix 1)", async ({ page }) => {
  await openBlank(page);
  await addRunContainer(page, { image: "alpine:3.20" });
  await page.locator(".name-input").fill(`fix1-${Date.now()}`);
  await waitSaved(page);

  // Clear the required image → the validity pill appears.
  await page.locator(".react-flow__node").last().click();
  const cfg = page.locator("#sec-config");
  await expect(cfg).toBeVisible();
  await cfg.locator("#root_image").fill("");
  await expect(page.locator(".canvas-validity")).toBeVisible();

  // Clicking Run raises the "Can't run this workflow yet" banner (validity origin).
  await page.locator(".tb-cta-main").click();
  const banner = page.locator(".run-error-banner");
  await expect(banner).toBeVisible();
  await expect(banner).toContainText("run this workflow yet");

  // Refill the image without touching the banner's × dismiss. Both the pill and
  // the banner must retract on their own once the workflow is valid again, and
  // the banner must not stay stuck showing a stale validity message.
  await cfg.locator("#root_image").fill("alpine:3.20");
  await expect(page.locator(".canvas-validity")).toHaveCount(0);
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
});

test("autosave persists a workflow to the workspace without a Save click", async ({ page }) => {
  const tag = `auto-${Date.now()}`;
  await openBlank(page);
  // A single step makes the workflow compilable; there is no Save button to click.
  await addRunContainer(page);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await page.locator(".name-input").fill(tag);

  // The autosave indicator settles on "Saved" once the debounced save lands.
  await waitSaved(page);

  // It reached the server create path, so it shows up in the workspace list.
  await wfMenu(page, "Workflows");
  await expect(
    page.locator(".ws-item").filter({ hasText: tag }),
  ).toHaveCount(1);

  // Cleanup.
  await rowAction(page, tag, "Delete");
  await answerConfirm(page, "Delete");
});

test('conditional steps render an "only when" condition chip on the node', async ({ page }) => {
  await openBlank(page);
  // Named outright: "conditional" only ever reached Coinflip through its description.
  await loadExample(page, "Coinflip", true);
  const guards = page.locator(".wf-node-when");
  await expect(guards.first()).toBeVisible();
  // The chip reads in plain language ("only when …"), not raw "when:".
  await expect(guards.first()).toContainText("only when");
});

test('a node with a loop shows the "for each" badge on the canvas', async ({ page }) => {
  await openBlank(page);
  // Start straight from a config-free step so the node is a typed canvas node.
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Suspend").click();
  await expect(page.locator(".wf-node")).toHaveCount(1);

  // Turn on a per-item loop from the Repeat section of the inspector.
  await page.locator(".wf-node").first().click();
  await openSection(page, /^Run this once per item/);
  await page.locator(".foreach-select").selectOption("withItems");
  await page.locator("textarea.foreach-items").fill("dev\nstaging\nprod");

  // The canvas node carries the "for each" loop badge summarizing the items.
  const badge = page.locator(".wf-node-loop");
  await expect(badge).toBeVisible();
  await expect(badge).toContainText("for each");
  await expect(badge).toContainText("3 items");
});

test("raw-template nodes show a readable identity, not a generic box", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  // recursive-for-loop's `loop` entrypoint stays a raw `steps` template (its
  // recursion cannot be flattened), so it imports as a raw node, unlike a nested
  // DAG/Steps template, which imports as an editable subflow node.
  await expect(page.locator(".wf-node-title", { hasText: "recurse" }).first()).toBeVisible();
  await expect(page.locator(".wf-node-type", { hasText: "loop · steps" }).first()).toBeVisible();
});

test("DAG tasks sharing one template are told apart by their task names", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "DAG Diamond", true);
  for (const task of ["A", "B", "C", "D"]) {
    await expect(
      page.locator(".wf-node-title", { hasText: new RegExp(`^${task}$`) }),
    ).toHaveCount(1);
  }
  await expect(page.locator(".wf-node-type", { hasText: "echo · container" })).toHaveCount(4);
});

test("an imported container node shows its step name, not the generic type", async ({ page }) => {
  await openBlank(page);
  // hello-world decompiles to a single typed container node. Typed nodes carry no
  // explicit name, so the canvas falls back to the node's semantic id (its
  // step/template name) and not the "Imported container" type label.
  await loadExample(page, "hello world");
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await expect(page.locator(".wf-node-name")).toHaveText("hello-world");
  await expect(page.locator(".wf-node-name", { hasText: "Imported container" })).toHaveCount(0);
});

test("loading an example onto an empty canvas doesn't fire a discard confirm", async ({ page }) => {
  await openBlank(page);
  await expect(page.locator(".react-flow__node")).toHaveCount(0);

  await loadExample(page, "hello world");
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  // There was nothing to discard, so no confirm panel should have appeared.
  await expect(page.locator(".confirm-dialog")).toHaveCount(0);
});

test("an imported artifact-passing workflow renders the data edge between its raw nodes", async ({ page }) => {
  await openBlank(page);
  // artifact-passing decompiles to two raw-template nodes joined by a single
  // data edge (generate-artifact.hello-art -> consume-artifact.message). React
  // Flow only draws an edge when both handles exist on the nodes, so this proves
  // the raw nodes expose the synthesized ports the edge references.
  await loadExample(page, "artifact passing");
  await expect(page.locator(".react-flow__node")).toHaveCount(2);
  await expect(page.locator(".react-flow__edge")).toHaveCount(1);
});

test("a raw-template node's inspector shows its verbatim template as editable YAML", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  // The Advanced (raw) section holds the verbatim template in a YAML editor.
  const raw = page.locator("#sec-raw");
  await raw.scrollIntoViewIfNeeded();
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  const editor = raw.locator(".insp-raw-editor .cm-content");
  await expect(editor).toBeVisible();
  // YAML, not JSON: a steps template renders `steps:` and `name:` without the
  // JSON object braces/quotes a JSON.stringify would produce.
  await expect(editor).toContainText("steps:");
  await expect(editor).not.toContainText('"name"');
});

test("a raw container node's quick-edit controls patch the verbatim manifest", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "custom metrics");
  // custom-metrics flattens into raw container nodes (random-int, flakey).
  await page.locator(".react-flow__node").first().click();
  const quick = page.locator("#sec-raw-container");
  await expect(quick).toBeVisible();
  const image = quick.getByLabel("Image", { exact: true });
  await expect(image).not.toHaveValue(""); // pre-filled from the imported template
  await image.fill("alpine:edited");
  // A CPU request typed into the Resources grid patches container.resources.
  await quick.getByLabel("CPU request").fill("250m");
  // The image pull policy dropdown patches container.imagePullPolicy.
  await quick.getByLabel("Image pull policy").selectOption("Always");
  // The coverage badge reports uncovered keys as a meter ("covered/total visual
  // · N raw") or "all typed" when nothing is left raw, never a bare key count.
  await expect(
    page.locator(".insp-raw-meter, .insp-raw-badge").first(),
  ).toHaveText(/raw|typed/);
  // All three patches land in the node's verbatim (raw) manifest.
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  const rawText = raw.locator(".insp-raw-editor .cm-content");
  await expect(rawText).toContainText("alpine:edited");
  await expect(rawText).toContainText("250m");
  await expect(rawText).toContainText("imagePullPolicy: Always");
});

test("a raw pod node's Pod scheduling overlay lifts serviceAccountName out of raw", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "Custom Prometheus Metrics", true);
  // random-int is a raw container node that still carries an uncovered key
  // (outputs), so its Advanced (raw) header shows the coverage meter.
  await page.locator(".react-flow__node", { hasText: "random-int" }).first().click();
  const meter = page.locator(".insp-raw-meter").first();
  await expect(meter).toBeVisible();
  const covered = async () =>
    Number(((await meter.textContent()) ?? "").match(/(\d+)\/(\d+)/)?.[1]);
  const before = await covered();

  // Set a service account through the Pod scheduling overlay (collapsed by
  // default). serviceAccountName is a covered field, so the visual count climbs
  // by one and the raw surface shrinks toward fully typed.
  const sched = page.locator("#sec-raw-scheduling");
  await sched.scrollIntoViewIfNeeded();
  await sched.getByRole("button", { name: /Pod scheduling/ }).click();
  await sched.locator("input").fill("ci-runner");
  await expect.poll(covered).toBe(before + 1);

  // The value patches the node's verbatim manifest and round-trips: reselecting
  // the node reads serviceAccountName back out of the stored template into the
  // same overlay (the section stays expanded across selections).
  await page.locator(".react-flow__node", { hasText: "flakey" }).first().click();
  await page.locator(".react-flow__node", { hasText: "random-int" }).first().click();
  await expect(sched.locator("input")).toHaveValue("ci-runner");
});

// `large` carries a pod budget and a sidecar, which is what stops it typing; `pause` runs no pod at all.
const POD_BUDGET_WF = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: pod-budget
spec:
  entrypoint: main
  podResources:
    limits:
      memory: 512Mi
  templates:
  - name: main
    steps:
    - - name: large
        template: large
    - - name: pause
        template: pause
  - name: large
    podResources:
      limits:
        cpu: "2"
        memory: 1Gi
    container:
      image: busybox
      command: [sh, -c]
      args: ["sleep 5"]
    sidecars:
    - name: helper
      image: busybox
  - name: pause
    metadata:
      labels:
        team: platform
    suspend: {}
`;

test("a multi-container imported step keeps its pod budget as a form field", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, POD_BUDGET_WF);
  await page.locator(".react-flow__node", { hasText: "large" }).first().click();

  const budget = page.locator("#sec-raw-podresources");
  await budget.scrollIntoViewIfNeeded();
  await budget.getByRole("button", { name: /Pod resources/ }).click();
  // Read out of the imported template, so the budget is not left to the YAML blob.
  await expect(budget.getByLabel("CPU limit")).toHaveValue("2");
  await expect(budget.getByLabel("Memory limit")).toHaveValue("1Gi");

  // The budget is a covered key, so emptying it costs the meter exactly one control.
  const meter = page.locator(".insp-raw-meter").first();
  const covered = async () =>
    Number(((await meter.textContent()) ?? "").match(/(\d+)\/(\d+)/)?.[1]);
  const before = await covered();
  await budget.getByLabel("CPU limit").fill("");
  await budget.getByLabel("Memory limit").fill("");
  await expect.poll(covered).toBe(before - 1);
});

test("editing a multi-container step's pod budget writes it back once", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, POD_BUDGET_WF);
  await page.locator(".react-flow__node", { hasText: "large" }).first().click();

  const budget = page.locator("#sec-raw-podresources");
  await budget.scrollIntoViewIfNeeded();
  await budget.getByRole("button", { name: /Pod resources/ }).click();
  await budget.getByLabel("Memory limit").fill("2Gi");

  await openYaml(page);
  await expect.poll(() => yamlDoc(page)).toContain("memory: 2Gi");
  const doc = await yamlDoc(page);
  // The workflow's own budget and the step's, and no third copy of either.
  expect(doc.match(/^\s*podResources:$/gm)?.length).toBe(2);
  // The quantity the edit never touched survives; the one it replaced is gone.
  expect(doc).toContain('cpu: "2"');
  expect(doc).not.toContain("memory: 1Gi");
});

test("an imported step that runs no pod shows no budget", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, POD_BUDGET_WF);
  await page.locator(".react-flow__node", { hasText: "pause" }).first().click();
  // It is a raw node like `large`, so the absent section is about the pod, not the typing.
  await expect(page.locator("#sec-raw")).toHaveCount(1);
  await expect(page.locator("#sec-raw-podresources")).toHaveCount(0);
});

test("an imported script template exposes its source and image", async ({ page }) => {
  await openBlank(page);
  // coinflip's flip-coin step is an inline python script; it imports as a
  // typed script node whose source and image are editable form fields.
  await loadExample(page, "Coinflip", true);
  await page
    .locator(".react-flow__node")
    .filter({ has: page.locator(".wf-node-type", { hasText: /^script$/ }) })
    .first()
    .click();
  const cfg = page.locator("#sec-config");
  await expect(cfg).toBeVisible();
  // The script body is pre-filled from the imported template's source.
  await expect(cfg.locator("#root_source")).toHaveValue(/random/);
  // The container image the script runs in is exposed too.
  await expect(cfg.locator("#root_image")).toHaveValue("python:alpine3.6");
});

test("a sub-workflow node opens as a nested canvas", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "DAG Diamond of Steps", true);
  // dag-diamond-steps' echo-thrice steps template imports as an editable subflow
  // node: a card with a "steps inside" hint and an Open affordance, not a raw
  // read-only blob.
  const node = page
    .locator(".react-flow__node", { hasText: "echo-thrice" })
    .first();
  await expect(node.locator(".wf-node-type")).toContainText("subflow");
  await expect(node.locator(".wf-node-sub-count")).toContainText("step");
  // Opening drills into the nested graph: a breadcrumb appears and the inner
  // canvas shows the child steps as their own editable nodes.
  await node.locator(".wf-node-sub-open").click();
  await expect(page.locator(".drill-crumbs")).toBeVisible();
  await expect(page.locator(".drill-crumb-item")).toHaveCount(1);
  // The inner `echo` step renders as a real node carrying its withItems loop.
  const inner = page
    .locator(".react-flow__node")
    .filter({ has: page.locator(".wf-node-loop") })
    .first();
  await expect(inner).toBeVisible();
  await expect(inner.locator(".wf-node-loop")).toContainText("for each");
  // The breadcrumb root pops back out to the parent canvas.
  await page.locator(".drill-crumbs .drill-crumb").first().click();
  await expect(page.locator(".drill-crumbs")).toHaveCount(0);
});

test("double-clicking a sub-workflow node drills in", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "DAG Diamond of Steps", true);
  await page
    .locator(".react-flow__node", { hasText: "echo-thrice" })
    .first()
    .dblclick();
  await expect(page.locator(".drill-crumbs")).toBeVisible();
});

test("drills recursively into a nested sub-workflow", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  // The `loop` steps template is imported as a raw node; its `continue` step
  // runs `loop` again, so the drill-in can recurse.
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  const steps = page.locator("#sec-raw-children");
  await expect(steps).toBeVisible();
  await steps.getByRole("button", { name: /Open as canvas/ }).click();
  const modal = page.locator(".subflow-modal");
  await expect(modal).toBeVisible();
  // The `continue` child runs `loop`, so its node is flagged drillable.
  const contNode = modal
    .locator(".react-flow__node", { hasText: "continue" })
    .first();
  await expect(contNode.locator(".subflow-node.is-drillable")).toBeVisible();
  // Selecting it offers a drill-in.
  await contNode.click();
  const drill = modal.getByRole("button", { name: /Open loop/ });
  await expect(drill).toBeVisible();
  await drill.click();
  // The breadcrumb has two levels.
  await expect(modal.locator(".subflow-crumb-item")).toHaveCount(2);
});

test("edits a child's arguments in the drill-in canvas", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  await page
    .locator("#sec-raw-children")
    .getByRole("button", { name: /Open as canvas/ })
    .click();
  const modal = page.locator(".subflow-modal");
  // The iterate-counter step passes parameter arguments to its template.
  await modal
    .locator(".react-flow__node", { hasText: "iterate-counter" })
    .first()
    .click();
  const arg = modal.locator(".subflow-arg input").first();
  await expect(arg).toBeVisible();
  await arg.fill("7");
  await expect(arg).toHaveValue("7");
});

test("the drill-in shows a child's loop", async ({ page }) => {
  await openBlank(page);
  // parallelism-nested's seq-worker steps template imports as a subflow node; its
  // seq-step child loops via withParam, so drilling in surfaces the loop on the
  // inner node's card.
  await loadExample(page, "Nested Parallelism", true);
  await page
    .locator(".react-flow__node", { hasText: "seq-worker" })
    .first()
    .locator(".wf-node-sub-open")
    .click();
  await expect(page.locator(".drill-crumbs")).toBeVisible();
  const inner = page
    .locator(".react-flow__node")
    .filter({ has: page.locator(".wf-node-loop") })
    .first();
  // The withParam fan-out reads as a "for each" badge pre-filled from seq-list.
  await expect(inner.locator(".wf-node-loop")).toContainText("for each");
  await expect(inner.locator(".wf-node-loop")).toContainText(
    "inputs.parameters.seq-list",
  );
});

test("a raw sub-workflow node lists its steps", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "recursive for loop");
  // recursive-for-loop's `loop` template imports as a raw steps node; its child
  // steps show in the structure overlay.
  await page.locator(".react-flow__node", { hasText: "loop" }).first().click();
  const steps = page.locator("#sec-raw-children");
  await expect(steps).toBeVisible();
  const row = steps.locator(".raw-child-row").first();
  await expect(row).toBeVisible();
  // Toggling continue-on-fail patches the child's continueOn into the manifest.
  await row.locator('input[type="checkbox"]').check();
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  await expect(raw.locator(".insp-raw-editor .cm-content")).toContainText(
    "continueOn",
  );
});

test("an imported resource template exposes its action and preserves its owner reference", async ({ page }) => {
  await openBlank(page);
  // k8s-owner-reference's single resource-leaf entrypoint imports as a typed
  // resource node: action and manifest are editable form fields, and the
  // setOwnerReference the source carries round-trips into the compiled manifest.
  await loadExample(page, "Owner Reference", true);
  await page
    .locator(".react-flow__node")
    .filter({ has: page.locator(".wf-node-type", { hasText: /^resource$/ }) })
    .first()
    .click();
  const cfg = page.locator("#sec-config");
  await expect(cfg).toBeVisible();
  // The resource action is pre-filled from the imported template.
  await expect(cfg.locator("#root_action")).toHaveValue("create");
  // setOwnerReference from the source survives to the compiled manifest.
  await openYaml(page);
  await expect.poll(() => yamlDoc(page)).toContain("setOwnerReference: true");
});

test("an imported resource template preserves its kubectl flags", async ({ page }) => {
  await openBlank(page);
  // resource-flags' create-route-without-validation leaf has flags [--validate=false].
  // Both leaves import as typed resource nodes; the flag is not a form
  // control but round-trips into the compiled manifest.
  await loadExample(page, "Resource Flags", true);
  await expect(
    page.locator(".wf-node-type", { hasText: /^resource$/ }).first(),
  ).toBeVisible();
  await openYaml(page);
  await expect.poll(() => yamlDoc(page)).toContain("flags:");
  expect(await yamlDoc(page)).toContain("--validate=false");
});

test("a raw node exposes its pod labels and annotations", async ({ page }) => {
  await openBlank(page);
  // pod-metadata's print-message leaf carries metadata labels + annotations.
  await loadExample(page, "pod metadata");
  await page
    .locator(".react-flow__node", { hasText: "print-message" })
    .first()
    .click();
  const meta = await secOpen(page, "#sec-raw-podmeta");
  await expect(meta).toBeVisible();
  // Annotations renders the same widget, so pick Labels by name, not position.
  await expect(
    meta
      .locator(".settings-field")
      .filter({ hasText: "Labels" })
      .locator(".params-value")
      .first(),
  ).toHaveValue("print-message");
});

test("a raw node exposes its daemon flag", async ({ page }) => {
  await openBlank(page);
  // daemon-nginx's nginx-server is a daemon template (has an unmodeled readinessProbe).
  await loadExample(page, "daemon nginx");
  await page
    .locator(".react-flow__node", { hasText: "nginx-server" })
    .first()
    .click();
  const dm = await secOpen(page, "#sec-raw-daemon");
  await expect(dm).toBeVisible();
  await expect(dm.locator('input[type="checkbox"]')).toBeChecked();
});

test("a raw node exposes its synchronization mutex", async ({ page }) => {
  await openBlank(page);
  // synchronization-mutex-tmpl-level's acquire-lock orphan holds mutex 'welcome'.
  await loadExample(page, "Mutex (Template)", true);
  await page
    .locator(".react-flow__node", { hasText: "acquire-lock" })
    .first()
    .click();
  const sync = await secOpen(page, "#sec-raw-sync");
  await expect(sync).toBeVisible();
  await expect(sync.getByLabel("Mutex")).toHaveValue("welcome");
});

test("a raw node exposes its memoize cache", async ({ page }) => {
  await openBlank(page);
  // memoize-simple's world-to-file leaf memoizes with key cache-key, maxAge 10s.
  await loadExample(page, "Memoization", true);
  await page.locator(".react-flow__node").first().click();
  const memo = await secOpen(page, "#sec-raw-memoize");
  await expect(memo).toBeVisible();
  await expect(memo.getByLabel("Key", { exact: true })).toHaveValue("cache-key");
  await expect(memo.getByLabel("Max age")).toHaveValue("10s");
});

test("a raw node exposes its prometheus metrics", async ({ page }) => {
  await openBlank(page);
  // custom-metrics' random-int leaf declares a prometheus histogram metric.
  await loadExample(page, "Custom Prometheus Metrics", true);
  await page
    .locator(".react-flow__node", { hasText: "random-int" })
    .first()
    .click();
  const met = await secOpen(page, "#sec-raw-metrics");
  await expect(met).toBeVisible();
  // Two metrics here: index the metric blocks, then name the field inside one.
  await expect(
    met.locator(".insp-substore").first().getByLabel("Name", { exact: true }),
  ).toHaveValue("random_int_step_histogram");
});

test("a raw node exposes its sidecars", async ({ page }) => {
  await openBlank(page);
  // sidecar's single container-leaf entrypoint carries a sidecars list (influxdb).
  await loadExample(page, "Sidecar", true);
  await page.locator(".react-flow__node").first().click();
  const sec = page.locator("#sec-raw-sidecars");
  await expect(sec).toBeVisible();
  await expect(sec.locator(".raw-child-when").first()).toHaveValue(/influxdb/);
});

test("a raw node exposes its init containers", async ({ page }) => {
  await openBlank(page);
  // init-container's leaf entrypoint carries an initContainers list.
  await loadExample(page, "init container");
  await page.locator(".react-flow__node").first().click();
  const sec = page.locator("#sec-raw-initcontainers");
  await expect(sec).toBeVisible();
  await expect(sec.locator(".raw-child-row").first()).toBeVisible();
});

test("a raw node exposes its pod spec patch", async ({ page }) => {
  await openBlank(page);
  // pod-spec-patch's single container-leaf entrypoint carries a podSpecPatch string.
  await loadExample(page, "pod spec patch");
  await page.locator(".react-flow__node").first().click();
  const patch = await secOpen(page, "#sec-raw-podspecpatch");
  await expect(patch).toBeVisible();
  // The imported patch JSON is shown in the editor.
  await expect(patch.locator(".cm-content").first()).toContainText("containers");
});

test("a raw node exposes its node selector", async ({ page }) => {
  await openBlank(page);
  // hello-windows' single container-leaf entrypoint has nodeSelector kubernetes.io/os=windows.
  await loadExample(page, "hello windows");
  await page.locator(".react-flow__node").first().click();
  const place = await secOpen(page, "#sec-raw-nodeselector");
  await expect(place).toBeVisible();
  await expect(place.locator(".params-value").first()).toHaveValue("windows");
});

test("a raw node exposes its output parameter path", async ({ page }) => {
  await openBlank(page);
  // output-parameter's hello-world-to-file leaf emits hello-param from a file path.
  await loadExample(page, "output parameter");
  await page
    .locator(".react-flow__node", { hasText: "hello-world-to-file" })
    .first()
    .click();
  const out = await secOpen(page, "#sec-raw-outputs");
  await expect(out).toBeVisible();
  // The imported path is pre-filled and editable.
  const pathInput = out
    .locator(".raw-child-row")
    .filter({ hasText: "hello-param" })
    .locator(".raw-child-when");
  await expect(pathInput).toHaveValue("/tmp/hello_world.txt");
  await pathInput.fill("/tmp/edited.txt");
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  await expect(raw.locator(".insp-raw-editor .cm-content")).toContainText(
    "/tmp/edited.txt",
  );
});

test("a raw node exposes its execution limits", async ({ page }) => {
  await openBlank(page);
  // timeouts-step's sleep leaf carries activeDeadlineSeconds 10.
  await loadExample(page, "Step Deadline", true);
  await page.locator(".react-flow__node").first().click();
  const exec = await secOpen(page, "#sec-raw-exec");
  await expect(exec).toBeVisible();
  // The imported deadline is pre-filled; changing it patches the manifest.
  const deadline = exec.getByLabel("Active deadline (seconds)");
  await expect(deadline).toHaveValue("10");
  await deadline.fill("45");
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  await expect(raw.locator(".insp-raw-editor .cm-content")).toContainText(
    "activeDeadlineSeconds: 45",
  );
});

test("a raw node's retry overlay covers limit, policy, backoff and expression", async ({ page }) => {
  await openBlank(page);
  // retry-script's single script-leaf entrypoint carries retryStrategy.limit "10".
  await loadExample(page, "retry script");
  await page.locator(".react-flow__node").first().click();
  const retry = await secOpen(page, "#sec-raw-retry");
  await expect(retry).toBeVisible();
  // The imported limit is pre-filled.
  await expect(retry.getByLabel("Limit", { exact: true })).toHaveValue("10");
  // Choosing a policy patches retryStrategy.retryPolicy into the manifest.
  await retry.locator("select").selectOption("Always");
  // The overlay lifts the nested backoff (duration/factor) and expression
  // out of raw YAML: editing them here patches the verbatim retryStrategy so the
  // whole key round-trips through typed controls instead of the blob.
  await retry.getByPlaceholder("e.g. 10s or 1m").fill("15s");
  await retry.getByPlaceholder("e.g. 2").fill("3");
  await retry
    .getByPlaceholder(/lastRetry/)
    .fill("lastRetry.status == 'Failed'");
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  const rawText = raw.locator(".insp-raw-editor .cm-content");
  await expect(rawText).toContainText("retryPolicy: Always");
  await expect(rawText).toContainText("duration: 15s");
  await expect(rawText).toContainText("factor: 3");
  await expect(rawText).toContainText("lastRetry.status");
});

test("a raw suspend node exposes its duration", async ({ page }) => {
  await openBlank(page);
  // suspend-template's delay step is a suspend template with duration "20".
  await loadExample(page, "Suspend / Approval", true);
  await page.locator(".react-flow__node", { hasText: "delay" }).first().click();
  const susp = page.locator("#sec-raw-suspend");
  await expect(susp).toBeVisible();
  await expect(susp.locator("input")).toHaveValue("20");
});

test("an imported data template exposes its transformation expressions", async ({ page }) => {
  await openBlank(page);
  // data-transformations' list-log-files leaf imports as a typed data node,
  // so its transformation lives in the typed config form, not a raw section.
  await loadExample(page, "Data Transformations", true);
  await page
    .locator(".react-flow__node")
    .filter({ has: page.locator(".wf-node-type", { hasText: /^data$/ }) })
    .first()
    .click();
  const cfg = page.locator("#sec-config");
  await expect(cfg).toBeVisible();
  // Its transformation expression is pre-filled from the imported template.
  await expect(cfg.locator("#root_transformation_0")).not.toHaveValue("");
});

test("a raw container set node lists its containers", async ({ page }) => {
  await openBlank(page);
  // artifacts (workflowtemplate) has a containerSet entrypoint (setup/gnuplot/main).
  await loadExample(page, "Artifact Types Template", true);
  await page.locator(".react-flow__node").first().click();
  const cset = page.locator("#sec-raw-containerset");
  await expect(cset).toBeVisible();
  const rows = cset.locator(".raw-child-row");
  await expect(rows.first()).toBeVisible();
  // Editing a container image patches containerSet.containers[].image. The
  // input is controlled by the value read back from data.raw, so the edit
  // sticking confirms the patch round-tripped through the manifest (the raw
  // YAML editor virtualizes long manifests, so assert on the input instead).
  const img = rows.first().locator("input");
  await img.fill("argoproj/argosay:edited");
  await expect(img).toHaveValue("argoproj/argosay:edited");
});

test("a raw http node exposes method and url", async ({ page }) => {
  await openBlank(page);
  // http-hello-world's http leaf template imports as a raw http node.
  await loadExample(page, "HTTP Template", true);
  await page.locator(".react-flow__node", { hasText: "http" }).first().click();
  // The http template also declares an input parameter (url), shown in Inputs.
  const inputs = await secOpen(page, "#sec-raw-inputs");
  await expect(inputs).toBeVisible();
  await expect(inputs.locator(".raw-child-name").first()).toHaveText(/url/);
  const httpSec = page.locator("#sec-raw-http");
  await expect(httpSec).toBeVisible();
  // Selecting a method patches http.method into the verbatim manifest.
  await httpSec.locator("select").selectOption("POST");
  // A timeout patches http.timeoutSeconds as a number.
  await httpSec.locator('input[type="number"]').fill("45");
  const raw = page.locator("#sec-raw");
  await raw.getByRole("button", { name: /Advanced \(raw\)/ }).click();
  const rawText = raw.locator(".insp-raw-editor .cm-content");
  await expect(rawText).toContainText("method: POST");
  await expect(rawText).toContainText("timeoutSeconds: 45");
});

test("loading an example compiles to valid YAML", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  const modal = await openYaml(page);
  await expect(modal).toContainText("apiVersion: argoproj.io");
  await expect(modal).not.toContainText("Compile failed");
});

// Every key Argo 4.1 added, plus an invented one for the 4.2 additions nobody has seen; between them they cover specExtras, templateExtras, rawTemplates and entrypoint.
const ARGO_41_MANIFEST = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: argo41-every-new-field
spec:
  entrypoint: main
  onExit: cleanup
  podResources:
    requests:
      cpu: 100m
      memory: 64Mi
  executorPlugins:
    - metadata:
        name: hello-executor-plugin
      spec:
        sidecar:
          container:
            name: hello-executor-plugin
            image: python:alpine3.23
            command: [python, -c, "print('hi')"]
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: work
          - name: b
            template: fetch
    - name: work
      pendingTimeout: 30s
      podResources:
        limits:
          memory: 1Gi
      container:
        image: busybox
        command: [echo]
        args: ["hi"]
    - name: fetch
      futureArgo42Knob:
        deep: [value]
      inputs:
        artifacts:
          - name: in
            path: /tmp/in
            s3:
              endpoint: s3.amazonaws.com
              bucket: my-bucket
              key: path/in
              addressingStyle: path
      outputs:
        artifacts:
          - name: out
            path: /tmp/out
            http:
              url: https://example.com/out
              saveStreamViaFile: true
      script:
        image: busybox
        command: [sh]
        source: echo hi
    - name: cleanup
      container:
        image: alpine:latest
        command: [echo]
        args: ["bye"]
`;

// A move touches nothing the compiler reads, so any YAML difference afterwards is loss, not intent.
async function dragNode(page: Page, node: ReturnType<Page["locator"]>) {
  const box = (await node.boundingBox())!;
  const cx = box.x + box.width / 2;
  const cy = box.y + box.height / 2;
  const before = await node.getAttribute("style");
  await page.mouse.move(cx, cy);
  await page.mouse.down();
  await page.mouse.move(cx + 140, cy + 90, { steps: 12 });
  await page.mouse.up();
  await expect.poll(() => node.getAttribute("style")).not.toBe(before);
}

// The corpus proves import-then-export is lossless. Nothing covered editing in between, which is what people actually do.
test("an edit between import and save keeps the keys the canvas cannot model", async ({
  page,
}) => {
  await openBlank(page);

  // The same manifest with no canvas in the middle. Generated instead of hand-copied, so the two paths cannot drift apart unnoticed.
  const untouched = await page.evaluate(async (src: string) => {
    const headers = { "X-Requested-With": "dagweave" };
    const ir = await (
      await fetch("/api/decompile", {
        method: "POST",
        headers: { ...headers, "Content-Type": "text/plain" },
        body: src,
      })
    ).json();
    const res = await fetch("/api/compile", {
      method: "POST",
      headers: { ...headers, "Content-Type": "application/json" },
      body: JSON.stringify(ir),
    });
    return ((await res.json()) as { yaml: string }).yaml;
  }, ARGO_41_MANIFEST);

  // Without this the comparison passes just as happily on a fixture that lost the fields before either path saw them.
  for (const key of [
    "podResources:",
    "executorPlugins:",
    "pendingTimeout: 30s",
    "addressingStyle: path",
    "saveStreamViaFile: true",
    "futureArgo42Knob:",
  ]) {
    expect(untouched, `the fixture stopped carrying ${key}`).toContain(key);
  }

  await importToCanvas(page, ARGO_41_MANIFEST);
  const node = page.locator(".react-flow__node").first();
  await expect(node).toBeVisible();
  await dragNode(page, node);
  await waitSaved(page);

  await openYaml(page);
  // The editor loads on first use, since no open settings section pulls it in early.
  await expect.poll(() => yamlDoc(page)).toBe(untouched);
});

// futureCronKnob stands for whatever a later Argo puts on a CronWorkflowSpec: rescued into cronExtras at import, emitted a level above the workflow spec.
const CRON_KNOB_MANIFEST = `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: nightly-with-a-future-knob
spec:
  schedules:
    - "0 * * * *"
  futureCronKnob:
    deep: [value]
  workflowSpec:
    entrypoint: main
    templates:
      - name: main
        container:
          image: busybox
          command: [echo]
          args: ["hi"]
`;

test("changing a CronWorkflow's kind leaves its cron-only keys behind", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, CRON_KNOB_MANIFEST);

  // While it is still a CronWorkflow the key is emitted, so the fixture is demonstrably carrying one.
  const drawer = await openYaml(page);
  await expect(drawer).toContainText("kind: CronWorkflow");
  expect(await yamlDoc(page), "the fixture stopped carrying futureCronKnob").toContain(
    "futureCronKnob",
  );
  await page.locator(".yaml-drawer-close").click();

  await gearMenu(page, "Workflow settings");

  await openWorkflowAdvanced(page);
  const output = page.locator("#sec-output");
  await expect(output).toBeVisible();
  await output.locator("select").first().selectOption("Workflow");
  await waitSaved(page);

  await openYaml(page);
  // Anchored, because "kind: WorkflowTemplate" would satisfy a bare substring.
  await expect.poll(() => yamlDoc(page)).toMatch(/^kind: Workflow$/m);
  // spec.futureCronKnob on a Workflow is a key from a level this manifest does not have.
  expect(await yamlDoc(page)).not.toContain("futureCronKnob");
});

test("workflow volumes compile into the manifest via the Storage editor", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");

  // Open the workflow (settings) view and its Storage section.
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);
  const storage = page.locator("#sec-storage");
  await expect(storage).toBeVisible();
  // Folded until it holds a volume.
  await storage.locator(".insp-section-head").click();

  // Volume and PVC rows share .params-row; tell them apart by their remove button.
  const volRows = storage
    .locator(".params-row")
    .filter({ has: page.locator('[title="Remove volume"]') });
  const pvcRows = storage
    .locator(".params-row")
    .filter({ has: page.locator('[title="Remove PVC template"]') });

  // Add an emptyDir volume (the default kind, no reference needed).
  await storage.getByRole("button", { name: "Add volume" }).click();
  await volRows.nth(0).locator(".params-name").fill("workdir");

  // Add a ConfigMap volume with a reference name.
  await storage.getByRole("button", { name: "Add volume" }).click();
  const cfgRow = volRows.nth(1);
  await expect(cfgRow.locator(".params-name")).toBeFocused();
  await cfgRow.locator(".params-name").fill("cfg");
  await cfgRow.locator("select").selectOption("configMap");
  await cfgRow.locator(".params-value").fill("app-config");

  // Add a PVC template (defaults to 1Gi ReadWriteOnce).
  await storage.getByRole("button", { name: "Add PVC template" }).click();
  await pvcRows.first().locator(".params-name").fill("scratch");

  // Volumes and the PVC template must all land in the compiled manifest.
  const modal = await openYaml(page);
  await expect(modal).not.toContainText("Compile failed");
  await expect.poll(() => yamlDoc(page)).toContain("volumeClaimTemplates:");
  const doc = await yamlDoc(page);
  for (const want of [
    "volumes:",
    "workdir",
    "emptyDir",
    "configMap:",
    "app-config",
    "scratch",
    "1Gi",
  ]) {
    expect(doc).toContain(want);
  }
});

test("workflow lifecycle controls compile podGC and timeout into the manifest", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);
  const life = page.locator("#sec-lifecycle");
  await expect(life).toBeVisible();
  await life.locator(".insp-section-head").click();

  await life
    .locator(".settings-field")
    .filter({ hasText: "Workflow timeout" })
    .locator("input")
    .fill("300");
  await life
    .locator(".settings-field")
    .filter({ hasText: "Pod garbage collection" })
    .locator("select")
    .selectOption("OnWorkflowSuccess");

  const modal = await openYaml(page);
  await expect(modal).not.toContainText("Compile failed");
  await expect(modal).toContainText("activeDeadlineSeconds: 300");
  await expect(modal).toContainText("podGC:");
  await expect(modal).toContainText("OnWorkflowSuccess");
});

test("workflow artifact repo and image pull secret compile into the manifest", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);

  const placement = page.locator("#sec-placement");
  await placement.locator(".insp-section-head").click();
  const secrets = placement
    .locator(".settings-field")
    .filter({ hasText: "Image pull secrets" });
  await secrets.getByRole("button", { name: "Add secret" }).click();
  await secrets.locator(".params-row input").last().fill("docker-registry-secret");

  const artifacts = page.locator("#sec-artifacts");
  await artifacts.locator(".insp-section-head").click();
  await artifacts.getByLabel("Repository key").fill("my-key");

  const modal = await openYaml(page);
  await expect(modal).not.toContainText("Compile failed");
  await expect(modal).toContainText("imagePullSecrets:");
  await expect(modal).toContainText("docker-registry-secret");
  await expect(modal).toContainText("artifactRepositoryRef:");
  await expect(modal).toContainText("my-key");
});

test("workflow metadata labels and artifact GC compile into the manifest", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);

  // Both sections stay folded until they hold a value.
  for (const sec of ["#sec-artifacts", "#sec-metadata"]) {
    const head = page.locator(`${sec} .insp-section-head`);
    if ((await head.getAttribute("aria-expanded")) !== "true") await head.click();
  }
  await page.locator("#sec-artifacts select").selectOption("OnWorkflowCompletion");

  const podLabels = page
    .locator("#sec-metadata .settings-field")
    .filter({ hasText: "Pod labels" });
  await podLabels.getByRole("button", { name: "+ Add" }).click();
  const row = podLabels.locator(".params-row").first();
  await expect(row.locator(".params-name")).toBeFocused();
  await row.locator(".params-name").fill("team");
  await row.locator(".params-value").fill("platform");

  const modal = await openYaml(page);
  await expect(modal).not.toContainText("Compile failed");
  await expect(modal).toContainText("artifactGC:");
  await expect(modal).toContainText("OnWorkflowCompletion");
  await expect(modal).toContainText("podMetadata:");
  await expect(modal).toContainText("team");
  await expect(modal).toContainText("platform");
});

test("a parameter marked Required compiles with no default at all", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);

  const section = page.locator("#sec-params");
  await section.getByRole("button", { name: "Add parameter", exact: true }).click();
  const row = section.locator(".params-row").last();
  // Add focuses the name box a frame later, which can land in the middle of the next fill.
  await expect(row.locator(".params-name")).toBeFocused();
  await row.locator(".params-name").fill("env");
  await row.locator(".params-value").fill("prod");

  // Only the toggle can drop a default, so it has to beat a box that already has one in it.
  await row.getByRole("checkbox").check();
  await expect(row.locator(".params-value")).toBeDisabled();

  const modal = await openYaml(page);
  await expect(modal).not.toContainText("Compile failed");
  await expect(modal).toContainText("name: env");
  await expect(modal).not.toContainText("prod");
});

test("the panel YAML tab scopes to just the selected node's template", async ({ page }) => {
  await openBlank(page);
  await loadExample(page, "hello world");
  // Select the (container) node so the config panel opens scoped to it.
  await page.locator(".react-flow__node").first().click();
  const panel = page.locator("aside .tabs");
  await expect(panel).toBeVisible();
  await openSection(page, /^YAML$/);

  const shown = page.locator(".yaml-preview .cm-content");
  await expect(shown).toBeVisible();
  // Wait for the debounced per-node compile to land the container template.
  await expect(shown).toContainText("container:");
  const text = (await shown.textContent()) ?? "";
  // The scoped view must be just the node's template, not the whole workflow.
  expect(text).not.toContain("apiVersion:");
  expect(text).not.toContain("kind:");
  expect(text).not.toContain("entrypoint:");
  expect(text).toContain("name:");
  // The scope note stays.
  await expect(page.locator(".yaml-scope-note")).toBeVisible();
});

test("save, duplicate, rename and delete a workflow in the browser", async ({ page }) => {
  // The API store is in-memory but persists across runs, so use a unique name.
  const tag = `e2e-${Date.now()}`;
  await openBlank(page);
  await loadExample(page, "hello world");
  await page.locator(".name-input").fill(tag);
  await waitSaved(page);

  await wfMenu(page, "Workflows");
  const named = (name: string) =>
    page.locator(".ws-item").filter({ hasText: name });
  await expect(named(tag)).toHaveCount(1);

  // Duplicate -> "<tag> copy" appears.
  await rowAction(page, tag, "Duplicate");
  await expect(named(`${tag} copy`)).toHaveCount(1);

  // Rename the copy. Entering edit mode swaps the row text into an input, so
  // target the (only) open rename form directly.
  const renamed = `${tag}-renamed`;
  await rowAction(page, `${tag} copy`, "Rename");
  const renameForm = page.locator(".workflow-rename");
  await renameForm.locator("input").fill(renamed);
  await renameForm.getByRole("button", { name: "Save" }).click();
  await expect(named(renamed)).toHaveCount(1);

  // Delete it: the confirm panel names the workflow before it goes.
  await rowAction(page, renamed, "Delete");
  await expect(page.locator(".confirm-title")).toHaveText(`Delete ${renamed}?`);
  await answerConfirm(page, "Delete");
  await expect(named(renamed)).toHaveCount(0);
});

test("labels a workflow and filters the list by that label", async ({ page }) => {
  const tag = `lbl-${Date.now()}`;
  const label = `lab-${Date.now()}`;
  await openBlank(page);
  await loadExample(page, "hello world");
  await page.locator(".name-input").fill(tag);
  await waitSaved(page);

  await wfMenu(page, "Workflows");
  const row = page.locator(".ws-item").filter({ hasText: tag });
  await expect(row).toHaveCount(1);

  // Add label opens the prompt panel: type the label, then Add.
  await rowAction(page, tag, "Add label");
  await answerPrompt(page, label, "Add");

  // The label renders as a chip on the row and as a filter chip in the left rail.
  await expect(row.locator(".ws-label")).toContainText(label);
  const filterChip = page.locator(".ws-rail-label", { hasText: label });
  await expect(filterChip).toBeVisible();

  // Filtering by a search term that doesn't match hides the workflow…
  await page.locator(".workflow-search").fill("zzz-no-match");
  await expect(page.locator(".ws-item").filter({ hasText: tag })).toHaveCount(0);
  await expect(page.locator(".ws-empty-title", { hasText: /No workflows match/ })).toBeVisible();

  // …and clearing the search then activating the label chip keeps it visible.
  await page.locator(".workflow-search").fill("");
  await filterChip.click();
  await expect(page.locator(".ws-item").filter({ hasText: tag })).toHaveCount(1);

  // The row's chip is the same filter, and only its x removes the label.
  const rowChip = row.locator(".ws-label-name", { hasText: label });
  await expect(rowChip).toHaveAttribute("aria-pressed", "true");
  await rowChip.click();
  await expect(rowChip).toHaveAttribute("aria-pressed", "false");
  await expect(row.locator(".ws-label")).toContainText(label);
  await row.getByRole("button", { name: `Remove label ${label}` }).click();
  await expect(row.locator(".ws-label")).toHaveCount(0);

  // Cleanup.
  await rowAction(page, tag, "Delete");
  await answerConfirm(page, "Delete");
});

test("the Triggers page opens on a saved workflow and handles the no-connector state", async ({ page }) => {
  // The API store persists across the run, so scope to a unique workflow name.
  const tag = `trig-${Date.now()}`;
  await openBlank(page);
  // A step makes the workflow compilable; saving it mints a workflowId.
  await addRunContainer(page);
  await expect(page.locator(".wf-node")).toHaveCount(1);

  await page.locator(".name-input").fill(tag);
  await waitSaved(page);

  await gearMenu(page, "Triggers");

  const modal = page.locator(".trig-panel");
  await expect(modal.getByRole("heading", { name: "Triggers" })).toBeVisible();
  // No triggers. A cron workflow another test saved is named instead of the empty sentence.
  await expect(modal.getByText(/No triggers yet/).or(modal.getByTestId("trig-undeployed")).first()).toBeVisible();

  // The local/CI API has no enrolled connectors, so the new-trigger form must
  // surface the no-connector state (not a half-broken picker) with a way to
  // connect one, and no Create trigger button that could never be pressed.
  await modal.getByRole("button", { name: "New trigger" }).click();
  await expect(modal.getByText(/No cluster is online/)).toBeVisible();
  await expect(modal.getByRole("button", { name: "Connect a cluster" })).toBeVisible();
  await expect(modal.getByRole("button", { name: "Create trigger" })).toHaveCount(0);

  await modal.getByRole("button", { name: "Close" }).click();
  await expect(page.locator(".trig-side")).toHaveCount(0);
});

test("bulk import creates a workflow per manifest and renders the results summary", async ({ page }) => {
  // The API store persists across the run, so scope names to a unique tag.
  const tag = `bulk-${Date.now()}`;
  const manifest = (name: string) => `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: ${name}
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.20
        command: [echo]
        args: ["hi"]`;
  const a = `${tag}-a`;
  const b = `${tag}-b`;

  await openBlank(page);
  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();

  // Switch to bulk mode and paste a two-manifest document.
  await modal.getByRole("button", { name: "Save many as workflows" }).click();
  await modal.locator(".import-input").fill(`${manifest(a)}\n---\n${manifest(b)}`);
  await modal.getByRole("button", { name: "Import all" }).click();

  // The per-item results summary renders both as imported.
  await expect(modal.locator(".import-results-head")).toContainText("Imported 2 of 2");
  await expect(modal.locator(".import-result.import-imported")).toHaveCount(2);
  await modal.getByRole("button", { name: "Close" }).click();

  // Both imported manifests appear as saved workflows in the list.
  await wfMenu(page, "Workflows");
  const named = (name: string) =>
    page.locator(".ws-item").filter({ hasText: name });
  await expect(named(a)).toHaveCount(1);
  await expect(named(b)).toHaveCount(1);
});

test("the Runs view opens from a workflow and renders health + list", async ({ page }) => {
  // The API store persists across the run, so scope to a unique workflow name.
  const tag = `exec-${Date.now()}`;
  await openBlank(page);
  await loadExample(page, "hello world");
  await page.locator(".name-input").fill(tag);
  await waitSaved(page);

  // Open the Runs view from the workflow's row in the Workflows modal.
  await wfMenu(page, "Workflows");
  const row = page.locator(".ws-item").filter({ hasText: tag });
  await expect(row).toHaveCount(1);
  await rowAction(page, tag, "Runs");

  const modal = page.locator(".modal.code");
  // Header carries the workflow name and the Runs title.
  await expect(modal.getByRole("heading", { name: new RegExp(`${tag}.*Runs`) })).toBeVisible();
  // Health header renders its stat tiles from /metrics.
  await expect(modal.locator(".exec-health")).toBeVisible();
  await expect(modal.locator(".exec-stat", { hasText: "Success" })).toBeVisible();
  // Filter tabs are present.
  await expect(modal.getByRole("button", { name: "All" })).toBeVisible();
  await expect(modal.getByRole("button", { name: /Failed/ })).toBeVisible();
  await expect(modal.getByRole("button", { name: /Running/ })).toBeVisible();
  // A freshly-saved workflow has no runs -> the empty history state, and the
  // list surface (its container) is present.
  await expect(modal.getByText(/No runs yet/)).toBeVisible();

  await modal.getByRole("button", { name: "Close" }).click();
  await expect(page.locator(".modal.code")).toHaveCount(0);
});

test("move a workflow into a folder surfaces it in the rail and tags the row", async ({ page }) => {
  const tag = `fld-${Date.now()}`;
  const folder = `folder-${Date.now()}`;
  await openBlank(page);
  await loadExample(page, "hello world");
  await page.locator(".name-input").fill(tag);
  await waitSaved(page);

  await wfMenu(page, "Workflows");
  const row = page.locator(".ws-item").filter({ hasText: tag });
  await expect(row).toHaveCount(1);

  // Move to folder opens the prompt panel: type the folder, then Move.
  await rowAction(page, tag, "Move to folder");
  await answerPrompt(page, folder, "Move");

  // The folder appears as a nav entry in the left rail; the moved workflow
  // also carries the folder as a tag on its row.
  const folderNav = page.locator(".ws-nav-item").filter({ hasText: folder });
  await expect(folderNav).toBeVisible();
  await expect(row.locator(".ws-item-tag", { hasText: folder })).toBeVisible();

  // Filtering by that folder in the rail narrows the list to the moved workflow.
  await folderNav.click();
  await expect(page.locator(".ws-item").filter({ hasText: tag })).toHaveCount(1);

  // Cleanup.
  await rowAction(page, tag, "Delete");
  await answerConfirm(page, "Delete");
});

// Run on the canvas

// A stable online connector so the primary CTA is Run, injected before the app
// loads its connectors on mount. Only the GET is answered; other methods pass
// through to the real in-memory API.
async function mockOnlineConnector(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: [
          {
            id: "conn-d",
            name: "prod-cluster",
            status: "online",
            servedInstances: [
              { argoInstanceId: "default", namespace: "argo", healthy: true },
            ],
          },
        ],
      });
    } else {
      await route.fallback();
    }
  });
}

// Render a run-events SSE payload the client's EventSource parses frame by frame.
function sseBody(frames: Record<string, unknown>[]): string {
  return frames.map((f) => `event: run\ndata: ${JSON.stringify(f)}\n\n`).join("");
}

// Read the canvas ids of the step (non-trigger) nodes, in canvas order. A step
// node with no display name compiles to a task named after its id, so these ids
// double as the run-node names a status frame carries.
async function stepNodeIds(page: Page): Promise<string[]> {
  return page.$$eval(".react-flow__node", (els) =>
    els
      .filter((e) => e.querySelector(".wf-node"))
      .map((e) => e.getAttribute("data-id") ?? ""),
  );
}

// Force the dark theme so the review screenshots match the deployed look.
async function useDarkTheme(page: Page) {
  await page.addInitScript(() => localStorage.setItem("wf-theme", "dark"));
}

test("hitting Run with no connector opens the just-in-time connect flow, not a dead end", async ({
  page,
}) => {
  await useDarkTheme(page);
  await openBlank(page);
  // A saved step makes Run reachable; Run is the always-visible primary CTA.
  await addRunContainer(page);
  await page.locator(".name-input").fill(`jit-${Date.now()}`);
  await waitSaved(page);

  // The CI harness has no connector, so clicking the primary Run opens the
  // connect-to-run flow and does not dead-end.
  await page.locator(".tb-cta-main").getByText("Run", { exact: true }).click();

  // Instead of dead-ending, Run opens the connect-to-run flow (reusing connector
  // enrollment) framed as the just-in-time step.
  const modal = page.locator(".modal");
  await expect(
    modal.getByRole("heading", { name: "Connect your cluster to run" }),
  ).toBeVisible();
  await expect(modal.locator(".connector-run-intent")).toBeVisible();
  // Visible is not enough: an empty name box left this button dead on arrival.
  const add = modal.getByRole("button", { name: "Add cluster" });
  await expect(add).toBeVisible();
  await expect(add).toBeEnabled();

  // The command installs into a cluster the first-run user does not have yet.
  const recipe = modal.locator(".connector-no-cluster");
  await expect(recipe).toBeVisible();
  await recipe.locator("summary").click();
  await expect(recipe.locator(".connector-helm")).toContainText("k3d cluster create");
  await expect(recipe.locator(".connector-helm")).toContainText("quick-start-minimal.yaml");

  await page.screenshot({ path: "../scratch-ui/phaseD-a-jit-connect.png", fullPage: true });
});

// "Fire one and it lands here" never said how, and the missing piece is a cluster.
test("the empty Runs screen names what makes a run and offers the missing cluster", async ({
  page,
}) => {
  await openBlank(page);
  await page.locator(".tb-runs").click();

  const empty = page.locator(".exec-no-runs");
  await expect(empty.getByRole("heading", { name: "No runs yet" })).toBeVisible();
  // The one next step is the only primary button on the page.
  await expect(page.locator(".exec-fullscreen button.primary:visible")).toHaveCount(1);

  // The button is the real connect flow, back on the editor where Run lives.
  await empty.getByRole("button", { name: "Connect a cluster" }).click();
  await expect(
    page.locator(".modal").getByRole("heading", { name: "Connect your cluster to run" }),
  ).toBeVisible();
  await expect(page.locator(".exec-fullscreen")).toHaveCount(0);
});

// Pre-run validation is gated ahead of the connector check:
// a workflow that won't compile can never run, so an invalid workflow must be
// called out before the connect-your-cluster prompt, even for a first-time user
// with no online connector, who would otherwise be sent to fetch a cluster before
// learning their workflow is broken.
test("an invalid workflow shows the pre-run validation error, not the connect modal, even with no connector", async ({
  page,
}) => {
  await useDarkTheme(page);
  await openBlank(page);
  // A saved, currently-valid step makes Run reachable (the CI harness has no
  // connector, so this is exactly the no-online-connector case).
  await addRunContainer(page);
  await page.locator(".name-input").fill(`invalid-${Date.now()}`);
  await waitSaved(page);

  // Break the live compile so the canvas holds a persistent yamlError, then nudge
  // a recompile (the name is a compile input) so it lands.
  await page.route("**/api/compile**", (route) =>
    route.fulfill({
      status: 400,
      json: { error: 'template "main": step "run" has no image' },
    }),
  );
  await page.locator(".name-input").fill(`invalid2-${Date.now()}`);

  // The persistent inline validity marker appears on its own, before any Run click.
  const chip = page.locator(".canvas-validity");
  await expect(chip).toBeVisible();
  await expect(chip).toContainText("This workflow has an error");
  await waitSaved(page);

  // Click Run. Validation runs before the connect-cluster modal, so the
  // persistent "Can't run this workflow yet" banner shows (naming the compile
  // problem) and the connect modal never opens.
  await page.locator(".tb-cta-main").getByText("Run", { exact: true }).click();

  const banner = page.locator(".run-error-banner");
  await expect(banner).toBeVisible();
  await expect(banner).toContainText("run this workflow yet");
  await expect(banner).toContainText("has no image");
  // No required field is empty, so there is no step to offer.
  await expect(banner.getByRole("button", { name: "Show step" })).toHaveCount(0);

  // The connect-your-cluster modal must NOT be shown.
  await expect(
    page
      .locator(".modal")
      .getByRole("heading", { name: "Connect your cluster to run" }),
  ).toHaveCount(0);
});

// The mirror of the test above, and the reason the shed answer carries a code.
// A full compute waiting room answers 503 without reading the document, so the
// canvas must not report the workflow as broken: no validity chip, Run not
// blocked, and a notice that says when to come back.
test("a busy compiler is not a broken workflow", async ({ page }) => {
  await useDarkTheme(page);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`busy-${Date.now()}`);
  await waitSaved(page);

  await page.route("**/api/compile**", (route) =>
    route.fulfill({
      status: 503,
      headers: { "Retry-After": "6" },
      json: {
        error:
          "The compiler is busy, so this wasn't checked. Try again in 6 seconds.",
        code: "compute_busy",
      },
    }),
  );
  await page.locator(".name-input").fill(`busy2-${Date.now()}`);

  // The validity chip is what a 400 raises. A 503 must not raise it.
  await expect(page.locator(".canvas-validity")).toHaveCount(0);

  // And the drawer says why the YAML is stale, and when to try again.
  const drawer = await openYaml(page);
  await expect(drawer.locator(".modal-notice")).toContainText("busy");
  await expect(drawer.locator(".modal-notice")).toContainText("6 seconds");
  await expect(drawer.locator(".modal-error")).toHaveCount(0);
  await page.locator(".yaml-drawer-close").click();

  // Run still goes to the connect-cluster flow and not to a validity block.
  await page.locator(".tb-cta-main").getByText("Run", { exact: true }).click();
  await expect(page.locator(".run-error-banner")).toHaveCount(0);
});

// A connector the operator started enrolling but hasn't installed the agent for
// sits at `pending`. That state must explain itself ("waiting for the agent" plus
// how to finish) instead of being a silent dead end.
test("a pending connector explains it is waiting for the agent and how to finish enrolling", async ({
  page,
}) => {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: [{ id: "conn-p", name: "my-cluster", status: "pending" }],
      });
    } else {
      await route.fallback();
    }
  });
  await openBlank(page);

  await gearMenu(page, "Clusters");
  const modal = page.locator(".modal");
  await expect(modal).toBeVisible();

  const row = modal.locator(".connector-item").filter({ hasText: "my-cluster" });
  await expect(row.locator(".conn-state")).toContainText("PENDING");
  await expect(row.locator(".connector-waiting")).toContainText(
    "Waiting for the cluster to connect",
  );
  // No live token to show for a reloaded pending connector, so it points the
  // operator back to the enrollment command.
  await expect(row.locator(".connector-hint-pending")).toContainText(
    "Run the helm command you copied when you added this cluster.",
  );
});

// A laptop between runs is stopped by design and has no cluster, so the usual offline advice is wrong for it.
test("a connector that said it was stopping is not told to check its cluster", async ({
  page,
}) => {
  const seen = new Date(Date.now() - 3 * 60_000).toISOString();
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() === "GET") {
      await route.fulfill({
        json: [
          { id: "conn-l", name: "laptop", status: "offline", disconnected: true, lastSeenAt: seen },
          { id: "conn-c", name: "prod-eu", status: "offline", disconnected: false, lastSeenAt: seen },
        ],
      });
    } else {
      await route.fallback();
    }
  });
  await openBlank(page);

  await gearMenu(page, "Clusters");
  const modal = page.locator(".modal");
  await expect(modal).toBeVisible();

  const laptop = modal.locator(".connector-item").filter({ hasText: "laptop" });
  // Still offline, because dispatch reads status and a machine between runs cannot take a run.
  await expect(laptop.locator(".conn-state")).toContainText("OFFLINE");
  await expect(laptop.locator(".connector-hint-disconnected")).toContainText(
    "goes back online when its next run starts",
  );
  await expect(laptop.locator(".connector-hint-offline")).toHaveCount(0);
  await expect(laptop).not.toContainText("cluster");

  const cluster = modal.locator(".connector-item").filter({ hasText: "prod-eu" });
  await expect(cluster.locator(".connector-hint-offline")).toContainText(
    "Check that Dagweave is still running in it",
  );
  await expect(cluster.locator(".connector-hint-offline")).toContainText("cannot start new runs here until it is back");
  await expect(cluster.locator(".connector-hint-disconnected")).toHaveCount(0);
});

// Phase E: the no-cluster output endpoint. Without a connector the flow ends at
// YAML (copy/download) or Publish, with a gentle nudge to connect a cluster
// for the full end-to-end run.
test("Phase E: the Get-YAML drawer shows compiled YAML, Copy/Download, and the connect-a-cluster upsell", async ({
  page,
}) => {
  await useDarkTheme(page);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`phaseE-${Date.now()}`);
  await waitSaved(page);

  const drawer = await openYaml(page);
  // The drawer shows the real compiled manifest for the current flow (a manual
  // trigger + a step compiles to a WorkflowTemplate).
  await expect(drawer.locator(".cm-content")).toContainText(
    "kind: WorkflowTemplate",
  );
  await expect(drawer.locator(".cm-content")).toContainText("templates:");
  // The free deliverable: Copy + Download.
  await expect(drawer.getByRole("button", { name: "Copy", exact: true })).toBeVisible();
  await expect(
    drawer.getByRole("button", { name: "Download", exact: true }),
  ).toBeVisible();
  // The getting-started checklist offers the cluster, so the drawer does not repeat it.
  await expect(drawer.locator(".yaml-drawer-upsell")).toHaveCount(0);

  await page.screenshot({
    path: "../scratch-ui/phaseE-a-get-yaml-upsell.png",
    fullPage: true,
  });
});

test("Phase E: Push to Git under the CTA caret opens the git-sync flow", async ({
  page,
}) => {
  await useDarkTheme(page);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`phaseE-git-${Date.now()}`);
  await waitSaved(page);

  // Run is the primary CTA; Push to Git rides under the caret.
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Push to Git", exact: true })
    .click();

  const modal = page.locator(".modal");
  await expect(modal.getByRole("heading", { name: "Push to Git" })).toBeVisible();
  await expect(modal).toContainText("Push this workflow's YAML to a Git repo");
  await expect(
    modal.getByRole("button", { name: "Open pull request", exact: true }),
  ).toBeVisible();
  // Out of .github/workflows, where GitHub Actions would try to run it.
  await expect(modal.getByLabel("Path")).toHaveValue(/^argo\/phasee-git-\d+\.yaml$/);

  await page.screenshot({
    path: "../scratch-ui/phaseE-c-sync-to-git.png",
    fullPage: true,
  });
});

// Mock the GitHub App repo enumeration. Passing repos drives the Publish dropdown
// (App auth, no PAT); passing [] leaves the PAT-fallback form. status.configured
// drives the Git-integration modal's connected/not-configured state.
// fault says GitHub failed and the user does not just have no repositories:
// a status for the whole failure, or the accounts that did not answer for a list
// that is merely short.
async function mockGitRepos(
  page: Page,
  repos: { owner: string; name: string; fullName: string; defaultBranch?: string }[],
  configured = repos.length > 0,
  fault?: {
    status?: number;
    unreachable?: { account: string; reason: "uninstalled" | "refused" | "timeout" }[];
  },
) {
  await page.route("**/api/git/repos", (route) =>
    route.request().method() === "GET"
      ? route.fulfill(
          fault?.status
            ? { status: fault.status, json: { error: "github said no" } }
            : { json: { repos, unreachable: fault?.unreachable ?? [] } },
        )
      : route.fallback(),
  );
  await page.route("**/api/git/status", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: { configured } })
      : route.fallback(),
  );
}

// Open the Publish modal via the CTA caret (Run is the primary action).
async function openPublish(page: Page) {
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Push to Git", exact: true })
    .click();
  return page.locator(".modal");
}

test("G3: Publish shows a repo dropdown and no PAT when the GitHub App reaches repos", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, [
    { owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" },
    { owner: "acme", name: "gadget", fullName: "acme/gadget", defaultBranch: "trunk" },
    { owner: "tim", name: "flows", fullName: "tim/flows", defaultBranch: "main" },
  ]);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`g3-dropdown-${Date.now()}`);
  await waitSaved(page);

  const modal = await openPublish(page);
  await expect(modal.getByRole("heading", { name: "Push to Git" })).toBeVisible();

  // The repo dropdown lists the App-accessible repos by full name...
  await expect(modal.getByRole("option", { name: "acme/widget" })).toBeAttached();
  await expect(modal.getByRole("option", { name: "tim/flows" })).toBeAttached();
  // ...and the PAT field is gone (the App mints the token server-side).
  await expect(modal.locator('input[type="password"]')).toHaveCount(0);
  await expect(modal.getByText("No token needed")).toBeVisible();

  await page.screenshot({
    path: "../scratch-ui/g3-publish-dropdown.png",
    fullPage: true,
  });
});

test("G3: Publish keeps the PAT fallback form when the App reaches no repos", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, []); // App unconfigured / no writable repos
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`g3-fallback-${Date.now()}`);
  await waitSaved(page);

  const modal = await openPublish(page);
  await expect(modal.getByRole("heading", { name: "Push to Git" })).toBeVisible();
  await expect(modal).toContainText("Push this workflow's YAML to a Git repo");
  // The free-text repo + PAT fields are present (the fallback path).
  await expect(modal.getByPlaceholder("owner/name")).toBeVisible();
  await expect(modal.locator('input[type="password"]')).toHaveCount(1);

  await page.screenshot({
    path: "../scratch-ui/g3-publish-pat-fallback.png",
    fullPage: true,
  });
});

test("Push to Git leads with Connect GitHub when the app is here and unconnected", async ({ page }) => {
  await mockGitRepos(page, []);
  await page.route("**/api/git/status", (route) =>
    route.fulfill({
      json: { configured: true, claimable: true, canConnect: true, accounts: [], installUrl: "https://github.com/apps/dagweave/installations/new" },
    }),
  );
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`git-connect-${Date.now()}`);
  await waitSaved(page);

  const modal = await openPublish(page);
  await expect(modal.getByRole("link", { name: "Connect GitHub" })).toHaveAttribute("href", /installations\/new/);
  // The token is the fallback, one click away and not the first thing asked for.
  await expect(modal.locator('input[type="password"]')).toHaveCount(0);
  await expect(modal.getByRole("button", { name: "Open pull request" })).toHaveCount(0);
  await modal.getByRole("button", { name: "Use a personal access token instead" }).click();
  await expect(modal.locator('input[type="password"]')).toHaveCount(1);
  await expect(modal.getByPlaceholder("owner/name")).toBeVisible();
});

// The same PAT form reached by a failed lookup, which must look different.
test("G3: Publish says the repo lookup failed rather than offering a silent PAT form", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, [], true, { status: 500 });
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`g3-repolist-down-${Date.now()}`);
  await waitSaved(page);

  const modal = await openPublish(page);
  await expect(modal).toContainText("Couldn't load your repositories");
  // The escape hatch stays: a failed lookup must not leave a modal nobody can use.
  await expect(modal.getByPlaceholder("owner/name")).toBeVisible();
  await expect(modal.locator('input[type="password"]')).toHaveCount(1);
});

test("G3: the Git integration settings modal opens from the gear", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, [
    { owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" },
    { owner: "tim", name: "flows", fullName: "tim/flows", defaultBranch: "main" },
  ]);
  await openBlank(page);

  await gearMenu(page, "Git integration");
  const modal = page.locator(".modal");
  await expect(modal.getByRole("heading", { name: "Git integration" })).toBeVisible();
  await expect(modal).toContainText("Connected");
  await expect(modal.getByText("acme/widget")).toBeVisible();

  await page.screenshot({
    path: "../scratch-ui/g3-git-integration.png",
    fullPage: true,
  });
});

// Mock POST /api/git/import so the "From GitHub" mode can be driven without the
// GitHub App: it returns the same per-item results shape bulk import uses.
async function mockGitImport(
  page: Page,
  body: {
    imported: number;
    results: { name: string; status: string; id?: string }[];
  },
) {
  await page.route("**/api/git/import", (route) =>
    route.request().method() === "POST"
      ? route.fulfill({ json: body })
      : route.fallback(),
  );
  // Linking answers in the same shape, and is what the tab does by default.
  await page.route("**/api/git/link", (route) =>
    route.request().method() === "POST"
      ? route.fulfill({ json: body })
      : route.fallback(),
  );
}

test("G4: the Import modal's From GitHub mode imports a repo and shows the results", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, [
    { owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" },
    { owner: "tim", name: "flows", fullName: "tim/flows", defaultBranch: "trunk" },
  ]);
  await mockGitImport(page, {
    imported: 2,
    results: [
      { name: "alpha", status: "imported", id: "w1" },
      { name: "beta", status: "imported", id: "w2" },
      { name: "ci-config", status: "skipped" },
    ],
  });
  await openBlank(page);

  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();

  // The GitHub tab is offered because the App reaches repos; switch to it.
  const githubTab = modal.getByRole("button", { name: "From GitHub" });
  await expect(githubTab).toBeVisible();
  await githubTab.click();
  await expect(githubTab).toHaveClass(/active/);

  // The repo dropdown lists the App-accessible repos by full name.
  await expect(modal.getByRole("option", { name: "acme/widget" })).toBeAttached();
  await expect(modal.getByRole("option", { name: "tim/flows" })).toBeAttached();

  await page.screenshot({
    path: "../scratch-ui/g4-import-github-mode.png",
    fullPage: true,
    // Snap the just-toggled tab's 120ms background transition to its end state.
    animations: "disabled",
  });

  // Keeping files in sync with Git is the default, so the first press links them.
  const sync = modal.getByLabel("Keep in sync with Git");
  await expect(sync).toBeChecked();
  const linkBody = page.waitForRequest((r) => r.url().endsWith("/api/git/link") && r.method() === "POST");
  await modal.getByRole("button", { name: "Link", exact: true }).click();
  expect((await linkBody).postDataJSON()).toEqual({ repo: "acme/widget", ref: "main", path: "" });
  await expect(modal.locator(".import-results-head")).toContainText("Linked 2 of 3");
  await expect(modal.locator(".import-result.import-imported")).toHaveCount(2);
  await expect(modal.locator(".import-result.import-imported").first()).toContainText("linked");
  await expect(modal.locator(".import-result.import-skipped")).toHaveCount(1);

  // Unticked, it copies the files once, as it always did.
  await sync.uncheck();
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal.locator(".import-results-head")).toContainText("Imported 2 of 3");

  await page.screenshot({
    path: "../scratch-ui/g4-import-github-results.png",
    fullPage: true,
  });
});

test("G4: the From GitHub mode says why when this server has no GitHub App", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, []); // App unconfigured / reaches no repos
  await openBlank(page);

  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();

  // A tab that vanished said nothing; it stays and explains itself.
  await expect(modal.getByRole("button", { name: "Open one on the canvas" })).toBeVisible();
  await expect(modal.getByRole("button", { name: "Save many as workflows" })).toBeVisible();
  await modal.getByRole("button", { name: "From GitHub" }).click();
  await expect(modal).toContainText("This server has no GitHub App");

  await page.screenshot({
    path: "../scratch-ui/g4-import-github-hidden.png",
    fullPage: true,
  });
});

// Hiding the tab because the lookup failed makes the feature vanish in silence.
test("G4: the From GitHub mode survives a repo lookup that failed, and says why", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(page, [], true, { status: 500 });
  await openBlank(page);

  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  const githubTab = modal.getByRole("button", { name: "From GitHub" });
  await expect(githubTab).toBeVisible();
  await githubTab.click();
  await expect(modal).toContainText("Couldn't load your repositories");
});

// The fourth reader, and the one that said nothing at all when the list failed.
test("G4: the github trigger's repo dropdown names the account it could not read", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockOnlineConnector(page);
  await mockGitRepos(
    page,
    [{ owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" }],
    true,
    { unreachable: [{ account: "acme-labs", reason: "uninstalled" }] },
  );
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`g4-trigger-repos-${Date.now()}`);
  await waitSaved(page);

  await gearMenu(page, "Triggers");
  const modal = page.locator(".trig-panel");
  await modal.getByRole("button", { name: "New trigger" }).click();
  await modal.getByLabel("Type").selectOption("github");

  await expect(modal.getByRole("option", { name: "acme/widget" })).toBeAttached();
  await expect(modal).toContainText("no longer installed on acme-labs");
});

// The server refuses an SNS trigger with no topic ARN, so the form says so before sending one.
test("an SNS trigger needs its topic ARN before it is sent", async ({ page }) => {
  await useDarkTheme(page);
  await mockOnlineConnector(page);
  const posted: Record<string, unknown>[] = [];
  await page.route(/\/api\/triggers$/, (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    posted.push(route.request().postDataJSON());
    return route.fulfill({ json: { id: "t-sns", snsUrl: "https://example.test/sns/t-sns" } });
  });
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`sns-arn-${Date.now()}`);
  await waitSaved(page);

  await gearMenu(page, "Triggers");
  const modal = page.locator(".trig-panel");
  await modal.getByRole("button", { name: "New trigger" }).click();
  await modal.getByLabel("Type").selectOption("sns");
  const arn = modal.getByLabel("Topic ARN");
  await expect(arn).toHaveAttribute("required", "");

  await modal.getByRole("button", { name: "Create trigger" }).click();
  await expect(modal.locator(".modal-error")).toHaveText(
    "Enter the topic ARN. Without it, any AWS account's SNS topic could fire this trigger.",
  );
  expect(posted).toHaveLength(0);

  await arn.fill("arn:aws:sns:us-east-1:123456789012:my-topic");
  await modal.getByRole("button", { name: "Create trigger" }).click();
  await expect(modal).toContainText("SNS trigger created");
  expect(posted).toHaveLength(1);
  expect(posted[0].snsTopicArn).toBe("arn:aws:sns:us-east-1:123456789012:my-topic");
});

// A list short of one account still imports from the rest, and names the one.
test("G4: the From GitHub mode offers the accounts that answered and names the one that did not", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(
    page,
    [{ owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" }],
    true,
    { unreachable: [{ account: "acme-labs", reason: "refused" }] },
  );
  await openBlank(page);

  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await modal.getByRole("button", { name: "From GitHub" }).click();
  await expect(modal.getByRole("option", { name: "acme/widget" })).toBeAttached();
  await expect(modal).toContainText("didn't answer for acme-labs");
});

// An account our own deadline reached first was never asked anything by GitHub.
test("G4: an account the repo fan-out ran out of time for is named as ours, not as GitHub's", async ({
  page,
}) => {
  await useDarkTheme(page);
  await mockGitRepos(
    page,
    [{ owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" }],
    true,
    { unreachable: [{ account: "acme-labs", reason: "timeout" }] },
  );
  await openBlank(page);

  await wfMenu(page, "Import");
  const modal = page.locator(".modal.code");
  await modal.getByRole("button", { name: "From GitHub" }).click();
  await expect(modal.getByRole("option", { name: "acme/widget" })).toBeAttached();
  await expect(modal).toContainText("Reading acme-labs took too long");
  await expect(modal).not.toContainText("no longer installed");
  await expect(modal).not.toContainText("rate limit");
});

test("a run paints live node phases onto the canvas from a mocked events stream", async ({
  page,
}) => {
  const runId = "run-canvas-live";
  await useDarkTheme(page);
  await mockOnlineConnector(page);
  await openBlank(page);

  // Build a two-step flow after a manual trigger, then save so it has an id.
  await addRunContainer(page, { image: "alpine:1", args: ["one"] });
  await addRunContainer(page, { image: "alpine:2", args: ["two"] });
  await page.locator(".name-input").fill(`live-${Date.now()}`);
  await waitSaved(page);

  const [a, b] = await stepNodeIds(page);
  expect(a && b).toBeTruthy();
  const started = new Date(Date.now() - 41_000).toISOString();
  // Step "a" finishes ~40s after it started, so its node card shows a per-node
  // duration: started_at/finished_at threaded through the run contract.
  const aFinished = new Date(Date.now() - 1_000).toISOString();

  // Dispatch is stubbed to a fixed run id; the stream ends mid-run (first step
  // done, second running) so the canvas shows a live, in-progress paint.
  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: sseBody([
        {
          id: runId,
          phase: "PENDING",
          progress: "0/2",
          startedAt: started,
          nodes: [
            { id: a, name: a, phase: "PENDING" },
            { id: b, name: b, phase: "PENDING" },
          ],
        },
        {
          id: runId,
          phase: "RUNNING",
          progress: "0/2",
          startedAt: started,
          etaSeconds: 90,
          nodes: [
            { id: a, name: a, phase: "RUNNING" },
            { id: b, name: b, phase: "PENDING" },
          ],
        },
        {
          id: runId,
          phase: "RUNNING",
          progress: "1/2",
          startedAt: started,
          etaSeconds: 45,
          nodes: [
            { id: a, name: a, phase: "SUCCEEDED", startedAt: started, finishedAt: aFinished },
            { id: b, name: b, phase: "RUNNING", message: "building image", startedAt: aFinished },
          ],
        },
      ]),
    }),
  );
  // Fallback poll target (the stream ends non-terminal, so EventSource errors on
  // EOF and the client polls this); keep it on the same mid-run state.
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "",
        connectorId: "",
        phase: "RUNNING",
        progress: "1/2",
        startedAt: started,
        nodes: [
          { id: a, name: a, phase: "SUCCEEDED", startedAt: started, finishedAt: aFinished },
          { id: b, name: b, phase: "RUNNING", message: "building image", startedAt: aFinished },
        ],
      },
    }),
  );

  await page.getByRole("button", { name: "Run", exact: true }).click();

  // The canvas is the run view: the rail appears and the two nodes tint by phase.
  const rail = page.locator(".canvas-run-rail");
  await expect(rail).toBeVisible();
  await expect(rail.locator(".phase-badge")).toContainText("Running");
  await expect(page.locator(`.wf-node[data-run-phase="SUCCEEDED"]`)).toHaveCount(1);
  await expect(page.locator(`.wf-node[data-run-phase="RUNNING"]`)).toHaveCount(1);
  await expect(page.locator(".wf-node-run", { hasText: "building image" })).toBeVisible();
  // The succeeded step shows its per-node duration (~40s) on the run row.
  await expect(page.locator(".wf-node-run-dur").first()).toContainText("s");

  // Frame the whole flow so the tinted nodes are visible in the review shot.
  await page.getByRole("button", { name: "Fit View" }).click();
  await page.waitForTimeout(400);
  await page.screenshot({ path: "../scratch-ui/phaseD-b-canvas-midrun.png" });

  // Stopping is on the rail itself, not only behind Logs.
  const stopped: string[] = [];
  await page.route(`**/api/runs/${runId}/stop`, (route) => {
    stopped.push(route.request().method());
    return route.fulfill({ status: 204 });
  });
  await rail.getByRole("button", { name: "Stop run" }).click();
  await page
    .getByRole("alertdialog", { name: "Stop this run?" })
    .getByRole("button", { name: "Stop run" })
    .click();
  await expect.poll(() => stopped).toEqual(["POST"]);
  await expect(rail.getByRole("button", { name: "Stopping…" })).toBeDisabled();
});

test("a failed run highlights the failing node on the canvas with its message", async ({
  page,
}) => {
  const runId = "run-canvas-fail";
  await useDarkTheme(page);
  await mockOnlineConnector(page);
  await openBlank(page);

  await addRunContainer(page, { image: "alpine:1", args: ["one"] });
  await addRunContainer(page, { image: "alpine:2", args: ["two"] });
  await page.locator(".name-input").fill(`fail-${Date.now()}`);
  await waitSaved(page);

  const [a, b] = await stepNodeIds(page);
  const started = new Date(Date.now() - 38_000).toISOString();

  await page.route("**/api/workflows/*/run", (route) => route.fulfill({ json: { runId } }));
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: sseBody([
        {
          id: runId,
          phase: "RUNNING",
          progress: "1/2",
          startedAt: started,
          nodes: [
            { id: a, name: a, phase: "SUCCEEDED" },
            { id: b, name: b, phase: "RUNNING" },
          ],
        },
        {
          id: runId,
          phase: "FAILED",
          progress: "1/2",
          startedAt: started,
          finishedAt: new Date().toISOString(),
          rootCauseNode: b,
          rootCauseMessage: "exit 137 (OOMKilled)",
          nodes: [
            { id: a, name: a, phase: "SUCCEEDED" },
            { id: b, name: b, phase: "FAILED", message: "exit 137 (OOMKilled)" },
          ],
        },
      ]),
    }),
  );

  await page.getByRole("button", { name: "Run", exact: true }).click();

  // The failing node turns red, pulls focus, and its message reads inline; the
  // rail carries the root cause.
  await expect(page.locator(`.wf-node[data-run-phase="FAILED"]`)).toHaveCount(1);
  await expect(page.locator(".wf-node.wf-node-focus")).toHaveCount(1);
  const rail = page.locator(".canvas-run-rail");
  await expect(rail.locator(".phase-badge")).toContainText("Failed");
  await expect(rail.locator(".crr-cause")).toContainText("OOMKilled");

  // Frame the whole flow so the red, focused failing node reads in the shot.
  await page.getByRole("button", { name: "Fit View" }).click();
  await page.waitForTimeout(400);
  await page.screenshot({ path: "../scratch-ui/phaseD-c-canvas-failed.png" });
});

test("run history stays reachable from the first-class Runs button", async ({ page }) => {
  await useDarkTheme(page);
  await openBlank(page);
  // Run history lives in the always-visible "Runs" button, which opens the
  // full-screen Runs destination.
  await page.locator(".tb-runs").click();
  const runs = page.locator(".exec-fullscreen");
  await expect(runs.getByRole("heading", { name: "Runs", exact: true })).toBeVisible();
  await page.screenshot({ path: "../scratch-ui/phaseD-d-run-history.png", fullPage: true });
  await page.goto("/");
  await expect(page.locator(".exec-fullscreen")).toHaveCount(0);
});

test("a run deep-link (/runs/:id) serves the editor and opens the RunViewer", async ({
  page,
}) => {
  // The link a run-failure notification carries: {APP_BASE_URL}/runs/{id}. The
  // editor has no path router, so it serves this path and reads the id back out of
  // the URL at boot. The RunViewer polls GET /api/runs/:id; return a terminal run
  // so it renders and stops polling.
  const runId = "deeplink-run-xyz";
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "",
        connectorId: "",
        phase: "FAILED",
        message: "boom",
        nodes: [],
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}`);

  // The editor opened the run page for the deep-linked id.
  const modal = page.locator(".rp");
  await expect(modal.getByRole("heading", { name: /^Run / })).toBeAttached();
  await expect(modal.locator(".phase-badge")).toContainText("Failed");

  // The run owns its path, so a refresh keeps it open.
  expect(new URL(page.url()).pathname).toBe(`/runs/${runId}`);
});

test("a step is one row: its bar, and its logs when you open it", async ({ page }) => {
  // The panel lists each step once, not as both a bar and a node row.
  const runId = "timeline-run-1";
  const t = (sec: number) =>
    new Date(Date.parse("2026-07-31T09:00:00Z") + sec * 1000).toISOString();
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [
          { id: "n1", name: "fetch-orders", phase: "SUCCEEDED", startedAt: t(0), finishedAt: t(60) },
          { id: "n2", name: "build-features", phase: "SUCCEEDED", startedAt: t(60), finishedAt: t(2000) },
          // No timestamps at all: an older connector reports none for this step.
          { id: "n3", name: "notify", phase: "SUCCEEDED" },
        ],
      },
    }),
  );
  await page.route(`**/api/runs/${runId}/nodes/n1/logs**`, (route) =>
    route.fulfill({ json: { kind: "content", nodeId: "n1", content: "fetched 40 orders" } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");

  // One list, one hint: no second Nodes section printing the same three names.
  await expect(modal.locator(".rtl-row")).toHaveCount(3);
  await expect(modal).not.toContainText("Click a node to see its logs.");
  await expect(modal.getByRole("heading", { name: "Nodes" })).toHaveCount(0);

  // Default order is the order the run reached the steps, not longest first.
  await expect(modal.locator(".rtl-name")).toHaveText([
    "fetch-orders",
    "build-features",
    "notify",
  ]);
  await expect(modal.locator(".rtl-scale")).toContainText("33m20s");

  // No start time from the connector means no bar, so the row has to say so.
  const untimed = modal.locator(".rtl-row", { hasText: "notify" });
  await expect(untimed.locator(".rtl-bar")).toHaveCount(0);
  await expect(untimed.locator(".rtl-queue-note")).toHaveText("no timing reported");

  // Sorting by duration restacks the rows and leaves the bars on the clock.
  const before = await modal
    .locator(".rtl-row", { hasText: "fetch-orders" })
    .locator(".rtl-bar")
    .evaluate((el) => (el as HTMLElement).style.cssText);
  await modal.getByRole("button", { name: "Duration" }).click();
  await expect(modal.locator(".rtl-name")).toHaveText([
    "build-features",
    "fetch-orders",
    "notify",
  ]);
  await expect(
    modal.locator(".rtl-row", { hasText: "fetch-orders" }).locator(".rtl-bar"),
  ).toHaveAttribute("style", before);

  // The row that carries the bar is the row that opens the logs.
  await modal.locator(".rtl-row", { hasText: "fetch-orders" }).click();
  await expect(modal.locator(".run-node-row.selected")).toContainText("fetch-orders");
  await expect(modal.locator(".run-node-row.selected .run-log-content")).toContainText(
    "fetched 40 orders",
  );
});

test("a step's phase is a shape, not only a colour", async ({ page }) => {
  // No word fits in this column, so colour would otherwise be the only mark.
  const runId = "timeline-run-marks";
  const t = (sec: number) =>
    new Date(Date.parse("2026-07-31T09:00:00Z") + sec * 1000).toISOString();
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "FAILED",
        nodes: [
          { id: "n1", name: "checkout", phase: "SUCCEEDED", startedAt: t(0), finishedAt: t(30) },
          { id: "n2", name: "build-image", phase: "FAILED", startedAt: t(30), finishedAt: t(90) },
          { id: "n3", name: "integration-tests", phase: "RUNNING", startedAt: t(60) },
          { id: "n4", name: "deploy-staging", phase: "PENDING", startedAt: t(90) },
        ],
      },
    }),
  );
  await page.route(`**/api/runs/${runId}/nodes/*/logs**`, (route) =>
    route.fulfill({ json: { kind: "none", nodeId: "n2", message: "No logs for this node." } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".rtl-row")).toHaveCount(4);

  // Four phases, four shapes, so a greyscale print still reads.
  const marks = modal.locator('.phase-mark [aria-hidden="true"]');
  await expect(marks).toHaveText(["✓", "✗", "◐", "◷"]);
  expect(new Set(await marks.allTextContents()).size).toBe(4);

  // The word still reads aloud for anyone who hears the row instead of seeing it.
  await expect(modal.locator(".phase-mark .sr-only")).toHaveText([
    "Succeeded",
    "Failed",
    "Running",
    "Pending",
  ]);
});

test("a timeline bar draws queue time apart from work, and only when measured", async ({
  page,
}) => {
  // 31 minutes unschedulable then 106 seconds of work must not be one 33m bar.
  const runId = "timeline-run-2";
  const t = (sec: number) =>
    new Date(Date.parse("2026-07-31T09:00:00Z") + sec * 1000).toISOString();
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [
          {
            id: "n1",
            name: "train-model",
            phase: "SUCCEEDED",
            startedAt: t(0),
            containerStartedAt: t(1860),
            finishedAt: t(1966),
          },
          // Same shape from a connector that reports no container start.
          {
            id: "n2",
            name: "publish",
            phase: "SUCCEEDED",
            startedAt: t(1966),
            finishedAt: t(2100),
          },
        ],
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");

  const train = modal.locator(".rtl-row", { hasText: "train-model" });
  const hatch = train.locator(".rtl-queue");
  await expect(hatch).toBeVisible();
  // 31m of the bar's 32m46s is queue, so the hatch owns most of the bar.
  const share = await hatch.evaluate((el) => (el as HTMLElement).style.width);
  expect(Math.round(parseFloat(share))).toBe(95);
  await expect(train).toHaveAttribute("title", /waited 31m00s for its pod, then ran for 1m46s/);

  // No container start degrades to a plain bar, not a zero-width hatch.
  const publish = modal.locator(".rtl-row", { hasText: "publish" });
  await expect(publish.locator(".rtl-bar")).toBeVisible();
  await expect(publish.locator(".rtl-queue")).toHaveCount(0);
});

test("a bar shows where the work went, and shows nothing when nobody measured it", async ({
  page,
}) => {
  // Four of train-model's five working minutes were an artifact load, not its own work.
  const runId = "timeline-run-3";
  const t = (sec: number) =>
    new Date(Date.parse("2026-07-31T09:00:00Z") + sec * 1000).toISOString();
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [
          {
            id: "n1",
            name: "train-model",
            phase: "SUCCEEDED",
            startedAt: t(0),
            containerStartedAt: t(60),
            finishedAt: t(360),
            // Log saving was timed at under a millisecond; artifact saving never was.
            segments: { podCreationMs: 12000, artifactLoadMs: 240000, logSaveMs: 0 },
          },
          // The common case: the OTLP receiver is off, so this step carries nothing.
          { id: "n2", name: "publish", phase: "SUCCEEDED", startedAt: t(360), finishedAt: t(400) },
        ],
      },
    }),
  );
  await page.route(`**/api/runs/${runId}/nodes/*/logs**`, (route) =>
    route.fulfill({ json: { kind: "none", nodeId: "n1", message: "No logs for this node." } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");
  const train = modal.locator(".rtl-row", { hasText: "train-model" });

  // The load owns two thirds of the bar, and starts after the queue and not at 0.
  const load = train.locator(".rtl-part-artifactLoad");
  await expect(load).toBeVisible();
  const geom = await load.evaluate((el) => [
    (el as HTMLElement).style.left,
    (el as HTMLElement).style.width,
  ]);
  expect(geom.map((v) => Math.round(parseFloat(v)))).toEqual([20, 67]);
  const queue = await train
    .locator(".rtl-queue")
    .evaluate((el) => parseFloat((el as HTMLElement).style.width));
  expect(parseFloat(geom[0])).toBeGreaterThanOrEqual(queue);

  // Measured at zero draws a tick; never measured draws nothing at all.
  const tick = train.locator(".rtl-part-logSave");
  await expect(tick).toHaveCount(1);
  expect((await tick.boundingBox())?.width ?? 0).toBeGreaterThanOrEqual(2);
  await expect(train.locator(".rtl-part-artifactSave")).toHaveCount(0);

  // A step nobody traced keeps the bar it already had: no empty shell over it.
  const publish = modal.locator(".rtl-row", { hasText: "publish" });
  await expect(publish.locator(".rtl-bar")).toBeVisible();
  await expect(publish.locator(".rtl-part")).toHaveCount(0);

  // The rest of the bar is left bare, and only the words call it unexplained.
  await expect(train).toHaveAttribute("title", /Artifact load 4m00s.*48s unexplained/);
  await train.click();
  const legend = modal.locator(".run-node-row.selected .rtl-work-legend");
  await expect(legend).toContainText("Artifact load 4m00s");
  await expect(legend).toContainText("Log save <1ms");
  await expect(legend).toContainText("48s unexplained");
  await expect(legend).not.toContainText("Artifact save");

  // Open the untraced step and it says nothing, not "all of it unexplained".
  await publish.click();
  await expect(modal.locator(".run-node-row.selected")).toContainText("publish");
  await expect(modal.locator(".run-node-row.selected .rtl-work-legend")).toHaveCount(0);
});

test("Re-run on a failed run opens the fresh re-dispatched run (878.4)", async ({
  page,
}) => {
  // A failed run reached via the failure-notification deep-link: the debug loop must
  // not dead-end. Clicking Re-run re-dispatches the same workflow and opens the new
  // run in the same detail view. The dispatch + both runs are mocked (no cluster).
  const runId = "failed-run-abc";
  const newRunId = "rerun-run-def";
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: { id: runId, workflowId: "wf1", connectorId: "c1", phase: "FAILED", message: "boom", nodes: [] },
    }),
  );
  let rerunPosted = false;
  await page.route(`**/api/runs/${runId}/rerun`, (route) => {
    rerunPosted = route.request().method() === "POST";
    return route.fulfill({ json: { runId: newRunId } });
  });
  await page.route(`**/api/runs/${newRunId}`, (route) =>
    route.fulfill({
      json: { id: newRunId, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [] },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".phase-badge")).toContainText("Failed");

  // Re-run opens the drawer; sending it fires the POST and offers the fresh run, which opens on a click.
  await modal.getByRole("button", { name: "Re-run" }).click();
  await page.getByRole("dialog", { name: "Re-run" }).getByRole("button", { name: "Re-run with the same inputs" }).click();
  expect(rerunPosted).toBe(true);
  await modal.getByRole("link", { name: "Open the new run" }).click();
  await expect(modal.locator(".phase-badge")).toContainText("Succeeded");
});

test("collecting logs say they are loading and offer a manual Refresh that pulls them", async ({
  page,
}) => {
  // Serves "collecting" until the test flips the feed, then real content.
  const runId = "collecting-run-1";
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [{ id: "pod-1", name: "hello-world", phase: "SUCCEEDED" }],
      },
    }),
  );
  let serveContent = false;
  await page.route(`**/api/runs/${runId}/nodes/pod-1/log-range**`, (route) =>
    route.fulfill({
      json: serveContent
        ? { kind: "content", nodeId: "pod-1", content: "hello world", total: 1, first: 1, hits: [], hitsTotal: 0, slices: [0] }
        : { kind: "collecting", nodeId: "pod-1", message: "collecting logs…" },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?step=pod-1`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".phase-badge").first()).toContainText("Succeeded");

  // No alarming wording while the logs are on their way, and a Refresh button.
  await expect(modal.locator(".rp-empty")).toContainText("Logs are still arriving.");
  const refresh = modal.getByRole("button", { name: "Refresh logs" });
  await expect(refresh).toBeVisible();

  // Once Loki has the lines, a manual Refresh pulls them without reopening the run.
  serveContent = true;
  await refresh.click();
  await expect(modal.locator(".rp-line")).toContainText("hello world");
});

test("a pending run says which lock it waits on and who holds it, and never how many are ahead (4w9.17)", async ({
  page,
}) => {
  // A mutex queue, an unplaceable pod and a slow image pull all render as the same
  // grey PENDING badge, so the person who built the workflow cannot tell them apart.
  // Argo's status.synchronization names the lock and its current holder; it
  // publishes no queue ordering anywhere, so the run view must name the holder and
  // must not claim a position in the queue.
  const runId = "stuck-run-1";
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "RUNNING",
        nodes: [
          {
            id: "pod-1",
            name: "deploy",
            phase: "PENDING",
            startedAt: new Date(Date.now() - 291_000).toISOString(),
            wait: { kind: "mutex", lock: "deploy-lock", holder: "release-prod" },
          },
          {
            id: "pod-2",
            name: "train-model",
            phase: "PENDING",
            startedAt: new Date(Date.now() - 724_000).toISOString(),
            message: "Unschedulable: 0/9 nodes are available: 9 Insufficient nvidia.com/gpu.",
            wait: { kind: "unschedulable" },
          },
        ],
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".run-node-wait")).toHaveCount(2);
  // Scoped by step, not by position: the reader can reorder the list.
  const deploy = modal.locator(".run-node-row", { hasText: "deploy" });
  const train = modal.locator(".run-node-row", { hasText: "train-model" });

  // The lock and its holder are both named, and the wait is timed.
  const deployWait = deploy.locator(".run-node-wait");
  await expect(deployWait).toContainText("Waiting on mutex");
  await expect(deployWait).toContainText("deploy-lock");
  await expect(deployWait).toContainText("held by");
  await expect(deployWait).toContainText("release-prod");
  await expect(deployWait).toContainText("4m51s");

  // The scheduler's own sentence survives verbatim next to the timed summary.
  await expect(train.locator(".run-node-wait")).toContainText("12m04s");
  await expect(train.locator(".run-node-msg")).toContainText(
    "0/9 nodes are available",
  );

  // Nothing anywhere in the run view may claim a queue position: Argo does not
  // report one, and "two runs ahead of you" would be invented.
  await expect(modal).not.toContainText(/ahead/i);
  await expect(modal).not.toContainText(/in queue|queue position/i);
});

// The other side of the test above: a queue we run is a queue we can count.
test("a run held by dagweave says what is ahead of it", async ({
  page,
}) => {
  const runId = "queued-run-1";
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "QUEUED",
        nodes: [],
        queueWait: {
          position: 3,
          reason: "team-ceiling",
          queuedAt: new Date(Date.now() - 252_000).toISOString(),
        },
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");
  const wait = modal.locator(".run-queue-wait");

  await expect(wait).toContainText("2 of your team's runs are ahead of it");
  // Ticking while the test runs, so only the minutes are pinned.
  await expect(wait).toContainText(/4m1\ds/);

  // Not an Argo lock, and not a promise about priority: FIFO is all there is yet.
  await expect(wait).not.toContainText(/held by|mutex|semaphore/i);
  await expect(modal).not.toContainText(/priority|fair share/i);
});

// Collapsing the two would rebuild the confusion the stuck-run work removed.
test("a run that waited in the queue and then on a lock shows both, in that order", async ({
  page,
}) => {
  const runId = "queued-then-locked";
  const queuedAt = new Date(Date.now() - 500_000).toISOString();
  const releasedAt = new Date(Date.now() - 200_000).toISOString();
  await page.route(`**/api/runs/${runId}`, (route) =>
    route.fulfill({
      json: {
        id: runId,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "RUNNING",
        queueWait: { queuedAt, releasedAt },
        nodes: [
          {
            id: "pod-1",
            name: "deploy",
            phase: "PENDING",
            startedAt: releasedAt,
            wait: { kind: "mutex", lock: "deploy-lock", holder: "release-prod" },
          },
        ],
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}?tab=overview`);
  const modal = page.locator(".rp");
  const queueWait = modal.locator(".run-queue-wait");
  const lockWait = modal
    .locator(".run-node-row", { hasText: "deploy" })
    .locator(".run-node-wait");

  // Released, not erased: the lock wait did not take the queue wait's place.
  await expect(queueWait).toContainText("Waited 5m00s in Dagweave's queue");
  await expect(lockWait).toContainText("Waiting on mutex");
  await expect(lockWait).toContainText("deploy-lock");
  await expect(lockWait).toContainText("held by");
  await expect(lockWait).toContainText("release-prod");

  // In the order they happened: the queue first, the lock under it.
  const queueBox = await queueWait.boundingBox();
  const lockBox = await lockWait.boundingBox();
  expect(queueBox).not.toBeNull();
  expect(lockBox).not.toBeNull();
  expect(queueBox!.y).toBeLessThan(lockBox!.y);

  // Neither line answers for the other.
  await expect(queueWait).not.toContainText(/held by|mutex|semaphore/i);
  await expect(lockWait).not.toContainText(/ahead|in line|team runs/i);
});

// The workspace list mixes seeded globals in with your own workflows, and the
// server refuses to update a global. Opening one must therefore detach its id, or
// every autosave that follows PUTs an id the server will never match and 404s.
test("opens a read-only global as an unsaved copy, so autosave creates instead of 404ing", async ({
  page,
}) => {
  const tag = `ro-${Date.now()}`;
  // Installed before the first save, because the list the modal renders is only
  // refetched on save, and it is that copy the editor reads the flag from.
  const writes: string[] = [];
  await page.route("**/api/workflows**", async (route) => {
    const method = route.request().method();
    const path = new URL(route.request().url()).pathname;
    if (method === "PUT" || method === "POST") {
      writes.push(`${method} ${path}`);
    }
    if (method !== "GET" || path !== "/api/workflows") {
      await route.fallback();
      return;
    }
    const res = await route.fetch();
    const list = (await res.json()) as { id: string; name: string }[];
    await route.fulfill({
      json: list.map((w) => (w.name === tag ? { ...w, readOnly: true } : w)),
    });
  });

  await openBlank(page);
  await loadExample(page, "hello world");
  await page.locator(".name-input").fill(tag);
  await waitSaved(page);
  writes.length = 0;

  await wfMenu(page, "Workflows");
  await page.locator(".ws-item").filter({ hasText: tag }).locator(".ws-item-open").click();
  // Let the load's own (skipped) autosave pass, so the edit below is a fresh one.
  await page.waitForTimeout(1500);
  await page.locator(".name-input").fill(`${tag}-edited`);
  await waitSaved(page);

  expect(writes.filter((w) => w.startsWith("PUT"))).toEqual([]);
  expect(writes.some((w) => w === "POST /api/workflows")).toBe(true);
});

// The store mints its own id but keeps the posted body as-is, so a blueprint or a duplicate leaves a row whose IR names some other id.
test("autosaves to the id a workflow was opened under, not the one its IR claims", async ({
  page,
}) => {
  const tag = `stale-${Date.now()}`;

  // Posted before the app mounts: the workspace list is fetched once, on mount.
  const blueprints = await (await page.request.get("/api/blueprints")).json();
  const bp = (blueprints as { id: string; ir: Record<string, unknown> }[]).find(
    (b) => b.id === "etl-csv-validate-clean",
  );
  if (!bp) throw new Error("blueprint etl-csv-validate-clean missing");
  expect(bp.ir.workflowId).toBe("etl-csv-validate-clean");
  const created = await page.request.post("/api/workflows", {
    data: { ...bp.ir, name: tag },
  });
  const realId = ((await created.json()) as { id: string }).id;
  expect(realId).not.toBe("etl-csv-validate-clean");

  const puts: string[] = [];
  page.on("request", (r) => {
    const path = new URL(r.url()).pathname;
    if (r.method() === "PUT" && /^\/api\/workflows\/[^/]+$/.test(path)) puts.push(path);
  });

  await openBlank(page);
  await wfMenu(page, "Workflows");
  await page.locator(".ws-item").filter({ hasText: tag }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(tag);
  // The load keeps the id and suppresses its own autosave; a read-only global would leave the indicator on idle instead.
  await waitSaved(page);
  await page.locator(".name-input").fill(`${tag}-edited`);
  // waitSaved reads the same here whether the edit autosaved or nothing happened, because the load already said Saved.
  await expect.poll(() => puts.length).toBeGreaterThan(0);

  // Aim at the body's id instead and it 404s under auth, or without teams overwrites the row it names.
  await expect
    .poll(async () => {
      const w = await (await page.request.get(`/api/workflows/${realId}`)).json();
      return (w as { name: string }).name;
    })
    .toBe(`${tag}-edited`);
  expect([...new Set(puts)]).toEqual([`/api/workflows/${realId}`]);
});
