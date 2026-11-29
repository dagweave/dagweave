package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func throughGzipJSON(t *testing.T, h http.Handler, accept string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	if accept != "" {
		r.Header.Set("Accept-Encoding", accept)
	}
	w := httptest.NewRecorder()
	gzipJSON(h).ServeHTTP(w, r)
	return w
}

func jsonOf(size int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"pad": strings.Repeat("a", size)})
	})
}

func TestABigJSONReplyIsCompressed(t *testing.T) {
	w := throughGzipJSON(t, jsonOf(40_000), "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if w.Body.Len() >= 40_000 {
		t.Errorf("body is %d bytes, no smaller than the 40000 it padded", w.Body.Len())
	}
	zr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("body is not gzip: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("body did not decompress: %v", err)
	}
	var back map[string]string
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("what came back is not the json that went in: %v", err)
	}
	if len(back["pad"]) != 40_000 {
		t.Errorf("padding came back %d long, want 40000", len(back["pad"]))
	}
}

func TestASmallJSONReplyIsLeftAlone(t *testing.T) {
	w := throughGzipJSON(t, jsonOf(10), "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("a short reply gained Content-Encoding %q, which costs more than it saves", got)
	}
	var back map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &back); err != nil {
		t.Fatalf("short reply was mangled: %v", err)
	}
}

func TestAClientThatDidNotAskGetsPlainJSON(t *testing.T) {
	w := throughGzipJSON(t, jsonOf(40_000), "")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("compressed for a client that never asked: %q", got)
	}
	if !json.Valid(w.Body.Bytes()) {
		t.Error("body is not the json it asked for")
	}
}

// The one that matters for the run view: an event stream must not be held back
// waiting for a compression buffer to fill.
func TestAnEventStreamIsNeitherHeldNorCompressed(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: one\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	})
	w := throughGzipJSON(t, h, "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("an event stream was compressed: %q", got)
	}
	if !strings.Contains(w.Body.String(), "data: one") {
		t.Errorf("the event never arrived: %q", w.Body.String())
	}
}
