package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// auditAuthServer builds an auth-on Server whose workflow store also backs the
// audit trail (both are the same *store.Memory).
func auditAuthServer() (*Server, *auth.MemoryStore, store.AuditStore) {
	as := auth.NewMemoryStore()
	ws := store.NewMemory()
	s := &Server{
		Store: ws,
		Audit: ws,
		Auth:  &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
	}
	return s, as, ws
}

func onlyEvent(t *testing.T, aud store.AuditStore, owner string) store.AuditEvent {
	t.Helper()
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: owner})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(ev) != 1 {
		t.Fatalf("events for owner %q = %d, want 1", owner, len(ev))
	}
	return ev[0]
}

func TestAuditLoginSuccess(t *testing.T) {
	s, as, aud := auditAuthServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "user@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d, want 200", w.Code)
	}

	e := onlyEvent(t, aud, u.ID)
	if e.Action != auditActionLogin || e.Outcome != store.AuditOutcomeSuccess {
		t.Errorf("event = %s/%s, want auth.login/success", e.Action, e.Outcome)
	}
	if e.ActorUserID != u.ID || e.ActorEmail != "user@test" || e.ActorIP == "" {
		t.Errorf("actor not captured: %+v", e)
	}
}

func TestAuditLoginUnknownEmailScopedToGlobal(t *testing.T) {
	s, _, aud := auditAuthServer()
	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "nobody@test", "whatever"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("login status %d, want 401", w.Code)
	}

	// No account -> scoped to the global sentinel, not a team.
	e := onlyEvent(t, aud, store.GlobalOwner)
	if e.Action != auditActionLogin || e.Outcome != store.AuditOutcomeFailure {
		t.Errorf("event = %s/%s, want auth.login/failure", e.Action, e.Outcome)
	}
	if e.ActorEmail != "nobody@test" || e.ActorUserID != "" {
		t.Errorf("expected empty actor id + attempted email, got %+v", e)
	}
}

func TestAuditLoginBadPasswordScopedToAccount(t *testing.T) {
	s, as, aud := auditAuthServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "user@test", "wrong-password"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("login status %d, want 401", w.Code)
	}

	e := onlyEvent(t, aud, u.ID)
	if e.Action != auditActionLogin || e.Outcome != store.AuditOutcomeFailure {
		t.Errorf("event = %s/%s, want auth.login/failure", e.Action, e.Outcome)
	}
}

func TestAuditSignupSuccess(t *testing.T) {
	s, as, aud := auditAuthServer()
	w := httptest.NewRecorder()
	s.signup(w, credsReq("/api/auth/signup", "new@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("signup status %d, want 200", w.Code)
	}
	u, _ := as.UserByEmail(context.Background(), "new@test")

	e := onlyEvent(t, aud, u.ID)
	if e.Action != auditActionSignup || e.Outcome != store.AuditOutcomeSuccess {
		t.Errorf("event = %s/%s, want auth.signup/success", e.Action, e.Outcome)
	}
}

func TestAuditLogout(t *testing.T) {
	s, as, aud := auditAuthServer()
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")
	token, _ := s.Auth.Sessions.Issue(context.Background(), u.ID)

	r := credsReq("/api/auth/logout", "", "")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	s.logout(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("logout status %d, want 200", w.Code)
	}

	e := onlyEvent(t, aud, u.ID)
	if e.Action != auditActionLogout {
		t.Errorf("event action = %s, want auth.logout", e.Action)
	}
}
