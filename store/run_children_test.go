package store

import (
	"context"
	"testing"
	"time"
)

func TestArchivedRunsFilterAndSurvivePruning(t *testing.T) {
	m := NewMemory()
	old := time.Now().Add(-90 * 24 * time.Hour)
	mk := func(name, ns string, archived bool) {
		fin := old
		if _, err := m.CreateRun(Run{OwnerID: "o", ConnectorID: "c", Adopted: true, Archived: archived, Phase: "SUCCEEDED",
			ArgoName: name, ArgoNamespace: ns, CreatedAt: old, FinishedAt: &fin}); err != nil {
			t.Fatal(err)
		}
	}
	mk("etl-1", "data", true)
	mk("etl-2", "data", false)
	mk("report-1", "ops", true)

	names := func(f RunFilter) int {
		rs, err := m.ListAdoptedRuns("o", "", []string{"c"}, 0, 0, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(rs)
	}
	for _, c := range []struct {
		f    RunFilter
		want int
	}{
		{RunFilter{}, 3},
		{RunFilter{Archived: "only"}, 2},
		{RunFilter{Archived: "none"}, 1},
		{RunFilter{Namespace: "data"}, 2},
		{RunFilter{NamePrefix: "etl"}, 2},
		{RunFilter{Archived: "only", Namespace: "data", NamePrefix: "etl"}, 1},
	} {
		if got := names(c.f); got != c.want {
			t.Errorf("filter %+v: %d rows, want %d", c.f, got, c.want)
		}
	}

	if _, err := m.PruneAdoptedRuns(context.Background(), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := names(RunFilter{}); got != 2 {
		t.Errorf("after pruning %d rows remain, want the two archived ones", got)
	}
}

func TestChildRunsAreOwnerScoped(t *testing.T) {
	m := NewMemory()
	parent, _ := m.CreateRun(Run{OwnerID: "a", Phase: "RUNNING"})
	kid, _ := m.CreateRun(Run{OwnerID: "a", Phase: "RUNNING"})
	if err := m.SetRunParent(kid, "b", parent); err != ErrNotFound {
		t.Fatalf("another owner linked a run: %v", err)
	}
	if err := m.SetRunParent(kid, "a", parent); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.ListChildRuns("a", "", parent); len(got) != 1 || got[0].ID != kid {
		t.Errorf("children = %+v", got)
	}
	if got, _ := m.ListChildRuns("b", "", parent); len(got) != 0 {
		t.Errorf("another owner sees children: %+v", got)
	}
}
