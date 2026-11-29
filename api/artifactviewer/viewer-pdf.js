// The page control around pdf.js, inlined into the document api/artifact_viewer.go
// serves. Nothing here may fetch: the response policy is default-src 'none', so
// the artifact arrives as base64 in a script element and the renderer arrives in
// the two script elements above this one.
// One page is on a canvas at a time. A document's page count is unbounded and
// what it may ask the compositor for is not, which is the same bound a served
// image gets from artifactMaxPixels.
const bin = atob(document.getElementById("artifact").textContent);
const bytes = new Uint8Array(bin.length);
for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);

const bar = document.getElementById("bar");
const note = document.getElementById("note");
const sheet = document.getElementById("sheet");
const count = document.getElementById("count");
const prev = document.getElementById("prev");
const next = document.getElementById("next");

let doc = null;
let page = 1;
let drawing = false;

async function draw() {
  drawing = true;
  const p = await doc.getPage(page);
  const unit = p.getViewport({ scale: 1 });
  const dpr = window.devicePixelRatio || 1;
  const width = Math.max(document.documentElement.clientWidth - 16, 320);
  // A page declares its own size the way a PNG declares its canvas, so it gets the same ceiling.
  const ceiling = Math.sqrt(__MAX_PIXELS__ / (unit.width * unit.height));
  const view = p.getViewport({ scale: Math.min((width / unit.width) * dpr, ceiling) });
  sheet.width = Math.round(view.width);
  sheet.height = Math.round(view.height);
  sheet.style.width = Math.round(view.width / dpr) + "px";
  await p.render({ canvas: sheet, viewport: view }).promise;
  count.textContent = "Page " + page + " of " + doc.numPages;
  prev.disabled = page === 1;
  next.disabled = page === doc.numPages;
  drawing = false;
}

function step(by) {
  const to = page + by;
  if (drawing || to < 1 || to > doc.numPages) return;
  page = to;
  draw().catch(failed);
}

// A password, a truncated upload and a decoder that gave up all look the same from here, so the message carries whatever pdf.js said rather than a guess.
function failed(err) {
  note.hidden = false;
  note.textContent = "This PDF could not be drawn: " + err.message;
}

prev.addEventListener("click", () => step(-1));
next.addEventListener("click", () => step(1));

pdfjsLib
  .getDocument({ data: bytes, isEvalSupported: false })
  .promise.then(async (opened) => {
    doc = opened;
    note.hidden = true;
    bar.hidden = false;
    await draw();
  })
  .catch(failed);
