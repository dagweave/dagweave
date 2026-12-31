import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// L5 follow-up: the Clusters pane (Share styled, versions whole, guided connect, ranking), Git with no App,
// the per-modal error sentence, and the inspector's toggle focus and width.

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

const RAW = /\b(40\d|50\d)\b|Not Found|Internal Server Error|Bad Gateway/i;

const onlineCluster = {
  id: "conn-1",
  name: "prod-eu",
  status: "online",
  connectorVersion: "v1.4.2",
  clusterId: "c-1",
  keyFingerprint: "ab12cd34",
  lastSeenAt: new Date().toISOString(),
  servedInstances: [
    { argoInstanceId: "default", namespace: "argo", healthy: true, argoVersion: "v3.7.4", kubernetesVersion: "v1.31.2" },
  ],
};

async function stubClusters(page: Page, list: unknown[] = [onlineCluster]) {
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return route.fulfill({ json: list });
  });
}

test("Share opened from the Clusters pane is a styled dialog over the page", async ({ page }) => {
  await stubClusters(page);
  await page.goto("/settings/clusters");
  await page.locator(".connector-item").getByRole("button", { name: "Share" }).click();
  const modal = page.locator(".modal-backdrop .modal");
  await expect(modal).toBeVisible();
  const style = await modal.evaluate((el) => {
    const s = getComputedStyle(el);
    return { position: getComputedStyle(el.parentElement!).position, bg: s.backgroundColor, shadow: s.boxShadow, pad: s.paddingTop };
  });
  expect(style.position).toBe("fixed");
  expect(style.bg).not.toBe("rgba(0, 0, 0, 0)");
  expect(style.shadow).not.toBe("none");
  expect(style.pad).not.toBe("0px");
});

test("the Versions column shows the whole Argo version", async ({ page }) => {
  await stubClusters(page);
  await page.goto("/settings/clusters");
  const cell = page.locator(".connector-item .conn-versions");
  await expect(cell).toContainText("Argo v3.7.4");
  const cut = await cell.evaluate((el) => [el, ...el.querySelectorAll("*")].some((n) => n.scrollWidth > n.clientWidth));
  expect(cut).toBe(false);
  // A narrow column wraps and does not clip: nothing in the row is hidden.
  await page.setViewportSize({ width: 900, height: 800 });
  const cutNarrow = await cell.evaluate((el) => [el, ...el.querySelectorAll("*")].some((n) => n.scrollWidth > n.clientWidth));
  expect(cutNarrow).toBe(false);
});

test("Connect gives no copyable command for a loopback address, and a way to run on this machine", async ({ page }) => {
  let listed: unknown[] = [];
  let creates = 0;
  let deletes = 0;
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: listed });
    creates++;
    listed = [{ id: `conn-${creates}`, name: "first", status: "pending" }];
    return route.fulfill({
      json: {
        id: `conn-${creates}`,
        name: "first",
        status: "pending",
        enrollmentToken: `tok-${creates}`,
        helmCommand: `helm install first oci://ghcr.io/dagweave/charts/connector --namespace connector-system --create-namespace --set connectorConfig.dagweaveEndpoint=http://localhost:8080 --set-string enrollment.token=tok-${creates}`,
      },
    });
  });
  await page.route("**/api/connectors/*", (route) => {
    if (route.request().method() !== "DELETE") return route.fallback();
    deletes++;
    listed = [];
    return route.fulfill({ status: 204 });
  });
  await page.goto("/settings/clusters");
  await page.locator(".connector-add input").fill("first");
  await page.locator(".connector-add").getByRole("button", { name: "Add cluster" }).click();

  const panel = page.locator(".connector-enroll");
  await expect(panel.getByTestId("connect-loopback")).toBeVisible();
  // Plain local dev is not an error, so the notice is a hint and not the red error style.
  await expect(panel.getByTestId("connect-loopback")).not.toHaveClass(/modal-error/);
  await expect(panel.getByRole("button", { name: "Copy command", exact: true })).toHaveCount(0);
  const local = panel.getByTestId("connect-local");
  await expect(local).toContainText("k3d cluster create");
  await expect(local).toContainText("helm install first");
  await expect(local).toContainText("host.k3d.internal:8080");
  await expect(local).not.toContainText("localhost:8080");
  await expect(local).toContainText("tok-1");

  // A lost token is replaced: the old cluster goes and a new one with a new token takes its name.
  await panel.getByRole("button", { name: "New token" }).click();
  await expect(panel.getByTestId("connect-local")).toContainText("tok-2");
  // The old cluster goes only after the new token is on screen.
  await expect.poll(() => deletes).toBe(1);
  expect(creates).toBe(2);
});

test("Git with no GitHub App on the server says what it needs and the steps to set it up", async ({ page }) => {
  await page.route("**/api/git/status", (route) => route.fulfill({ json: { configured: false } }));
  await page.goto("/settings/git");
  const note = page.getByTestId("git-not-configured");
  await expect(note).toBeVisible();
  await expect(note.locator("li")).toHaveCount(4);
  await expect(note).toContainText("GITHUB_APP_ID");
  await expect(note).toContainText("GITHUB_APP_PRIVATE_KEY");
});

test("the Clusters pane ranks the open workflow's clusters in place", async ({ page }) => {
  const res = await page.request.post("/api/workflows", {
    data: { name: `rank-${Date.now()}`, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  await stubClusters(page);
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({
      json: {
        clusters: [
          { connectorId: "conn-1", connectorName: "prod-eu", argoInstanceId: "default", namespace: "argo", available: true, rank: 1, unschedulable: 0, podWaitSeconds: null, podWaitSamples: 0 },
        ],
      },
    }),
  );
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await openHeaderItem(page, "Clusters");
  const pane = page.getByTestId("cluster-rank-pane");
  await expect(pane).toBeVisible();
  await expect(pane.getByTestId("cluster-ranking")).toContainText("prod-eu");
  // A pane, not a dialog: no backdrop over the page.
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
});

test("the Clusters pane says a workflow is needed when none is open", async ({ page }) => {
  await stubClusters(page);
  await page.goto("/settings/clusters");
  await expect(page.getByTestId("cluster-rank-none")).toBeVisible();
});

test("a bare status from the server in a dialog becomes a sentence with a next step", async ({ page }) => {
  await stubClusters(page, []);
  // Add cluster: a JSON body that is only a status phrase.
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    return route.fulfill({ status: 502, contentType: "application/json", body: JSON.stringify({ error: "502 Bad Gateway" }) });
  });
  await page.goto("/settings/clusters");
  await page.locator(".connector-add input").fill("x");
  await page.locator(".connector-add").getByRole("button", { name: "Add cluster" }).click();
  const err = page.locator(".settings-pane .modal-error");
  await expect(err).toBeVisible();
  await expect(err).not.toContainText(RAW);
  await expect(err).toContainText(/try again/i);
});

test("Share's 404 and 500 with JSON status-phrase bodies are sentences", async ({ page }) => {
  await stubClusters(page);
  for (const [status, error] of [
    [404, "not found"],
    [500, "Internal Server Error"],
  ] as const) {
    await page.route(/\/api\/connector\/[^/]+\/grants/, (route) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify({ error }) }),
    );
    await page.goto("/settings/clusters");
    await page.locator(".connector-item").getByRole("button", { name: "Share" }).click();
    const modal = page.locator(".modal-backdrop .modal");
    await expect(modal).toBeVisible();
    await expect(modal).not.toContainText(RAW);
    await expect(modal).not.toContainText(new RegExp(`^${error}$`, "m"));
    await page.unroute(/\/api\/connector\/[^/]+\/grants/);
  }
});

async function openSaved(page: Page) {
  const res = await page.request.post("/api/workflows", {
    data: { name: `insp-${Date.now()}`, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(1);
}

test("the inspector opens 280 to 300px wide at 1280, and keeps a width it was given", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.addInitScript(() => {
    localStorage.removeItem("dagweave:inspector:width:v1");
    localStorage.removeItem("dagweave:inspector:collapsed:v1");
  });
  await openSaved(page);
  const box = await page.locator("aside.inspector").boundingBox();
  expect(box!.width).toBeGreaterThanOrEqual(280);
  expect(box!.width).toBeLessThanOrEqual(300);

});

test("a width the user dragged to is still the width the inspector opens at", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.addInitScript(() => localStorage.setItem("dagweave:inspector:width:v1", "480"));
  await openSaved(page);
  expect((await page.locator("aside.inspector").boundingBox())!.width).toBe(480);
});

test("collapsing and expanding the inspector leaves focus on the toggle", async ({ page }) => {
  await page.addInitScript(() => localStorage.removeItem("dagweave:inspector:collapsed:v1"));
  await openSaved(page);
  await page.getByRole("button", { name: "Collapse inspector" }).click();
  await expect(page.getByRole("button", { name: "Expand inspector" })).toBeFocused();
  await page.getByRole("button", { name: "Expand inspector" }).click();
  await expect(page.getByRole("button", { name: "Collapse inspector" })).toBeFocused();
});

const GO_LIVE = /\/settings\/clusters\/live$/;

test("at 390 the Versions cell stays readable when a cluster has a version but no key fingerprint", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await stubClusters(page, [{ ...onlineCluster, keyFingerprint: undefined }]);
  await page.goto("/settings/clusters");
  const cell = page.locator(".connector-item .conn-versions");
  await expect(cell).toContainText("v1.4.2");
  const box = await cell.boundingBox();
  expect(box!.width).toBeGreaterThan(80);
  expect(box!.height).toBeLessThan(120);
});

test("a New token that fails to create keeps the old cluster and does not delete it", async ({ page }) => {
  let deletes = 0;
  let creates = 0;
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: [{ id: "conn-1", name: "first", status: "pending" }] });
    creates++;
    return route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: "the store is down" }) });
  });
  await page.route("**/api/connectors/*", (route) => {
    if (route.request().method() !== "DELETE") return route.fallback();
    deletes++;
    return route.fulfill({ status: 204 });
  });
  await page.goto("/settings/clusters");
  await page.locator(".connector-item").getByRole("button", { name: "New token" }).click();
  await expect.poll(() => creates).toBe(1);
  await expect(page.locator(".connector-item")).toHaveCount(1);
  expect(deletes).toBe(0);
});

test("Share on a cluster that no longer exists says so, and not that teams are off", async ({ page }) => {
  await stubClusters(page);
  await page.route(/\/api\/connector\/[^/]+\/grants/, (route) =>
    route.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ error: "connector not found" }) }),
  );
  await page.goto("/settings/clusters");
  await page.locator(".connector-item").getByRole("button", { name: "Share" }).click();
  await expect(page.getByTestId("share-gone")).toContainText("no longer exists");
  await expect(page.getByTestId("share-unavailable")).toHaveCount(0);
});

test("a bare /settings and /resources are replaced by the pane they show", async ({ page }) => {
  await page.goto("/settings");
  await expect(page).toHaveURL(/\/settings\/clusters$/);
  await page.goto("/resources");
  await expect(page).toHaveURL(GO_LIVE);
});

test("at 390 the settings list is one row, not a third of the screen", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings/clusters");
  const box = await page.getByRole("navigation", { name: "Settings" }).boundingBox();
  expect(box!.height).toBeLessThan(110);
});

test("at 390 the Runs page still reaches Analysis", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/runs");
  const link = page.getByTestId("runs-analysis-link");
  const box = await link.boundingBox();
  expect(box!.width).toBeGreaterThan(20);
  await link.click();
  await expect(page).toHaveURL(/\/analysis$/);
});

test("at 1280 each version sits on its own line and none is cut mid-word", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await stubClusters(page);
  await page.goto("/settings/clusters");
  const lines = page.locator(".connector-item .conn-ver-line");
  await expect(lines.first()).toBeVisible();
  expect(await lines.count()).toBeGreaterThan(1);
  for (const l of await lines.all()) {
    const oneLine = await l.evaluate((el) => el.getBoundingClientRect().height <= parseFloat(getComputedStyle(el).lineHeight) * 1.5);
    expect(oneLine, await l.innerText()).toBe(true);
  }
});

test("the avatar menu has no Analysis, and the Runs page links to it", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.locator(".tb-dropdown").getByRole("menuitem", { name: "Analysis" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await page.goto("/runs");
  await page.getByTestId("runs-analysis-link").click();
  await expect(page).toHaveURL(/\/analysis$/);
});

test("on a phone the Settings strip shows no half title beside the open tab", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await stubClusters(page);
  await page.goto("/settings/clusters");
  const title = page.getByRole("heading", { name: "Settings", exact: true });
  await expect(title).toBeAttached();
  const box = (await title.boundingBox())!;
  // Hidden from sight, still there for a screen reader.
  expect(box.width).toBeLessThanOrEqual(1);
});
