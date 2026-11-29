// The two artifact kinds no browser will draw on the terms this origin serves
// under: a PDF, which Chromium gives no viewer to in a frame carrying a sandbox
// attribute, and an SVG, which is only safe while it cannot be a document of its
// own. Both are inlined into a wrapper document served from here under the same
// policy as everything else, so the renderer arrives in the response and not from a
// source the policy would have to name, and the artifact's own bytes never sit at a
// URL that serves them as their own type.
// pdf.js is vendored verbatim from pdfjs-dist 6.2.108.
package api

import (
	"embed"
	"encoding/base64"
	"io"
	"net/http"
	"strconv"
	"strings"
)

//go:embed artifactviewer/viewer-pdf.html artifactviewer/viewer-pdf.js artifactviewer/viewer-svg.html artifactviewer/pdf.min.mjs artifactviewer/pdf.worker.min.mjs
var artifactViewerFS embed.FS

// artifactPayloadMarker is where the artifact's own bytes go. Base64 is the
// container because it holds no <, no " and no &, so nothing has to escape it.
const artifactPayloadMarker = "__ARTIFACT_BASE64__"

// artifactViewer is one wrapper document, held split at the payload so the
// base64 can be written between the halves instead of into a copy of them.
type artifactViewer struct{ before, after string }

// pdfViewer carries its whole renderer: 1.7 MiB of pdf.js on top of the artifact,
// on a response that may not be cached. The alternative is a script source in the
// policy, which every artifact response would then grant, so the extra bandwidth
// on one click is the cheaper cost.
var pdfViewer = viewerDocument("viewer-pdf.html", map[string]string{
	"__PDFJS_WORKER__": viewerAsset("pdf.worker.min.mjs"),
	"__PDFJS_MAIN__":   viewerAsset("pdf.min.mjs"),
	"__PDF_VIEWER__":   strings.Replace(viewerAsset("viewer-pdf.js"), "__MAX_PIXELS__", strconv.Itoa(artifactMaxPixels), 1),
})

// svgViewer runs no script at all: an SVG inside an &lt;img&gt; element cannot.
// That only holds while the bytes have no URL of their own, so they are inlined.
var svgViewer = viewerDocument("viewer-svg.html", nil)

// viewerAsset reads one embedded file. A missing one is a binary that should not
// have linked, so there is nothing to return it to.
func viewerAsset(name string) string {
	b, err := artifactViewerFS.ReadFile("artifactviewer/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// viewerDocument splices the renderer into a template and splits what is left at
// the payload. A marker nothing replaced would ship the literal to a browser, so
// each one has to land.
func viewerDocument(name string, parts map[string]string) artifactViewer {
	doc := viewerAsset(name)
	for marker, part := range parts {
		spliced := strings.Replace(doc, marker, part, 1)
		if spliced == doc {
			panic(name + " has no " + marker + " for the renderer to go in")
		}
		doc = spliced
	}
	before, after, ok := strings.Cut(doc, artifactPayloadMarker)
	if !ok {
		panic(name + " has no " + artifactPayloadMarker + " for the artifact to go in")
	}
	return artifactViewer{before: before, after: after}
}

// serve writes the document with the artifact base64 between its halves. The
// encoder goes straight at the response: a 20 MiB artifact is 27 MiB of base64,
// and a copy of that per concurrent viewer buys nothing.
func (v artifactViewer) serve(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Length", strconv.Itoa(len(v.before)+base64.StdEncoding.EncodedLen(len(b))+len(v.after)))
	_, _ = io.WriteString(w, v.before)
	enc := base64.NewEncoder(base64.StdEncoding, w)
	_, _ = enc.Write(b)
	_ = enc.Close()
	_, _ = io.WriteString(w, v.after)
}
