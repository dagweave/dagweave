import { test, expect, type Page } from "@playwright/test";
import { openWorkflowAdvanced } from "./support/inspector";

import { openHeaderItem } from "./support/header";

// podResources and pendingTimeout only survive on some clusters: both need Argo
// 4.1, and podResources also needs the Kubernetes PodLevelResources gate, on by
// default from 1.34. The connector reports what it found on the cluster, and the
// inspector has to say what that cluster will do with each field. The three
// answers each get asserted here, on the rendered line rather than the state
// behind it: the cluster honours it, the cluster drops it, and we cannot tell.
// Nothing reported must never render as an old cluster.

type Served = {
  argoVersion?: string;
  kubernetesVersion?: string;
  argoVersionSource?: string;
  features?: { name: string; enabled: boolean }[];
  draApiState?: "served" | "absent";
  draApiVersion?: string;
};

// Answer the connectors list with one online connector serving `argo`, reporting
// whatever versions the case is about. Only the GET is intercepted; everything
// else falls through to the real in-memory API.
async function mockCluster(page: Page, served: Served | null) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") {
      await route.fallback();
      return;
    }
    await route.fulfill({
      json:
        served === null
          ? []
          : [
              {
                id: "conn-v",
                name: "prod-cluster",
                status: "online",
                servedInstances: [
                  {
                    argoInstanceId: "default",
                    namespace: "argo",
                    healthy: true,
                    ...served,
                  },
                ],
              },
            ],
    });
  });
}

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

// The workflow-level Pod resources section's verdict line.
function workflowPodResourcesNote(page: Page) {
  return page.locator("#sec-pod-resources .cluster-note");
}

async function openWorkflowPodResources(page: Page, served: Served | null) {
  await mockCluster(page, served);
  await openBlank(page);
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);
  const section = page.locator("#sec-pod-resources");
  await expect(section).toBeVisible();
  // Pod resources ships collapsed, so open it before reading the note.
  if ((await section.locator(".insp-section-body").count()) === 0) {
    await section.locator(".insp-section-head").click();
  }
  return section;
}

test("a cluster that can honour a pod budget confirms it, naming both versions", async ({
  page,
}) => {
  await openWorkflowPodResources(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  const note = workflowPodResourcesNote(page);
  await expect(note).toContainText("prod-cluster runs Argo v4.1.0");
  await expect(note).toContainText("Kubernetes v1.34.1");
  await expect(note).toContainText("The budget reaches the pod.");
  // A confirmation is not a warning and must not be painted as one.
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

test("an Argo too old for podResources says so, and names the version it found", async ({
  page,
}) => {
  await openWorkflowPodResources(page, {
    argoVersion: "v4.0.3",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  const note = workflowPodResourcesNote(page);
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText(
    "prod-cluster runs Argo v4.0.3, which drops podResources",
  );
  await expect(note).toContainText("It needs 4.1");
});

test("Argo 4.1 on a pre-1.34 Kubernetes warns about the gate, not about Argo", async ({
  page,
}) => {
  await openWorkflowPodResources(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.31.4",
    argoVersionSource: "controller-metric",
  });
  const note = workflowPodResourcesNote(page);
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("prod-cluster runs Kubernetes v1.31.4");
  await expect(note).toContainText("PodLevelResourcesDropped");
  await expect(note).not.toContainText("which drops podResources");
});

test("no connected cluster says the answer is unknown instead of guessing at one", async ({
  page,
}) => {
  await openWorkflowPodResources(page, null);
  const note = workflowPodResourcesNote(page);
  await expect(note).toContainText("No cluster is connected.");
  await expect(note).toContainText(
    "Pod-level resources need Argo 4.1 and the Kubernetes PodLevelResources gate",
  );
  // Unknown is not a verdict against the cluster, so it is not coloured as one.
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

test("a connector that reported no Argo version says that, rather than reading as old", async ({
  page,
}) => {
  await openWorkflowPodResources(page, { kubernetesVersion: "v1.34.1" });
  const note = workflowPodResourcesNote(page);
  await expect(note).toContainText("prod-cluster reported no Argo version.");
  await expect(note).not.toHaveClass(/cluster-note-warn/);
  await expect(note).not.toContainText("v4.0");
});

test("a controller with no version metric is dated by the bound it carries, with no invented number", async ({
  page,
}) => {
  await openWorkflowPodResources(page, { argoVersionSource: "pre-metric" });
  const note = workflowPodResourcesNote(page);
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText(
    "an Argo controller older than v3.6.0, which drops podResources",
  );
});

test("a version read off the argoexec image tag owns up to where the number came from", async ({
  page,
}) => {
  await openWorkflowPodResources(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "image-tag",
  });
  const note = workflowPodResourcesNote(page);
  await expect(note).toContainText("prod-cluster runs Argo v4.1.0");
  await expect(note).toContainText(
    "That version comes from the argoexec image tag",
  );
  // The controller's own metric carries no such caveat.
  await openWorkflowPodResources(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  await expect(workflowPodResourcesNote(page)).not.toContainText(
    "argoexec image tag",
  );
});

// pendingTimeout has no workflow-level control: it is a template field, so its
// verdict rides the step's Advanced form next to the input it is about.
async function openStepAdvanced(page: Page, served: Served | null) {
  await mockCluster(page, served);
  await openBlank(page);

  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page
    .locator(".node-picker-name")
    .filter({ hasText: /^Manually$/ })
    .click();

  const trigger = page.locator(".react-flow__node").last();
  await trigger.click();
  await trigger.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page
    .locator(".node-picker-name")
    .filter({ hasText: /^Container$/ })
    .click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();

  await page.locator(".wf-node").first().click();
  const advanced = page.locator("#sec-advanced");
  await advanced.locator(".insp-section-head").first().click();
  return advanced
    .locator(".insp-sections > .insp-section")
    .filter({ hasText: "Scheduling & retries" })
    .locator(".cluster-note");
}

test("Argo 4.1 confirms the step's pending timeout is applied", async ({ page }) => {
  const note = await openStepAdvanced(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  await expect(note).toContainText(
    "prod-cluster runs Argo v4.1.0, which fails a pod left Pending past this.",
  );
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

test("Argo 4.0 says the pending timeout is dropped and what that leaves behind", async ({
  page,
}) => {
  const note = await openStepAdvanced(page, {
    argoVersion: "v4.0.3",
    argoVersionSource: "controller-metric",
  });
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText(
    "prod-cluster runs Argo v4.0.3, which drops pendingTimeout. It needs 4.1, so nothing times the pod out of Pending.",
  );
});

test("with nothing connected the pending timeout note states the requirement, not a verdict", async ({
  page,
}) => {
  const note = await openStepAdvanced(page, null);
  await expect(note).toContainText(
    "No cluster is connected. pendingTimeout needs Argo 4.1.",
  );
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

// resourceClaims is gated twice like podResources, but the second gate is
// Kubernetes' DynamicResourceAllocation, and a cluster that lacks it strips the
// claims and reports nothing at all. The note is the only place that says so
// before the run, and it has to stop short of promising the device: nothing
// reports whether a DRA driver is installed.
async function openWorkflowResourceClaims(page: Page, served: Served | null) {
  await mockCluster(page, served);
  await openBlank(page);
  await gearMenu(page, "Workflow settings");
  await openWorkflowAdvanced(page);
  const section = page.locator("#sec-resource-claims");
  await section.scrollIntoViewIfNeeded();
  if ((await section.locator(".insp-section-body").count()) === 0) {
    await section.getByRole("button", { name: /Resource claims/ }).click();
  }
  return section.locator(".cluster-note");
}

test("a cluster with DRA on says the claim reaches the pod, and no more than that", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  await expect(note).toContainText("prod-cluster runs Argo v4.1.0");
  await expect(note).toContainText(
    "DynamicResourceAllocation is on by default, so the claim reaches the pod",
  );
  // The half we cannot see has to be named, not implied by an unqualified yes.
  await expect(note).toContainText("Dagweave can't check");
  await expect(note).toContainText("stays Pending unless a DRA driver publishes");
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

test("an Argo too old for resourceClaims says the pod runs with nothing attached", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.0.3",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText(
    "prod-cluster runs Argo v4.0.3, which drops resourceClaims",
  );
  await expect(note).toContainText("the pod runs with no device attached");
});

test("Argo 4.1 on a pre-1.34 Kubernetes blames the gate, and says the loss is silent", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.31.4",
    argoVersionSource: "controller-metric",
  });
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("prod-cluster runs Kubernetes v1.31.4");
  await expect(note).toContainText(
    "turns the gate on and serves the resource.k8s.io API",
  );
  // Unlike a dropped pod budget, nothing anywhere reports this.
  await expect(note).toContainText("nothing in the run says so");
  await expect(note).not.toContainText("which drops resourceClaims");
});

test("with nothing connected the claims note states what DRA needs, not a verdict", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, null);
  await expect(note).toContainText("No cluster is connected.");
  await expect(note).toContainText(
    "Resource claims need Argo 4.1 and the Kubernetes DynamicResourceAllocation gate, on by default from 1.34. Allocating the device also needs a DRA driver installed on the cluster.",
  );
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

// Above, the version is all an older connector reports. Below, discovery answered, and that is taken first.

test("a cluster that reports the group served is believed over its Kubernetes version", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.31.4",
    argoVersionSource: "controller-metric",
    draApiState: "served",
    draApiVersion: "v1",
  });
  // 1.31 is before the gate defaults on, and an operator turned it on anyway.
  await expect(note).not.toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("serves resource.k8s.io/v1");
  await expect(note).toContainText("so the claim reaches the pod");
  await expect(note).toContainText("Dagweave can't check");
  await expect(note).not.toContainText("v1.31.4");
});

test("a 1.34 cluster that serves no resource.k8s.io is warned about, not cleared", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
    draApiState: "absent",
  });
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("serves no resource.k8s.io API");
  await expect(note).toContainText("the pod runs without the device");
  // The version says on-by-default here, and it is wrong, so it must not be quoted.
  await expect(note).not.toContainText("on by default, so the claim reaches the pod");
});

test("a beta-only DRA API is not a warning, because Argo never calls the group", async ({
  page,
}) => {
  const note = await openWorkflowResourceClaims(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
    draApiState: "served",
    draApiVersion: "v1beta1",
  });
  // Argo v4.1.0 sets a core/v1 pod field and imports nothing from k8s.io/api/resource.
  await expect(note).not.toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("serves resource.k8s.io/v1beta1");
  await expect(note).toContainText("so the claim reaches the pod");
  await expect(note).toContainText("Dagweave can't check");
});

test("the step's own claims control carries the verdict too, beside the control", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.0.3",
    argoVersionSource: "controller-metric",
  });
  // Found by the field it sits under, because every note here says "claim".
  const note = page.locator(
    '#sec-advanced [data-field="resourceClaims"] .cluster-note',
  );
  await expect(note).toHaveCount(1);
  await expect(note).toContainText(
    "prod-cluster runs Argo v4.0.3, which drops resourceClaims",
  );
});

// container.resources.claims is the other half of a device and is gated once,
// not twice: it rides Argo's plain corev1.Container, so no Argo version drops it
// and only the DynamicResourceAllocation gate decides whether it survives. Its
// verdict therefore reads the gate first, and the Argo version means something
// different to it than to the pod-level list beside it.
function containerClaimsNote(page: Page) {
  return page.locator('#sec-advanced [data-field="containerClaims"] .cluster-note');
}

test("a container claim on a DRA cluster is cleared without waiting on Argo's version", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  const note = containerClaimsNote(page);
  await expect(note).toContainText("asks its pod for the device by name");
  await expect(note).not.toHaveClass(/cluster-note-warn/);
  // The device is still nobody's promise to make here.
  await expect(note).toContainText("Dagweave can't check");
});

test("Argo 4.0 does not drop a container claim, so the note says rejected and not dropped", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.0.3",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  const note = containerClaimsNote(page);
  await expect(note).toHaveClass(/cluster-note-warn/);
  // 4.0 keeps this field and drops the one declaring it, so blaming this one lies.
  await expect(note).not.toContainText("which drops containerClaims");
  await expect(note).toContainText("this name is kept");
  await expect(note).toContainText("drops the pod's resourceClaims");
  await expect(note).toContainText(
    "rejects the whole pod",
  );
});

test("the pod half and the container half disagree on 4.0 without contradicting each other", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.0.3",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
  });
  const pod = page.locator(
    '#sec-advanced [data-field="resourceClaims"] .cluster-note',
  );
  const container = containerClaimsNote(page);
  // Both render at once, and each names the field it is about.
  await expect(pod).toHaveCount(1);
  await expect(container).toHaveCount(1);
  await expect(pod).toContainText("which drops resourceClaims");
  // The container's note must not repeat the pod's verdict as its own.
  await expect(container).not.toContainText("which drops resourceClaims");
  await expect(container).not.toContainText("the pod runs with no device attached");
});

test("a cluster without the DRA gate blames the gate for the container half too", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.31.4",
    argoVersionSource: "controller-metric",
  });
  const note = containerClaimsNote(page);
  await expect(note).toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("prod-cluster runs Kubernetes v1.31.4");
  await expect(note).toContainText("strips this name and the pod's claim together");
  // With the gate off both halves go, so Argo is not the story and is not named.
  await expect(note).not.toContainText("Argo");
});

test("a beta-only DRA API still keeps the container's name, which needs no group version", async ({
  page,
}) => {
  await openStepAdvanced(page, {
    argoVersion: "v4.1.0",
    kubernetesVersion: "v1.34.1",
    argoVersionSource: "controller-metric",
    draApiState: "served",
    draApiVersion: "v1beta1",
  });
  const note = containerClaimsNote(page);
  // The pod note clears this cluster too, and no group version reaches the container half at all.
  await expect(note).not.toHaveClass(/cluster-note-warn/);
  await expect(note).toContainText("serves resource.k8s.io/v1beta1");
  await expect(note).toContainText("asks its pod for the device by name");
});

test("with nothing connected the container claim note states the gate, not a verdict", async ({
  page,
}) => {
  await openStepAdvanced(page, null);
  const note = containerClaimsNote(page);
  await expect(note).toContainText("No cluster is connected.");
  await expect(note).toContainText(
    "A container names a claim its pod declares.",
  );
  await expect(note).toContainText("No Argo version gates the field itself.");
  await expect(note).not.toHaveClass(/cluster-note-warn/);
});

// A stock install: the four features that ship on, the three that ship off.
const STOCK = [
  { name: "submit", enabled: true },
  { name: "status", enabled: true },
  { name: "logs", enabled: true },
  { name: "artifacts", enabled: true },
  { name: "sources", enabled: false },
  { name: "runIdentity", enabled: false },
  { name: "ephemeralNamespaces", enabled: false },
];

function withLogsOff() {
  return STOCK.map((f) => (f.name === "logs" ? { ...f, enabled: false } : f));
}

// The toggles land on the connector card, where an operator goes to ask why a
// panel is empty.
async function openConnectorCard(page: Page, served: Served) {
  await mockCluster(page, served);
  await openBlank(page);
  await gearMenu(page, "Clusters");
  await expect(page.locator(".modal")).toBeVisible();
  return page.locator(".connector-item").filter({ hasText: "prod-cluster" });
}

test("a cluster with logs turned off says so on its card, and names the value to flip", async ({
  page,
}) => {
  const row = await openConnectorCard(page, { features: withLogsOff() });
  const hint = row.locator(".connector-hint-features");
  await expect(hint.locator(".feature-off")).toHaveText(["logs off"]);
  await expect(hint).toContainText("Step logs stay empty");
  await expect(hint).toContainText("features.logs=true");
  await expect(hint).toContainText("Helm values");
});

test("a connector too old to report its toggles is not accused of having them off", async ({
  page,
}) => {
  const row = await openConnectorCard(page, { argoVersion: "v4.1.0" });
  await expect(row).toBeVisible();
  await expect(row.locator(".connector-hint-features")).toHaveCount(0);
});

test("a stock install is not badged for the features that ship off", async ({
  page,
}) => {
  const row = await openConnectorCard(page, { features: STOCK });
  await expect(row).toBeVisible();
  await expect(row.locator(".connector-hint-features")).toHaveCount(0);
});
