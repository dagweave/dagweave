// Both audit reads take their owner from s.ownerID(r) and hand it to the store; neither calls
// authorize. A leak here shows up as a longer list, not a status, and a fixture that arranges
// nothing passes with the owner clause deleted, since an empty trail answers every question
// with the empty list. Bob holds a twin of every row a filter below reaches, and box holds two
// of its own, which is what an owner dropped to "" reads back.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

var auditScopeBase = time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)

func auditScopeAt(m int) time.Time { return auditScopeBase.Add(time.Duration(m) * time.Minute) }

// Bob acts the same actions by the same people at the same minutes as alice, so
// every filter below has a row of his that matches it and must not come back.
func auditScopeFixture() []store.AuditEvent {
	return []store.AuditEvent{
		{ID: "al-1", OwnerID: "alice", OccurredAt: auditScopeAt(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "203.0.113.7", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
		{ID: "al-2", OwnerID: "alice", OccurredAt: auditScopeAt(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "203.0.113.7", Action: "workflow.publish", Outcome: store.AuditOutcomeSuccess},
		{ID: "al-3", OwnerID: "alice", OccurredAt: auditScopeAt(2), ActorUserID: "u-raj", ActorEmail: "raj@x.io", ActorIP: "203.0.113.9", Action: "auth.login", Outcome: store.AuditOutcomeDenied},
		{ID: "al-4", OwnerID: "alice", OccurredAt: auditScopeAt(3), ActorUserID: "u-raj", ActorEmail: "raj@x.io", ActorIP: "203.0.113.9", Action: "workflow.run", Outcome: store.AuditOutcomeFailure},
		{ID: "al-5", OwnerID: "alice", OccurredAt: auditScopeAt(4), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "203.0.113.7", Action: "team.member.add", Outcome: store.AuditOutcomeSuccess},

		{ID: "bo-1", OwnerID: "bob", OccurredAt: auditScopeAt(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "198.51.100.4", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
		{ID: "bo-2", OwnerID: "bob", OccurredAt: auditScopeAt(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "198.51.100.4", Action: "workflow.publish", Outcome: store.AuditOutcomeSuccess},
		{ID: "bo-3", OwnerID: "bob", OccurredAt: auditScopeAt(2), ActorUserID: "u-raj", ActorEmail: "raj@x.io", ActorIP: "198.51.100.4", Action: "auth.login", Outcome: store.AuditOutcomeDenied},
		{ID: "bo-4", OwnerID: "bob", OccurredAt: auditScopeAt(3), ActorUserID: "u-raj", ActorEmail: "raj@x.io", ActorIP: "198.51.100.4", Action: "workflow.run", Outcome: store.AuditOutcomeFailure},
		{ID: "bo-5", OwnerID: "bob", OccurredAt: auditScopeAt(4), ActorUserID: "u-raj", ActorEmail: "raj@x.io", ActorIP: "198.51.100.4", Action: "connector.enroll", Outcome: store.AuditOutcomeSuccess},

		{ID: "gl-1", OwnerID: store.GlobalOwner, OccurredAt: auditScopeAt(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "192.0.2.5", Action: "auth.login", Outcome: store.AuditOutcomeDenied},
		{ID: "gl-2", OwnerID: store.GlobalOwner, OccurredAt: auditScopeAt(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "192.0.2.5", Action: "cluster.connect", Outcome: store.AuditOutcomeSuccess},
	}
}

func auditViewIDs(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s, want 200", w.Code, w.Body.String())
	}
	var views []auditEventView
	if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out := make([]string, len(views))
	for i, v := range views {
		out[i] = v.ID
	}
	return out
}

func auditTrailOf(t *testing.T, s *Server, query string, u auth.User) []string {
	t.Helper()
	w := httptest.NewRecorder()
	s.listAudit(w, auditGet("/api/audit"+query, u))
	return auditViewIDs(t, w)
}

func TestAuditReadsAreOwnerScoped(t *testing.T) {
	ws := store.NewMemory()
	s := &Server{Audit: ws}
	seedAudit(t, ws, auditScopeFixture()...)
	alice := auth.User{ID: "alice", Email: "ann@x.io"}

	// Fatal and ahead of the subtests: a premise written as a case leaves the rest green in the run where it goes red.
	aliceTrail := []string{"al-5", "al-4", "al-3", "al-2", "al-1"}
	if got := auditTrailOf(t, s, "", alice); !slices.Equal(got, aliceTrail) {
		t.Fatalf("alice's own trail through the handler reads back as %v, want %v; nothing below proves anything until it does", got, aliceTrail)
	}
	bobTrail := []string{"bo-5", "bo-4", "bo-3", "bo-2", "bo-1"}
	if got := auditTrailOf(t, s, "", auth.User{ID: "bob"}); !slices.Equal(got, bobTrail) {
		t.Fatalf("bob's trail reads back as %v, want %v; without rows of his to leak, every case below passes on a trail he never reached", got, bobTrail)
	}
	// requireAuth means this request never reaches the handler in production; it is how the fixture proves the box's own rows exist to be handed to alice.
	w := httptest.NewRecorder()
	s.listAudit(w, httptest.NewRequest(http.MethodGet, "/api/audit", nil))
	if got, want := auditViewIDs(t, w), []string{"gl-2", "gl-1"}; !slices.Equal(got, want) {
		t.Fatalf("the owner-less trail reads back as %v, want %v; these are the rows an owner that stops being asked for falls back to", got, want)
	}

	t.Run("GET /api/audit", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			query string
			want  []string
			why   string
		}{
			{"a tenant reads its whole trail and nobody else's", "",
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"bob's five are the same actions by the same actors at the same minutes, and the box has two of its own"},
			{"the action filter stays inside the tenant", "?action=auth.login",
				[]string{"al-3", "al-1"},
				"bob signed in twice here and the box logged a refused sign-in, so a widened owner shows one tenant who has been logging in to another"},
			{"the actor filter stays inside the tenant", "?actor=ann@x.io",
				[]string{"al-5", "al-2", "al-1"},
				"the same human acts for both teams in this fixture, which is the case an actor search that forgets the owner gets worst"},
			{"the outcome filter stays inside the tenant", "?outcome=denied",
				[]string{"al-3"},
				"refusals are the page a reviewer opens first, and bob was refused at the same minute"},
			{"the window stays inside the tenant", "?from=" + auditScopeAt(1).Format(time.RFC3339) + "&to=" + auditScopeAt(3).Format(time.RFC3339),
				[]string{"al-3", "al-2"},
				"bob has a row on each minute of this window, so a widened owner doubles the page rather than emptying it"},
			{"the cursor stays inside the tenant", "?before=" + auditScopeAt(2).Format(time.RFC3339),
				[]string{"al-2", "al-1"},
				"paging back through a widened trail walks the other tenant's history a page at a time"},
			{"a bounded page is the tenant's own newest", "?limit=2",
				[]string{"al-5", "al-4"},
				"a leak on a bounded page pushes the caller's own newest rows off it, so the trail looks short rather than wrong"},
			{"the owner is not a query parameter", "?owner=bob",
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"the owner is the one field of the filter the caller does not get to set, and this route already reads six that it does"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := auditTrailOf(t, s, tc.query, alice); !slices.Equal(got, tc.want) {
					t.Fatalf("GET /api/audit%s = %v, want %v; %s", tc.query, got, tc.want, tc.why)
				}
			})
		}
	})

	// The export is the copy that leaves the building and renders whatever the same call returned,
	// so the assertion is on its rows, not the query.
	t.Run("GET /api/audit?format=csv", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.listAudit(w, auditGet("/api/audit?format=csv", alice))
		body := w.Body.String()
		if lines := strings.Split(strings.TrimSpace(body), "\n"); len(lines) != 6 {
			t.Fatalf("the export is %d lines, want 6 (a header and alice's five):\n%s", len(lines), body)
		}
		for who, ip := range map[string]string{"bob": "198.51.100.4", "the box": "192.0.2.5"} {
			if strings.Contains(body, ip) {
				t.Fatalf("alice downloaded %s's audit trail: %s appears in the export\n%s", who, ip, body)
			}
		}
	})

	t.Run("GET /api/audit/actions", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.listAuditActions(w, auditGet("/api/audit/actions", alice))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d %s, want 200", w.Code, w.Body.String())
		}
		var got []string
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		// The export subtest above wrote alice an audit.export row.
		want := []string{"audit.export", "auth.login", "team.member.add", "workflow.publish", "workflow.run"}
		if !slices.Equal(got, want) {
			t.Fatalf("GET /api/audit/actions = %v, want %v; connector.enroll is bob's alone and cluster.connect is the box's, so either one in this dropdown is a filter offering to search another tenant", got, want)
		}
	})
}
