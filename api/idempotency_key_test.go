package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The refusal is read on every write, most of which start no run.
func TestMissingIdempotencyKeyIsNotAboutRuns(t *testing.T) {
	s := &Server{}
	w := httptest.NewRecorder()
	s.idempotent(func(http.ResponseWriter, *http.Request) {})(w, httptest.NewRequest(http.MethodDelete, "/api/v1/triggers/x", nil))
	if w.Code != http.StatusBadRequest ||
		strings.Contains(w.Body.String(), "run") || !strings.Contains(w.Body.String(), "UUID") {
		t.Fatalf("= %d %s", w.Code, w.Body.String())
	}
}
