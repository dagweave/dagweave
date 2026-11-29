package auth

import (
	"context"
	"testing"
	"time"
)

func mintInto(t *testing.T, m *MemoryStore, tok APIToken) (string, string) {
	t.Helper()
	plaintext, hash, err := NewAPIToken()
	if err != nil {
		t.Fatalf("NewAPIToken: %v", err)
	}
	tok.TokenHash = hash
	id, err := m.CreateAPIToken(context.Background(), tok)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	return id, plaintext
}

func TestAPITokenHashIsTheOnlySecretStored(t *testing.T) {
	m := NewMemoryStore()
	id, plaintext := mintInto(t, m, APIToken{UserID: "u1", Scopes: []string{"runs:read"}})

	list, err := m.ListAPITokens(context.Background(), "u1")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListAPITokens = %v, %v", list, err)
	}
	if list[0].ID != id {
		t.Fatalf("id = %q, want %q", list[0].ID, id)
	}
	if list[0].TokenHash != HashToken(plaintext) {
		t.Error("stored hash is not the sha256 of the plaintext")
	}
	if list[0].TokenHash == plaintext {
		t.Fatal("the plaintext itself was persisted")
	}
	if got, err := m.APITokenByHash(context.Background(), HashToken(plaintext)); err != nil || got.ID != id {
		t.Fatalf("APITokenByHash = %+v, %v; want the minted token", got, err)
	}
}

func TestAPITokenRevocationAndExpiryAreRefused(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()

	id, live := mintInto(t, m, APIToken{UserID: "u1"})
	if err := m.RevokeAPIToken(ctx, id, "u1", time.Now()); err != nil {
		t.Fatalf("RevokeAPIToken: %v", err)
	}
	if _, err := m.APITokenByHash(ctx, HashToken(live)); err != ErrAPITokenNotFound {
		t.Errorf("revoked lookup err = %v, want ErrAPITokenNotFound", err)
	}
	if err := m.RevokeAPIToken(ctx, id, "u1", time.Now()); err != ErrAPITokenNotFound {
		t.Errorf("double revoke err = %v, want ErrAPITokenNotFound", err)
	}

	past := time.Now().Add(-time.Minute)
	_, stale := mintInto(t, m, APIToken{UserID: "u1", ExpiresAt: &past})
	if _, err := m.APITokenByHash(ctx, HashToken(stale)); err != ErrAPITokenNotFound {
		t.Errorf("expired lookup err = %v, want ErrAPITokenNotFound", err)
	}
}

func TestAPITokenRevokeIsOwnerScoped(t *testing.T) {
	m := NewMemoryStore()
	id, plaintext := mintInto(t, m, APIToken{UserID: "u1"})
	if err := m.RevokeAPIToken(context.Background(), id, "u2", time.Now()); err != ErrAPITokenNotFound {
		t.Fatalf("stranger revoke err = %v, want ErrAPITokenNotFound", err)
	}
	if _, err := m.APITokenByHash(context.Background(), HashToken(plaintext)); err != nil {
		t.Fatalf("the token was killed by a stranger: %v", err)
	}
}

func TestAPITokenTouchRecordsUseAndThrottles(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	_, plaintext := mintInto(t, m, APIToken{UserID: "u1"})

	tok, _ := m.APITokenByHash(ctx, HashToken(plaintext))
	if !APITokenNeedsTouch(tok, time.Now()) {
		t.Fatal("a never-used token should want its first touch")
	}
	now := time.Now()
	if err := m.TouchAPIToken(ctx, tok.TokenHash, now); err != nil {
		t.Fatalf("TouchAPIToken: %v", err)
	}
	tok, _ = m.APITokenByHash(ctx, HashToken(plaintext))
	if tok.LastUsedAt == nil || !tok.LastUsedAt.Equal(now) {
		t.Fatalf("LastUsedAt = %v, want %v", tok.LastUsedAt, now)
	}
	if APITokenNeedsTouch(tok, now.Add(time.Minute)) {
		t.Error("a just-touched token should not be rewritten a minute later")
	}
	if !APITokenNeedsTouch(tok, now.Add(2*time.Hour)) {
		t.Error("a token unused for two hours should be touched again")
	}
}

func TestAPITokenScopesAreExact(t *testing.T) {
	tok := APIToken{Scopes: []string{"runs:read"}}
	if !tok.HasScope("runs:read") {
		t.Error("an exact scope was not matched")
	}
	for _, s := range []string{"", "*", "runs", "runs:write", "audit:read"} {
		if tok.HasScope(s) {
			t.Errorf("scope %q was wrongly matched", s)
		}
	}
}
