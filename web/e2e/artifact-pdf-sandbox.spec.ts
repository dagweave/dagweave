import { test, expect, type Page } from "@playwright/test";
import { artifactHeaders } from "./artifact-headers";

// Can a PDF render in the browser's own viewer inside sandbox="allow-scripts"?
// This runs it, in whatever engine the project names, against the header set
// api/artifact_serve.go really sends. The signal is paint, not load: a refused
// viewer still gives you a frame and a load event, so the fixture is a page filled
// corner to corner with a colour nothing else on the screen has. Every case has an
// unsandboxed twin, so an engine that paints no PDF at all says so and does not
// look like a sandbox refusing one. This is why the pages are drawn by a renderer
// of ours instead, which artifact-viewer.spec.ts measures. Chromium runs on
// every `make e2e`; all three on `make e2e-pdf`.

const CAP = "https://dagweaveusercontent.com/a/tok-1";

// What each engine does. A row that stops being true is a browser bump worth
// reading about.
const PAINTS: Record<string, { unsandboxed: boolean; sandboxed: boolean }> = {
  // Refuses its viewer to any frame carrying the attribute, whatever it lists.
  chromium: { unsandboxed: true, sandboxed: false },
  // pdf.js is an HTML application and allow-scripts is all it wants.
  firefox: { unsandboxed: true, sandboxed: true },
  // Playwright's Linux WebKit has no PDF viewer to sandbox. This is not Safari.
  webkit: { unsandboxed: false, sandboxed: false },
};

// The whole page, in a colour no browser furniture uses.
const INK = "1 0 1 rg";

function onePagePDF(): Buffer {
  const content = `${INK} 0 0 400 400 re f\n`;
  const objs = [
    "<</Type/Catalog/Pages 2 0 R>>",
    "<</Type/Pages/Kids[3 0 R]/Count 1>>",
    "<</Type/Page/Parent 2 0 R/MediaBox[0 0 400 400]/Contents 4 0 R/Resources<<>>>>",
    `<</Length ${content.length}>>\nstream\n${content}endstream`,
  ];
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

const PDF = onePagePDF();

// The app page, so the frame is written under the app's own CSP frame-src.
async function openApp(page: Page): Promise<string> {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  return new URL(page.url()).origin;
}

// How many pixels of the fixture's own colour reached the screen. Decoded in the page because a canvas is the one PNG decoder every engine here ships.
async function inkOnScreen(page: Page): Promise<number> {
  const shot = await page.locator("#pdf-under-test").screenshot({ timeout: 15_000 });
  return page.evaluate(async (b64) => {
    const img = new Image();
    img.src = `data:image/png;base64,${b64}`;
    await img.decode();
    const canvas = document.createElement("canvas");
    canvas.width = img.width;
    canvas.height = img.height;
    const ctx = canvas.getContext("2d");
    ctx.drawImage(img, 0, 0);
    const px = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
    let ink = 0;
    for (let i = 0; i < px.length; i += 4) {
      if (px[i] > 180 && px[i + 1] < 90 && px[i + 2] > 180) ink++;
    }
    return ink;
  }, shot.toString("base64"));
}

// The frame the viewer writes, or that frame with a piece taken away, and then fifteen seconds for the engine to paint something into it.
async function framePDF(
  page: Page,
  opts: { attr: string | null; policySandbox: string | null },
): Promise<number> {
  const appOrigin = await openApp(page);
  await page.route(`${CAP}*`, (route) =>
    route.fulfill({
      headers: artifactHeaders(appOrigin, {
        contentType: "application/pdf",
        sandbox: opts.policySandbox,
      }),
      body: PDF,
    }),
  );
  await page.evaluate(
    ({ src, attr }) => {
      const frame = document.createElement("iframe");
      frame.id = "pdf-under-test";
      if (attr !== null) frame.setAttribute("sandbox", attr);
      frame.setAttribute(
        "style",
        "position:fixed;left:0;top:0;width:600px;height:600px;border:0;z-index:2147483647",
      );
      frame.src = src;
      document.body.append(frame);
    },
    { src: CAP, attr: opts.attr },
  );

  const deadline = Date.now() + 15_000;
  let ink = 0;
  while (ink === 0 && Date.now() < deadline) {
    await page.waitForTimeout(500);
    ink = await inkOnScreen(page);
  }
  return ink;
}

// A tenth of the 600x600 frame, which is more than any error glyph or spinner.
const PAINTED = 36_000;

test("the engine's own viewer paints a PDF when nothing sandboxes the frame", async ({
  page,
  browserName,
}) => {
  const ink = await framePDF(page, { attr: null, policySandbox: null });
  if (!PAINTS[browserName].unsandboxed) {
    expect(
      ink,
      `${browserName} painted a PDF where none was expected. The sandbox cases were written for ` +
        `an engine with no viewer here and prove nothing once it has one. Re-read them.`,
    ).toBe(0);
    return;
  }
  expect(
    ink,
    `${browserName} painted none of a PDF with no sandbox anywhere near it, so nothing ` +
      `else here is about the sandbox. Check the fixture and the viewer this build ships.`,
  ).toBeGreaterThan(PAINTED);
});

test("the frame: sandbox=allow-scripts under the handler's own policy", async ({
  page,
  browserName,
}) => {
  const ink = await framePDF(page, { attr: "allow-scripts", policySandbox: "allow-scripts" });
  if (!PAINTS[browserName].sandboxed) {
    expect(
      ink,
      `${browserName} painted a PDF that a sandboxed frame should refuse. If its own ` +
        `viewer opens in a sandboxed frame now, the viewer document could stop shipping pdf.js.`,
    ).toBe(0);
    return;
  }
  expect(
    ink,
    `${browserName} stopped painting a PDF under exactly this ` +
      `frame and these headers.`,
  ).toBeGreaterThan(PAINTED);
});

// allow-same-origin beside allow-scripts is no sandbox at all, so a viewer that needed it would be a reason to drop PDF and not a way to keep it.
test("allow-same-origin does not buy a refused viewer back", async ({ page, browserName }) => {
  const ink = await framePDF(page, {
    attr: "allow-scripts allow-same-origin",
    policySandbox: "allow-scripts allow-same-origin",
  });
  if (!PAINTS[browserName].sandboxed) {
    expect(
      ink,
      `${browserName} paints a PDF only once the frame may reach its embedder and take the ` +
        `sandbox off. dagweave does not make that trade.`,
    ).toBe(0);
    return;
  }
  expect(ink).toBeGreaterThan(PAINTED);
});

// Which of the two mechanisms refuses, given both set the same flags.
test("the response policy alone sandboxes without refusing the viewer", async ({
  page,
  browserName,
}) => {
  const ink = await framePDF(page, { attr: null, policySandbox: "allow-scripts" });
  if (!PAINTS[browserName].unsandboxed) {
    expect(ink).toBe(0);
    return;
  }
  expect(
    ink,
    `${browserName} refuses the viewer under a CSP sandbox as well as under the frame ` +
      `attribute, so dropping the attribute would not have brought PDF back either.`,
  ).toBeGreaterThan(PAINTED);
});
