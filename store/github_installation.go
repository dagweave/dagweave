// A GitHub App installation belongs to one team. A claimed installation is the
// ownership boundary for everything GitHub-shaped: which repos a team may bind a
// trigger to, and which team's triggers a delivery may fire. An unclaimed
// installation grants nothing.
package store

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// ErrAlreadyClaimed is a claim on an installation another team already holds. It
// is distinct from ErrNotFound so the API can answer 409 rather than 404.
var ErrAlreadyClaimed = errors.New("this GitHub installation is already claimed by another team")

// GitHubInstallation binds one GitHub App installation to one team. AccountLogin
// is the org or user the App is installed on; every repo the installation can
// reach is owned by that account, which is how a repo full name resolves back to
// a team. ClaimedBy is the user who proved they could administer it.
type GitHubInstallation struct {
	ID           int64
	OwnerID      string
	AccountLogin string
	ClaimedBy    string
	ClaimedAt    time.Time
}

// GitHubInstallationStore persists the installation-to-team binding. Unlike every
// other store here its reads are not owner-scoped by argument: they answer "whose
// is this?", which is the question the webhook receiver and the authz owner
// resolver both have to ask before they know whose anything it is.
type GitHubInstallationStore interface {
	// ClaimGitHubInstallation records the binding. ErrAlreadyClaimed when another
	// team holds it; re-claiming for the same team refreshes the row, so a
	// reinstall does not need an unclaim step.
	ClaimGitHubInstallation(inst GitHubInstallation) error
	// GitHubInstallationOwner returns the team that claimed the installation.
	// ErrNotFound means unclaimed, which is the state that grants nothing.
	GitHubInstallationOwner(installationID int64) (string, error)
	// GitHubInstallationsForOwner returns the team's claimed installations, newest first.
	GitHubInstallationsForOwner(ownerID string) ([]GitHubInstallation, error)
	// GitHubAccountOwner returns the team that claimed the installation on
	// accountLogin, matched case-insensitively as GitHub treats logins. ErrNotFound
	// when no team has. It is the repo-to-team resolution the authz layer needs.
	GitHubAccountOwner(accountLogin string) (string, error)
	// ReleaseGitHubInstallation drops ownerID's claim, so another team can claim it.
	// ErrNotFound when ownerID doesn't hold it.
	ReleaseGitHubInstallation(installationID int64, ownerID string) error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ GitHubInstallationStore = (*Memory)(nil)
	_ GitHubInstallationStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) ClaimGitHubInstallation(inst GitHubInstallation) error {
	if err := m.requireOwner(inst.OwnerID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.githubInstallations[inst.ID]; ok && existing.OwnerID != inst.OwnerID {
		return ErrAlreadyClaimed
	}
	if inst.ClaimedAt.IsZero() {
		inst.ClaimedAt = time.Now()
	}
	m.githubInstallations[inst.ID] = inst
	return nil
}

func (m *Memory) GitHubInstallationOwner(installationID int64) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.githubInstallations[installationID]
	if !ok {
		return "", ErrNotFound
	}
	return inst.OwnerID, nil
}

func (m *Memory) GitHubInstallationsForOwner(ownerID string) ([]GitHubInstallation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []GitHubInstallation{}
	for _, inst := range m.githubInstallations {
		if inst.OwnerID == ownerID {
			out = append(out, inst)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ClaimedAt.After(out[j].ClaimedAt) })
	return out, nil
}

func (m *Memory) GitHubAccountOwner(accountLogin string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if accountLogin == "" {
		return "", ErrNotFound
	}
	// Newest claim wins: an account that uninstalled and reinstalled leaves the old row behind.
	var newest GitHubInstallation
	found := false
	for _, inst := range m.githubInstallations {
		if !strings.EqualFold(inst.AccountLogin, accountLogin) {
			continue
		}
		if !found || inst.ClaimedAt.After(newest.ClaimedAt) {
			newest, found = inst, true
		}
	}
	if !found {
		return "", ErrNotFound
	}
	return newest.OwnerID, nil
}

func (m *Memory) ReleaseGitHubInstallation(installationID int64, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.githubInstallations[installationID]
	if !ok || inst.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.githubInstallations, installationID)
	return nil
}
