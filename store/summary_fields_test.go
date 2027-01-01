package store

import (
	"encoding/json"
	"testing"
)

func TestMemoryListCarriesNodeCountKindAndUpdatedAt(t *testing.T) {
	m := NewMemory()
	ir := json.RawMessage(`{"kind":"CronWorkflow","nodes":[{"id":"a"},{"id":"b"}]}`)
	id, err := m.Create(ir, "wf", "", GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	row := mustList(t, m, GlobalOwner)[0]
	if row.NodeCount != 2 || row.Kind != "CronWorkflow" {
		t.Fatalf("row = %+v", row)
	}
	if row.UpdatedAt == nil {
		t.Fatal("Create must set updatedAt")
	}
	first := *row.UpdatedAt
	if err := m.Update(id, GlobalOwner, json.RawMessage(`{"nodes":[]}`), "wf", ""); err != nil {
		t.Fatal(err)
	}
	row = mustList(t, m, GlobalOwner)[0]
	if row.Kind != "" || row.NodeCount != 0 || row.UpdatedAt == nil || row.UpdatedAt.Before(first) {
		t.Fatalf("after update row = %+v", row)
	}
	m.mu.Lock()
	r := m.data[id]
	r.updatedAt = r.updatedAt.AddDate(-1, 0, 0)
	m.data[id] = r
	m.mu.Unlock()
	if err := m.SetLabels(id, GlobalOwner, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if got := mustList(t, m, GlobalOwner)[0].UpdatedAt; got == nil || got.Year() < first.Year() {
		t.Fatalf("SetLabels must set updatedAt, got %v", got)
	}
}

func TestSummaryOmitsUnsetFields(t *testing.T) {
	b, _ := json.Marshal(Summary{ID: "1", Name: "n"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"updatedAt", "nodeCount", "kind"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s present on an unset summary", k)
		}
	}
}
