//go:build pg_integration

// The installation-to-team binding, against the SQL that actually runs it. The api
// suite exercises this store through Memory only, so the three predicates that keep
// one team's GitHub reach out of another's (the owner filter, the installation-id
// lookup and the conflict guard on the claim) pass `make check` whatever they say.
package store

import (
	"errors"
	"slices"
	"sort"
	"testing"
)

// TestPostgresInstallationsAreOwnerScoped is the second-installation case in SQL.
// Alice holds two installations on two GitHub accounts, bob holds one of his own,
// and one is claimed by nobody. Listing alice's must return both of hers and
// neither of the others: a team resolves to a set, and widening one team's set
// must not widen anybody else's.
func TestPostgresInstallationsAreOwnerScoped(t *testing.T) {
	p := startPostgres(t)

	for _, inst := range []GitHubInstallation{
		{ID: 100, OwnerID: "alice", AccountLogin: "alice", ClaimedBy: "alice"},
		{ID: 101, OwnerID: "alice", AccountLogin: "alice-org", ClaimedBy: "alice"},
		{ID: 200, OwnerID: "bob", AccountLogin: "bob", ClaimedBy: "bob"},
	} {
		if err := p.ClaimGitHubInstallation(inst); err != nil {
			t.Fatalf("ClaimGitHubInstallation(%d): %v", inst.ID, err)
		}
	}

	if got := accountsOf(t, p, "alice"); !slices.Equal(got, []string{"alice", "alice-org"}) {
		t.Fatalf("alice's accounts = %v, want [alice alice-org]: both of hers and only hers", got)
	}
	if got := accountsOf(t, p, "bob"); !slices.Equal(got, []string{"bob"}) {
		t.Fatalf("bob's accounts = %v, want [bob]: alice's second installation is alice's", got)
	}
	if got := accountsOf(t, p, "carol"); len(got) != 0 {
		t.Fatalf("a team that has claimed nothing lists %v, want none", got)
	}

	// A delivery names its installation, and each one resolves to its own team.
	for id, want := range map[int64]string{100: "alice", 101: "alice", 200: "bob"} {
		owner, err := p.GitHubInstallationOwner(id)
		if err != nil || owner != want {
			t.Fatalf("GitHubInstallationOwner(%d) = %q (%v), want %q", id, owner, err, want)
		}
	}
	if _, err := p.GitHubInstallationOwner(999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an installation nobody claimed resolved to a team: %v, want ErrNotFound", err)
	}

	// A repo resolves through its owner segment, which GitHub matches case-blind.
	for account, want := range map[string]string{"alice": "alice", "ALICE-ORG": "alice", "bob": "bob"} {
		owner, err := p.GitHubAccountOwner(account)
		if err != nil || owner != want {
			t.Fatalf("GitHubAccountOwner(%q) = %q (%v), want %q", account, owner, err, want)
		}
	}
	if _, err := p.GitHubAccountOwner("nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unclaimed account resolved to a team: %v, want ErrNotFound", err)
	}
}

// TestPostgresClaimIsFirstClaimWins pins the conflict guard, which is the only
// thing stopping a second team taking an installation the first team is already
// publishing through. Bob holds a code GitHub honours for the wrong installation;
// the DO UPDATE's WHERE is what turns that into a refusal rather than a takeover.
func TestPostgresClaimIsFirstClaimWins(t *testing.T) {
	p := startPostgres(t)

	if err := p.ClaimGitHubInstallation(GitHubInstallation{
		ID: 100, OwnerID: "alice", AccountLogin: "alice", ClaimedBy: "alice"}); err != nil {
		t.Fatalf("alice's claim: %v", err)
	}

	err := p.ClaimGitHubInstallation(GitHubInstallation{
		ID: 100, OwnerID: "bob", AccountLogin: "bob-renamed", ClaimedBy: "bob"})
	if !errors.Is(err, ErrAlreadyClaimed) {
		t.Fatalf("bob claiming alice's installation = %v, want ErrAlreadyClaimed", err)
	}
	if owner, _ := p.GitHubInstallationOwner(100); owner != "alice" {
		t.Fatalf("installation 100 now belongs to %q, want alice: a refused claim must not rewrite the row", owner)
	}
	if owner, _ := p.GitHubAccountOwner("alice"); owner != "alice" {
		t.Fatalf("account alice resolves to %q, want alice: the refused claim moved the account login too", owner)
	}

	// The same team re-claiming refreshes, so a reinstall needs no unclaim step.
	if err := p.ClaimGitHubInstallation(GitHubInstallation{
		ID: 100, OwnerID: "alice", AccountLogin: "alice-renamed", ClaimedBy: "alice2"}); err != nil {
		t.Fatalf("alice re-claiming her own installation: %v", err)
	}
	if got := accountsOf(t, p, "alice"); !slices.Equal(got, []string{"alice-renamed"}) {
		t.Fatalf("alice's accounts after the refresh = %v, want [alice-renamed]", got)
	}
}

// accountsOf lists the account logins one team has claimed, sorted.
func accountsOf(t *testing.T, p *Postgres, owner string) []string {
	t.Helper()
	insts, err := p.GitHubInstallationsForOwner(owner)
	if err != nil {
		t.Fatalf("GitHubInstallationsForOwner(%s): %v", owner, err)
	}
	out := []string{}
	for _, inst := range insts {
		out = append(out, inst.AccountLogin)
	}
	sort.Strings(out)
	return out
}
