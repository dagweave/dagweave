package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// Only an owner can give up an installation claimed by the wrong team. Its linked
// workflows are unlinked instead of left to fail, a link on another account stays,
// and the right team can then claim it.
func TestReleaseInstallation(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatal(err)
	}
	for user, role := range map[string]authz.Role{"alice": auth.RoleOwner, "bob": auth.RoleAdmin} {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	st := store.NewMemory()
	s := &Server{Store: st, Audit: st, Installations: st, Auth: &Auth{Store: as}, TeamsEnabled: true}
	if err := st.ClaimGitHubInstallation(store.GitHubInstallation{ID: 100, OwnerID: "acme", AccountLogin: "wrong-org", ClaimedBy: "alice"}); err != nil {
		t.Fatal(err)
	}
	onAccount, _ := st.Create([]byte(`{"name":"a","nodes":[],"edges":[]}`), "a", "", "acme")
	elsewhere, _ := st.Create([]byte(`{"name":"b","nodes":[],"edges":[]}`), "b", "", "acme")
	for id, repo := range map[string]string{onAccount: "Wrong-Org/flows", elsewhere: "acme/flows"} {
		if err := st.PutGitLink(store.GitLink{WorkflowID: id, OwnerID: "acme", Repo: repo, Ref: "main", Path: "x.yaml", State: store.GitLinkOK}); err != nil {
			t.Fatal(err)
		}
	}
	release := func(uid string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := reqAsTeam(http.MethodDelete, "", uid, "acme")
		r.SetPathValue("id", "100")
		s.releaseInstallation(w, r)
		return w
	}

	if w := release("bob"); w.Code != http.StatusForbidden {
		t.Fatalf("an admin releasing = %d %s, want 403", w.Code, w.Body)
	}
	if owner, _ := st.GitHubInstallationOwner(100); owner != "acme" {
		t.Fatalf("after a refused release the owner is %q", owner)
	}

	w := release("alice")
	if w.Code != http.StatusOK || w.Body.String() != "{\"unlinked\":1}\n" {
		t.Fatalf("the owner releasing = %d %s, want 200 with one unlinked", w.Code, w.Body)
	}
	if _, err := st.GitHubInstallationOwner(100); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("installation still claimed after release: %v", err)
	}
	if _, err := st.GetGitLink(onAccount, "acme"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the link on the released account survived: %v", err)
	}
	if _, err := st.GetGitLink(elsewhere, "acme"); err != nil {
		t.Fatalf("a link on another account went too: %v", err)
	}
	var outcomes []string
	events, _ := st.ListAudit(store.AuditFilter{OwnerID: "acme"})
	for _, e := range events {
		if e.Action == auditActionInstallationRelease {
			outcomes = append(outcomes, e.Outcome)
		}
	}
	if len(outcomes) != 2 {
		t.Fatalf("release audit outcomes = %v, want the refusal and the release", outcomes)
	}
	if err := st.ClaimGitHubInstallation(store.GitHubInstallation{ID: 100, OwnerID: "right-team", AccountLogin: "wrong-org", ClaimedBy: "carol"}); err != nil {
		t.Fatalf("the right team can't claim it after the release: %v", err)
	}
}
