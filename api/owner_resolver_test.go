package api

import (
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// TestOwnerIDResolver locks the resolver contract that every store query depends
// on: auth-off is the global sentinel; auth-on defaults to user.ID; teams-on
// prefers a pinned active team but still returns user.ID for a solo user.
func TestOwnerIDResolver(t *testing.T) {
	u := auth.User{ID: "user-abc"}

	// Auth off: no user in context -> global sentinel "", unchanged.
	{
		s := &Server{}
		r := httptest.NewRequest("GET", "/", nil)
		if got := s.ownerID(r); got != "" {
			t.Fatalf("auth off: ownerID=%q, want \"\"", got)
		}
	}

	// Teams OFF (default), authed: returns user.ID exactly as before teams.
	{
		s := &Server{}
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(contextWithUser(r.Context(), u))
		if got := s.ownerID(r); got != u.ID {
			t.Fatalf("teams off, authed: ownerID=%q, want %q", got, u.ID)
		}
	}

	// Teams ON, authed, no active team pinned: solo user still resolves to
	// user.ID (== personal team id by aliasing), so store rows are identical.
	{
		s := &Server{TeamsEnabled: true}
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(contextWithUser(r.Context(), u))
		if got := s.ownerID(r); got != u.ID {
			t.Fatalf("teams on, solo: ownerID=%q, want %q", got, u.ID)
		}
	}

	// Teams ON, authed, active team pinned: resolves to the active team id.
	{
		s := &Server{TeamsEnabled: true}
		r := httptest.NewRequest("GET", "/", nil)
		ctx := contextWithActiveTeam(contextWithUser(r.Context(), u), "team-xyz")
		r = r.WithContext(ctx)
		if got := s.ownerID(r); got != "team-xyz" {
			t.Fatalf("teams on, active team: ownerID=%q, want team-xyz", got)
		}
	}

	// // Teams OFF is a hard no-op: even with an active team in context, the flag
	// // being off keeps ownerID at user.ID.
	{
		s := &Server{} // TeamsEnabled zero value == false
		r := httptest.NewRequest("GET", "/", nil)
		ctx := contextWithActiveTeam(contextWithUser(r.Context(), u), "team-xyz")
		r = r.WithContext(ctx)
		if got := s.ownerID(r); got != u.ID {
			t.Fatalf("teams off no-op: ownerID=%q, want %q (flag must gate active team)", got, u.ID)
		}
	}
}
