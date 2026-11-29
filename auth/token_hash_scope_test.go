// One table for the three lookups keyed by a token hash, driven over both
// implementations. None of them takes an owner: the hash is the authority, and
// the row it finds says who the caller is. The cases assert which row comes back
// as well as whether one does, because a lookup that returns another account's
// token is a failure a refusal case cannot see. Memory walks its maps and
// Postgres spells the same rules in SQL, once inside the UPDATE that spends the
// token.
package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// tokenHashStore is the three lookups plus what has to exist before a row can be
// written: both token tables reference users(id), which only Postgres enforces.
type tokenHashStore interface {
	CreateUser(ctx context.Context, u User) error
	CreateAPIToken(ctx context.Context, t APIToken) (string, error)
	APITokenByHash(ctx context.Context, hash string) (APIToken, error)
	RevokeAPIToken(ctx context.Context, id, userID string, at time.Time) error
	CreateToken(ctx context.Context, t UserToken) error
	TokenByHash(ctx context.Context, hash string) (UserToken, error)
	ConsumeToken(ctx context.Context, hash, kind string) (UserToken, error)
}

func runTokenHashScope(t *testing.T, s tokenHashStore) {
	t.Helper()
	ctx := context.Background()
	for _, u := range []User{
		{ID: "u-ann", Email: "ann@x.io", CreatedAt: inviteBase},
		{ID: "u-raj", Email: "raj@x.io", CreatedAt: inviteBase},
	} {
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.ID, err)
		}
	}

	t.Run("APITokenByHash", func(t *testing.T) {
		// Whole seconds, because Postgres keeps TIMESTAMPTZ only to the microsecond.
		gone := time.Now().Add(-time.Hour).Truncate(time.Second)
		future := time.Now().Add(24 * time.Hour).Truncate(time.Second)
		for _, tok := range []APIToken{
			{ID: "at-live", UserID: "u-ann", TeamID: "acme", Name: "ci", TokenHash: "h-at-live",
				Scopes: []string{"runs:read", "runs:write"}, CreatedAt: inviteAt(1), ExpiresAt: &future},
			// The token most installs actually hold: no expiry at all, which the NULL branch is for.
			{ID: "at-forever", UserID: "u-ann", TeamID: "acme", Name: "laptop", TokenHash: "h-at-forever",
				Scopes: []string{"runs:read"}, CreatedAt: inviteAt(2)},
			{ID: "at-expired", UserID: "u-ann", TeamID: "acme", Name: "old", TokenHash: "h-at-expired",
				Scopes: []string{"runs:read"}, CreatedAt: inviteAt(0), ExpiresAt: &gone},
			// Another account's live token, so a lookup that widened has a wrong row to find.
			{ID: "at-other", UserID: "u-raj", TeamID: "globex", Name: "ci", TokenHash: "h-at-other",
				Scopes: []string{"runs:write"}, CreatedAt: inviteAt(1), ExpiresAt: &future},
			{ID: "at-revoked", UserID: "u-raj", TeamID: "globex", Name: "leaked", TokenHash: "h-at-revoked",
				Scopes: []string{"runs:write"}, CreatedAt: inviteAt(1)},
		} {
			if _, err := s.CreateAPIToken(ctx, tok); err != nil {
				t.Fatalf("CreateAPIToken(%s): %v", tok.ID, err)
			}
		}
		if err := s.RevokeAPIToken(ctx, "at-revoked", "u-raj", time.Now()); err != nil {
			t.Fatalf("RevokeAPIToken: %v", err)
		}

		// Fatal, and first: every refusal below is a liveness clause only if a live token resolves.
		live, err := s.APITokenByHash(ctx, "h-at-live")
		if err != nil {
			t.Fatalf("a live token does not resolve, so every API request fails closed and nothing below proves anything: %v", err)
		}
		if live.ID != "at-live" || live.UserID != "u-ann" || live.TeamID != "acme" ||
			!slices.Equal(live.Scopes, []string{"runs:read", "runs:write"}) {
			t.Fatalf("the live token came back as %+v; the row is what says who the request runs as and what it may do, so a wrong one here is a request acting as somebody else", live)
		}

		for _, tc := range []struct {
			name string
			hash string
			want string
			why  string
		}{
			{"a token with no expiry resolves", "h-at-forever", "at-forever",
				"a NULL expires_at means live until revoked, so an expiry test that forgets the NULL branch logs every non-expiring token out at once"},
			{"another tenant's token resolves to that tenant", "h-at-other", "at-other",
				"the hash is the authority and no owner is passed in, so what this guarantees is that the row found is the row the hash belongs to and never the one beside it"},
			{"a revoked token does not resolve", "h-at-revoked", "",
				"revocation bites because every request re-reads the row, so a missing revoked_at clause leaves a leaked token working until it expires"},
			{"an expired token does not resolve", "h-at-expired", "",
				"an expiry nobody reads is a token that outlives the reason it was scoped"},
			{"an unknown hash does not resolve", "h-nothing", "",
				"a miss that differs from the refusals above tells a guesser which hashes exist"},
			{"the empty hash does not resolve", "", "",
				"a request with no credential hashes to nothing, and nothing must not match the row that stored an empty string"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.APITokenByHash(ctx, tc.hash)
				if tc.want == "" {
					if !errors.Is(err, ErrAPITokenNotFound) {
						t.Fatalf("APITokenByHash(%q) = %+v, %v, want ErrAPITokenNotFound; %s", tc.hash, got, err, tc.why)
					}
					return
				}
				if err != nil {
					t.Fatalf("APITokenByHash(%q): %v; %s", tc.hash, err, tc.why)
				}
				if got.ID != tc.want {
					t.Fatalf("APITokenByHash(%q) resolved to %s, want %s; %s", tc.hash, got.ID, tc.want, tc.why)
				}
			})
		}

		// The one owner clause in this file, and what stops one account retiring another's credential by id.
		t.Run("revoking is the caller's own token only", func(t *testing.T) {
			if err := s.RevokeAPIToken(ctx, "at-other", "u-ann", time.Now()); !errors.Is(err, ErrAPITokenNotFound) {
				t.Fatalf("RevokeAPIToken across users = %v, want ErrAPITokenNotFound; a held token id is the only thing between one account and another's credentials", err)
			}
			if got, err := s.APITokenByHash(ctx, "h-at-other"); err != nil || got.ID != "at-other" {
				t.Fatalf("the other user's token reads back as %+v, %v after a refused revoke; a refusal that revokes anyway is invisible to the returned error alone", got, err)
			}
		})
	})

	t.Run("TokenByHash", func(t *testing.T) {
		used := inviteAt(1)
		for _, tok := range []UserToken{
			{TokenHash: "h-ut-live", UserID: "u-ann", Kind: TokenKindVerify,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(time.Hour)},
			{TokenHash: "h-ut-used", UserID: "u-ann", Kind: TokenKindVerify,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(time.Hour), UsedAt: &used},
			{TokenHash: "h-ut-expired", UserID: "u-ann", Kind: TokenKindVerify,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(-time.Hour)},
			{TokenHash: "h-ut-other", UserID: "u-raj", Kind: TokenKindReset,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(time.Hour)},
		} {
			if err := s.CreateToken(ctx, tok); err != nil {
				t.Fatalf("CreateToken(%s): %v", tok.TokenHash, err)
			}
		}

		// Fatal, and first: the three refusals below are liveness only if a live link resolves.
		got, err := s.TokenByHash(ctx, "h-ut-live")
		if err != nil {
			t.Fatalf("a live link does not resolve, so no address can be confirmed and nothing below proves anything: %v", err)
		}
		if got.UserID != "u-ann" || got.Kind != TokenKindVerify {
			t.Fatalf("the live link came back as %+v; the row names the account the link acts on, so a wrong one confirms or resets somebody else", got)
		}

		for _, tc := range []struct {
			name string
			hash string
			want error
			who  string
			why  string
		}{
			{"another account's link resolves to that account", "h-ut-other", nil, "u-raj",
				"no user is passed in, so what this guarantees is that a hash finds its own row: a lookup that returned the neighbouring one would reset the wrong password"},
			{"a spent link is refused as spent", "h-ut-used", ErrTokenUsed, "",
				"used and expired are separate answers because the caller words them differently, and a spent link folded into not-found reads as a link that never existed"},
			{"an expired link is refused as expired", "h-ut-expired", ErrTokenExpired, "",
				"expiry is the whole reason a reset link is safe to put in an email"},
			{"an unknown hash is a miss", "h-nothing", ErrTokenNotFound, "",
				"a hash nobody wrote must answer the same way whoever asks"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.TokenByHash(ctx, tc.hash)
				if tc.want == nil {
					if err != nil {
						t.Fatalf("TokenByHash(%q) = %v, want it to resolve; %s", tc.hash, err, tc.why)
					}
					if got.UserID != tc.who {
						t.Fatalf("TokenByHash(%q) resolved to %s, want %s; %s", tc.hash, got.UserID, tc.who, tc.why)
					}
					return
				}
				if !errors.Is(err, tc.want) {
					t.Fatalf("TokenByHash(%q) = %+v, %v, want %v; %s", tc.hash, got, err, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("ConsumeToken", func(t *testing.T) {
		for _, tok := range []UserToken{
			{TokenHash: "h-ct-reset", UserID: "u-ann", Kind: TokenKindReset,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(time.Hour)},
			{TokenHash: "h-ct-verify", UserID: "u-raj", Kind: TokenKindVerify,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(time.Hour)},
			{TokenHash: "h-ct-expired", UserID: "u-ann", Kind: TokenKindReset,
				CreatedAt: inviteAt(0), ExpiresAt: time.Now().Add(-time.Hour)},
		} {
			if err := s.CreateToken(ctx, tok); err != nil {
				t.Fatalf("CreateToken(%s): %v", tok.TokenHash, err)
			}
		}

		// Kind is the scope this lookup has instead of an owner, and a refusal must not spend the row.
		if _, err := s.ConsumeToken(ctx, "h-ct-reset", TokenKindVerify); !errors.Is(err, ErrTokenNotFound) {
			t.Fatalf("spending a reset link as a verification one = %v, want ErrTokenNotFound; the kind is what stops a password-reset link confirming an address, and the two are issued down different paths", err)
		}
		if _, err := s.ConsumeToken(ctx, "h-ct-expired", TokenKindReset); !errors.Is(err, ErrTokenNotFound) {
			t.Fatalf("spending an expired link = %v, want ErrTokenNotFound", err)
		}
		if _, err := s.ConsumeToken(ctx, "h-nothing", TokenKindReset); !errors.Is(err, ErrTokenNotFound) {
			t.Fatalf("spending an unknown hash = %v, want ErrTokenNotFound", err)
		}

		spent, err := s.ConsumeToken(ctx, "h-ct-reset", TokenKindReset)
		if err != nil {
			t.Fatalf("the reset link cannot be spent as its own kind (%v), so either it never worked or one of the refusals above burned it", err)
		}
		if spent.UserID != "u-ann" || spent.Kind != TokenKindReset {
			t.Fatalf("the spend returned %+v; the row is what names the account whose password is about to change", spent)
		}
		if _, err := s.ConsumeToken(ctx, "h-ct-reset", TokenKindReset); !errors.Is(err, ErrTokenNotFound) {
			t.Fatalf("spending the same link twice = %v, want ErrTokenNotFound; the check and the spend are one statement so two requests racing a link cannot both come away with a session", err)
		}
		if got, err := s.ConsumeToken(ctx, "h-ct-verify", TokenKindVerify); err != nil || got.UserID != "u-raj" {
			t.Fatalf("the other account's link came back as %+v, %v; a spend that matched on kind alone would retire every pending link of that kind on the box", got, err)
		}
	})
}

// The memory half of the table, in `go test ./auth/...` with no tag.
func TestMemoryTokenHashScope(t *testing.T) {
	runTokenHashScope(t, NewMemoryStore())
}
