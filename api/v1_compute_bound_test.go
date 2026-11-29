package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// v1CompileCalls is every public route whose handler reaches the compiler, with
// the least a caller has to send to get as far as the bound. What the handler
// would then make of the body never matters here: a shed call is refused before
// the body is read, and a bounded one never starts at all.
var v1CompileCalls = []struct {
	name   string
	method string
	path   string
}{
	{"validate", http.MethodPost, "/api/v1/workflows/validate"},
	{"create", http.MethodPost, "/api/v1/workflows"},
	{"update", http.MethodPut, "/api/v1/workflows/wf-1"},
	{"run", http.MethodPost, "/api/v1/workflows/wf-1/run"},
	{"rerun", http.MethodPost, "/api/v1/runs/run-1/rerun"},
}

// boundProbe drives one public route as mounted, carrying a token that holds
// every scope the five demand and an idempotency key, so nothing in front of the
// bound answers first and hides it.
func (f *v1Fixture) boundProbe(t *testing.T, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(`{"workflow":"x"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set(idempotencyHeader, "bound-key")
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// boundToken mints a token carrying every scope the five compiling routes ask for.
func (f *v1Fixture) boundToken(t *testing.T) string {
	t.Helper()
	_, sess := f.user(t, "owner@test")
	return f.mint(t, sess, scopeWorkflowsRead, scopeWorkflowsWrite, scopeRunsWrite).Token
}

// TestV1ComputeIsBounded: a token's budget is per minute and the bound is per
// request in flight, so the budget cannot see a handful of megabyte documents in
// the compiler at once. This holds every compute slot and drives the route as
// mounted, like TestPublicComputeIsBounded does for /api/compile. A route outside
// the bound answers at once, so a call that cannot start is inside one.
func TestV1ComputeIsBounded(t *testing.T) {
	for _, c := range v1CompileCalls {
		t.Run(c.name, func(t *testing.T) {
			f := newV1Fixture(t)
			token := f.boundToken(t)

			held := cap(publicComputeSlots)
			for i := 0; i < held; i++ {
				publicComputeSlots <- struct{}{}
			}
			freed := 0
			defer func() {
				for i := freed; i < held; i++ {
					<-publicComputeSlots
				}
			}()

			answered := make(chan int, 1)
			go func() { answered <- f.boundProbe(t, c.method, c.path, token).Code }()

			select {
			case code := <-answered:
				t.Fatalf("%s %s answered %d with every compute slot held: the route is not behind boundPublicCompute, so a token holder can hold about 100 MiB of heap per megabyte in flight and the per-minute budget never sees it", c.method, c.path, code)
			case <-time.After(100 * time.Millisecond):
			}

			<-publicComputeSlots
			freed = 1
			select {
			case <-answered:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s %s: a freed slot did not let the waiting request through", c.method, c.path)
			}
		})
	}
}

// TestV1ComputeShedsAFullWaitingRoom: past the ceiling a public caller is told to
// come back, carrying the code a client branches on, rather than joining a queue
// nothing bounds. Same contract as the canvas gets from /api/compile.
func TestV1ComputeShedsAFullWaitingRoom(t *testing.T) {
	for _, c := range v1CompileCalls {
		t.Run(c.name, func(t *testing.T) {
			f := newV1Fixture(t)
			token := f.boundToken(t)

			admitted := cap(publicComputeAdmitted)
			for i := 0; i < admitted; i++ {
				publicComputeAdmitted <- struct{}{}
			}
			defer func() {
				for i := 0; i < admitted; i++ {
					<-publicComputeAdmitted
				}
			}()

			w := f.boundProbe(t, c.method, c.path, token)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s %s with all %d places taken answered %d, want 503", c.method, c.path, admitted, w.Code)
			}
			var body struct{ Error, Code string }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s %s shed answer is not JSON (%q): %v", c.method, c.path, w.Body, err)
			}
			if body.Code != computeBusyCode {
				t.Fatalf("%s %s shed answer carries code %q, want %q", c.method, c.path, body.Code, computeBusyCode)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatalf("%s %s shed answer carries no Retry-After, so the caller is not told when to come back", c.method, c.path)
			}
		})
	}
}
