import { test, expect, type Page } from "@playwright/test";
import { openWorkflowAdvanced } from "./support/inspector";

import { openHeaderItem } from "./support/header";

// Attaching a device to a step: Argo 4.1's resourceClaims survive a round trip,
// so the editor has to be able to set one. These drive the two controls that do
// it (the step's Advanced → Resources form and the workflow's own Resource claims
// section) and read each one back out of the compiled manifest, so a control that
// writes nowhere fails here and does not look like it worked.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function gearMenu(page: Page, label: string) {
  await openHeaderItem(page, label);
}

async function openYaml(page: Page) {
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  await expect(page.locator(".yaml-drawer")).toBeVisible();
}

// CodeMirror leaves off-screen lines out of the DOM, so read the document itself.
async function yamlDoc(page: Page): Promise<string> {
  return page.evaluate(() => {
    type Host = Element & {
      cmTile?: { root?: { view?: { state: { doc: { toString(): string } } } } };
    };
    const el = document.querySelector(".yaml-drawer .cm-content") as Host | null;
    return el?.cmTile?.root?.view?.state.doc.toString() ?? "";
  });
}

// The Import modal closes only once the decompile has landed on the canvas.
async function importToCanvas(page: Page, yaml: string) {
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

function pickItem(page: Page, label: string) {
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${label}$`) });
}

// A container step through the trigger-first flow, which is how a person reaches
// the Advanced form at all.
async function addContainerStep(page: Page) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Manually").click();

  const trigger = page.locator(".react-flow__node").last();
  await trigger.click();
  await trigger.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();

  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

// Open the selected step's Advanced section, which ships collapsed. Its body is
// matched as a direct child, since the form inside is sections all the way down.
async function openAdvanced(page: Page) {
  const advanced = page.locator("#sec-advanced");
  const body = page.locator("#sec-advanced > .insp-section-body");
  await advanced.scrollIntoViewIfNeeded();
  if ((await body.count()) === 0) {
    await advanced.getByRole("button", { name: /Advanced/ }).click();
  }
  await expect(body).toBeVisible();
  return advanced;
}

test("a step can claim a device without touching the YAML", async ({ page }) => {
  await openBlank(page);
  await addContainerStep(page);
  await page.locator(".react-flow__node").last().click();

  const advanced = await openAdvanced(page);
  await advanced.locator("#root_resourceClaims__add").click();
  await advanced.locator("#root_resourceClaims_0_name").fill("accelerator");
  await advanced
    .locator("#root_resourceClaims_0_resourceClaimTemplateName")
    .fill("example-device-claim-template");

  await openYaml(page);
  await expect
    .poll(() => yamlDoc(page))
    .toContain("resourceClaimTemplateName: example-device-claim-template");
  const doc = await yamlDoc(page);
  expect(doc).toContain("name: accelerator");
  // The step's list and no second copy of it.
  expect(doc.match(/^\s*resourceClaims:$/gm)?.length).toBe(1);
});

// Drawn from the IR schema, so a wrong name in ADVANCED_SECTIONS hides it.
test("a claimed device reaches the container that asks for it", async ({
  page,
}) => {
  await openBlank(page);
  await addContainerStep(page);
  await page.locator(".react-flow__node").last().click();

  const advanced = await openAdvanced(page);
  await advanced.locator("#root_resourceClaims__add").click();
  await advanced.locator("#root_resourceClaims_0_name").fill("accelerator");
  await advanced
    .locator("#root_resourceClaims_0_resourceClaimTemplateName")
    .fill("example-device-claim-template");
  await advanced.locator("#root_containerClaims__add").click();
  await advanced.locator("#root_containerClaims_0").fill("accelerator");

  await openYaml(page);
  await expect.poll(() => yamlDoc(page)).toContain("claims:");
  const doc = await yamlDoc(page);
  // The pod's reservation, and the container asking for it by the same name.
  expect(doc).toContain("resourceClaims:");
  expect(doc.match(/^\s*- name: accelerator$/gm)?.length).toBe(2);
});

const IMPORTED_CLAIM_WF = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: imported-claim
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: gpu-step
  - name: gpu-step
    resourceClaims:
    - name: accelerator
      resourceClaimTemplateName: example-device-claim-template
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`;

// A step carrying claims imports as editable, not as a read-only passthrough.
test("an imported step's claim lands in the form and can be changed", async ({
  page,
}) => {
  await openBlank(page);
  await importToCanvas(page, IMPORTED_CLAIM_WF);
  await page.locator(".react-flow__node").first().click();

  const advanced = await openAdvanced(page);
  await expect(advanced.locator("#root_resourceClaims_0_name")).toHaveValue(
    "accelerator",
  );
  await expect(
    advanced.locator("#root_resourceClaims_0_resourceClaimTemplateName"),
  ).toHaveValue("example-device-claim-template");

  await advanced
    .locator("#root_resourceClaims_0_resourceClaimTemplateName")
    .fill("example-large-device-claim-template");

  // The edit has to replace the imported value, not sit alongside it.
  await openYaml(page);
  await expect
    .poll(() => yamlDoc(page))
    .toContain("resourceClaimTemplateName: example-large-device-claim-template");
  expect(await yamlDoc(page)).not.toContain(
    ": example-device-claim-template",
  );
});

// A sidecar is what holds this one raw, not the claim, so it lands as a verbatim
// passthrough with a device on it.
const RAW_CLAIM_WF = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: raw-claim
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: gpu-step
        template: gpu-step
  - name: gpu-step
    resourceClaims:
    - name: accelerator
      resourceClaimTemplateName: example-device-claim-template
    podResources:
      limits:
        cpu: "2"
    container:
      image: busybox
      command: [sh, -c]
      args: ["sleep 5"]
    sidecars:
    - name: helper
      image: busybox
`;

async function openRawClaims(page: Page) {
  const section = page.locator("#sec-raw-resourceclaims");
  await section.scrollIntoViewIfNeeded();
  if ((await section.locator(".insp-section-body").count()) === 0) {
    await section.getByRole("button", { name: /Resource claims/ }).click();
  }
  return section;
}

test("a step held raw by a sidecar can still be given a device", async ({
  page,
}) => {
  await openBlank(page);
  await importToCanvas(page, RAW_CLAIM_WF);
  await page.locator(".react-flow__node").first().click();
  // Its pod budget is a form field, and the device beside it is editable too.
  await expect(page.locator("#sec-raw-podresources")).toHaveCount(1);

  const section = await openRawClaims(page);
  const row = section.locator(".params-row").first();
  await expect(row.locator(".params-name")).toHaveValue("accelerator");
  await expect(row.locator(".params-value")).toHaveValue(
    "example-device-claim-template",
  );

  await row.locator(".params-value").fill("example-large-device-claim-template");

  // The edit patches the verbatim manifest and does not sit beside it.
  await openYaml(page);
  await expect
    .poll(() => yamlDoc(page))
    .toContain("resourceClaimTemplateName: example-large-device-claim-template");
  expect(await yamlDoc(page)).not.toContain(": example-device-claim-template");
});

test("a raw step's claims count as covered on the meter", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, RAW_CLAIM_WF);
  await page.locator(".react-flow__node").first().click();

  // The two left raw are the empty inputs and outputs the round trip hands back.
  await expect(page.locator("#sec-raw .insp-raw-meter")).toContainText(
    "6/8 visual · 2 raw",
  );

  // Dropping the only claim drops the key, so the meter loses a control and a key.
  const section = await openRawClaims(page);
  await section.locator(".params-remove").first().click();
  await expect(page.locator("#sec-raw .insp-raw-meter")).toContainText(
    "5/7 visual · 2 raw",
  );
});

test("the workflow can claim a device for every pod it runs", async ({ page }) => {
  await openBlank(page);
  await addContainerStep(page);

  await gearMenu(page, "Workflow settings");

  await openWorkflowAdvanced(page);
  const section = page.locator("#sec-resource-claims");
  await section.scrollIntoViewIfNeeded();
  if ((await section.locator(".insp-section-body").count()) === 0) {
    await section.getByRole("button", { name: /Resource claims/ }).click();
  }
  await expect(section).toContainText("No resource claims yet.");

  await section.getByRole("button", { name: "Add resource claim" }).click();
  const row = section.locator(".params-row").first();
  await expect(row.locator(".params-name")).toBeFocused();
  await row.locator(".params-name").fill("accelerator");
  await row.locator("select").selectOption("existing");
  await row.locator(".params-value").fill("shared-accelerator");

  await openYaml(page);
  await expect
    .poll(() => yamlDoc(page))
    .toContain("resourceClaimName: shared-accelerator");
  // Workflow-wide, so it sits on the spec and not on the step's template.
  const doc = await yamlDoc(page);
  expect(doc.match(/^ {2}resourceClaims:$/gm)?.length).toBe(1);
});

// A declared device no container names costs the pod a real device and changes
// nothing about the run, so neither Argo nor the API server objects.
// The editor is the only thing that can say so, and these drive it.
const ORPHAN_NOTE = ".claim-orphan-note";

async function openWorkflowClaims(page: Page) {
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);
  const section = page.locator("#sec-resource-claims");
  await section.scrollIntoViewIfNeeded();
  if ((await section.locator(".insp-section-body").count()) === 0) {
    await section.getByRole("button", { name: /Resource claims/ }).click();
  }
  return section;
}

test("a workflow device no step asks for says so, and stops once one does", async ({
  page,
}) => {
  await openBlank(page);
  await addContainerStep(page);

  const section = await openWorkflowClaims(page);
  await section.getByRole("button", { name: "Add resource claim" }).click();
  const row = section.locator(".params-row").first();
  await expect(row.locator(".params-name")).toBeFocused();
  await row.locator(".params-name").fill("accelerator");
  await row.locator(".params-value").fill("example-device-claim-template");

  await expect(section.locator(ORPHAN_NOTE)).toContainText(
    "No step uses accelerator.",
  );

  // Wiring the other half is the only edit; the manifest was already valid.
  await page.locator(".react-flow__node").last().click();
  const advanced = await openAdvanced(page);
  await advanced.locator("#root_containerClaims__add").click();
  await advanced.locator("#root_containerClaims_0").fill("accelerator");

  const again = await openWorkflowClaims(page);
  await expect(again.locator(ORPHAN_NOTE)).toHaveCount(0);
});

test("a step's own device it never asks for says so", async ({ page }) => {
  await openBlank(page);
  await addContainerStep(page);
  await page.locator(".react-flow__node").last().click();

  const advanced = await openAdvanced(page);
  await advanced.locator("#root_resourceClaims__add").click();
  await advanced.locator("#root_resourceClaims_0_name").fill("accelerator");

  await expect(advanced.locator(ORPHAN_NOTE)).toContainText(
    "This step's container doesn't use accelerator.",
  );

  await advanced.locator("#root_containerClaims__add").click();
  await advanced.locator("#root_containerClaims_0").fill("accelerator");
  await expect(advanced.locator(ORPHAN_NOTE)).toHaveCount(0);
});

// corpus/upstream/resource-claims.yaml, which ships as an example. Both halves
// are wired, but the container's half imports into the node's blueprint config
// and not Advanced, where the decompiler leaves it out so the name is not
// held twice. A check reading Advanced alone warns on a correct workflow.
const WIRED_CLAIM_WF = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: wired-claim
spec:
  entrypoint: show-devices
  resourceClaims:
  - name: accelerator
    resourceClaimTemplateName: example-device-claim-template
  templates:
  - name: show-devices
    container:
      image: busybox
      command: [sh, -c]
      args: ["echo using the allocated device"]
      resources:
        claims:
        - name: accelerator
`;

test("an imported workflow whose container already asks is left alone", async ({
  page,
}) => {
  await openBlank(page);
  await importToCanvas(page, WIRED_CLAIM_WF);

  const section = await openWorkflowClaims(page);
  await expect(section.locator(".params-name").first()).toHaveValue(
    "accelerator",
  );
  await expect(section.locator(ORPHAN_NOTE)).toHaveCount(0);
});

// Nothing here names the device, but the podSpecPatch rewrites the pod after
// the template is built and could hand it over where no form would show it. An
// unknown answer is not a no, so the section stays quiet.
const PATCHED_CLAIM_WF = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: patched-claim
spec:
  entrypoint: main
  resourceClaims:
  - name: accelerator
    resourceClaimTemplateName: example-device-claim-template
  templates:
  - name: main
    dag:
      tasks:
      - name: a
        template: worker
  - name: worker
    podSpecPatch: '{"containers":[{"name":"main","resources":{"claims":[{"name":"accelerator"}]}}]}'
    container:
      image: busybox
      command: [echo]
      args: ["hi"]
`;

test("a step that hides its containers gets no verdict", async ({ page }) => {
  await openBlank(page);
  await importToCanvas(page, PATCHED_CLAIM_WF);

  const section = await openWorkflowClaims(page);
  await expect(section.locator(".params-name").first()).toHaveValue(
    "accelerator",
  );
  await expect(section.locator(ORPHAN_NOTE)).toHaveCount(0);
});
