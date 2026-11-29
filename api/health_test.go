// Proves the liveness route needs no credential and every other route stays behind
// its gate.
package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// healthMountServer builds the real OuterHandler with auth switched on, so these
// tests ask the mux the deployment builds rather than the handler on its own.
func healthMountServer(t *testing.T) http.Handler {
	t.Helper()
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	s := &Server{
		Store:      st,
		Connectors: st,
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
		},
	}
	return s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil))
}

func TestHealthzNeedsNoCredential(t *testing.T) {
	w := httptest.NewRecorder()
	healthMountServer(t).ServeHTTP(w, httptest.NewRequest(http.MethodGet, healthzPath, nil))

	if w.Code != http.StatusOK {
		t.Fatalf("GET %s with no cookie, no bearer and no CSRF header answered %d; a liveness probe holds none of the three", healthzPath, w.Code)
	}
	if got := w.Body.String(); got != "ok" {
		t.Errorf("body is %q, want %q; anyone who can reach the API can read this, so every byte is deliberate", got, "ok")
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control is %q, want no-store; a cached 200 from a proxy in front reads green over a dead container", got)
	}
}

// The mount sits before the "/" fallback in OuterHandler, which is where a
// mistake would take the routes around it public too.
func TestHealthzLeftEveryOtherRouteGated(t *testing.T) {
	h := healthMountServer(t)

	for _, path := range []string{"/api/workflows", "/api/templates"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with no credential answered %d, want 401 from requireAuth; the owner_id isolation suite rests on this", path, w.Code)
		}
	}

	// An exact pattern, so neither of these may inherit the 200.
	for _, path := range []string{healthzPath + "/sub", healthzPath + "x", "/api/health"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code == http.StatusOK {
			t.Errorf("GET %s answered 200; the health pattern is matching as a prefix", path)
		}
	}
}
