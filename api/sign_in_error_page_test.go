package api

import (
	"net/http"
	"strings"
	"testing"
)

// A refused sign-in leg is a page a person can read when a browser asks for one, and JSON for anything else.
func TestASignInRefusalIsAPageInABrowser(t *testing.T) {
	mux := productionConfigServer(t).browserMux()
	target := "/api/auth/oidc/callback?state=x"
	page := serveOn(mux, http.MethodGet, target, "", func(r *http.Request) {
		r.Header.Set("Accept", "text/html,application/xhtml+xml")
	})
	body := page.Body.String()
	if page.Code != http.StatusBadRequest || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(body, "didn&#39;t go through") || !strings.Contains(body, `href="/"`) {
		t.Fatalf("a browser got %d %q: %s", page.Code, page.Header().Get("Content-Type"), body)
	}
	plain := serveOn(mux, http.MethodGet, target, "", nil)
	if plain.Code != http.StatusBadRequest || !strings.HasPrefix(plain.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("a caller asking for no page got %d %q", plain.Code, plain.Header().Get("Content-Type"))
	}
}
