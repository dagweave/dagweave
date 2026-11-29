// The redeem end of an artifact capability, and the only place in dagweave that
// serves bytes a workflow wrote. The served type comes from the leading bytes and
// from nothing else, five kinds render inside a sandbox and everything else is an
// octet-stream attachment. Two of the five are drawn by a renderer we ship instead
// of by the browser (see artifact_viewer.go).
//
// This route is mounted outside securityHeaders (see OuterHandler), because that
// middleware puts frame-ancestors 'none' on every response it touches and an
// artifact that refuses to be framed is a viewer that never loads. Sitting
// outside it means owning the whole header set, so artifactHeaders re-states the
// four headers the middleware would have set and replaces the one that had to
// change.
package api

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dagweave/dagweave/store"
	_ "golang.org/x/image/webp"
)

// ArtifactRequest names one object of one run in the terms the connector needs
// to find it. Namespace and ArgoInstanceID pick the ArgoConnection whose
// artifactRepoRef Secret holds the store credentials, which is why the run row
// is read before this is built rather than after.
type ArtifactRequest struct {
	ConnectorID    string
	Namespace      string
	ArgoInstanceID string
	Bucket         string
	Key            string
}

// ArtifactSource hands back the bytes of one object of one run. The read
// credentials live in the user's cluster and the presigned URL on a stored
// run has usually expired, so the bytes come back down the channel the connector
// already holds. Nil leaves this route unmounted.
type ArtifactSource interface {
	FetchArtifact(ctx context.Context, req ArtifactRequest) ([]byte, error)
}

// artifactRenderCap is the largest object the viewer will render, and it is sent to
// the connector as FetchArtifact.max_bytes. The connector owns the guarantee: it
// HEADs first and refuses anything larger without reading a byte. The check
// below it here is defence in depth against a connector that ignored the field.
const artifactRenderCap = 20 << 20

// artifactSniffLen bounds how far the type decision reads. The prolog of an HTML
// or SVG document is the only thing being looked for, and one that has not opened
// its root element inside this is not one we render.
const artifactSniffLen = 1024

// artifactMaxPixels bounds what a decoded image asks the browser to allocate,
// which is what the compressed cap above does not: a 20 MiB PNG can declare a
// canvas of any size it likes. 50 megapixels clears every camera and every
// screenshot and is still only a fifth of a gigabyte once four bytes a pixel are
// handed to the compositor. A PDF page is drawn under the same ceiling, one page
// on a canvas at a time, since the page count has no ceiling of its own.
const artifactMaxPixels = 50_000_000

// artifactUnreadable is what a reader gets when the store had nothing to hand
// back, which retention makes the ordinary end of an artifact. It blames the store
// and not the cluster, because the cluster answered, and it allows that the object
// might only be unreachable, because dagweave cannot tell which: the connector
// flattens every error its store returns to one fixed string (PublicMessage in
// internal/artifacts/fetch.go), so a deleted object, a rotated credential and a
// store that is down all arrive here identical. The last sentence says the row
// outlives the object.
const artifactUnreadable = "Dagweave couldn't read this artifact. It was deleted from your artifact store, or the store didn't respond. " +
	"The run still lists it because Dagweave never keeps its own copy."

// artifactServing holds the two decisions this handler owns: the type we chose,
// never the one the file claimed, and whether it renders.
type artifactServing struct {
	contentType string
	attachment  bool
	// Set when the response is a document we write with the artifact inside it, rather than the artifact.
	viewer *artifactViewer
}

// artifactDownload is every row of the table that is not one of the renderable
// kinds, collapsed into the one answer they all get.
var artifactDownload = artifactServing{contentType: "application/octet-stream", attachment: true}

// serveArtifact redeems a capability and serves the object it names. Every
// refusal is a 404 with the same body, so a token nobody minted, one that ran
// out, and one whose run no longer carries the object are indistinguishable.
func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request) {
	// Serving artifact bytes from the app's own origin would silently hand hostile files the app's trust; this check makes that a 404.
	if !s.onArtifactOrigin(r) {
		s.refuseArtifact(w, http.StatusNotFound, "no such artifact")
		return
	}
	tok, err := s.ArtifactTokens.ArtifactTokenByHash(store.HashToken(r.PathValue("token")), time.Now())
	if err != nil {
		s.refuseArtifact(w, http.StatusNotFound, "no such artifact")
		return
	}
	// The capability records the owner because this request carries no session; the object is checked again against a row the holder did not choose.
	run, err := s.Runs.GetRun(tok.RunID, tok.OwnerID)
	if err != nil || !runProducedArtifact(run, tok.Bucket, tok.Key) {
		s.refuseArtifact(w, http.StatusNotFound, "no such artifact")
		return
	}

	b, err := s.ArtifactBytes.FetchArtifact(r.Context(), ArtifactRequest{
		ConnectorID:    run.ConnectorID,
		Namespace:      run.ArgoNamespace,
		ArgoInstanceID: run.ArgoInstanceID,
		Bucket:         tok.Bucket,
		Key:            tok.Key,
	})
	if err != nil {
		s.refuseArtifact(w, http.StatusBadGateway, artifactUnreadable)
		return
	}
	if len(b) > artifactRenderCap {
		s.refuseArtifact(w, http.StatusRequestEntityTooLarge, "this file is too big to show here. Download it instead")
		return
	}

	serving := classifyArtifact(b, tok.Key)
	h := s.artifactHeaders(w)
	h.Set("Content-Type", serving.contentType)
	if serving.attachment {
		// The URL ends in the token, so a download with no filename is saved under the token.
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(tok.Key)}))
	} else {
		h.Set("Content-Disposition", "inline")
	}
	if serving.viewer != nil {
		serving.viewer.serve(w, b)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// refuseArtifact answers in plain text under the same policy as the bytes would
// have been. It is still a document on the artifact origin, so it is not exempt
// from any of it.
func (s *Server) refuseArtifact(w http.ResponseWriter, status int, msg string) {
	h := s.artifactHeaders(w)
	h.Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg + "\n"))
}

// artifactHeaders sets what every response from this origin carries, refusal or
// bytes. The last four are securityHeaders' own, restated because this route
// sits outside it; the CSP is the one that had to change.
func (s *Server) artifactHeaders(w http.ResponseWriter) http.Header {
	h := w.Header()
	h.Set("Content-Security-Policy", s.artifactCSP())
	h.Set("X-Content-Type-Options", "nosniff")
	// A capability in a URL, so no shared cache keeps a copy after it expires.
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Strict-Transport-Security", apiHSTS)
	h.Set("Permissions-Policy", apiPermissionsPolicy)
	return h
}

// artifactCSP is the response policy for artifact bytes. The sandbox directive, not
// only the iframe attribute, is what makes an address-bar paste an opaque-origin
// document; allow-same-origin is not in it and cannot join it, because a sandboxed
// document sharing its embedder's origin reaches up and removes the attribute that
// sandboxed it. default-src 'none' stops exfiltration, which is what lets scripts
// run at all.
func (s *Server) artifactCSP() string {
	return "sandbox allow-scripts; default-src 'none'; img-src data:; " +
		"style-src 'unsafe-inline'; script-src 'unsafe-inline'; " +
		"frame-ancestors " + s.artifactFrameAncestors()
}

// artifactFrameAncestors names the app, which is ALLOWED_ORIGINS: the same list
// artifactOriginUsable already refuses to find the artifact origin in. 'self'
// would mean this origin and refuse the frame. Nothing configured means nothing
// may frame it, which is a viewer that visibly does not load rather than one any
// site can embed.
func (s *Server) artifactFrameAncestors() string {
	origins := s.allowedOrigins()
	if len(origins) == 0 {
		return "'none'"
	}
	trimmed := make([]string, 0, len(origins))
	for _, o := range origins {
		trimmed = append(trimmed, strings.TrimRight(o, "/"))
	}
	return strings.Join(trimmed, " ")
}

// onArtifactOrigin reports whether this request arrived at the host artifact
// URLs are minted for. The vhost fronting this has to pass Host through
// unchanged.
func (s *Server) onArtifactOrigin(r *http.Request) bool {
	u, err := url.Parse(s.ArtifactOrigin)
	if err != nil || u.Host == "" {
		return false
	}
	return r.Host == u.Host
}

// artifactRouteMountable reports whether there is a safe place to serve bytes
// from and something to serve. It is artifactOriginUsable's conditions plus a
// source for the bytes; the mint half logs the allowlisted-origin case already,
// and Handler runs inside this, so nothing is silently unmounted.
func (s *Server) artifactRouteMountable() bool {
	return s.ArtifactTokens != nil && s.ArtifactBytes != nil && s.Runs != nil && s.artifactOriginUsable()
}

// classifyArtifact maps sniffed bytes to a type. The key is consulted for one
// thing only, which is whether it contradicts what the bytes say; it never
// decides the type, and neither does anything the user's store reported.
// The one place the key narrows instead of refusing is text under a page's name:
// the bytes say text, which HTML is, and a fragment that opens with an h2 or a
// meta would otherwise be a download, which a sandboxed frame draws as a blank page.
func classifyArtifact(b []byte, key string) artifactServing {
	serving, exts := sniffRenderable(b)
	if serving.contentType == artifactText && extensionAgrees(key, artifactPageExts) && path.Ext(key) != "" {
		return artifactServing{contentType: artifactPage}
	}
	if serving.contentType == "" || !extensionAgrees(key, exts) {
		return artifactDownload
	}
	return serving
}

const (
	artifactPage = "text/html; charset=utf-8"
	artifactText = "text/plain; charset=utf-8"
)

var artifactPageExts = []string{".html", ".htm", ".xhtml"}

// htmlSignatures is the HTML rows of the pattern table in WHATWG MIME Sniffing
// section 7.1, less the bare comment, which rootElementIs already looks past to
// find the element behind it. These are what a browser would call a page with no
// name to go on, so an object with no extension gets the same reading.
var htmlSignatures = []string{"html", "head", "body", "script", "iframe", "h1", "div", "font", "table", "a", "style", "title", "b", "br", "p"}

// sniffRenderable returns how to serve the bytes and the extensions consistent
// with them, or a zero serving for everything that downloads. The two wrapped
// kinds sit above textRenderable, which would otherwise claim an SVG: calling
// one of those text/plain is true, and it is not what the reader opened it for.
// A wrapped kind is served as the document around it, never as its own type.
func sniffRenderable(b []byte) (artifactServing, []string) {
	const asPage = artifactPage
	for _, tag := range htmlSignatures {
		if rootElementIs(b, tag) {
			return artifactServing{contentType: asPage}, artifactPageExts
		}
	}
	if rootElementIs(b, "svg") {
		return artifactServing{contentType: asPage, viewer: &svgViewer}, []string{".svg"}
	}
	// The header at the front and nowhere else: a PDF with bytes before its magic is one the reader can fix by looking at it.
	if bytes.HasPrefix(b, []byte("%PDF-")) {
		return artifactServing{contentType: asPage, viewer: &pdfViewer}, []string{".pdf"}
	}
	if ct, exts := textRenderable(b); ct != "" {
		return artifactServing{contentType: ct}, exts
	}
	ct, exts := imageRenderable(b)
	return artifactServing{contentType: ct}, exts
}

// textRenderable serves the plain-text family as text/plain, whatever the name
// says it is. The accurate type per member could only come from the extension,
// which classifyArtifact refuses to trust, and a sandboxed frame draws nothing at
// all of a text/csv. The bytes have to be text: anything holding a NUL is binary
// wearing a .log, and that downloads.
func textRenderable(b []byte) (string, []string) {
	if len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", nil
	}
	return artifactText, []string{".txt", ".log", ".json", ".csv", ".tsv", ".yaml", ".yml", ".md"}
}

// extensionAgrees reports whether the object key contradicts the sniffed type.
// A key with no extension contradicts nothing; anything else has to be one the
// type actually uses, so bytes that say HTML under a name that says PNG land on
// the download row rather than either party's guess.
func extensionAgrees(key string, exts []string) bool {
	ext := strings.ToLower(path.Ext(key))
	if ext == "" {
		return true
	}
	for _, e := range exts {
		if ext == e {
			return true
		}
	}
	return false
}

// rootElementIs reports whether the document's first element is the named one,
// looking past a byte-order mark, an XML declaration, comments and a doctype and
// stopping at the root. Stopping there is the point: an SVG carries an <html>
// inside a foreignObject, and a scan that read on would call it a page.
func rootElementIs(b []byte, name string) bool {
	if len(b) > artifactSniffLen {
		b = b[:artifactSniffLen]
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	for {
		b = bytes.TrimLeft(b, " \t\r\n\v\f")
		switch {
		case hasPrefixFold(b, "<!doctype"):
			rest := b[len("<!doctype"):]
			if len(rest) == 0 || strings.IndexByte(" \t\r\n", rest[0]) < 0 {
				return false
			}
			return hasPrefixFold(bytes.TrimLeft(rest, " \t\r\n"), name)
		case bytes.HasPrefix(b, []byte("<?")):
			i := bytes.Index(b, []byte("?>"))
			if i < 0 {
				return false
			}
			b = b[i+2:]
		case bytes.HasPrefix(b, []byte("<!--")):
			i := bytes.Index(b, []byte("-->"))
			if i < 0 {
				return false
			}
			b = b[i+3:]
		case hasPrefixFold(b, "<"+name):
			rest := b[len("<"+name):]
			return len(rest) == 0 || strings.IndexByte(" \t\r\n>/", rest[0]) >= 0
		default:
			return false
		}
	}
}

func hasPrefixFold(b []byte, prefix string) bool {
	return len(b) >= len(prefix) && strings.EqualFold(string(b[:len(prefix)]), prefix)
}

// imageRenderable parses the header and serves the original bytes, with no
// re-encode. The magic and the decoder have to name the same format, so a file that
// opens like a PNG and is not one downloads, and the declared canvas is bounded
// because nothing else bounds it.
func imageRenderable(b []byte) (string, []string) {
	magic, exts := imageMagic(b)
	if magic == "" {
		return "", nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || format != magic {
		return "", nil
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > artifactMaxPixels {
		return "", nil
	}
	return "image/" + magic, exts
}

// imageMagic names the format the leading bytes claim, using the same strings
// image.DecodeConfig reports so the two can be compared.
func imageMagic(b []byte) (string, []string) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png", []string{".png"}
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "jpeg", []string{".jpg", ".jpeg"}
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif", []string{".gif"}
	case len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp", []string{".webp"}
	}
	return "", nil
}
