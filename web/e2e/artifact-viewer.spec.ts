// The two kinds a browser will not draw for us on the terms this origin serves
// under, drawn anyway. artifact-pdf-sandbox.spec.ts measures why the plugin is
// not an option; this measures the answer, a renderer of our own inside a
// document of ours, under the header set the handler really sends and inside the
// sandbox attribute the app really writes. The signal is paint, not load: a
// frame that drew nothing still loads, so each fixture is filled corner to
// corner with a colour nothing else on the screen has, and what gets counted is
// how much of it reached the screen.
import { test, expect, type Page, type Locator } from "@playwright/test";
import { artifactHeaders } from "./artifact-headers";
import { artifactViewerDocument, artifactViewerHash } from "./artifact-viewer";
import { ARTIFACT_VIEWER_SHA256 } from "./artifact-viewer.generated";

const CAP = "https://dagweaveusercontent.com/a/tok-1";
const AT = new Date(Date.now() - 60 * 1000).toISOString();

// A page per colour, each filled to its own edges. Hand-built because a PDF writer is a dependency for four objects a page.
function pdfOf(inks: string[]): Buffer {
  const objs = ["<</Type/Catalog/Pages 2 0 R>>", ""];
  const kids: string[] = [];
  inks.forEach((ink, i) => {
    const page = 3 + i * 2;
    kids.push(`${page} 0 R`);
    const stream = `${ink} 0 0 400 400 re f\n`;
    objs.push(
      `<</Type/Page/Parent 2 0 R/MediaBox[0 0 400 400]/Contents ${page + 1} 0 R/Resources<<>>>>`,
      `<</Length ${stream.length}>>\nstream\n${stream}endstream`,
    );
  });
  objs[1] = `<</Type/Pages/Kids[${kids.join(" ")}]/Count ${inks.length}>>`;

  let out = "%PDF-1.4\n";
  const offsets: number[] = [];
  objs.forEach((o, i) => {
    offsets.push(out.length);
    out += `${i + 1} 0 obj\n${o}\nendobj\n`;
  });
  const startxref = out.length;
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`;
  for (const off of offsets) out += `${String(off).padStart(10, "0")} 00000 n \n`;
  out += `trailer\n<</Size ${objs.length + 1}/Root 1 0 R>>\nstartxref\n${startxref}\n%%EOF\n`;
  return Buffer.from(out, "latin1");
}

// Bigger than the frame, so what is measured is the frame and not the fixture.
const svgOf = (fill: string) =>
  Buffer.from(
    `<svg xmlns="http://www.w3.org/2000/svg" width="1000" height="1000">` +
      `<rect width="1000" height="1000" fill="${fill}"/></svg>`,
  );

function runWith(key: string) {
  return {
    id: "run-view",
    workflowId: "wf",
    connectorId: "c1",
    phase: "SUCCEEDED",
    source: "manual",
    createdAt: AT,
    startedAt: AT,
    finishedAt: AT,
    nodes: [],
    logs: [],
    artifacts: [{ name: key.split("/").pop(), bucket: "bkt", key }],
    artifactsState: "enabled",
    artifactViewer: true,
  };
}

// Opens the run, clicks View, and hands back the frame the app wrote around the document the handler would have served.
async function frameArtifact(
  page: Page,
  kind: "pdf" | "svg",
  key: string,
  artifact: Buffer,
): Promise<Locator> {
  await page.route("**/api/runs/run-view", (route) => route.fulfill({ json: runWith(key) }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-view?tab=outputs");
  const row = page.locator(".run-artifact-table tbody tr").first();
  await expect(row.getByRole("button", { name: "View" })).toBeVisible();

  const app = new URL(page.url()).origin;
  await page.route("**/api/runs/run-view/artifacts/token", (route) =>
    route.fulfill({ json: { url: CAP, expiresAt: new Date(Date.now() + 900_000).toISOString() } }),
  );
  await page.route(`${CAP}*`, (route) =>
    route.fulfill({
      headers: artifactHeaders(app),
      body: artifactViewerDocument(kind, artifact),
    }),
  );
  await row.getByRole("button", { name: "View" }).click();
  return page.locator("iframe.run-artifact-frame");
}

// What share of the frame came back in the fixture's own colour. Decoded in the page because a canvas is the one PNG decoder every engine here ships.
async function painted(page: Page, frame: Locator, ink: "magenta" | "green"): Promise<number> {
  const shot = await frame.screenshot({ timeout: 15_000 });
  return page.evaluate(
    async ({ b64, ink }) => {
      const img = new Image();
      img.src = `data:image/png;base64,${b64}`;
      await img.decode();
      const canvas = document.createElement("canvas");
      canvas.width = img.width;
      canvas.height = img.height;
      const ctx = canvas.getContext("2d");
      ctx.drawImage(img, 0, 0);
      const px = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
      let hits = 0;
      for (let i = 0; i < px.length; i += 4) {
        const [r, g, b] = [px[i], px[i + 1], px[i + 2]];
        if (ink === "magenta" ? r > 180 && g < 90 && b > 180 : r < 90 && g > 140 && b < 90) hits++;
      }
      return hits / (px.length / 4);
    },
    { b64: shot.toString("base64"), ink },
  );
}

// A page fills the frame, so anything above a third of it is the fixture and not furniture.
const FILLED = 0.33;

async function settle(page: Page, frame: Locator, ink: "magenta" | "green"): Promise<number> {
  const deadline = Date.now() + 20_000;
  let share = 0;
  while (share < FILLED && Date.now() < deadline) {
    await page.waitForTimeout(250);
    share = await painted(page, frame, ink);
  }
  return share;
}

// Without this the specs below prove that one assembly of the viewer equals itself.
test("the document these specs frame is the one the handler serves", () => {
  for (const kind of ["pdf", "svg"] as const) {
    expect(
      artifactViewerHash(kind),
      `the ${kind} viewer these specs build is not the one api/artifact_viewer.go serves, so ` +
        `everything below measures a document nobody is ever sent. Run: go test ./api -run ` +
        `TestArtifactViewerFixture -update`,
    ).toBe(ARTIFACT_VIEWER_SHA256[kind]);
  }
});

test("a pdf paints its first page inside the sandbox attribute that refuses a plugin", async ({
  page,
}) => {
  const frame = await frameArtifact(page, "pdf", "runs/report.pdf", pdfOf(["1 0 1 rg"]));
  const share = await settle(page, frame, "magenta");
  expect(
    share,
    "the frame came back with none of the page in it. Chromium gives no PDF viewer to a frame " +
      "carrying a sandbox attribute, which is why the document carries a renderer of its own.",
  ).toBeGreaterThan(FILLED);
});

test("a second page is one click away, and one page is on a canvas at a time", async ({ page }) => {
  const frame = await frameArtifact(page, "pdf", "runs/report.pdf", pdfOf(["1 0 1 rg", "0 1 0 rg"]));
  await settle(page, frame, "magenta");

  const inside = page.frameLocator("iframe.run-artifact-frame");
  await expect(inside.locator("#count")).toHaveText("Page 1 of 2");
  await inside.getByRole("button", { name: "Next" }).click();
  await expect(inside.locator("#count")).toHaveText("Page 2 of 2");

  expect(
    await settle(page, frame, "green"),
    "the second page did not paint, so a document is one page and a download after all",
  ).toBeGreaterThan(FILLED);
  // Three hundred pages must not be three hundred canvases; one at a time is what holds a document under artifactMaxPixels.
  await expect(inside.locator("canvas")).toHaveCount(1);
});

test("an svg paints in the frame without ever being served as an svg", async ({ page }) => {
  const frame = await frameArtifact(page, "svg", "runs/chart.svg", svgOf("#ff00ff"));
  expect(
    await settle(page, frame, "magenta"),
    "the svg did not paint inside the <img> the wrapper puts it in",
  ).toBeGreaterThan(FILLED);
});
