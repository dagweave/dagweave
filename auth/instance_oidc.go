// The OpenID Connect client an instance admin sets up in the app, and the seam over it.
// One per deployment. The OIDC_* variables still configure the same thing and win when set.
package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// ErrInstanceOIDCNotConfigured is returned when nobody has saved a client yet.
var ErrInstanceOIDCNotConfigured = errors.New("No sign-in provider is saved yet.")

// ErrInstanceOIDCNotTested refuses enforcement until a test sign-in has come back for the saved fields.
var ErrInstanceOIDCNotTested = errors.New("Run the test sign-in before you turn this on.")

// InstanceOIDC is the saved client plus what the last test sign-in showed.
type InstanceOIDC struct {
	Issuer, ClientID, ClientSecret, Name, Scopes, GroupsClaim string
	TestedAt                                                  *time.Time
	TestedFingerprint                                         string
	TestedEmail                                               string
	TestGroups                                                []string
	Enforced                                                  bool
	UpdatedAt                                                 time.Time
}

// Fingerprint names what a test sign-in proves: change any of these and the proof is about something else.
func (c InstanceOIDC) Fingerprint() string {
	h := sha256.Sum256([]byte(strings.Join([]string{c.Issuer, c.ClientID, c.ClientSecret, c.Scopes, c.GroupsClaim}, "\x00")))
	return hex.EncodeToString(h[:])
}

// Tested reports whether the last test sign-in was against the fields as they are now.
func (c InstanceOIDC) Tested() bool {
	return c.TestedAt != nil && c.TestedFingerprint == c.Fingerprint()
}

// IDPGroupMapping is one team group that mirrors a provider group, with the role it gives.
type IDPGroupMapping struct {
	TeamID, TeamName, GroupName, IDPGroupID string
	Role                                    authz.Role
}

// InstanceOIDCStore persists the client.
type InstanceOIDCStore interface {
	// InstanceOIDC returns the saved client, or ErrInstanceOIDCNotConfigured.
	InstanceOIDC(ctx context.Context) (InstanceOIDC, error)
	// SaveInstanceOIDC replaces the client. Changed fields drop the test and the enforcement that rested on it.
	SaveInstanceOIDC(ctx context.Context, c InstanceOIDC) error
	// RecordInstanceOIDCTest stamps a successful test sign-in against the saved fields.
	RecordInstanceOIDCTest(ctx context.Context, fingerprint, email string, groups []string, at time.Time) error
	// SetInstanceOIDCEnforced turns the client on or off, refusing ErrInstanceOIDCNotTested until a test matches the saved fields.
	SetInstanceOIDCEnforced(ctx context.Context, on bool) error
	// IDPGroupMappings lists every team group that mirrors a provider group, across teams.
	IDPGroupMappings(ctx context.Context) ([]IDPGroupMapping, error)
}

func (m *MemoryStore) InstanceOIDC(_ context.Context) (InstanceOIDC, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.instanceOIDC == nil {
		return InstanceOIDC{}, ErrInstanceOIDCNotConfigured
	}
	return *m.instanceOIDC, nil
}

func (m *MemoryStore) SaveInstanceOIDC(_ context.Context, c InstanceOIDC) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.instanceOIDC; old != nil && old.Fingerprint() == c.Fingerprint() {
		c.TestedAt, c.TestedFingerprint, c.TestedEmail, c.TestGroups, c.Enforced = old.TestedAt, old.TestedFingerprint, old.TestedEmail, old.TestGroups, old.Enforced
	} else {
		c.TestedAt, c.TestedFingerprint, c.TestedEmail, c.TestGroups, c.Enforced = nil, "", "", nil, false
	}
	c.UpdatedAt = time.Now()
	m.instanceOIDC = &c
	return nil
}

func (m *MemoryStore) RecordInstanceOIDCTest(_ context.Context, fingerprint, email string, groups []string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.instanceOIDC == nil {
		return ErrInstanceOIDCNotConfigured
	}
	m.instanceOIDC.TestedAt, m.instanceOIDC.TestedFingerprint, m.instanceOIDC.TestedEmail = &at, fingerprint, email
	m.instanceOIDC.TestGroups = append([]string(nil), groups...)
	return nil
}

func (m *MemoryStore) SetInstanceOIDCEnforced(_ context.Context, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.instanceOIDC == nil {
		return ErrInstanceOIDCNotConfigured
	}
	if on && !m.instanceOIDC.Tested() {
		return ErrInstanceOIDCNotTested
	}
	m.instanceOIDC.Enforced = on
	return nil
}

func (m *MemoryStore) IDPGroupMappings(_ context.Context) ([]IDPGroupMapping, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []IDPGroupMapping{}
	for _, g := range m.groups {
		if g.Source == GroupSourceIDP {
			out = append(out, IDPGroupMapping{TeamID: g.TeamID, TeamName: m.teams[g.TeamID].Name, GroupName: g.Name, IDPGroupID: g.IDPGroupID, Role: g.SSORole})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TeamName != out[j].TeamName {
			return out[i].TeamName < out[j].TeamName
		}
		return out[i].GroupName < out[j].GroupName
	})
	return out, nil
}
