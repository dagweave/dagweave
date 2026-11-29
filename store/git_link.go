// A Git link ties one workflow to one file on one branch of a repo, and makes
// Dagweave's copy of it read-only.
package store

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Git link states. A link that is not ok still holds its last good copy.
const (
	GitLinkOK         = "ok"
	GitLinkMissing    = "missing"
	GitLinkUnreadable = "unreadable"
)

// GitLink is one workflow's link. CommitSHA and ContentHash describe the version
// Dagweave holds; Name and Kind are read out of that file.
type GitLink struct {
	WorkflowID  string    `json:"workflowId"`
	OwnerID     string    `json:"-"`
	Repo        string    `json:"repo"`
	Ref         string    `json:"ref"`
	Path        string    `json:"path"`
	CommitSHA   string    `json:"sha"`
	ContentHash string    `json:"contentHash"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"`
	Error       string    `json:"error,omitempty"`
	SyncedAt    time.Time `json:"syncedAt"`
	// The last pull request a push opened, and the file version it was opened against.
	PullRequest     string `json:"pullRequest,omitempty"`
	PullRequestHash string `json:"pullRequestHash,omitempty"`
}

// GitLinkStore persists links. Every read is owner-exact.
type GitLinkStore interface {
	// PutGitLink inserts or replaces the link for l.WorkflowID. ErrAlreadyLinked
	// when another workflow of the owner already links the same file.
	PutGitLink(l GitLink) error
	// GetGitLink returns a workflow's link, ErrNotFound when it has none.
	GetGitLink(workflowID, ownerID string) (GitLink, error)
	// GitLinksFor returns the owner's links on one repo and branch, repo matched
	// case-insensitively as GitHub treats it.
	GitLinksFor(ownerID, repo, ref string) ([]GitLink, error)
	// GitLinksForOwner returns every link the owner has.
	GitLinksForOwner(ownerID string) ([]GitLink, error)
	// DeleteGitLink removes a workflow's link. Absent is not an error.
	DeleteGitLink(workflowID, ownerID string) error
}

var (
	_ GitLinkStore = (*Memory)(nil)
	_ GitLinkStore = (*Postgres)(nil)
)

// ErrAlreadyLinked is a second workflow linking a file one already links.
var ErrAlreadyLinked = errors.New("another workflow already links that file")

func sameGitFile(a, b GitLink) bool {
	return a.OwnerID == b.OwnerID && strings.EqualFold(a.Repo, b.Repo) && a.Ref == b.Ref && a.Path == b.Path
}

func (m *Memory) PutGitLink(l GitLink) error {
	if err := m.requireOwner(l.OwnerID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.data[l.WorkflowID]; !ok || r.owner != l.OwnerID {
		return ErrNotFound
	}
	for id, other := range m.gitLinks {
		if id != l.WorkflowID && sameGitFile(other, l) {
			return ErrAlreadyLinked
		}
	}
	if l.SyncedAt.IsZero() {
		l.SyncedAt = time.Now()
	}
	m.gitLinks[l.WorkflowID] = l
	return nil
}

func (m *Memory) GetGitLink(workflowID, ownerID string) (GitLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.gitLinks[workflowID]
	if !ok || l.OwnerID != ownerID {
		return GitLink{}, ErrNotFound
	}
	return l, nil
}

func (m *Memory) GitLinksFor(ownerID, repo, ref string) ([]GitLink, error) {
	all, _ := m.GitLinksForOwner(ownerID)
	out := []GitLink{}
	for _, l := range all {
		if strings.EqualFold(l.Repo, repo) && l.Ref == ref {
			out = append(out, l)
		}
	}
	return out, nil
}

func (m *Memory) GitLinksForOwner(ownerID string) ([]GitLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []GitLink{}
	for _, l := range m.gitLinks {
		if l.OwnerID == ownerID {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (m *Memory) DeleteGitLink(workflowID, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.gitLinks[workflowID]; ok && l.OwnerID == ownerID {
		delete(m.gitLinks, workflowID)
	}
	return nil
}
