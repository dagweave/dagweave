//go:build pg_integration

// Team tokens and trust rules against a real Postgres, where the check constraint
// and the NULL user_id are what the memory store cannot show.
package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPostgresTeamTokensIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	seedUser(t, p, "u-maker", "maker@example.test")
	personal := seedToken(t, p, "u-maker")

	_, hash, _ := NewAPIToken()
	team, err := p.CreateAPIToken(ctx, APIToken{Kind: APITokenKindTeam, CreatedBy: "u-maker", TeamID: "t1", Name: "ci", TokenHash: hash, Scopes: []string{"runs:read"}})
	if err != nil {
		t.Fatalf("create team token: %v", err)
	}

	got, err := p.APITokenByHash(ctx, hash)
	if err != nil || got.ID != team || got.UserID != "" || got.Kind != APITokenKindTeam || got.CreatedBy != "u-maker" {
		t.Fatalf("APITokenByHash = %+v %v, want the team token with no user", got, err)
	}

	// The account that made it going away takes nothing with it.
	if _, err := p.pool.Exec(ctx, `DELETE FROM users WHERE id = 'u-maker'`); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, err := p.APITokenByID(ctx, team); err != nil {
		t.Fatalf("team token after its maker's account was deleted: %v", err)
	}
	if _, err := p.APITokenByID(ctx, personal); !errors.Is(err, ErrAPITokenNotFound) {
		t.Fatalf("personal token after its account was deleted: %v, want gone", err)
	}

	list, err := p.ListTeamTokens(ctx, "t1")
	if err != nil || len(list) != 1 || list[0].ID != team {
		t.Fatalf("ListTeamTokens = %+v %v", list, err)
	}
	if err := p.RevokeTeamToken(ctx, team, "t2", time.Now()); !errors.Is(err, ErrAPITokenNotFound) {
		t.Fatalf("revoke from another team = %v, want not found", err)
	}
	if err := p.RevokeTeamToken(ctx, team, "t1", time.Now()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if all, err := p.ListOwnerAPITokens(ctx, "t1"); err != nil || len(all) != 1 || all[0].ID != team || all[0].RevokedAt == nil {
		t.Fatalf("ListOwnerAPITokens = %+v %v, want the revoked token", all, err)
	}
	if all, err := p.ListOwnerAPITokens(ctx, "t2"); err != nil || len(all) != 0 {
		t.Fatalf("ListOwnerAPITokens of another team = %+v %v", all, err)
	}
	if _, err := p.APITokenByHash(ctx, hash); !errors.Is(err, ErrAPITokenNotFound) {
		t.Fatalf("revoked team token still authenticates: %v", err)
	}

	// The constraint refuses a team token pinned to no team, and a personal one with no person.
	if _, err := p.CreateAPIToken(ctx, APIToken{Kind: APITokenKindTeam, TokenHash: "h-noteam"}); err == nil {
		t.Error("a team token with no team was stored")
	}
	if _, err := p.CreateAPIToken(ctx, APIToken{Kind: APITokenKindPersonal, TeamID: "t1", TokenHash: "h-noone"}); err == nil {
		t.Error("a personal token with no user was stored")
	}
}

func TestPostgresGitHubTrustRulesIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	id, err := p.CreateGitHubTrustRule(ctx, GitHubTrustRule{TeamID: "t1", Repository: "acme/infra", Ref: "refs/heads/main", Scopes: []string{"runs:write"}, CreatedBy: "u1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := p.CreateGitHubTrustRule(ctx, GitHubTrustRule{TeamID: "t2", Repository: "acme/infra"}); err != nil {
		t.Fatalf("create other team: %v", err)
	}
	rules, err := p.ListGitHubTrustRules(ctx, "t1")
	if err != nil || len(rules) != 1 || rules[0].ID != id || rules[0].Ref != "refs/heads/main" || len(rules[0].Scopes) != 1 {
		t.Fatalf("list = %+v %v", rules, err)
	}
	if err := p.DeleteGitHubTrustRule(ctx, id, "t2"); !errors.Is(err, ErrGitHubTrustRuleNotFound) {
		t.Fatalf("delete from another team = %v, want not found", err)
	}
	if err := p.DeleteGitHubTrustRule(ctx, id, "t1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
}
