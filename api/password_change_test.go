package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// pwAudit is the password-change rows the trail holds for owner.
func pwAudit(t *testing.T, aud store.AuditStore, owner, outcome string) int {
	t.Helper()
	ev, err := aud.ListAudit(store.AuditFilter{OwnerID: owner, Action: auditActionPasswordChange, Outcome: outcome})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	return len(ev)
}

// A signed-in person can change their password, and only by proving the old one.
// Every other session goes, the way a reset drops them, and this browser is
// signed back in on a new one.
func TestChangePasswordNeedsTheCurrentOneAndEndsOtherSessions(t *testing.T) {
	s, as, aud, _ := impServer(t)
	target, _ := as.UserByEmail(context.Background(), "target@test")
	here := issueCookie(t, s, as, "target@test")
	elsewhere := issueCookie(t, s, as, "target@test")

	w := do(t, s, http.MethodPost, "/api/auth/password", `{"currentPassword":"wrong-horse","newPassword":"battery-staple"}`, here)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "current password") {
		t.Fatalf("wrong current password: %d %s", w.Code, w.Body)
	}
	if n := pwAudit(t, aud, target.ID, store.AuditOutcomeFailure); n != 1 {
		t.Fatalf("failed change audited %d times, want 1", n)
	}

	w = do(t, s, http.MethodPost, "/api/auth/password", `{"currentPassword":"correct-horse","newPassword":"short"}`, here)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("too short: %d %s", w.Code, w.Body)
	}

	w = do(t, s, http.MethodPost, "/api/auth/password", `{"currentPassword":"correct-horse","newPassword":"battery-staple"}`, here)
	if w.Code != http.StatusOK {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	fresh := sessionCookieFrom(w)
	if fresh == nil {
		t.Fatal("the browser that changed it was left signed out")
	}
	if n := pwAudit(t, aud, target.ID, store.AuditOutcomeSuccess); n != 1 {
		t.Fatalf("change audited %d times, want 1", n)
	}

	for name, c := range map[string]*http.Cookie{"the other session": elsewhere, "the old session here": here} {
		if w := do(t, s, http.MethodGet, "/api/auth/me", "", c); w.Code != http.StatusUnauthorized {
			t.Errorf("%s still works after the change: %d", name, w.Code)
		}
	}
	if w := do(t, s, http.MethodGet, "/api/auth/me", "", fresh); w.Code != http.StatusOK {
		t.Fatalf("the new session does not work: %d", w.Code)
	}

	u, _ := as.UserByEmail(context.Background(), "target@test")
	if ok, _ := auth.Verify(u.PasswordHash, "battery-staple"); !ok {
		t.Fatal("the new password was not stored")
	}
}

// The route is a mutation behind a cookie, so the CSRF guard covers it, and a
// support session may not change the password of the account it is looking at.
func TestChangePasswordRefusals(t *testing.T) {
	s, as, _, secret := impServer(t)
	body := `{"currentPassword":"correct-horse","newPassword":"battery-staple"}`

	r := jsonReq("/api/auth/password", body)
	r.AddCookie(issueCookie(t, s, as, "target@test"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("no CSRF header: %d, want 403", w.Code)
	}

	if w := do(t, s, http.MethodPost, "/api/auth/password", body, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d, want 401", w.Code)
	}

	imp := startImp(t, s, as, secret)
	if w := do(t, s, http.MethodPost, "/api/auth/password", body, imp); w.Code != http.StatusForbidden {
		t.Fatalf("impersonating: %d, want 403 (%s)", w.Code, w.Body)
	}
	u, _ := as.UserByEmail(context.Background(), "target@test")
	if ok, _ := auth.Verify(u.PasswordHash, "correct-horse"); !ok {
		t.Fatal("a refused change still changed the password")
	}
}
