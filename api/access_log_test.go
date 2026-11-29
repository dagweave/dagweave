package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

func (f *v1Fixture) outer() http.Handler {
	return f.srv.OuterHandler(NewConnectorService(f.store, f.store, NewDispatcher(), nil))
}

func accessLines(logged *bytes.Buffer) []string {
	var lines []string
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.Contains(l, " access method=") {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestAccessLogNamesTheRouteAndTheToken(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)
	runID := f.seedRun(t, uid, "RUNNING")
	h := f.outer()
	logged := captureLog(t)

	r := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runID+"?cursor=query-value", nil)
	r.Header.Set("Authorization", "Bearer "+tok.Token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body)
	}

	lines := accessLines(logged)
	if len(lines) != 1 {
		t.Fatalf("access lines = %q, want exactly one", lines)
	}
	for _, want := range []string{
		"method=GET", `route="GET /api/v1/runs/{id}"`, "status=200",
		fmt.Sprintf("bytes=%d", w.Body.Len()), "ip=192.0.2.1", "token=" + tok.ID,
	} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q is missing %q", lines[0], want)
		}
	}
	for _, never := range []string{tok.Token, "Bearer", "/api/v1/runs/" + runID, "query-value", "user="} {
		if strings.Contains(logged.String(), never) {
			t.Errorf("log carries %q: %s", never, logged)
		}
	}
}

func TestAccessLogNamesTheSessionUser(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	h := f.outer()
	logged := captureLog(t)

	r := httptest.NewRequest(http.MethodGet, "/api/workflows", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body)
	}

	lines := accessLines(logged)
	if len(lines) != 1 || !strings.Contains(lines[0], `route="GET /api/workflows"`) || !strings.Contains(lines[0], "user="+uid) {
		t.Fatalf("access lines = %q, want one naming the route and user %s", lines, uid)
	}
	if strings.Contains(logged.String(), sess) {
		t.Errorf("log carries the session cookie: %s", logged)
	}
}

// The case that left no trace: an MCP client holding a token nothing issued.
func TestAccessLogRecordsAnUnknownTokenWithoutIt(t *testing.T) {
	f := newV1Fixture(t)
	h := f.outer()
	logged := captureLog(t)

	secret := auth.APITokenPrefix + "nobody-issued-this"
	r := httptest.NewRequest(http.MethodPost, mcpPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401: %s", w.Code, w.Body)
	}

	lines := accessLines(logged)
	if len(lines) != 1 {
		t.Fatalf("access lines = %q, want exactly one", lines)
	}
	for _, want := range []string{"method=POST", `route="POST /api/v1/mcp"`, "status=401"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q is missing %q", lines[0], want)
		}
	}
	for _, never := range []string{"token=", "user=", secret, "nobody-issued", "Bearer"} {
		if strings.Contains(logged.String(), never) {
			t.Errorf("log carries %q: %s", never, logged)
		}
	}
}

func TestAccessLogSkipsHealthz(t *testing.T) {
	f := newV1Fixture(t)
	h := f.outer()
	logged := captureLog(t)

	for range 3 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, healthzPath, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("healthz status %d, want 200", w.Code)
		}
	}
	if lines := accessLines(logged); len(lines) != 0 {
		t.Errorf("healthz was logged: %q", lines)
	}
}
