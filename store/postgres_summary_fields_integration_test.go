//go:build pg_integration

package store

import (
	"context"
	"testing"
)

// The list derives nodeCount and kind in SQL and reads updated_at, which Create,
// Update and SetLabels set and a pre-migration row leaves NULL. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresListSummaryFieldsIntegration -v
func TestPostgresListSummaryFieldsIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()
	id, err := p.Create([]byte(`{"kind":"Workflow","nodes":[{"id":"a"},{"id":"b"},{"id":"c"}]}`), "wf", "", "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx,
		`INSERT INTO workflows (id, name, folder, ir, owner_id, updated_at) VALUES ('old', 'old', '', '{"nodes":"x"}', 'team-a', NULL)`); err != nil {
		t.Fatal(err)
	}
	find := func(id string) Summary {
		for _, s := range mustList(t, p, "team-a") {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("%s not listed", id)
		return Summary{}
	}
	s := find(id)
	if s.NodeCount != 3 || s.Kind != "Workflow" || s.UpdatedAt == nil {
		t.Fatalf("created row = %+v", s)
	}
	old := find("old")
	if old.UpdatedAt != nil || old.NodeCount != 0 || old.Kind != "" {
		t.Fatalf("pre-migration row = %+v", old)
	}
	for name, write := range map[string]func() error{
		"Update":    func() error { return p.Update("old", "team-a", []byte(`{"nodes":[]}`), "old", "") },
		"SetLabels": func() error { return p.SetLabels(id, "team-a", []string{"x"}) },
	} {
		if err := write(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if find("old").UpdatedAt == nil {
		t.Error("Update did not set updated_at")
	}
	if find(id).UpdatedAt == nil || !find(id).UpdatedAt.After(*s.UpdatedAt) {
		t.Error("SetLabels did not advance updated_at")
	}
}
