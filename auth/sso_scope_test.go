// One table for the SSO connection store, driven over both implementations. The
// four rules here are each enforced twice and in different languages: memory
// loops its map and branches in Go, Postgres spells the same things as a unique
// index, a CASE in an upsert and a CHECK. That is where a pair like this drifts,
// and a drift in any of them is either a company locked out of its own account
// or two teams claiming one domain.
package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// ssoScopeStore is SSOStore plus the teams the fixture needs, since sso_connections.team_id references teams(id).
type ssoScopeStore interface {
	SSOStore
	CreateTeam(ctx context.Context, t Team) error
}

var ssoVerifiedAt = time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)

func runSSOScope(t *testing.T, st ssoScopeStore) {
	t.Helper()
	ctx := context.Background()
	acme, globex := "acme-"+mustID(t), "globex-"+mustID(t)
	for _, id := range []string{acme, globex} {
		if err := st.CreateTeam(ctx, Team{ID: id, Name: id}); err != nil {
			t.Fatalf("seed team %s: %v", id, err)
		}
	}
	domain := mustID(t) + ".example"

	t.Run("a domain belongs to one team", func(t *testing.T) {
		if err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: acme, HDDomain: domain}); err != nil {
			t.Fatalf("save the first connection: %v", err)
		}
		err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: globex, HDDomain: domain})
		if !errors.Is(err, ErrSSODomainTaken) {
			t.Fatalf("globex claimed a domain acme already owns, so an address at it has two answers: %v", err)
		}
	})

	t.Run("the lookup ignores case", func(t *testing.T) {
		got, err := st.SSOConnectionsInForceByDomain(ctx, "  "+upper(domain)+" ")
		if err != nil || len(got) != 1 || got[0].TeamID != acme {
			t.Fatalf("a domain typed in another case found %+v, %v; the login screen would send them nowhere", got, err)
		}
	})

	t.Run("enforcement waits for the proof", func(t *testing.T) {
		err := st.SetSSOEnforced(ctx, acme, true)
		if !errors.Is(err, ErrSSONotVerified) {
			t.Fatalf("enforcement went on before any round trip proved the domain: %v", err)
		}
		if err := st.VerifySSOConnection(ctx, acme, ssoVerifiedAt); err != nil {
			t.Fatalf("verify: %v", err)
		}
		if err := st.SetSSOEnforced(ctx, acme, true); err != nil {
			t.Fatalf("enforcement is refused even after the proof, so it can never be turned on: %v", err)
		}
	})

	t.Run("a changed domain drops the proof and the enforcement resting on it", func(t *testing.T) {
		if err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: acme, HDDomain: "moved-" + domain}); err != nil {
			t.Fatalf("move the domain: %v", err)
		}
		got, err := st.SSOConnectionByTeam(ctx, acme)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if got.VerifiedAt != nil {
			t.Fatal("the new domain inherited the old one's proof, so an unverified domain counts as verified")
		}
		if got.Enforced {
			t.Fatal("enforcement survived the domain it was granted for, which is the lockout this all exists to stop")
		}
	})

	t.Run("the same domain keeps its proof", func(t *testing.T) {
		if err := st.VerifySSOConnection(ctx, acme, ssoVerifiedAt); err != nil {
			t.Fatalf("verify: %v", err)
		}
		if err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: acme, HDDomain: "moved-" + domain}); err != nil {
			t.Fatalf("re-save the same domain: %v", err)
		}
		got, err := st.SSOConnectionByTeam(ctx, acme)
		if err != nil || got.VerifiedAt == nil {
			t.Fatalf("saving the same domain threw the proof away, so an admin re-saving the form is asked to verify again: %+v, %v", got, err)
		}
	})

	t.Run("a blank admin subject leaves the stored one alone", func(t *testing.T) {
		if err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: acme, HDDomain: "moved-" + domain, AdminSubject: "admin@acme.co.uk"}); err != nil {
			t.Fatalf("set the subject: %v", err)
		}
		// The domain form saves without it, and losing it would silently stop the group sync.
		if err := st.SaveSSOConnection(ctx, SSOConnection{TeamID: acme, HDDomain: "moved-" + domain}); err != nil {
			t.Fatalf("re-save without a subject: %v", err)
		}
		got, err := st.SSOConnectionByTeam(ctx, acme)
		if err != nil || got.AdminSubject != "admin@acme.co.uk" {
			t.Fatalf("saving the domain alone cleared the admin subject: %+v, %v", got, err)
		}
	})

	t.Run("delete is the way back in", func(t *testing.T) {
		if err := st.DeleteSSOConnection(ctx, acme); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, err := st.SSOConnectionByTeam(ctx, acme); !errors.Is(err, ErrSSONotConfigured) {
			t.Fatalf("the connection outlived its delete, so the superadmin override does not restore password login: %v", err)
		}
	})
}

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

func mustID(t *testing.T) string {
	t.Helper()
	id, err := NewUserID()
	if err != nil {
		t.Fatalf("new id: %v", err)
	}
	return id
}

func TestMemorySSOScope(t *testing.T) { runSSOScope(t, NewMemoryStore()) }
