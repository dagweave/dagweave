package api

import (
	"compress/gzip"
	"net/http"
	"strings"
)

// gzipMinBytes is where compressing starts paying. Below it the header costs more
// than the saving, which is the same reason connectorCompressMinBytes exists.
const gzipMinBytes = 1024

// gzipJSON compresses JSON replies for clients that asked for it. Large replies
// such as /api/examples shrink by about five sixths. A reverse proxy in front
// may compress the HTML and not this, and doing it here means anybody
// self-hosting gets it too without having to know.
//
// JSON only. Anything streaming sets its own content type and the check below
// leaves it alone, which matters because compressing an event stream holds events
// back until the buffer fills.
func gzipJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.done()
		next.ServeHTTP(gw, r)
	})
}

// gzipWriter holds the first gzipMinBytes back to find out whether the reply is
// worth compressing, then either sends what it held plainly or starts a gzip
// stream with it. A handler that flushes gives up on the question and goes
// through uncompressed, since a flush means somebody is waiting for the bytes.
type gzipWriter struct {
	http.ResponseWriter
	status  int
	held    []byte
	zw      *gzip.Writer
	decided bool
	plain   bool
}

func (g *gzipWriter) WriteHeader(status int) {
	g.status = status
}

func (g *gzipWriter) Write(p []byte) (int, error) {
	if g.decided {
		if g.plain {
			return g.ResponseWriter.Write(p)
		}
		return g.zw.Write(p)
	}
	g.held = append(g.held, p...)
	if len(g.held) < gzipMinBytes {
		return len(p), nil
	}
	g.decide()
	if g.plain {
		return len(p), g.flushHeld()
	}
	held := g.held
	g.held = nil
	_, err := g.zw.Write(held)
	return len(p), err
}

// decide settles compression once, on the content type the handler chose.
func (g *gzipWriter) decide() {
	g.decided = true
	ct := g.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "application/json") {
		g.plain = true
		g.writeStatus()
		return
	}
	g.Header().Set("Content-Encoding", "gzip")
	g.Header().Add("Vary", "Accept-Encoding")
	g.Header().Del("Content-Length")
	g.writeStatus()
	g.zw = gzip.NewWriter(g.ResponseWriter)
}

func (g *gzipWriter) writeStatus() {
	if g.status == 0 {
		g.status = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(g.status)
}

func (g *gzipWriter) flushHeld() error {
	if len(g.held) == 0 {
		return nil
	}
	held := g.held
	g.held = nil
	_, err := g.ResponseWriter.Write(held)
	return err
}

// done sends whatever is still held. A short reply reaches here undecided, which
// is the common case and the one that must not gain a header for nothing.
func (g *gzipWriter) done() {
	if !g.decided {
		g.plain = true
		g.decided = true
		g.writeStatus()
		_ = g.flushHeld()
		return
	}
	if g.zw != nil {
		_ = g.zw.Close()
	}
}

// Flush means somebody is waiting, so stop holding bytes and stop compressing.
func (g *gzipWriter) Flush() {
	if !g.decided {
		g.decided = true
		g.plain = true
		g.writeStatus()
		_ = g.flushHeld()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
