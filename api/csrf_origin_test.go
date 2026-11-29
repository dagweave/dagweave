package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// writeReq is a state-changing request that already carries the custom CSRF
// header, so only the Origin check can decide the outcome.
func writeReq(origin string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/workflows", strings.NewReader(`{"name":"w"}`))
	r.Header.Set(csrfHeader, "dagweave")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

// TestCSRFRejectsForeignOrigin: the custom header alone would be the only thing
// between a cross-site page and a cookie-authenticated write. A request whose
// Origin names somebody else is refused before it reaches a handler, so a
// failing header check is not the whole defence.
func TestCSRFRejectsForeignOrigin(t *testing.T) {
	s, _ := authServer()
	s.AllowedOrigins = []string{"https://app.dagweave.com"}
	h := s.Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, writeReq("https://evil.example"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("write from https://evil.example: status %d, want 403", w.Code)
	}
}

// TestCSRFAcceptsConfiguredOrigin: the app's own origin gets through the gate.
// 401 is the proof it reached the auth check rather than being turned back.
func TestCSRFAcceptsConfiguredOrigin(t *testing.T) {
	s, _ := authServer()
	s.AllowedOrigins = []string{"https://app.dagweave.com"}
	h := s.Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, writeReq("https://app.dagweave.com"))
	if w.Code == http.StatusForbidden {
		t.Fatalf("the configured origin was refused: %s", w.Body.String())
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 (past CSRF, stopped by requireAuth)", w.Code)
	}
}

// TestCSRFWithoutAllowlistIsUnchanged: the API sits behind the Next rewrite and
// its own Host is an internal service name, so the allowlist is the only place
// that knows the public origin. With none configured the check has nothing to
// say and must not start refusing writes on a self-host deployment.
func TestCSRFWithoutAllowlistIsUnchanged(t *testing.T) {
	s, _ := authServer() // no AllowedOrigins
	h := s.Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, writeReq("https://anything.example"))
	if w.Code == http.StatusForbidden {
		t.Fatalf("unconfigured deployment refused a write: %s", w.Body.String())
	}
}

// TestCSRFAllowsMissingOrigin: not every proxy forwards the header, and a write
// that arrives without one still has the custom header behind it. Refusing
// those would break a topology we cannot see from inside the process.
func TestCSRFAllowsMissingOrigin(t *testing.T) {
	s, _ := authServer()
	s.AllowedOrigins = []string{"https://app.dagweave.com"}
	h := s.Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, writeReq(""))
	if w.Code == http.StatusForbidden {
		t.Fatalf("a write with no Origin was refused: %s", w.Body.String())
	}
}

// TestCSRFToleratesTrailingSlashInConfig: a browser Origin never carries one and
// an operator writing the variable by hand often does. Without the tolerance that
// typo would refuse every write in the app.
func TestCSRFToleratesTrailingSlashInConfig(t *testing.T) {
	s, _ := authServer()
	s.AllowedOrigins = []string{"https://app.dagweave.com/"}
	h := s.Handler()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, writeReq("https://app.dagweave.com"))
	if w.Code == http.StatusForbidden {
		t.Fatalf("a trailing slash in ALLOWED_ORIGINS refused the app's own writes: %s", w.Body.String())
	}
}
