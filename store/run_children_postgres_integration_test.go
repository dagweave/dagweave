//go:build pg_integration

package store

import "testing"

// CreateRun lists every column of runs in one INSERT, so a column added to
// runFields without a placeholder fails here and nowhere in the Memory store.
func TestPostgresCreateRunKeepsArchivedAndParent(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()
	parent, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, Phase: "RUNNING"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, Phase: "RUNNING", ParentRunID: parent, Archived: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.GetRun(child, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got.ParentRunID != parent || !got.Archived {
		t.Fatalf("run came back with parent %q archived %v", got.ParentRunID, got.Archived)
	}
}

// The link is by the parent's Argo uid on the same connector, and only ever set once.
func TestPostgresLinkRunParentByArgoUID(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()
	other, _ := newID()
	parent, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, ArgoUID: "uid-parent", Phase: "RUNNING"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: other, ArgoUID: "uid-elsewhere", Phase: "RUNNING"}); err != nil {
		t.Fatal(err)
	}
	child, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, ArgoUID: "uid-child", Phase: "RUNNING"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.LinkRunParentByArgoUID(child, owner, conn, "uid-elsewhere"); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.GetRun(child, owner); got.ParentRunID != "" {
		t.Fatalf("linked to a run on another connector: %q", got.ParentRunID)
	}
	if err := p.LinkRunParentByArgoUID(child, owner, conn, "uid-parent"); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.GetRun(child, owner); got.ParentRunID != parent {
		t.Fatalf("parent = %q, want %q", got.ParentRunID, parent)
	}
}
