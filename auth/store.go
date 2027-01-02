package auth

import (
	"context"
	"strings"
	"sync"
	"time"
)

// NormalizeEmail canonicalises an email for storage and lookup: trimmed and
// lowercased. Every boundary where an email enters (password signup/login and
// GitHub OAuth) normalises through this so the case-sensitive store keys and the
// OAuth account-linking-by-email path all agree on one identity per address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// Store persists users and sessions. It is a small seam with an in-memory
// implementation for tests and a Postgres implementation for production.
type Store interface {
	CreateUser(ctx context.Context, u User) error
	UserByEmail(ctx context.Context, email string) (User, error)
	UserByID(ctx context.Context, id string) (User, error)
	// UserByIdentity returns the account a provider identity signs into, or ErrUserNotFound.
	UserByIdentity(ctx context.Context, provider, providerUserID string) (User, error)
	// LinkIdentity adds an identity to an account holding none for that provider, and leaves an existing link alone.
	LinkIdentity(ctx context.Context, userID, provider, providerUserID string) error

	CreateSession(ctx context.Context, s Session) error
	SessionByTokenHash(ctx context.Context, tokenHash string) (Session, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	// TouchSession updates a session's last_seen_at (the idle-timeout clock). It
	// is a no-op for an unknown token hash.
	TouchSession(ctx context.Context, tokenHash string, lastSeen time.Time) error
}

// MemoryStore is a concurrency-safe in-memory Store for tests and local runs.
type MemoryStore struct {
	ended   map[string]endedSession
	mu      sync.RWMutex
	users   map[string]User   // id -> user
	byEmail map[string]string // email -> id
	// provider\x00providerUserID -> user id, and user id\x00provider -> providerUserID
	identities   map[string]string
	userProvider map[string]string
	sessions     map[string]Session       // tokenHash -> session
	teams        map[string]Team          // team id -> team
	members      map[string]TeamMember    // memberKey(team,user) -> membership
	notices      map[string]RemovalNotice // removalNoticeID(team,user) -> notice not dismissed yet
	tuples       map[tupleKey]bool        // relation_tuples rows (authz.TupleStore)
	// Groups (GroupStore): a named set of users usable as a tuple subject.
	groups       map[string]Group         // group id -> group
	groupMembers map[string]GroupMember   // groupMemberKey(group,user) -> membership
	tokens       map[string]UserToken     // tokenHash -> verify/reset token
	invites      map[string]TeamInvite    // invite id -> team invite
	inviteGroups map[string]time.Time     // inviteGroupKey(invite,group) -> when it was put there
	ssoConns     map[string]SSOConnection // team id -> its Google connection
	orgSSO       map[string]SSOConnection // organisation id -> its connection
	instanceOIDC *InstanceOIDC            // the in-app OIDC client, nil until saved
	// MFA: the TOTP factor and step-up state (MFAStore).
	totp        map[string]*mfaTOTP          // userID -> confirmed/pending secret
	recovery    map[string]*mfaRecovery      // codeHash -> single-use recovery code
	mfaTokens   map[string]MFAToken          // tokenHash -> pending step-up token
	stepUpFails map[string]mfaStepUpFailures // userID -> rolling failed step-ups, across tokens
	// Passkeys / WebAuthn: registered credentials and the
	// short-lived in-flight ceremony challenges.
	webauthnCreds    map[string]WebAuthnCredential // credentialID -> credential
	webauthnSessions map[string]webauthnSession    // session key -> pending challenge
	apiTokens        map[string]APIToken           // token id -> scoped API token
	apiUsage         map[APIUsageKey]int64         // per-token request counters
	apiRates         map[string]APIRateCount       // shared /api/v1 fixed-window budget
	githubTrust      map[string]GitHubTrustRule    // rule id -> OIDC trust rule
	orgs             map[string]Organisation       // organisation id -> organisation
	orgAdmins        map[string]bool               // orgMemberKey(org,user) -> admin
	orgInvites       map[string]bool               // orgMemberKey(org,team) -> invited
	now              func() time.Time              // injectable for tests; nil means time.Now
}

// clock is the store now, injectable so a test can age a step-up window.
func (m *MemoryStore) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// webauthnSession is one in-flight ceremony's stored challenge in the memory
// store, with its expiry.
type webauthnSession struct {
	data      []byte
	expiresAt time.Time
}

// NewMemoryStore returns an empty in-memory Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users:        map[string]User{},
		byEmail:      map[string]string{},
		identities:   map[string]string{},
		userProvider: map[string]string{},
		sessions:     map[string]Session{},
		teams:        map[string]Team{},
		members:      map[string]TeamMember{},
		notices:      map[string]RemovalNotice{},
		tuples:       map[tupleKey]bool{},
		tokens:       map[string]UserToken{},
		invites:      map[string]TeamInvite{},
		inviteGroups: map[string]time.Time{},
		ssoConns:     map[string]SSOConnection{},
		orgSSO:       map[string]SSOConnection{},
		totp:         map[string]*mfaTOTP{},
		recovery:     map[string]*mfaRecovery{},
		mfaTokens:    map[string]MFAToken{},
		stepUpFails:  map[string]mfaStepUpFailures{},

		webauthnCreds:    map[string]WebAuthnCredential{},
		webauthnSessions: map[string]webauthnSession{},
		apiTokens:        map[string]APIToken{},
		apiUsage:         map[APIUsageKey]int64{},
		githubTrust:      map[string]GitHubTrustRule{},
		orgs:             map[string]Organisation{},
		orgAdmins:        map[string]bool{},
		orgInvites:       map[string]bool{},
		groups:           map[string]Group{},
		groupMembers:     map[string]GroupMember{},
	}
}

func (m *MemoryStore) CreateUser(_ context.Context, u User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byEmail[u.Email]; ok {
		return ErrEmailTaken
	}
	u.CreatedAt = stampCreated(u.CreatedAt)
	m.users[u.ID] = u
	m.byEmail[u.Email] = u.ID
	return nil
}

// identityKey joins two fields that never contain a NUL byte.
func identityKey(a, b string) string { return a + "\x00" + b }

func (m *MemoryStore) UserByIdentity(_ context.Context, provider, providerUserID string) (User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.identities[identityKey(provider, providerUserID)]
	if !ok {
		return User{}, ErrUserNotFound
	}
	// An index that outlived its row would otherwise sign somebody in as the zero User.
	u, ok := m.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

func (m *MemoryStore) LinkIdentity(_ context.Context, userID, provider, providerUserID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[userID]; !ok {
		return ErrUserNotFound
	}
	if _, ok := m.userProvider[identityKey(userID, provider)]; ok {
		return nil
	}
	if _, ok := m.identities[identityKey(provider, providerUserID)]; ok {
		return nil
	}
	m.identities[identityKey(provider, providerUserID)] = userID
	m.userProvider[identityKey(userID, provider)] = providerUserID
	return nil
}

func (m *MemoryStore) UserByEmail(_ context.Context, email string) (User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.byEmail[email]
	if !ok {
		return User{}, ErrUserNotFound
	}
	u, ok := m.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

func (m *MemoryStore) UserByID(_ context.Context, id string) (User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

func (m *MemoryStore) CreateSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.TokenHash] = s
	return nil
}

func (m *MemoryStore) SessionByTokenHash(_ context.Context, tokenHash string) (Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[tokenHash]
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	return s, nil
}

func (m *MemoryStore) DeleteSession(_ context.Context, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, tokenHash)
	return nil
}

// TouchSessionGroups records when this session last had its membership reconciled.
func (m *MemoryStore) TouchSessionGroups(_ context.Context, tokenHash string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[tokenHash]; ok {
		s.GroupsCheckedAt = &at
		m.sessions[tokenHash] = s
	}
	return nil
}

// SetSessionRefreshToken keeps the refresh token an OpenID Connect sign-in or refresh handed back.
func (m *MemoryStore) SetSessionRefreshToken(_ context.Context, tokenHash, refreshToken string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[tokenHash]; ok {
		s.OIDCRefreshToken = refreshToken
		m.sessions[tokenHash] = s
	}
	return nil
}

func (m *MemoryStore) TouchSession(_ context.Context, tokenHash string, lastSeen time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[tokenHash]; ok {
		s.LastSeenAt = lastSeen
		m.sessions[tokenHash] = s
	}
	return nil
}

// --- VerificationStore ---------------------------------------------------

func (m *MemoryStore) CreateToken(_ context.Context, t UserToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[t.TokenHash] = t
	return nil
}

func (m *MemoryStore) TokenByHash(_ context.Context, hash string) (UserToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tokens[hash]
	if !ok {
		return UserToken{}, ErrTokenNotFound
	}
	if t.UsedAt != nil {
		return UserToken{}, ErrTokenUsed
	}
	if !time.Now().Before(t.ExpiresAt) {
		return UserToken{}, ErrTokenExpired
	}
	return t, nil
}

func (m *MemoryStore) UseToken(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[hash]
	if !ok {
		return nil
	}
	now := time.Now()
	t.UsedAt = &now
	m.tokens[hash] = t
	return nil
}

func (m *MemoryStore) ConsumeToken(_ context.Context, hash, kind string) (UserToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[hash]
	if !ok || t.Kind != kind || t.UsedAt != nil || !time.Now().Before(t.ExpiresAt) {
		return UserToken{}, ErrTokenNotFound
	}
	now := time.Now()
	t.UsedAt = &now
	m.tokens[hash] = t
	return t, nil
}

func (m *MemoryStore) InvalidateUserTokens(_ context.Context, userID, kind string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for h, t := range m.tokens {
		if t.UserID == userID && t.Kind == kind && t.UsedAt == nil {
			t.UsedAt = &now
			m.tokens[h] = t
		}
	}
	return nil
}

func (m *MemoryStore) SetEmailVerified(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return ErrUserNotFound
	}
	u.EmailVerified = true
	m.users[userID] = u
	return nil
}

func (m *MemoryStore) UpdatePassword(_ context.Context, userID, passwordHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return ErrUserNotFound
	}
	u.PasswordHash = passwordHash
	m.users[userID] = u
	return nil
}

func (m *MemoryStore) DeleteUserSessions(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, s := range m.sessions {
		if s.UserID == userID {
			delete(m.sessions, h)
		}
	}
	return nil
}

// stampCreated fills in a user's creation time when the caller left it zero.
// The Postgres insert names created_at explicitly, so a zero time would
// overwrite the column's DEFAULT now(). Doing it in the stores covers every way
// of making a user.
func stampCreated(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t
}
