// A deployment can put a load balancer in front of two app instances, and the
// limiters then count per process: two maps, every budget served twice over. These
// tests build the second instance for real (its own Server and handler, sharing
// only the stores a second container would) and alternate one caller between them
// the way round-robin does. Both fail on a per-process counter and neither can be
// satisfied by making the numbers smaller.

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// instanceTwo is the other container: everything a Server owns built fresh, and
// only the stores in common, as a second container would share them.
func (f *v1Fixture) instanceTwo() *Server {
	return &Server{
		Store:       f.store,
		Runs:        f.store,
		Audit:       f.store,
		Connectors:  f.store,
		Idempotency: f.store,
		Dispatcher:  NewDispatcher(),
		Auth:        &Auth{Sessions: auth.NewSessions(f.auth, 0), Store: f.auth},
	}
}

func TestAPIRateHoldsAtItsLimitAcrossTwoInstances(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "free@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	balanced := []http.Handler{f.srv.Handler(), f.instanceTwo().Handler()}
	call := func(n int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/workflows", nil)
		r.Header.Set("Authorization", "Bearer "+tok.Token)
		w := httptest.NewRecorder()
		balanced[n%len(balanced)].ServeHTTP(w, r)
		return w
	}

	perUser := apiRateLimitDefault.user
	served := 0
	// Room to run well past the cap, so a doubled budget is measured and not just missed.
	for n := 0; n < 2*perUser+2; n++ {
		w := call(n)
		if w.Code == http.StatusTooManyRequests {
			break
		}
		if w.Code != http.StatusOK {
			t.Fatalf("call #%d, served by instance %d, = %d, want 200 or 429", n+1, n%2+1, w.Code)
		}
		served++
	}

	if served != perUser {
		t.Fatalf("two instances round-robining one caller served %d requests before the 429; "+
			"the per-user cap is %d, so the budget is being counted %.1f times over and a user "+
			"gets that multiple of the rate they pay for",
			served, perUser, float64(served)/float64(perUser))
	}
}

func TestAPIRateUsageScreenSeesTheOtherInstance(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "free@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)
	two := f.instanceTwo()

	const spent = 5
	for i := 0; i < spent; i++ {
		if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
			t.Fatalf("call #%d on instance one = %d, want 200", i+1, w.Code)
		}
	}

	r := httptest.NewRequest(http.MethodGet, "/api/tokens/usage", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	two.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/tokens/usage on instance two = %d, want 200", w.Code)
	}
	var got apiUsageView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode the usage view: %v", err)
	}

	perUser := apiRateLimitDefault.user
	if want := perUser - spent; got.User.Remaining != want {
		t.Fatalf("instance two says %d of the %d-request budget is left after instance one spent %d, want %d; "+
			"the screen is reading its own process and telling the user they have room somebody already used",
			got.User.Remaining, perUser, spent, want)
	}
}
