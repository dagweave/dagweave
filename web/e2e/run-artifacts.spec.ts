import { test, expect, type Page } from "@playwright/test";
import { artifactHeaders } from "./artifact-headers";
import { ARTIFACT_APP_ORIGIN, ARTIFACT_HEADERS } from "./artifact-headers.generated";

// E2E for expired artifact links. An artifact's presigned URL is
// signed for one hour and the run row keeps it for good, so an old
// artifact link points at an expired signature. The server withholds those; what is
// under test here is that the view says why the link is gone and does not
// show a bare name, and that a link still inside its hour is left alone.
//
// The run detail is stubbed, so nothing here needs a cluster or an object store.

const AT = new Date(Date.now() - 60 * 1000).toISOString();

function runWith(artifacts: unknown[], artifactsState?: string, artifactViewer?: boolean) {
  return {
    id: "run-arts",
    workflowId: "wf",
    connectorId: "c1",
    phase: "SUCCEEDED",
    source: "manual",
    createdAt: AT,
    startedAt: AT,
    finishedAt: AT,
    nodes: [],
    logs: [],
    artifacts,
    artifactsState,
    artifactViewer,
  };
}

async function openRun(
  page: Page,
  artifacts: unknown[],
  artifactsState?: string,
  artifactViewer?: boolean,
) {
  await page.route("**/api/runs/run-arts", (route) =>
    route.fulfill({ json: runWith(artifacts, artifactsState, artifactViewer) }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-arts?tab=outputs");
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("heading", { name: /^Run / })).toBeAttached();
  // One tr per artifact. The frame opens in a row of its own, matched by class and not by holding an iframe, so a frame that has not painted yet is still excluded.
  return dialog.locator("table.run-artifact-table tbody tr:not(.run-artifact-frame-row)");
}

test("an artifact past its signature says so instead of offering a dead link", async ({
  page,
}) => {
  const items = await openRun(page, [
    { name: "report.html", bucket: "bkt", key: "runs/report.html", urlExpired: true },
  ]);
  await expect(items).toHaveCount(1);
  await expect(items.first().locator("a")).toHaveCount(0);
  await expect(items.first()).toContainText("link expired");
  await expect(page.locator(".run-artifact-note")).toContainText("Renew link");
});

test("Renew link swaps an expired artifact for the link the connector signs", async ({ page }) => {
  const fresh = "https://minio.example.com/bkt/runs/report.html?X-Amz-Signature=fresh";
  const items = await openRun(page, [
    { name: "report.html", bucket: "bkt", key: "runs/report.html", urlExpired: true },
  ]);
  let body: unknown;
  await page.route("**/api/runs/run-arts/artifacts/link", (route) => {
    body = route.request().postDataJSON();
    return route.fulfill({ json: { url: fresh, expiresAt: new Date(Date.now() + 3_600_000).toISOString() } });
  });
  await items.first().getByRole("button", { name: "Renew link" }).click();
  await expect(items.first().locator("a")).toHaveAttribute("href", fresh);
  await expect(items.first()).not.toContainText("link expired");
  expect(body).toEqual({ bucket: "bkt", key: "runs/report.html" });
});

test("Renew link tells a user whose connector is too old, in the connector's terms", async ({ page }) => {
  const items = await openRun(page, [
    { name: "report.html", bucket: "bkt", key: "runs/report.html", urlExpired: true },
  ]);
  await page.route("**/api/runs/run-arts/artifacts/link", (route) =>
    route.fulfill({
      status: 501,
      json: { error: "this run's cluster can't renew download links until its Dagweave connector is upgraded" },
    }),
  );
  await items.first().getByRole("button", { name: "Renew link" }).click();
  await expect(page.locator(".modal-error")).toContainText("connector is upgraded");
  await expect(items.first()).toContainText("link expired");
});

test("an artifact still inside its signature keeps the link it has", async ({ page }) => {
  const live = "https://minio.example.com/bkt/runs/report.html?X-Amz-Signature=abc";
  const items = await openRun(page, [
    { name: "report.html", bucket: "bkt", key: "runs/report.html", url: live },
  ]);
  await expect(items.first().locator("a")).toHaveAttribute("href", live);
  await expect(page.locator(".run-artifact-note")).toHaveCount(0);
});

// On a healthy run too: it is what the table has always meant, not a diagnosis of one run.
test("the artifacts table says up front that dagweave holds none of these files", async ({
  page,
}) => {
  const live = "https://minio.example.com/bkt/runs/report.html?X-Amz-Signature=abc";
  await openRun(page, [{ name: "report.html", bucket: "bkt", key: "runs/report.html", url: live }]);
  const scope = page.locator(".run-artifact-scope");
  await expect(scope).toContainText("not in Dagweave");
  await expect(scope).toContainText("stays listed here but won't open");
  // A class of its own, since the note above it is a fault diagnosis and one test asserts its absence.
  await expect(page.locator(".run-artifact-note")).toHaveCount(0);
});

// The other two causes of a bare artifact name. Both draw no expired note.
test("a cluster with features.artifacts off names the toggle rather than a lapsed link", async ({
  page,
}) => {
  const items = await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html" }],
    "disabled",
  );
  await expect(items).toHaveCount(1);
  await expect(items.first().locator("a")).toHaveCount(0);
  await expect(items.first()).toContainText("bkt/runs/report.html");
  const note = page.locator(".run-artifact-note");
  await expect(note).toContainText("Artifact downloads are off on this cluster");
  await expect(note).not.toContainText("expire an hour");
});

test("an artifact the cluster never signed names the presign, not the toggle", async ({
  page,
}) => {
  await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html" }],
    "enabled",
  );
  const note = page.locator(".run-artifact-note");
  await expect(note).toContainText("artifactRepoRef");
  await expect(note).not.toContainText("Artifact downloads are off");
});

// The viewer half. dagweaveusercontent.com is not registered, and the mint route
// is unmounted without ARTIFACT_ORIGIN, so both are stubbed here; what the specs
// hold is the shape of the two responses, not the hostname.
const LIVE = "https://minio.example.com/bkt/runs/report.html?X-Amz-Signature=abc";
const CAP = "https://dagweaveusercontent.com/a/tok-1";

// The bytes come back under the handler's own policy, frame-ancestors included:
// get that wrong and the browser refuses the frame, which is what these assert.
// The headers are generated from a served response and not typed here, so
// the frame under test is the one production serves (./artifact-headers).
// contentType is left out for the html default and given for the plain-text
// family, which api/artifact_serve.go serves as text/plain whatever the name says.
async function stubCapability(page: Page, body: string, contentType?: string) {
  const app = new URL(page.url()).origin;
  await page.route("**/api/runs/run-arts/artifacts/token", (route) =>
    route.fulfill({ json: { url: CAP, expiresAt: new Date(Date.now() + 900_000).toISOString() } }),
  );
  await page.route(`${CAP}*`, (route) =>
    route.fulfill({ headers: artifactHeaders(app, { contentType }), body }),
  );
}

test("a renderable artifact is framed from the artifact origin, sandboxed", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html", url: LIVE }],
    "enabled",
    true,
  );
  await stubCapability(page, "<!doctype html><html><body><p id=body>a report</p></body></html>");
  await items.first().getByRole("button", { name: "View" }).click();

  const frame = page.locator("iframe.run-artifact-frame");
  await expect(frame).toHaveAttribute("src", CAP);
  // allow-same-origin beside allow-scripts is the same as no sandbox at all.
  await expect(frame).toHaveAttribute("sandbox", "allow-scripts");
  await expect(page.frameLocator("iframe.run-artifact-frame").locator("#body")).toHaveText(
    "a report",
  );
});

// api/artifact_headers_fixture_test.go holds the set to the handler; this holds the stub's answer to the set, which is what every framing test above measured.
test("the stubbed artifact origin answers with the handler's whole header set", async ({
  page,
}) => {
  const items = await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html", url: LIVE }],
    "enabled",
    true,
  );
  await stubCapability(page, "<!doctype html><html><body><p id=body>a report</p></body></html>");
  const served = page.waitForResponse((res) => res.url().startsWith(CAP));
  await items.first().getByRole("button", { name: "View" }).click();

  // The fixture, not the helper that builds the stub, or this would only prove that one equals itself.
  const app = new URL(page.url()).origin;
  const want = Object.fromEntries(
    Object.entries(ARTIFACT_HEADERS).map(([name, value]) => [
      name,
      value.replaceAll(ARTIFACT_APP_ORIGIN, app),
    ]),
  );
  expect(await (await served).allHeaders()).toMatchObject(want);
});

// An archive, not an office format: xlsx is not rendered, and this row had to move once when csv became renderable.
test("a type the handler will not render offers the download and no frame", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "bundle.zip", bucket: "bkt", key: "runs/bundle.zip", url: LIVE }],
    "enabled",
    true,
  );
  await expect(items.first().getByRole("button", { name: "View" })).toHaveCount(0);
  await expect(items.first().locator("a")).toHaveAttribute("href", LIVE);
});

// The signed link names the store's endpoint, which a browser outside the cluster may not resolve, so the same file also comes through the artifact origin.
test("a type the handler will not render downloads through the artifact origin", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "bundle.zip", bucket: "bkt", key: "runs/bundle.zip", url: LIVE }],
    "enabled",
    true,
  );
  const app = new URL(page.url()).origin;
  await page.route("**/api/runs/run-arts/artifacts/token", (route) =>
    route.fulfill({ json: { url: CAP, expiresAt: new Date(Date.now() + 900_000).toISOString() } }),
  );
  await page.route(`${CAP}*`, (route) =>
    route.fulfill({
      headers: {
        ...artifactHeaders(app, { contentType: "application/octet-stream" }),
        "content-disposition": 'attachment; filename="bundle.zip"',
      },
      body: "PK",
    }),
  );
  const saved = page.waitForEvent("download");
  await items.first().getByRole("button", { name: "Download" }).click();
  expect((await saved).suggestedFilename()).toBe("bundle.zip");
  await expect(page.locator("table.run-artifact-table")).toBeVisible();
});

// Past the 20 MiB cap the artifact origin refuses the object, so only the signed link is offered.
test("an artifact over the serve cap offers no Download", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "big.zip", bucket: "bkt", key: "runs/big.zip", url: LIVE, sizeBytes: 21 * 1024 * 1024 }],
    "enabled",
    true,
  );
  await expect(items.first().getByRole("button", { name: "Download" })).toHaveCount(0);
});

// The handler draws a pdf into a document of its own, because Chromium refuses a pdf in a sandboxed frame; artifact-viewer.spec.ts paints one.
test("a pdf offers a frame as well as the download", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "report.pdf", bucket: "bkt", key: "runs/report.pdf", url: LIVE }],
    "enabled",
    true,
  );
  await expect(items.first().getByRole("button", { name: "View" })).toHaveCount(1);
  await expect(items.first().locator("a")).toHaveAttribute("href", LIVE);
});

// The eight names a run writes most often, none of which needs a renderer to be downloaded.
const TEXT_FAMILY = [
  "stdout.txt",
  "reload.log",
  "audit.json",
  "expiry.csv",
  "hosts.tsv",
  "values.yaml",
  "values.yml",
  "notes.md",
];

test("the plain-text family a run writes offers a frame, name by name", async ({ page }) => {
  const items = await openRun(
    page,
    TEXT_FAMILY.map((name) => ({ name, bucket: "bkt", key: `runs/${name}`, url: LIVE })),
    "enabled",
    true,
  );
  await expect(items).toHaveCount(TEXT_FAMILY.length);
  await expect(items.getByRole("button", { name: "View" })).toHaveCount(TEXT_FAMILY.length);
});

// A log arrives as text/plain, so the browser draws characters and parses no
// document out of them. The fixture puts a tag in the middle of one to say so:
// served as html, that line is an element and it runs.
const LOG =
  '2026-08-12T09:14:02Z reload-ingress ok\n<script>parent.location="/taken"</script>\n' +
  "2026-08-12T09:14:04Z reload-ingress done\n";

test("a log is drawn as characters, and its markup never becomes a document", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "reload.log", bucket: "bkt", key: "runs/reload.log", url: LIVE }],
    "enabled",
    true,
  );
  await stubCapability(page, LOG, "text/plain; charset=utf-8");
  await items.first().getByRole("button", { name: "View" }).click();

  const inside = page.frameLocator("iframe.run-artifact-frame");
  await expect(inside.locator("body")).toContainText("reload-ingress done");
  // The tag reached the screen as its own characters, so nothing in the file became an element.
  await expect(inside.locator("body")).toContainText('<script>parent.location="/taken"</script>');
  await expect(inside.locator("script")).toHaveCount(0);
  // The embedder still holds its own document, which is the half a hijack would take.
  await expect(page.locator("table.run-artifact-table")).toBeVisible();
});

// Rendering it is not the only reason to open an artifact; somebody may want the file.
test("a renderable artifact keeps its download link while it is framed", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html", url: LIVE }],
    "enabled",
    true,
  );
  await stubCapability(page, "<!doctype html><html><body><p id=body>a report</p></body></html>");
  await items.first().getByRole("button", { name: "View" }).click();
  await expect(page.locator("iframe.run-artifact-frame")).toHaveCount(1);
  await expect(items.first().locator("a")).toHaveAttribute("href", LIVE);
});

// Every install today: no artifact origin, so no route to redeem a capability at.
test("a dagweave that serves no artifact bytes offers no viewer", async ({ page }) => {
  const items = await openRun(
    page,
    [{ name: "report.html", bucket: "bkt", key: "runs/report.html", url: LIVE }],
    "enabled",
  );
  await expect(items.first().getByRole("button", { name: "View" })).toHaveCount(0);
  await expect(items.first().locator("a")).toHaveAttribute("href", LIVE);
});

test("a run whose device claim the cluster could not honour says so", async ({ page }) => {
  await page.route("**/api/runs/run-arts", (route) =>
    route.fulfill({
      json: { ...runWith([]), deviceNote: "prod serves no resource.k8s.io API, so its pods ran without the device." },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-arts?tab=overview");
  await expect(page.locator(".run-device-note")).toContainText("ran without the device");
});

test("a run with no device note shows none", async ({ page }) => {
  await page.route("**/api/runs/run-arts", (route) => route.fulfill({ json: runWith([]) }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-arts?tab=overview");
  await expect(page.locator(".rp").getByRole("heading", { name: /^Run / })).toBeAttached();
  await expect(page.locator(".run-device-note")).toHaveCount(0);
});
