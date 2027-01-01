// Scoped, revocable per-user API tokens for the public API.
// The plaintext is shown once at creation; only its sha256 hash is stored, the
// same construction sessions, invites and verification links already use. A
// token pins the team it was minted for and carries scopes that can only narrow
// what its owner may already do, never widen it.

package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// Unknown, revoked and expired are one error: a dead token learns nothing more.
var ErrAPITokenNotFound = errors.New("api token not found")

// APITokenPrefix marks a dagweave key for secret scanners and support tickets.
const APITokenPrefix = "dwk_"

// apiTokenTouchInterval throttles last_used_at writes like sessionTouchInterval.
const apiTokenTouchInterval = time.Hour

// Who a token belongs to. A personal token acts as its user; the other two belong
// to the team and act as themselves, so nobody leaving takes them down.
const (
	APITokenKindPersonal = "personal"
	APITokenKindTeam     = "team"
	// Minted by a GitHub Actions OIDC exchange, never by a person.
	APITokenKindGitHub = "github"
)

// tokenPrincipalPrefix marks the stand-in user id a team-owned token acts under.
// User ids are 32 hex characters, so no account can ever carry this prefix.
const tokenPrincipalPrefix = "tok_"

// TokenPrincipal is the user id a team-owned token's requests run as.
func TokenPrincipal(tokenID string) string { return tokenPrincipalPrefix + tokenID }

// TokenIDFromPrincipal reports whether id is a token's stand-in, and which token.
func TokenIDFromPrincipal(id string) (string, bool) {
	tok, ok := strings.CutPrefix(id, tokenPrincipalPrefix)
	return tok, ok && tok != ""
}

// APIToken is one minted credential; only TokenHash is ever persisted.
type APIToken struct {
	ID string
	// UserID is empty on a team-owned token.
	UserID string
	Kind   string
	// CreatedBy is the user, or for a github token the trust rule, that made it.
	CreatedBy string
	// TeamID is the owner the request resolves to, like a session's active team.
	TeamID    string
	Name      string
	TokenHash string
	Scopes    []string
	CreatedAt time.Time
	// ExpiresAt nil means the token lives until revoked.
	ExpiresAt *time.Time
	// LastUsedAt is nil until the first authenticated call.
	LastUsedAt *time.Time
	// RevokedAt bites immediately: every request re-reads the row.
	RevokedAt *time.Time
}

// TeamOwned reports whether the token belongs to its team rather than a person.
func (t APIToken) TeamOwned() bool {
	return t.Kind == APITokenKindTeam || t.Kind == APITokenKindGitHub
}

// DisplayName is how runs and the audit log name a team-owned token.
func (t APIToken) DisplayName() string {
	if t.Kind == APITokenKindTeam {
		return t.Name + " (team token)"
	}
	return t.Name
}

// NewAPIToken returns a fresh plaintext token and the hash to persist.
func NewAPIToken() (plaintext, hash string, err error) {
	t, err := newToken()
	if err != nil {
		return "", "", err
	}
	t = APITokenPrefix + t
	return t, hashToken(t), nil
}

// APITokenStore persists API tokens, a separate seam like TeamStore.
type APITokenStore interface {
	// CreateAPIToken inserts a token, allocating a blank ID and CreatedAt.
	CreateAPIToken(ctx context.Context, t APIToken) (string, error)
	// APITokenByHash returns the LIVE token for a hash, else ErrAPITokenNotFound.
	APITokenByHash(ctx context.Context, hash string) (APIToken, error)
	// ListAPITokens returns a user's tokens newest first, revoked ones included.
	ListAPITokens(ctx context.Context, userID string) ([]APIToken, error)
	// RevokeAPIToken marks a token revoked, scoped to its owner.
	RevokeAPIToken(ctx context.Context, id, userID string, at time.Time) error
	// TouchAPIToken records a token's most recent use; unknown hash is a no-op.
	TouchAPIToken(ctx context.Context, hash string, at time.Time) error
	// APITokenByID returns a token whatever its state, else ErrAPITokenNotFound.
	APITokenByID(ctx context.Context, id string) (APIToken, error)
	// ListTeamTokens returns a team's team tokens newest first, revoked ones included.
	ListTeamTokens(ctx context.Context, teamID string) ([]APIToken, error)
	// ListOwnerAPITokens returns every token whose requests resolve to owner, personal ones and revoked ones included.
	ListOwnerAPITokens(ctx context.Context, owner string) ([]APIToken, error)
	// RevokeTeamToken marks a team token revoked, scoped to its team.
	RevokeTeamToken(ctx context.Context, id, teamID string, at time.Time) error
	// UpdateAPITokenScopes replaces a live personal token's scopes, scoped to its owner.
	UpdateAPITokenScopes(ctx context.Context, id, userID string, scopes []string) error
	// UpdateTeamTokenScopes replaces a live team token's scopes, scoped to its team.
	UpdateTeamTokenScopes(ctx context.Context, id, teamID string, scopes []string) error
}

// APITokenLive reports whether t is usable at now, so both stores agree.
func APITokenLive(t APIToken, now time.Time) bool {
	if t.RevokedAt != nil {
		return false
	}
	return t.ExpiresAt == nil || now.Before(*t.ExpiresAt)
}

// APITokenNeedsTouch reports whether last_used_at is stale enough to rewrite.
func APITokenNeedsTouch(t APIToken, now time.Time) bool {
	return t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) >= apiTokenTouchInterval
}

// There is no wildcard scope, so a scope the API never checks grants nothing.
func (t APIToken) HasScope(scope string) bool {
	for _, s := range t.Scopes {
		if strings.EqualFold(s, scope) {
			return true
		}
	}
	return false
}

// --- Memory implementation ---

func (m *MemoryStore) CreateAPIToken(_ context.Context, t APIToken) (string, error) {
	if t.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		t.ID = id
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	if t.Kind == "" {
		t.Kind = APITokenKindPersonal
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apiTokens[t.ID] = t
	return t.ID, nil
}

func (m *MemoryStore) APITokenByHash(_ context.Context, hash string) (APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now()
	for _, t := range m.apiTokens {
		if subtle.ConstantTimeCompare([]byte(t.TokenHash), []byte(hash)) == 1 && APITokenLive(t, now) {
			return t, nil
		}
	}
	return APIToken{}, ErrAPITokenNotFound
}

func (m *MemoryStore) ListAPITokens(_ context.Context, userID string) ([]APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []APIToken{}
	for _, t := range m.apiTokens {
		if t.Kind == APITokenKindPersonal && t.UserID == userID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) RevokeAPIToken(_ context.Context, id, userID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.apiTokens[id]
	if !ok || t.Kind != APITokenKindPersonal || t.UserID != userID || t.RevokedAt != nil {
		return ErrAPITokenNotFound
	}
	t.RevokedAt = &at
	m.apiTokens[id] = t
	return nil
}

func (m *MemoryStore) APITokenByID(_ context.Context, id string) (APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.apiTokens[id]
	if !ok {
		return APIToken{}, ErrAPITokenNotFound
	}
	return t, nil
}

func (m *MemoryStore) ListTeamTokens(_ context.Context, teamID string) ([]APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []APIToken{}
	for _, t := range m.apiTokens {
		if t.Kind == APITokenKindTeam && t.TeamID == teamID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) ListOwnerAPITokens(_ context.Context, owner string) ([]APIToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []APIToken{}
	for _, t := range m.apiTokens {
		if t.TeamID == owner {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *MemoryStore) RevokeTeamToken(_ context.Context, id, teamID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.apiTokens[id]
	if !ok || t.Kind != APITokenKindTeam || t.TeamID != teamID || t.RevokedAt != nil {
		return ErrAPITokenNotFound
	}
	t.RevokedAt = &at
	m.apiTokens[id] = t
	return nil
}

func (m *MemoryStore) UpdateAPITokenScopes(_ context.Context, id, userID string, scopes []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.apiTokens[id]
	if !ok || t.Kind != APITokenKindPersonal || t.UserID != userID || !APITokenLive(t, time.Now()) {
		return ErrAPITokenNotFound
	}
	t.Scopes = slices.Clone(scopes)
	m.apiTokens[id] = t
	return nil
}

func (m *MemoryStore) UpdateTeamTokenScopes(_ context.Context, id, teamID string, scopes []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.apiTokens[id]
	if !ok || t.Kind != APITokenKindTeam || t.TeamID != teamID || !APITokenLive(t, time.Now()) {
		return ErrAPITokenNotFound
	}
	t.Scopes = slices.Clone(scopes)
	m.apiTokens[id] = t
	return nil
}

func (m *MemoryStore) TouchAPIToken(_ context.Context, hash string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.apiTokens {
		if t.TokenHash == hash {
			t.LastUsedAt = &at
			m.apiTokens[id] = t
			return nil
		}
	}
	return nil
}
