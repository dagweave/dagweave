package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestGitLinkMemory(t *testing.T) {
	m := NewMemory()
	a, _ := m.Create(json.RawMessage(`{"name":"a"}`), "a", "", "team1")
	b, _ := m.Create(json.RawMessage(`{"name":"b"}`), "b", "", "team1")

	link := GitLink{WorkflowID: a, OwnerID: "team1", Repo: "Acme/Flows", Ref: "main", Path: "wft/a.yaml", State: GitLinkOK}
	if err := m.PutGitLink(link); err != nil {
		t.Fatal(err)
	}
	// The same file under another workflow is one file linked twice.
	dup := link
	dup.WorkflowID = b
	if err := m.PutGitLink(dup); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("second link to the same file: %v, want ErrAlreadyLinked", err)
	}
	// Someone else's team can't read it, or link a workflow it doesn't hold.
	if _, err := m.GetGitLink(a, "team2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other team read: %v", err)
	}
	other := link
	other.OwnerID = "team2"
	if err := m.PutGitLink(other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other team link: %v", err)
	}
	got, _ := m.GitLinksFor("team1", "acme/flows", "main")
	if len(got) != 1 || got[0].WorkflowID != a {
		t.Fatalf("links on acme/flows@main = %+v", got)
	}
	if got, _ := m.GitLinksFor("team1", "acme/flows", "dev"); len(got) != 0 {
		t.Fatalf("links on another branch = %+v", got)
	}
	// Deleting the workflow takes the link with it.
	if err := m.Delete(a, "team1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.GetGitLink(a, "team1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link survived its workflow: %v", err)
	}
}
