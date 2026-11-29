package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The headers hang off OuterHandler, so they have to be there on the /api surface and on the routes
// mounted beside it, which the app handler never sees. Pin the two directives that matter (nothing
// fetchable, no framing) instead of the whole string.
func TestOuterHandlerSetsSecurityHeaders(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil)))
	defer srv.Close()

	for _, path := range []string{"/api/config", "/api/examples", "/nothing-here"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()

		csp := resp.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("GET %s Content-Security-Policy = %q, missing %q", path, csp, want)
			}
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s X-Content-Type-Options = %q, want nosniff", path, got)
		}
	}
}

// A public address means the first request of the day can be intercepted before any redirect.
// HSTS makes that request https, and includeSubDomains extends it to sibling hosts. Referrer-Policy
// keeps the token in a /reset link out of cross-origin requests, and Permissions-Policy denies
// features nothing here uses.
func TestOuterHandlerSetsTransportAndPrivacyHeaders(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil)))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	resp.Body.Close()

	hsts := resp.Header.Get("Strict-Transport-Security")
	if !strings.Contains(hsts, "max-age=") {
		t.Errorf("Strict-Transport-Security = %q, want a max-age", hsts)
	}
	if !strings.Contains(hsts, "includeSubDomains") {
		t.Errorf("Strict-Transport-Security = %q, missing includeSubDomains", hsts)
	}
	if got := resp.Header.Get("Referrer-Policy"); got == "" {
		t.Error("no Referrer-Policy: the browser default is the only thing keeping a reset token out of a cross-origin Referer")
	}
	pp := resp.Header.Get("Permissions-Policy")
	if pp == "" {
		t.Error("no Permissions-Policy")
	}
	// Naming either of these disables passkey MFA, which is why they are left off.
	for _, feature := range []string{"publickey-credentials-get", "publickey-credentials-create"} {
		if strings.Contains(pp, feature) {
			t.Errorf("Permissions-Policy names %q, which disables passkey MFA: %q", feature, pp)
		}
	}
}
