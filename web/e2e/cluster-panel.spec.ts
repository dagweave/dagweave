import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// The Clusters panel lists what the team has. Adding one is a button away, and a
// row's logs open under that row and close back to exactly what was there.

const CLUSTERS = ["prod-eu-west", "prod-us-east", "sandbox-us-east"].map((name, i) => ({
  id: `conn-${i}`,
  name,
  status: i === 2 ? "offline" : "online",
  connectorVersion: "v1.4.2",
  keyFingerprint: "1d84 6f20 c9a7",
  lastSeenAt: new Date(Date.now() - 60_000).toISOString(),
}));

// Long and wide to push the panel about.
const LOGS = {
  podName: "dagweave-connector-6f9c847d54-nvq2b",
  truncated: true,
  lines: Array.from(
    { length: 80 },
    (_, i) =>
      `09:${String(i % 60).padStart(2, "0")}:00 level=info msg="reconciled ArgoConnection default in namespace data-platform, next heartbeat in 15s" n=${i}`,
  ),
};

async function openClusters(page: Page, width: number, sources: unknown[] = []) {
  await page.setViewportSize({ width, height: 900 });
  await page.route("**/api/sources", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: sources }) : route.fallback(),
  );
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: CLUSTERS }) : route.fallback(),
  );
  await page.route(/\/api\/connectors\/[^/]+\/logs/, (route) => route.fulfill({ json: LOGS }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  // A phone gets no editor, but the gear and its Clusters entry are still there.
  await openHeaderItem(page, "Clusters");
  const modal = page.locator(".modal.mid");
  await expect(modal.locator(".connector-item")).toHaveCount(CLUSTERS.length);
  // Machines load separately, and their empty state is a line taller than the loading text.
  await expect(modal.getByTestId("your-machines")).not.toContainText("Loading your machines");
  // Sources load on their own too, and settle before anything is measured.
  const settled = sources.length ? modal.locator(".source-item").first() : modal.getByText("No data sources yet.");
  await expect(settled).toBeVisible();
  return modal;
}

async function layout(page: Page) {
  return page.evaluate(() => {
    const boxes = [...document.querySelectorAll(".modal.mid, .modal.mid .connector-item")].map(
      (el) => {
        const r = el.getBoundingClientRect();
        return [r.x, r.y, r.width, r.height];
      },
    );
    const list = document.querySelector(".modal.mid .connector-list") as HTMLElement;
    return { boxes, scrollLeft: list.scrollLeft };
  });
}

test("with clusters listed, the add form waits behind its button", async ({ page }) => {
  const modal = await openClusters(page, 1280);
  await expect(modal.getByLabel("Name the new cluster")).toHaveCount(0);

  await modal.getByRole("button", { name: "Add cluster" }).click();
  await expect(modal.getByLabel("Name the new cluster")).toBeFocused();
  // One button by that name at a time, and the open form's is the one that adds.
  await expect(modal.getByRole("button", { name: "Add cluster" })).toHaveCount(1);
  await expect(modal.getByRole("button", { name: "Add cluster" })).toHaveAttribute(
    "type",
    "submit",
  );

  await modal.getByRole("button", { name: "Cancel" }).click();
  await expect(modal.getByLabel("Name the new cluster")).toHaveCount(0);
});

for (const width of [1280, 420]) {
  test(`at ${width}px a row's logs stay in that row and Hide logs puts everything back`, async ({
    page,
  }) => {
    const modal = await openClusters(page, width);
    const before = await layout(page);

    const row = modal.locator(".connector-item", { hasText: "prod-eu-west" });
    await row.getByRole("button", { name: "Logs" }).click();
    const block = row.locator(".connector-log-lines");
    await expect(block).toContainText("reconciled ArgoConnection");

    // Bounded and scrolling on its own, inside the row, with nothing wider than the panel.
    const b = (await block.boundingBox())!;
    const r = (await row.boundingBox())!;
    expect(b.height).toBeLessThanOrEqual(16 * 16 + 1);
    expect(b.x).toBeGreaterThanOrEqual(r.x);
    expect(b.x + b.width).toBeLessThanOrEqual(r.x + r.width + 1);
    expect(await block.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
    expect(await block.evaluate((el) => getComputedStyle(el).fontFamily)).toMatch(/mono/i);
    expect(await modal.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
    // The panel is pinned at the top, so the rows above the logs do not move.
    expect((await layout(page)).boxes[0].slice(0, 2)).toEqual(before.boxes[0].slice(0, 2));

    await row.getByRole("button", { name: "Hide logs" }).click();
    await expect(block).toHaveCount(0);
    expect(await layout(page)).toEqual(before);
  });
}

// SourcePicker offers an add form, and the form answers with the label the
// operator has to put on the Secret.
test("a data source is added on a cluster and removed again", async ({ page }) => {
  const modal = await openClusters(page, 1280);
  let posted: Record<string, string> | null = null;
  await page.route("**/api/sources", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    posted = route.request().postDataJSON();
    return route.fulfill({
      json: {
        id: "src-1",
        secretLabel: "sources.connector.dagweave.io/id=src-1",
        connectorId: "conn-1",
        name: "orders",
        type: "s3",
      },
    });
  });
  let deleted = "";
  await page.route(/\/api\/sources\/[^/]+$/, (route) => {
    deleted = new URL(route.request().url()).pathname;
    return route.fulfill({ status: 204 });
  });

  const sources = modal.getByRole("region", { name: "Data sources" });
  await sources.getByRole("button", { name: "Add data source" }).click();
  await sources.getByLabel("Name").fill("orders");
  await sources.getByLabel("Type").selectOption("s3");
  await sources.getByLabel("Cluster").selectOption({ label: "prod-us-east" });
  await sources.getByRole("button", { name: "Add", exact: true }).click();

  expect(posted).toEqual({ name: "orders", type: "s3", connectorId: "conn-1" });
  const row = sources.locator(".source-item", { hasText: "orders" });
  await expect(row).toContainText("prod-us-east");
  await expect(row).toContainText("sources.connector.dagweave.io/id=src-1");
  await expect(row.locator("pre")).toContainText("kubectl label secret");

  await row.getByRole("button", { name: "Remove" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(row).toHaveCount(0);
  expect(deleted).toBe("/api/sources/src-1");
});

test("the install command comes with what it installs and may do", async ({ page }) => {
  const modal = await openClusters(page, 390);
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "POST"
      ? route.fulfill({
          json: {
            id: "new-1",
            name: "staging",
            helmCommand:
              "helm install staging oci://ghcr.io/dagweave/charts/connector --set connectorConfig.dagweaveEndpoint=https://dagweave.example.com",
          },
        })
      : route.fallback(),
  );
  await modal.getByRole("button", { name: "Add cluster" }).click();
  await modal.getByLabel("Name the new cluster").fill("staging");
  await modal.getByRole("button", { name: "Add cluster" }).click();

  const what = modal.locator("details", { hasText: "What this installs" });
  await expect(what.getByRole("listitem").first()).toBeHidden();
  await what.getByText("What this installs").click();
  await expect(what).toContainText("needs no open port");
  await expect(what).toContainText("Create, change and delete Argo workflows, templates and schedules");
  await expect(what).toContainText("mount any secret");
  await expect(what).toContainText("on every node");
});

test("with no cluster connected, the page says what one is before the commands", async ({ page }) => {
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/settings/clusters");
  const modal = page.locator(".modal.mid");
  const what = modal.getByTestId("cluster-what");
  for (const word of ["Kubernetes", "Argo Workflows", "helm"]) await expect(what).toContainText(word);
  const first = (await what.boundingBox())!;
  expect(first.y).toBeLessThan((await modal.getByTestId("your-machines").boundingBox())!.y);
});
