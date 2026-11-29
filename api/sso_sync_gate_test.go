// The fifteen-minute gate on the request path. It bounds how long a directory
// removal takes to bite, against a thirty-day session, without asking Google on
// every request: a fresh session asks nothing and a stale one asks once.
package api

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// countingDirectory records how many times the request path reached Google.
type countingDirectory struct {
	calls  atomic.Int32
	groups []string
}

func (c *countingDirectory) GroupsFor(context.Context, string, string) ([]string, error) {
	c.calls.Add(1)
	return c.groups, nil
}

func TestGroupSyncAsksGoogleOnlyWhenTheSessionIsStale(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	s.Auth.Google = fakeOAuth{}
	dir := &countingDirectory{}
	s.Directory = dir
	ctx := context.Background()

	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatalf("look up alice: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatalf("membership: %v", err)
	}
	// A connection with a subject, proved and enforced, which is the state the sync runs in.
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk", AdminSubject: "admin@acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	// One mapped group too, since a team with nothing mapped returns before Google is asked.
	if err := as.CreateGroup(ctx, auth.Group{
		ID: "g-platform", TeamID: "alice@test", Name: "Platform",
		Source: auth.GroupSourceIDP, IDPGroupID: "platform@acme.co.uk", SSORole: auth.RoleEditor,
	}); err != nil {
		t.Fatalf("mapped group: %v", err)
	}

	cookie := issueCookie(t, s, as, "alice@test")
	// The team has to be the pinned one, since the sync hangs off active-team resolution.
	if w := do(t, s, http.MethodPost, "/api/teams/switch", `{"teamId":"alice@test"}`, cookie); w.Code != http.StatusOK {
		t.Fatalf("switch team: status %d, body %s", w.Code, w.Body)
	}

	if w := do(t, s, http.MethodGet, "/api/workflows", "", cookie); w.Code != http.StatusOK {
		t.Fatalf("first request: status %d, body %s", w.Code, w.Body)
	}
	first := dir.calls.Load()
	if first == 0 {
		t.Fatal("a session that had never been checked asked Google nothing, so a removal would never bite")
	}

	// A second request inside the window must not ask again.
	if w := do(t, s, http.MethodGet, "/api/workflows", "", cookie); w.Code != http.StatusOK {
		t.Fatalf("second request: status %d, body %s", w.Code, w.Body)
	}
	if got := dir.calls.Load(); got != first {
		t.Fatalf("a fresh session asked Google again: %d calls, want %d; that is one Admin SDK round trip per request", got, first)
	}

	// Age the stamp past the window and it asks once more.
	sess, err := as.SessionByTokenHash(ctx, auth.HashToken(cookie.Value))
	if err != nil {
		t.Fatalf("read the session: %v", err)
	}
	if sess.GroupsCheckedAt == nil {
		t.Fatal("the sync left no stamp, so every request would ask Google")
	}
	if err := as.TouchSessionGroups(ctx, sess.TokenHash, time.Now().Add(-2*ssoGroupRecheck)); err != nil {
		t.Fatalf("age the stamp: %v", err)
	}
	if w := do(t, s, http.MethodGet, "/api/workflows", "", cookie); w.Code != http.StatusOK {
		t.Fatalf("third request: status %d, body %s", w.Code, w.Body)
	}
	if got := dir.calls.Load(); got <= first {
		t.Fatalf("a stale session did not recheck: %d calls, still %d", got, first)
	}
}
