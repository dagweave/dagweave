// Builds the real route table. The grants suite drives its handlers directly and
// sets path values by hand, so a wildcard pattern that makes ServeMux panic on
// startup would pass it.
//
// Both sides of the collision have to be mounted for it to happen: the grants
// routes need Authz and Auth, and /api/v1/runs/{id} needs Runs and Dispatcher.
package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandlerMountsEveryRouteWithoutConflict(t *testing.T) {
	s, mem := grantsServer(t)
	s.Runs = mem
	s.Dispatcher = NewDispatcher()

	var h http.Handler
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Handler panicked building the route table: %v", r)
			}
		}()
		h = s.Handler()
	}()

	// 401 not 404: the route matched and reached requireAuth.
	for _, objType := range []string{"workflow", "connector", "template"} {
		path := "/api/" + objType + "/wf-1/grants"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s: want 401 from requireAuth, got %d", path, w.Code)
		}
	}

	// The pattern the wildcard collided with.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/runs/run-1", nil))
	if w.Code == http.StatusNotFound {
		t.Error("GET /api/v1/runs/{id} is not mounted")
	}
}
