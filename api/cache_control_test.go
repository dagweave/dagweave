package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A JSON answer describes one user's account, and a browser given no instruction decides for
// itself where to keep it. On a shared machine that can be another person's disk.
func TestJSONRepliesAreNotKept(t *testing.T) {
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, map[string]string{"team": "acme"})
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// run_events.go sets no-cache for the event stream; the rule above must not overwrite a route
// that already chose.
func TestARouteThatAlreadyChoseKeepsItsChoice(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, map[string]string{"ok": "yes"})
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want the no-cache the route asked for", got)
	}
}
