// E2E for ranking the clusters a run may go to: first choice, second, third.
// A cluster that cannot take the run is shown with its reason and not left
// out, since a missing row is indistinguishable from a cluster nobody ever connected,
// and Run sends the ranking in the order the picker was left in.
import { test, expect, type Page } from "@playwright/test";

async function openBlank(page: Page) {
  page.on("dialog", (d) => {
    if (d.type() !== "prompt") void d.accept();
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

// A manual trigger and a container step, so the workflow is valid and saves.
async function addRunContainer(page: Page) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Manually").click();
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);

  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

async function mockConnectors(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-prod",
          name: "prod-cluster",
          status: "online",
          servedInstances: [
            { argoInstanceId: "default", namespace: "argo", healthy: true },
          ],
        },
      ],
    });
  });
}

// The picker's payload: prod can take a run, staging says whether it can.
function clusters(stagingAvailable: boolean, prodStuck = 0, stagingStuck = 0) {
  return {
    clusters: [
      {
        connectorId: "conn-prod",
        connectorName: "prod-cluster",
        argoInstanceId: "default",
        namespace: "argo",
        available: true,
        rank: 1,
        unschedulable: prodStuck,
        podWaitSeconds: null,
        podWaitSamples: 0,
      },
      {
        connectorId: "conn-staging",
        connectorName: "staging-cluster",
        argoInstanceId: "default",
        namespace: "argo",
        available: stagingAvailable,
        reason: stagingAvailable ? undefined : "unhealthy",
        rank: stagingAvailable ? 2 : 0,
        unschedulable: stagingStuck,
        podWaitSeconds: null,
        podWaitSamples: 0,
      },
    ],
  };
}

// Four clusters with the labels an estate really has, which is what broke the picker.
function realEstate() {
  const at = (
    connectorId: string,
    connectorName: string,
    namespace: string,
    extra: Record<string, unknown>,
  ) => ({
    connectorId,
    connectorName,
    argoInstanceId: "default",
    namespace,
    unschedulable: null,
    podWaitSeconds: null,
    podWaitSamples: 0,
    ...extra,
  });
  return {
    clusters: [
      at("conn-prod-eu", "prod-eu-west", "data-platform", {
        available: true,
        rank: 1,
        unschedulable: 2,
        podWaitSeconds: 96,
        podWaitSamples: 31,
      }),
      at("conn-prod-us", "prod-us-east", "data-platform", {
        available: true,
        rank: 2,
        unschedulable: 1,
        podWaitSeconds: 11,
        podWaitSamples: 27,
      }),
      at("conn-staging", "staging-eu-west", "data-platform", {
        available: false,
        reason: "not-permitted",
        rank: 0,
      }),
      at("conn-sandbox", "sandbox-us-east", "data-platform", {
        available: false,
        reason: "offline",
        rank: 0,
      }),
    ],
  };
}

// A row fails three ways: label broken in two, row stacked into a ribbon, row under the edge.
async function pickerReport(page: Page) {
  return await page.evaluate(() => {
    const modal = document.querySelector(".modal.cluster-rank") as HTMLElement;
    const box = modal.getBoundingClientRect();
    const rows = [...document.querySelectorAll(".cluster-rank-row")] as HTMLElement[];
    const text = (el: Element) => (el.textContent ?? "").slice(0, 40);
    // A flex item reports one box however many lines it drew, so count the text's own.
    const lines = (el: Element) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return range.getClientRects().length;
    };
    // One flex line is as tall as its tallest child, a wrapped one taller.
    const ribbon = (r: HTMLElement) => {
      const pad = getComputedStyle(r);
      const inner =
        r.getBoundingClientRect().height -
        parseFloat(pad.paddingTop) -
        parseFloat(pad.paddingBottom);
      const tallest = Math.max(
        ...[...r.children].map((k) => k.getBoundingClientRect().height),
      );
      return inner > tallest + 1;
    };
    return {
      pastTheEdge: Math.round(box.width - document.documentElement.clientWidth),
      hidden: modal.scrollHeight - modal.clientHeight,
      broken: rows
        .map((r) => r.querySelector(".cluster-rank-name") as HTMLElement)
        .filter((name) => lines(name) > 1)
        .map(text),
      ribbons: rows.filter(ribbon).map(text),
      outside: rows
        .filter((r) => {
          const b = r.getBoundingClientRect();
          return b.top < box.top - 0.5 || b.bottom > box.bottom + 0.5;
        })
        .map(text),
    };
  });
}

async function assertEveryRowReadable(page: Page) {
  const report = await pickerReport(page);
  expect(report.broken).toEqual([]);
  expect(report.ribbons).toEqual([]);
  expect(report.outside).toEqual([]);
  expect(report.hidden).toBeLessThanOrEqual(0);
  expect(report.pastTheEdge).toBeLessThanOrEqual(0);
}

async function openRealEstate(page: Page, name: string) {
  await mockConnectors(page);
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({ json: realEstate() }),
  );
  await openBlank(page);
  await addRunContainer(page);
  await saveAs(page, `${name}-${Date.now()}`);
  await openPicker(page);
  await expect(page.locator(".cluster-rank-row")).toHaveCount(4);
}

// Drop the width, or let the load note bid for its whole sentence, and these break in two.
test("every cluster's label is one line, and every row is inside the modal", async ({
  page,
}) => {
  await openRealEstate(page, "ranking-fit");
  await assertEveryRowReadable(page);
});

// The picker lives in the editor's Run menu, and a phone gets a notice in place of the editor.
test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("there is no picker, only the notice that the editor needs a bigger screen", async ({
    page,
  }) => {
    await mockConnectors(page);
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.removeItem("dagweave:draft:v1");
    });
    await page.goto("/");
    await expect(page.locator(".editor-narrow")).toContainText("The editor needs a bigger screen.");
    await expect(page.getByRole("button", { name: "More actions" })).toBeHidden();
    await expect(page.locator(".modal.cluster-rank")).toHaveCount(0);
  });
});

// Wide enough for a desktop must not mean wider than a laptop.
test.describe("on a small laptop", () => {
  test.use({ viewport: { width: 1024, height: 640 } });

  test("the picker still fits, labels unbroken", async ({ page }) => {
    await openRealEstate(page, "ranking-fit-small");
    await assertEveryRowReadable(page);
  });
});

async function saveAs(page: Page, name: string) {
  await page.locator(".name-input").fill(name);
  await expect(page.locator(".tb-save")).toContainText("Saved");
}

async function openPicker(page: Page) {
  await page.getByRole("button", { name: "More actions" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Where this runs", exact: true })
    .click();
  await expect(page.locator(".modal.cluster-rank")).toBeVisible();
}

// Filter the unavailable rows out of the picker and this fails.
test("the picker shows a cluster it cannot use, with the reason", async ({ page }) => {
  await mockConnectors(page);
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({ json: clusters(false) }),
  );
  await openBlank(page);
  await addRunContainer(page);
  await saveAs(page, `ranking-${Date.now()}`);

  await openPicker(page);

  // The one that can take a run is the first choice.
  const ranking = page.getByTestId("cluster-ranking");
  await expect(ranking.locator(".cluster-rank-row")).toHaveCount(1);
  await expect(ranking).toContainText("prod-cluster");

  // The one that cannot is still on screen, greyed, saying why.
  const rest = page.getByTestId("cluster-unranked");
  await expect(rest).toContainText("staging-cluster");
  await expect(rest).toContainText("Unavailable: Dagweave can't reach Argo here");
  await expect(rest.locator(".cluster-rank-out")).toHaveCount(1);
  await expect(rest.getByRole("button", { name: "Add" })).toHaveCount(0);

  // A cluster reporting no stuck runs says nothing, not zero.
  await expect(page.locator(".cluster-rank-load")).toHaveCount(0);

  // The reason is something to go and fix, so it links to where that is done.
  await rest.getByRole("button", { name: "Clusters" }).click();
  await expect(page.locator(".modal.cluster-rank")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Clusters", exact: true })).toBeVisible();
  expect(new URL(page.url()).pathname).toBe("/settings/clusters");
});

// Turn the load count into a refusal and this fails twice over.
test("the picker says which cluster cannot get a node, and still offers it", async ({
  page,
}) => {
  await mockConnectors(page);
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({ json: clusters(true, 3, 1) }),
  );
  await openBlank(page);
  await addRunContainer(page);
  await saveAs(page, `ranking-load-${Date.now()}`);

  await openPicker(page);

  const ranking = page.getByTestId("cluster-ranking");
  const prod = ranking
    .locator(".cluster-rank-row")
    .filter({ hasText: "prod-cluster" });
  await expect(prod).toContainText("3 runs here can't get a node");
  await expect(prod).not.toContainText("Unavailable");
  await expect(prod.getByRole("button", { name: /^Remove/ })).toHaveCount(1);

  const staging = ranking
    .locator(".cluster-rank-row")
    .filter({ hasText: "staging-cluster" });
  await expect(staging).toContainText("1 run here can't get a node");
});

// Leave the wait or its sample count off the row and this fails: the modal promises pods waiting for a node, and the stuck count is 0 on both of these.
test("the picker says what pods waited for a node here, and over how many waits", async ({
  page,
}) => {
  await mockConnectors(page);
  await page.route("**/api/workflows/*/clusters", (route) => {
    const payload = clusters(true);
    payload.clusters[0].podWaitSeconds = 95;
    payload.clusters[0].podWaitSamples = 42;
    payload.clusters[1].podWaitSeconds = 4;
    payload.clusters[1].podWaitSamples = 18;
    return route.fulfill({ json: payload });
  });
  await openBlank(page);
  await addRunContainer(page);
  await saveAs(page, `ranking-wait-${Date.now()}`);

  await openPicker(page);

  const ranking = page.getByTestId("cluster-ranking");
  await expect(
    ranking.locator(".cluster-rank-row").filter({ hasText: "prod-cluster" }),
  ).toContainText("pods usually wait 95s for a node (median of 42)");
  await expect(
    ranking.locator(".cluster-rank-row").filter({ hasText: "staging-cluster" }),
  ).toContainText("pods usually wait 4s for a node (median of 18)");
  // Nothing is stuck on either, so the older half of the line has nothing to say.
  await expect(ranking).not.toContainText("can't get a node");
});

// Send only the first choice and this fails on the second one being missing.
test("Run sends the ranking in the order the picker was left in", async ({ page }) => {
  await mockConnectors(page);
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({ json: clusters(true) }),
  );
  const runId = "run-ranked";
  let body: { connectorId?: string; clusters?: { connectorId: string }[] } = {};
  await page.route("**/api/workflows/*/run", (route) => {
    body = route.request().postDataJSON();
    return route.fulfill({ json: { runId } });
  });
  await page.route(`**/api/runs/${runId}/events`, (route) =>
    route.fulfill({
      status: 200,
      headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
      body: `event: run\ndata: ${JSON.stringify({ id: runId, phase: "SUCCEEDED", progress: "1/1", nodes: [] })}\n\n`,
    }),
  );

  await openBlank(page);
  await addRunContainer(page);
  await saveAs(page, `ranking-order-${Date.now()}`);

  await openPicker(page);
  const ranking = page.getByTestId("cluster-ranking");
  await expect(ranking.locator(".cluster-rank-row")).toHaveCount(2);
  await ranking
    .getByRole("button", { name: "Move staging-cluster · default · argo up" })
    .click();
  // Nothing is saved server-side until a run carries the order, so the button says so, and so does the note.
  await expect(page.locator(".cluster-rank")).toContainText("Triggers keep the cluster each one was set up with.");
  await page.getByRole("button", { name: "Use for my next run" }).click();

  await page.locator(".tb-cta-main").click();
  await expect.poll(() => body.clusters?.length ?? 0).toBe(2);
  expect(body.clusters?.map((c) => c.connectorId)).toEqual([
    "conn-staging",
    "conn-prod",
  ]);
  expect(body.connectorId).toBe("conn-staging");
});
