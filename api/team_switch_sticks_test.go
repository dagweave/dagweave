package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// A team switch persists across sessions: a fresh sign-in lands on the last
// team the user switched to, so a script that signs in fresh need not switch
// again on every run.
func TestSwitchedTeamSurvivesTheNextSignIn(t *testing.T) {
	s, as := teamServer()
	s.TeamsEnabled = true
	ctx := context.Background()
	owner := mkTeamUser(t, as, "owner@test")
	member := mkTeamUser(t, as, "member@test")
	tid := createTeamAs(t, s, owner, "Acme")
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: tid, UserID: member.ID, Role: auth.RoleEditor, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	signIn := func() *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		s.login(w, credsReq("/api/auth/login", "member@test", "correct-horse"))
		c := sessionCookieFrom(w)
		if w.Code != http.StatusOK || c == nil {
			t.Fatalf("login: status %d, cookie %v, body %s", w.Code, c, w.Body)
		}
		return c
	}
	activeTeam := func(c *http.Cookie) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/teams", nil)
		r.AddCookie(c)
		s.requireAuth(s.listTeams)(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/teams: status %d, body %s", w.Code, w.Body)
		}
		var out struct {
			ActiveTeamID string `json:"activeTeamId"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode teams: %v", err)
		}
		return out.ActiveTeamID
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/teams/switch", strings.NewReader(`{"teamId":"`+tid+`"}`))
	r.AddCookie(signIn())
	s.requireAuth(s.switchTeam)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("switch: status %d, body %s", w.Code, w.Body)
	}

	if got := activeTeam(signIn()); got != tid {
		t.Fatalf("the sign-in after switching to %s landed on %q", tid, got)
	}

	// The remembered team is a claim about membership, so it goes when the membership does.
	if err := as.RemoveMember(ctx, tid, member.ID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if got := activeTeam(signIn()); got == tid {
		t.Fatalf("a sign-in after removal from %s still landed on it", tid)
	}
}
