//go:build pg_integration

// Real-Postgres round-trip for run-identity specs. The memory store keeps structs
// in a map, so it never runs the UNIQUE (owner, name, version) constraint, the
// version-minting SELECT inside the create transaction, the sa_spec_scopes cascade,
// or the compare-and-set that stops two approvers both winning. Getting any of
// those wrong in an authorization table is a security incident, not a failing test.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresSASpec -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import (
	"errors"
	"testing"
)

func TestPostgresSASpecIntegration(t *testing.T) {
	p := startPostgres(t)

	first, err := p.CreateSASpec(SASpec{
		OwnerID: "acme", Name: "prod-reader", TemplateID: "read-configmaps",
		Params: []byte(`{"namespace":"prod"}`), SubjectType: SASubjectGroup, SubjectID: "release",
		CreatedBy: "alice", ScopeIDs: []string{"scope-a", "scope-b"},
	})
	if err != nil {
		t.Fatalf("CreateSASpec: %v", err)
	}
	if first.Version != 1 || first.State != SASpecDraft {
		t.Fatalf("first spec = version %d state %q, want version 1 draft", first.Version, first.State)
	}

	got, err := p.GetSASpec(first.ID, "acme")
	if err != nil {
		t.Fatalf("GetSASpec: %v", err)
	}
	if len(got.ScopeIDs) != 2 || got.Params == nil || got.SubjectID != "release" {
		t.Fatalf("spec did not round-trip: %+v", got)
	}
	if _, err := p.GetSASpec(first.ID, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSASpec across owners = %v, want ErrNotFound", err)
	}

	// A second spec under the same name mints the next version rather than colliding.
	second, err := p.CreateSASpec(SASpec{OwnerID: "acme", Name: "prod-reader", TemplateID: "read-configmaps", CreatedBy: "alice"})
	if err != nil {
		t.Fatalf("CreateSASpec (fork): %v", err)
	}
	if second.Version != 2 {
		t.Fatalf("fork version = %d, want 2", second.Version)
	}

	// Editing a draft replaces its scope set wholesale.
	got.ScopeIDs = []string{"scope-b"}
	got.TemplateID = "write-pvc"
	if err := p.UpdateSASpecDraft(got); err != nil {
		t.Fatalf("UpdateSASpecDraft: %v", err)
	}
	after, err := p.GetSASpec(first.ID, "acme")
	if err != nil || len(after.ScopeIDs) != 1 || after.ScopeIDs[0] != "scope-b" || after.TemplateID != "write-pvc" {
		t.Fatalf("after edit = %+v, %v; want one scope and the new template", after, err)
	}

	// The transitions, and the compare-and-set that makes the second decider lose.
	if _, err := p.TransitionSASpec(first.ID, "acme", SASpecDraft, SASpecPending, "alice", ""); err != nil {
		t.Fatalf("submit: %v", err)
	}
	approved, err := p.TransitionSASpec(first.ID, "acme", SASpecPending, SASpecApproved, "bob", "fine")
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if approved.DecidedBy != "bob" || approved.DecidedAt == nil || approved.DecisionNote != "fine" {
		t.Fatalf("approved spec = %+v, want decided_by bob with a timestamp and the note", approved)
	}
	if _, err := p.TransitionSASpec(first.ID, "acme", SASpecPending, SASpecRejected, "carol", ""); !errors.Is(err, ErrSASpecState) {
		t.Fatalf("second decision = %v, want ErrSASpecState", err)
	}
	if err := p.UpdateSASpecDraft(approved); !errors.Is(err, ErrSASpecState) {
		t.Fatalf("editing an approved spec = %v, want ErrSASpecState", err)
	}
	if _, err := p.TransitionSASpec("no-such-id", "acme", SASpecPending, SASpecApproved, "bob", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("transitioning a missing spec = %v, want ErrNotFound", err)
	}

	// The dispatch lookup only ever sees approved specs on the scope they name.
	onScope, err := p.ListApprovedSASpecs("acme", "scope-b")
	if err != nil || len(onScope) != 1 || onScope[0].ID != first.ID {
		t.Fatalf("ListApprovedSASpecs(scope-b) = %+v, %v; want the approved spec", onScope, err)
	}
	if got, _ := p.ListApprovedSASpecs("acme", "scope-a"); len(got) != 0 {
		t.Fatalf("the edit left %d specs on the dropped scope, want 0", len(got))
	}
	if got, _ := p.ListApprovedSASpecs("other", "scope-b"); len(got) != 0 {
		t.Fatal("another team's dispatch lookup found this team's spec")
	}
	if _, err := p.TransitionSASpec(first.ID, "acme", SASpecApproved, SASpecRevoked, "bob", "no longer needed"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got, _ := p.ListApprovedSASpecs("acme", "scope-b"); len(got) != 0 {
		t.Fatal("a revoked spec is still offered at dispatch")
	}

	// Deleting cascades the join rows rather than leaving them dangling.
	if err := p.DeleteSASpec(first.ID, "acme"); err != nil {
		t.Fatalf("DeleteSASpec: %v", err)
	}
	var n int
	if err := p.pool.QueryRow(t.Context(), `SELECT count(*) FROM sa_spec_scopes WHERE sa_spec_id = $1`, first.ID).Scan(&n); err != nil {
		t.Fatalf("count scope rows: %v", err)
	}
	if n != 0 {
		t.Fatalf("%d sa_spec_scopes rows survived the delete, want 0", n)
	}
	if err := p.DeleteSASpec(first.ID, "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice = %v, want ErrNotFound", err)
	}
}

// The connector's permission menu is what the builder may offer, so it has to survive a heartbeat round-trip.
func TestPostgresConnectorRunIdentityMenu(t *testing.T) {
	p := startPostgres(t)

	id, _, err := p.CreateConnector("acme", "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	// A connector that never reported a menu reads back empty, which is a stock install.
	c, err := p.GetConnector(id, "acme")
	if err != nil || len(c.RunIdentityTemplates) != 0 {
		t.Fatalf("fresh connector menu = %+v, %v; want empty", c.RunIdentityTemplates, err)
	}

	menu := []RunIdentityTemplate{{
		ID: "read-configmaps", Label: "Read ConfigMaps",
		Params: []RunIdentityTemplateParam{{Name: "namespace", Label: "Namespace", Required: true}},
	}}
	if err := p.TouchHeartbeat(id, "v1", nil, menu, ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	c, err = p.GetConnector(id, "acme")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}
	if len(c.RunIdentityTemplates) != 1 || c.RunIdentityTemplates[0].ID != "read-configmaps" ||
		len(c.RunIdentityTemplates[0].Params) != 1 || !c.RunIdentityTemplates[0].Params[0].Required {
		t.Fatalf("menu did not round-trip: %+v", c.RunIdentityTemplates)
	}

	// Turning every template off in Helm has to clear the menu, not leave the old one standing.
	if err := p.TouchHeartbeat(id, "v1", nil, nil, ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat (empty menu): %v", err)
	}
	c, _ = p.GetConnector(id, "acme")
	if len(c.RunIdentityTemplates) != 0 {
		t.Fatalf("menu after the operator turned everything off = %+v, want empty", c.RunIdentityTemplates)
	}
}
