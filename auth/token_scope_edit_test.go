// Editing a token's scopes, run against both stores. The owner check is what stops
// one account widening another's token by id, and the liveness check keeps an edit
// off a revoked or expired token. postgres_test.go runs the same table on Postgres.
package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type tokenScopeEditStore interface {
	APITokenStore
	CreateUser(ctx context.Context, u User) error
}

func runTokenScopeEdit(t *testing.T, s tokenScopeEditStore) {
	t.Helper()
	ctx := context.Background()
	for _, u := range []User{
		{ID: "u-ann", Email: "ann@x.io", CreatedAt: time.Now()},
		{ID: "u-raj", Email: "raj@x.io", CreatedAt: time.Now()},
	} {
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.ID, err)
		}
	}
	gone := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, tok := range []APIToken{
		{ID: "se-mine", UserID: "u-ann", TeamID: "acme", TokenHash: "h-se-mine", Scopes: []string{"runs:read"}},
		{ID: "se-other", UserID: "u-raj", TeamID: "globex", TokenHash: "h-se-other", Scopes: []string{"runs:read"}},
		{ID: "se-revoked", UserID: "u-ann", TeamID: "acme", TokenHash: "h-se-revoked", Scopes: []string{"runs:read"}},
		{ID: "se-expired", UserID: "u-ann", TeamID: "acme", TokenHash: "h-se-expired", Scopes: []string{"runs:read"}, ExpiresAt: &gone},
		{ID: "se-team", Kind: APITokenKindTeam, CreatedBy: "u-ann", TeamID: "acme", Name: "ci", TokenHash: "h-se-team", Scopes: []string{"runs:read"}},
		{ID: "se-team-revoked", Kind: APITokenKindTeam, CreatedBy: "u-ann", TeamID: "acme", Name: "old", TokenHash: "h-se-team-revoked", Scopes: []string{"runs:read"}},
		{ID: "se-team-expired", Kind: APITokenKindTeam, CreatedBy: "u-ann", TeamID: "acme", Name: "stale", TokenHash: "h-se-team-expired", Scopes: []string{"runs:read"}, ExpiresAt: &gone},
	} {
		if _, err := s.CreateAPIToken(ctx, tok); err != nil {
			t.Fatalf("CreateAPIToken(%s): %v", tok.ID, err)
		}
	}
	if err := s.RevokeAPIToken(ctx, "se-revoked", "u-ann", time.Now()); err != nil {
		t.Fatalf("RevokeAPIToken: %v", err)
	}
	if err := s.RevokeTeamToken(ctx, "se-team-revoked", "acme", time.Now()); err != nil {
		t.Fatalf("RevokeTeamToken: %v", err)
	}

	scopesOf := func(t *testing.T, id string) []string {
		t.Helper()
		got, err := s.APITokenByID(ctx, id)
		if err != nil {
			t.Fatalf("APITokenByID(%s): %v", id, err)
		}
		return got.Scopes
	}
	untouched := func(t *testing.T, id string) {
		t.Helper()
		if got := scopesOf(t, id); !slices.Equal(got, []string{"runs:read"}) {
			t.Fatalf("%s now carries %v after a refused edit; a refusal that writes anyway is invisible to the returned error", id, got)
		}
	}

	t.Run("the owner widens and narrows their own token", func(t *testing.T) {
		wide := []string{"runs:read", "git:read", "git:write"}
		if err := s.UpdateAPITokenScopes(ctx, "se-mine", "u-ann", wide); err != nil {
			t.Fatalf("widen: %v", err)
		}
		// Read back by hash, as every request does, so the next call sees the change.
		got, err := s.APITokenByHash(ctx, "h-se-mine")
		if err != nil || !slices.Equal(got.Scopes, wide) {
			t.Fatalf("after widening the token authenticates as %v, %v; want %v", got.Scopes, err, wide)
		}
		if err := s.UpdateAPITokenScopes(ctx, "se-mine", "u-ann", []string{"git:read"}); err != nil {
			t.Fatalf("narrow: %v", err)
		}
		if got := scopesOf(t, "se-mine"); !slices.Equal(got, []string{"git:read"}) {
			t.Fatalf("after narrowing = %v, want [git:read]", got)
		}
	})

	for _, tc := range []struct {
		name, id, user, why string
	}{
		{"another user's token is not found", "se-other", "u-ann",
			"a held token id is the only thing between one account and widening another's credential"},
		{"a revoked token is not found", "se-revoked", "u-ann",
			"a revoked token stays revoked, and an edit must not read as the way back"},
		{"an expired token is not found", "se-expired", "u-ann",
			"an expired token is as dead as a revoked one"},
		{"a team token is out of reach of the personal edit", "se-team", "",
			"a team token has no user, and an empty caller must not match that empty column"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.UpdateAPITokenScopes(ctx, tc.id, tc.user, []string{"team:write"}); !errors.Is(err, ErrAPITokenNotFound) {
				t.Fatalf("UpdateAPITokenScopes(%s, %s) = %v, want ErrAPITokenNotFound; %s", tc.id, tc.user, err, tc.why)
			}
			untouched(t, tc.id)
		})
	}

	t.Run("a team edits its own team token", func(t *testing.T) {
		if err := s.UpdateTeamTokenScopes(ctx, "se-team", "acme", []string{"runs:read", "runs:write"}); err != nil {
			t.Fatalf("UpdateTeamTokenScopes: %v", err)
		}
		if got := scopesOf(t, "se-team"); !slices.Equal(got, []string{"runs:read", "runs:write"}) {
			t.Fatalf("team token scopes = %v, want [runs:read runs:write]", got)
		}
		if err := s.UpdateTeamTokenScopes(ctx, "se-team", "acme", []string{"runs:read"}); err != nil {
			t.Fatalf("put it back: %v", err)
		}
	})

	for _, tc := range []struct {
		name, id, team, why string
	}{
		{"another team's token is not found", "se-team", "globex",
			"the team is the owner here, so a team id is all that keeps one team out of another's credentials"},
		{"a revoked team token is not found", "se-team-revoked", "acme",
			"a revoked token stays revoked, and an edit must not read as the way back"},
		{"an expired team token is not found", "se-team-expired", "acme",
			"an expired token is as dead as a revoked one"},
		{"a personal token is out of reach of the team edit", "se-other", "globex",
			"an Admin manages the team's own tokens, not the personal tokens its members made in it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.UpdateTeamTokenScopes(ctx, tc.id, tc.team, []string{"team:write"}); !errors.Is(err, ErrAPITokenNotFound) {
				t.Fatalf("UpdateTeamTokenScopes(%s, %s) = %v, want ErrAPITokenNotFound; %s", tc.id, tc.team, err, tc.why)
			}
			untouched(t, tc.id)
		})
	}
}

func TestMemoryTokenScopeEdit(t *testing.T) {
	runTokenScopeEdit(t, NewMemoryStore())
}
