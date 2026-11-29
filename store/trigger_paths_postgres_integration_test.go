//go:build pg_integration

// The path filter is a JSONB column, and the memory store keeps structs in a map,
// so nothing in `make check` ever runs the SQL that reads or writes it. A column
// missing from the INSERT list, or an UPDATE that forgot it, is green on one side
// is green on one side and loses a user's filter on the other. This walks the three states: set at
// create, changed by an edit, and taken off again.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresTriggerPathFilter -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import "testing"

func TestPostgresTriggerPathFilterSurvivesTheColumn(t *testing.T) {
	p := startPostgres(t)

	id, err := p.CreateTrigger(Trigger{
		OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "prod", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: GitEventPush,
		GitPaths: GitPathFilter{Include: []string{"services/api/**"}, Exclude: []string{"docs/**", "**.md"}},
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	stored, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if len(stored.GitPaths.Include) != 1 || stored.GitPaths.Include[0] != "services/api/**" {
		t.Fatalf("include = %v, want the glob the create was given", stored.GitPaths.Include)
	}
	if len(stored.GitPaths.Exclude) != 2 || stored.GitPaths.Exclude[1] != "**.md" {
		t.Fatalf("exclude = %v, want both globs in the order they were posted", stored.GitPaths.Exclude)
	}

	// An edit changes it, which is the half the config column never had.
	stored.GitPaths = GitPathFilter{Exclude: []string{".beads/**"}}
	if err := p.UpdateTrigger(stored); err != nil {
		t.Fatalf("UpdateTrigger: %v", err)
	}
	edited, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger after edit: %v", err)
	}
	if len(edited.GitPaths.Include) != 0 || len(edited.GitPaths.Exclude) != 1 || edited.GitPaths.Exclude[0] != ".beads/**" {
		t.Fatalf("edit did not reach the row: %+v", edited.GitPaths)
	}

	// And an edit can take it off, back to the NULL every existing row holds.
	edited.GitPaths = GitPathFilter{}
	if err := p.UpdateTrigger(edited); err != nil {
		t.Fatalf("UpdateTrigger clearing: %v", err)
	}
	cleared, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger after clear: %v", err)
	}
	if !cleared.GitPaths.Empty() {
		t.Fatalf("filter not cleared: %+v", cleared.GitPaths)
	}

	// A trigger created without one reads back as no filter, not as an empty object.
	plain, err := p.CreateTrigger(Trigger{
		OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "prod", Type: TriggerTypeManual, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateTrigger plain: %v", err)
	}
	got, err := p.GetTrigger(plain, "acme")
	if err != nil {
		t.Fatalf("GetTrigger plain: %v", err)
	}
	if !got.GitPaths.Empty() {
		t.Fatalf("want no filter on a manual trigger, got %+v", got.GitPaths)
	}
}
