// Auth events are written against the user id, because login runs before there is a session
// and so before there is an active team, while the trail is read for whatever ownerID
// resolves. With teams on and a team pinned those are different owners, and the events that
// fall down the gap are sign-ins, which an audit trail is opened for. The read reaches the
// caller's own id as well as the resolved owner; a teammate's id is not reachable from either.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// ann is a member of team-acme; raj is the teammate whose rows must stay his.
// Rows are stamped explicitly, so the interleaving below is the one an auditor sees, whatever
// order the fixture wrote them in.
var auditSelfFixture = []store.AuditEvent{
	{ID: "tm-1", OccurredAt: auditScopeAt(4), OwnerID: "team-acme", ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "workflow.publish", Outcome: store.AuditOutcomeSuccess},
	{ID: "an-1", OccurredAt: auditScopeAt(1), OwnerID: "u-ann", ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "auth.login", Outcome: store.AuditOutcomeFailure},
	{ID: "an-2", OccurredAt: auditScopeAt(3), OwnerID: "u-ann", ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "auth.mfa.stepup", Outcome: store.AuditOutcomeSuccess},
	{ID: "ra-1", OccurredAt: auditScopeAt(2), OwnerID: "u-raj", ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "auth.login", Outcome: store.AuditOutcomeFailure},
	{ID: "gl-1", OccurredAt: auditScopeAt(0), OwnerID: store.GlobalOwner, ActorEmail: "stranger@x.io", Action: "auth.login", Outcome: store.AuditOutcomeFailure},
}

// auditSelfServer is teams-on with the fixture loaded, plus ann's request pinned to team-acme.
func auditSelfServer(t *testing.T, activeTeam string) (*Server, *http.Request) {
	t.Helper()
	m := store.NewMemory()
	seedAudit(t, m, auditSelfFixture...)
	s := &Server{Store: m, Audit: m, TeamsEnabled: true}
	r := httptest.NewRequest(http.MethodGet, "/api/audit", nil)
	ctx := contextWithUser(r.Context(), auth.User{ID: "u-ann", Email: "ann@x.io"})
	if activeTeam != "" {
		ctx = contextWithActiveTeam(ctx, activeTeam)
	}
	return s, r.WithContext(ctx)
}

func TestAuditTrailReachesTheCallersOwnAuthEvents(t *testing.T) {
	for _, tc := range []struct {
		name       string
		activeTeam string
		want       []string
		why        string
	}{
		{"a pinned team reads its own rows and the reader's", "team-acme",
			[]string{"tm-1", "an-2", "an-1"},
			"an-1 is ann's own refused sign-in, and before this it was written against u-ann and read for team-acme, so it reached nobody"},
		{"no pin is the trail it always was", "",
			[]string{"an-2", "an-1"},
			"a solo user resolves both owners to u-ann, and a widening that shows something new here has widened past the caller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, r := auditSelfServer(t, tc.activeTeam)
			w := httptest.NewRecorder()
			s.listAudit(w, r)
			if got := auditViewIDs(t, w); !slices.Equal(got, tc.want) {
				t.Fatalf("GET /api/audit = %v, want %v; %s", got, tc.want, tc.why)
			}
		})
	}
}

func TestAuditTrailStillRefusesTheOtherOwners(t *testing.T) {
	s, r := auditSelfServer(t, "team-acme")
	w := httptest.NewRecorder()
	s.listAudit(w, r)
	got := auditViewIDs(t, w)

	for _, tc := range []struct{ id, why string }{
		{"ra-1", "raj is in the same team, and his refused sign-in is still his; the second owner is the session's user id and never a teammate's"},
		{"gl-1", "a failed login against an address matching no account belongs to no tenant, and showing it to one tells that tenant which addresses strangers tried"},
	} {
		if slices.Contains(got, tc.id) {
			t.Errorf("ann read %s: %v; %s", tc.id, got, tc.why)
		}
	}
}

// The dropdown filters the list, so an action the list can return and this cannot
// offer is a row nobody can search for.
func TestAuditActionsOfferWhatTheTrailReturns(t *testing.T) {
	s, r := auditSelfServer(t, "team-acme")
	w := httptest.NewRecorder()
	s.listAuditActions(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s, want 200", w.Code, w.Body.String())
	}
	var got []string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []string{"auth.login", "auth.mfa.stepup", "workflow.publish"}
	if !slices.Equal(got, want) {
		t.Fatalf("GET /api/audit/actions = %v, want %v; auth.login is ann's own and raj's, and this list must offer it because hers comes back", got, want)
	}
}
