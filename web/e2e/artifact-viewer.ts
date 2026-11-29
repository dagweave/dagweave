// The document the handler wraps an artifact it draws itself in, assembled out
// of the files api/artifact_viewer.go embeds. A spec cannot ask the handler for
// it: the e2e servers leave the artifact route unmounted (see
// api/artifact_headers_fixture_test.go), so a stub serves the bytes and this
// builds them. ./artifact-viewer.generated.ts is the hash that says this
// assembly is still the handler's, and the spec checks it before framing.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const VIEWER = fileURLToPath(new URL("../../api/artifactviewer/", import.meta.url));
const PAYLOAD = "__ARTIFACT_BASE64__";

// A function replacement, because $& in 450 KiB of minified renderer is not a back-reference.
const asset = (name: string) => readFileSync(VIEWER + name, "utf8");
const splice = (into: string, marker: string, part: string) => into.replace(marker, () => part);

// artifactMaxPixels, which api/artifact_serve.go splices in the same place.
const MAX_PIXELS = "50000000";

const DOCUMENT: Record<string, string> = {
  pdf: splice(
    splice(
      splice(asset("viewer-pdf.html"), "__PDFJS_WORKER__", asset("pdf.worker.min.mjs")),
      "__PDFJS_MAIN__",
      asset("pdf.min.mjs"),
    ),
    "__PDF_VIEWER__",
    splice(asset("viewer-pdf.js"), "__MAX_PIXELS__", MAX_PIXELS),
  ),
  svg: asset("viewer-svg.html"),
};

export function artifactViewerDocument(kind: "pdf" | "svg", artifact: Buffer): string {
  return splice(DOCUMENT[kind], PAYLOAD, artifact.toString("base64"));
}

// The document with nothing of the artifact in it, which is all the handler and
// this file have to agree on.
export function artifactViewerHash(kind: "pdf" | "svg"): string {
  const [before, after] = DOCUMENT[kind].split(PAYLOAD);
  return createHash("sha256")
    .update(before + after)
    .digest("hex");
}
