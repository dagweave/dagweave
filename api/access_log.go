package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"
)

// accessEntry is filled in by contextWithUser and contextWithAPIToken, which run on request copies the middleware never gets back.
type accessEntry struct {
	tokenID string
	userID  string
}

type accessEntryKey struct{}

func accessEntryFrom(ctx context.Context) *accessEntry {
	e, _ := ctx.Value(accessEntryKey{}).(*accessEntry)
	return e
}

// accessLog writes one line per request: the matched pattern, not the path, and nothing from the body, query or headers.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The balancer polls this every few seconds.
		if r.URL.Path == healthzPath {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		e := &accessEntry{}
		r = r.WithContext(context.WithValue(r.Context(), accessEntryKey{}, e))
		aw := &accessWriter{statusWriter: statusWriter{ResponseWriter: w}}
		next.ServeHTTP(aw, r)

		// Each ServeMux sets Pattern on this same request, so the innermost match is what's left.
		line := fmt.Sprintf("access method=%s route=%q status=%d latency_ms=%.1f bytes=%d ip=%s",
			r.Method, r.Pattern, aw.code(), float64(time.Since(start).Microseconds())/1000, aw.bytes, s.sourceIP(r))
		switch {
		case e.tokenID != "":
			line += " token=" + e.tokenID
		case e.userID != "":
			line += " user=" + e.userID
		}
		log.Print(line)
	})
}

// accessWriter counts bytes sent. Flush and Unwrap are there so SSE and the connector stream still flush.
type accessWriter struct {
	statusWriter
	bytes int
}

func (a *accessWriter) Write(p []byte) (int, error) {
	n, err := a.statusWriter.Write(p)
	a.bytes += n
	return n, err
}

func (a *accessWriter) Flush() {
	_ = http.NewResponseController(a.ResponseWriter).Flush()
}

func (a *accessWriter) Unwrap() http.ResponseWriter {
	return a.ResponseWriter
}
