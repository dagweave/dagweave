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

// A personal team's id is its account's user id, so the account's sign-ins and the team's work share one owner in the trail. Adding people to a personal team is how it gets shared, so they keep the team's work and lose the sign-ins.
var personalTeamAuditFixture = []store.AuditEvent{
	{ID: "al-signup", OccurredAt: auditScopeAt(0), OwnerID: "u-alice", ActorUserID: "u-alice", ActorEmail: "alice@x.io", Action: "auth.signup", Outcome: store.AuditOutcomeSuccess},
	{ID: "al-login", OccurredAt: auditScopeAt(1), OwnerID: "u-alice", ActorUserID: "u-alice", ActorEmail: "alice@x.io", Action: "auth.login", Outcome: store.AuditOutcomeFailure},
	{ID: "al-publish", OccurredAt: auditScopeAt(2), OwnerID: "u-alice", ActorUserID: "u-alice", ActorEmail: "alice@x.io", Action: "workflow.publish", Outcome: store.AuditOutcomeSuccess},
	{ID: "bo-update", OccurredAt: auditScopeAt(3), OwnerID: "u-alice", ActorUserID: "u-bob", ActorEmail: "bob@x.io", Action: "workflow.update", Outcome: store.AuditOutcomeSuccess},
	{ID: "bo-login", OccurredAt: auditScopeAt(4), OwnerID: "u-bob", ActorUserID: "u-bob", ActorEmail: "bob@x.io", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
}

func readPersonalTeamTrail(t *testing.T, userID, activeTeam string, route func(*Server) http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	m := store.NewMemory()
	seedAudit(t, m, personalTeamAuditFixture...)
	s := &Server{Store: m, Audit: m, TeamsEnabled: true}
	r := httptest.NewRequest(http.MethodGet, "/api/audit", nil)
	ctx := contextWithUser(r.Context(), auth.User{ID: userID})
	if activeTeam != "" {
		ctx = contextWithActiveTeam(ctx, activeTeam)
	}
	w := httptest.NewRecorder()
	route(s)(w, r.WithContext(ctx))
	return w
}

func TestPersonalTeamMembersDoNotReadTheAccountsSignIns(t *testing.T) {
	for _, tc := range []struct {
		name, user, team string
		want             []string
		why              string
	}{
		{"a member pinned to somebody's personal team", "u-bob", "u-alice",
			[]string{"bo-login", "bo-update", "al-publish"},
			"al-signup carries alice's address and al-login her failed password, and bob was added to share her plan"},
		{"the account holder on her own team", "u-alice", "",
			[]string{"bo-update", "al-publish", "al-login", "al-signup"},
			"the rows are hidden from other readers, and alice losing her own sign-ins would be a bug of its own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := readPersonalTeamTrail(t, tc.user, tc.team, func(s *Server) http.HandlerFunc { return s.listAudit })
			if got := auditViewIDs(t, w); !slices.Equal(got, tc.want) {
				t.Fatalf("GET /api/audit = %v, want %v; %s", got, tc.want, tc.why)
			}
		})
	}

	w := readPersonalTeamTrail(t, "u-bob", "u-alice", func(s *Server) http.HandlerFunc { return s.listAuditActions })
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/audit/actions status %d: %s", w.Code, w.Body)
	}
	var actions []string
	if err := json.Unmarshal(w.Body.Bytes(), &actions); err != nil {
		t.Fatalf("decode actions: %v", err)
	}
	if want := []string{"auth.login", "workflow.publish", "workflow.update"}; !slices.Equal(actions, want) {
		t.Errorf("the action filter offers bob %v, want %v; auth.signup there says alice's signup is in the trail", actions, want)
	}
}
