import { test, expect, type Page } from "@playwright/test";

// E2E for attaching a file to a run. The workflow has to declare an artifact
// argument for the dialog to open at all, and only a loaded workflow carries
// one, so this builds a valid graph in the UI, takes the IR the app itself
// autosaved, and serves it back with an artifact argument added.
//
// The request carries the name of the file, because that name is the only
// readable segment of the key the upload lands under in the user's own store.

const ARTIFACT = "input-data";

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

// A manual trigger and a container step, so the workflow is valid and Run gets
// past the validity gate to the attach dialog.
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

type Feature = { name: string; enabled: boolean };

async function mockOnlineConnector(page: Page, features?: Feature[]) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-a",
          name: "prod-cluster",
          status: "online",
          servedInstances: [
            { argoInstanceId: "default", namespace: "argo", healthy: true, features },
          ],
        },
      ],
    });
  });
}

// A connector too old to know the toggle reports nothing about it at all.
const UPLOADS_UNREPORTED = [
  { name: "submit", enabled: true },
  { name: "artifacts", enabled: true },
];
const UPLOADS_OFF = [...UPLOADS_UNREPORTED, { name: "artifactUploads", enabled: false }];
const UPLOADS_ON = [...UPLOADS_UNREPORTED, { name: "artifactUploads", enabled: true }];

// The app's own autosaved IR, so the graph served back is one it thinks is valid.
async function autosavedIR(page: Page) {
  const draft = await page.evaluate(async () => {
    for (let i = 0; i < 50; i++) {
      const raw = localStorage.getItem("dagweave:draft:v1");
      if (raw) return raw;
      await new Promise((r) => setTimeout(r, 100));
    }
    return null;
  });
  expect(draft).not.toBeNull();
  return JSON.parse(draft as string) as Record<string, unknown>;
}

type RunBody = {
  test?: boolean;
  inputArtifacts?: Record<string, { filename?: string; content: string }>;
  inputHandles?: Record<string, string>;
  clusters?: unknown[];
};

// What the upload route saw, so a test can say the file weighed itself and not
// the 4/3 base64 costs it inside the run request.
type Uploads = { posts: number; bytes: number; artifact: string };

// Everything up to the dialog being open, so a test can spend itself on what it says.
async function openAttachDialog(page: Page, features?: Feature[], uploadRoute = false, via: "run" | "test" = "run") {
  await mockOnlineConnector(page, features);
  const uploads: Uploads = { posts: 0, bytes: 0, artifact: "" };
  if (uploadRoute) {
    await page.route(
      (url) => url.pathname === "/api/config",
      (route) => route.fulfill({ json: { authEnabled: false, runUploadRoute: true } }),
    );
    // A real ranking, so the run below has one to give up.
    await page.route(
      (url) => url.pathname === "/api/workflows/wf-art/clusters",
      (route) =>
        route.fulfill({
          json: {
            clusters: [
              {
                connectorId: "conn-a", connectorName: "prod-cluster", argoInstanceId: "default",
                namespace: "argo", available: true, rank: 1,
                unschedulable: 0, podWaitSeconds: null, podWaitSamples: 0,
              },
              {
                connectorId: "conn-b", connectorName: "dr-cluster", argoInstanceId: "default",
                namespace: "argo", available: true, rank: 2,
                unschedulable: 0, podWaitSeconds: null, podWaitSamples: 0,
              },
            ],
          },
        }),
    );
    await page.route(
      (url) => url.pathname === "/api/workflows/wf-art/inputs",
      (route) => {
        uploads.posts++;
        uploads.bytes = (route.request().postDataBuffer() ?? Buffer.alloc(0)).length;
        uploads.artifact = ARTIFACT;
        return route.fulfill({
          json: { handle: "signed-handle", filename: "rows.csv", expiresAt: "2099-01-01T00:00:00Z" },
        });
      },
    );
  }
  await openBlank(page);
  await addRunContainer(page);

  const ir = {
    ...(await autosavedIR(page)),
    workflowId: "wf-art",
    name: "reads-a-file",
    artifacts: [{ name: ARTIFACT, source: { s3: { key: "seed/nobody-wrote-this.csv" } } }],
  };

  await page.route(
    (url) => url.pathname === "/api/workflows",
    (route) =>
      route.request().method() === "GET"
        ? route.fulfill({ json: [{ id: "wf-art", name: "reads-a-file" }] })
        : route.fulfill({ json: { id: "wf-art" } }),
  );
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-art",
    (route) => route.fulfill({ json: ir }),
  );

  const sent: { body: RunBody } = { body: {} };
  await page.route(
    (url) => url.pathname === "/api/workflows/wf-art/run",
    (route) => {
      sent.body = route.request().postDataJSON();
      return route.fulfill({ json: { runId: "run-attach" } });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/runs/run-attach/events",
    (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: `event: run\ndata: ${JSON.stringify({ id: "run-attach", phase: "SUCCEEDED", progress: "1/1", nodes: [] })}\n\n`,
      }),
  );

  // The artifact argument only reaches the canvas on a load, never on an edit.
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  await page
    .locator(".ws-item")
    .filter({ hasText: "reads-a-file" })
    .locator(".ws-item-open")
    .click();
  await expect(page.locator(".name-input")).toHaveValue("reads-a-file");

  // Run asks for the file before it asks for a cluster, and so does a test run.
  if (via === "test") {
    await page.locator(".tb-test").click();
    const panel = page.locator(".test-run-panel");
    await expect(panel.locator(".trp-files")).toContainText(`It also takes a file: ${ARTIFACT}.`);
    await panel.getByRole("button", { name: "Run test" }).click();
  } else {
    await page.getByRole("button", { name: "Run", exact: true }).click();
  }
  const dialog = page.locator(".attach-dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog.locator(".attach-name")).toHaveText(ARTIFACT);
  return { dialog, sent, uploads };
}

// Invalid UTF-8, which is the fork's other arm: any size of it takes the store path.
function binaryFile() {
  return {
    name: "seed.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from([0xff, 0xfe, 0x00, 0x41]),
  };
}

// Over maxInputArtifactBytes, so text alone is enough to leave the manifest.
function bigTextFile() {
  return {
    name: "rows.csv",
    mimeType: "text/csv",
    buffer: Buffer.alloc(129 * 1024, "a"),
  };
}

test("the run carries the name of the file, not just the argument it feeds", async ({
  page,
}) => {
  const { dialog, sent } = await openAttachDialog(page);

  await dialog.locator('input[type="file"]').setInputFiles({
    name: "quarterly.csv",
    mimeType: "text/csv",
    buffer: Buffer.from("id,rows\n1,alpha\n"),
  });
  await expect(dialog.locator(".attach-size")).toBeVisible();
  await dialog.getByRole("button", { name: "Run" }).click();

  await expect(page.locator(".canvas-run-rail")).toBeVisible();
  const file = sent.body.inputArtifacts?.[ARTIFACT];
  expect(file?.filename).toBe("quarterly.csv");
  expect(atob(file?.content ?? "")).toBe("id,rows\n1,alpha\n");
});

test("a test run asks for the file Run would, and sends it with the test", async ({ page }) => {
  const { dialog, sent } = await openAttachDialog(page, undefined, false, "test");
  await dialog.locator('input[type="file"]').setInputFiles({
    name: "sample.csv",
    mimeType: "text/csv",
    buffer: Buffer.from("id\n1\n"),
  });
  await dialog.getByRole("button", { name: "Run" }).click();

  await expect(page.locator(".canvas-run-rail .crr-test-badge")).toContainText("TEST");
  expect(sent.body.test).toBe(true);
  expect(sent.body.inputArtifacts?.[ARTIFACT]?.filename).toBe("sample.csv");
  await expect(page.locator(".test-run-panel")).toHaveCount(0);
});

test("a file bound for a cluster with artifactUploads off says so before the run", async ({
  page,
}) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_OFF);
  await dialog.locator('input[type="file"]').setInputFiles(binaryFile());

  await expect(dialog.locator(".attach-note-warn")).toContainText(
    "None of your clusters accept file uploads yet",
  );
  await expect(dialog.getByRole("button", { name: "Run", exact: true })).toBeDisabled();
  // A refused file is never written, so the note about it persisting would contradict this.
  await expect(dialog.locator(".attach-note:not(.attach-note-warn)")).toHaveCount(0);
});

test("a file the cluster will take says that nothing ever deletes it", async ({
  page,
}) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_ON);
  await dialog.locator('input[type="file"]').setInputFiles(bigTextFile());

  const note = dialog.locator(".attach-note");
  await expect(note).toContainText("saved in this cluster's artifact store");
  await expect(note).toContainText("Dagweave never deletes them");
  await expect(note).toContainText("lifecycle rules");
  await expect(dialog.locator(".attach-note-warn")).toHaveCount(0);
});

test("a small text file is told neither thing, because it never reaches a bucket", async ({
  page,
}) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_OFF);
  await dialog.locator('input[type="file"]').setInputFiles({
    name: "quarterly.csv",
    mimeType: "text/csv",
    buffer: Buffer.from("id,rows\n1,alpha\n"),
  });

  await expect(dialog.locator(".attach-size")).toBeVisible();
  await expect(dialog.locator(".attach-note")).toHaveCount(0);
});

test("a connector that never reported the toggle is not read as a refusal", async ({
  page,
}) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_UNREPORTED);
  await dialog.locator('input[type="file"]').setInputFiles(binaryFile());

  await expect(dialog.locator(".attach-note-warn")).toHaveCount(0);
  await expect(dialog.locator(".attach-note")).toContainText("Dagweave never deletes them");
});

// A megabyte of CSV, which the run request refuses outright: 4/3 of it is past
// readBody's maxBody. With the route it goes as itself and the run carries only
// the handle.
function overTheInlineCap() {
  return { name: "rows.csv", mimeType: "text/csv", buffer: Buffer.alloc(1024 * 1024, "a") };
}

test("a file past the inline cap goes on its own route and the run carries a handle", async ({
  page,
}) => {
  const { dialog, sent, uploads } = await openAttachDialog(page, UPLOADS_ON, true);
  await dialog.locator('input[type="file"]').setInputFiles(overTheInlineCap());
  await expect(dialog.locator(".attach-error")).toHaveCount(0);
  await dialog.getByRole("button", { name: "Run" }).click();

  await expect(page.locator(".canvas-run-rail")).toBeVisible();
  expect(uploads.posts, "the file did not take the route of its own").toBe(1);
  expect(
    uploads.bytes,
    "the upload weighed more than the file, so it is still being base64'd somewhere",
  ).toBeLessThan(1024 * 1024 * 1.1);
  expect(sent.body.inputHandles?.[ARTIFACT]).toBe("signed-handle");
  expect(
    sent.body.inputArtifacts,
    "the bytes rode the run request as well as the route, which is the coupling this removes",
  ).toBeUndefined();
  expect(
    sent.body.clusters,
    "the run still ranked clusters, and the bytes are in one cluster's bucket that nothing can move them out of",
  ).toBeUndefined();
});

// What the person attaching it is owed before they press Run, not after.
test("the store-bound note says the run is pinned and cannot be re-run", async ({
  page,
}) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_ON, true);
  await dialog.locator('input[type="file"]').setInputFiles(overTheInlineCap());

  const note = dialog.locator(".attach-note");
  await expect(note).toContainText("Dagweave keeps no copy");
  await expect(note).toContainText("This run goes to this cluster only");
  await expect(note).toContainText("again to re-run it");
});

// The per-file limit is the connector's, and a refusal has to name the file.
test("a file over the connector's own 3 MiB is refused by name", async ({ page }) => {
  const { dialog } = await openAttachDialog(page, UPLOADS_ON, true);
  await dialog.locator('input[type="file"]').setInputFiles({
    name: "enormous.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.alloc(3 * 1024 * 1024 + 1, "a"),
  });

  await expect(dialog.locator(".attach-error")).toContainText("enormous.bin");
  await expect(dialog.locator(".attach-error")).toContainText("3 MiB");
  await expect(dialog.getByRole("button", { name: "Run" })).toBeDisabled();
});
