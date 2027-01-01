package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func mustList(t *testing.T, st Store, owner string) []Summary {
	t.Helper()
	list, err := st.List(owner)
	if err != nil {
		t.Fatalf("List(%q): %v", owner, err)
	}
	return list
}

func TestMemoryDelete(t *testing.T) {
	m := NewMemory()

	id, err := m.Create(json.RawMessage(`{"a":1}`), "wf", "", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Delete removes the record; a subsequent Get returns ErrNotFound.
	if err := m.Delete(id, "alice"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := m.Get(id, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
	}

	// Deleting a missing id returns ErrNotFound.
	if err := m.Delete("nope", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: want ErrNotFound, got %v", err)
	}
}

func TestMemoryFolder(t *testing.T) {
	m := NewMemory()

	// A workflow created with a folder comes back in List with that folder.
	id, err := m.Create(json.RawMessage(`{"a":1}`), "wf", "prod", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	list := mustList(t, m, "alice")
	if len(list) != 1 || list[0].Folder != "prod" {
		t.Fatalf("List folder: want prod, got %+v", list)
	}

	// Update changes the folder.
	if err := m.Update(id, "alice", json.RawMessage(`{"a":2}`), "wf", "staging"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	list = mustList(t, m, "alice")
	if len(list) != 1 || list[0].Folder != "staging" {
		t.Fatalf("List folder after Update: want staging, got %+v", list)
	}
}

func TestMemoryNamespaceFacet(t *testing.T) {
	m := NewMemory()

	// The namespace facet is derived from the IR's settings.namespace, not a
	// stored column, so a workflow whose IR carries it comes back with it in List.
	_, err := m.Create(json.RawMessage(`{"settings":{"namespace":"team-a"}}`), "wf", "", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	list := mustList(t, m, "alice")
	if len(list) != 1 || list[0].Namespace != "team-a" {
		t.Fatalf("List namespace: want team-a, got %+v", list)
	}
}

func TestMemorySetLabels(t *testing.T) {
	m := NewMemory()

	id, err := m.Create(json.RawMessage(`{"a":1}`), "wf", "", "alice")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// SetLabels normalises (trim, dedup, sort) and shows up in List.
	if err := m.SetLabels(id, "alice", []string{"prod", " staging ", "prod", ""}); err != nil {
		t.Fatalf("SetLabels: %v", err)
	}
	list := mustList(t, m, "alice")
	if len(list) != 1 || len(list[0].Labels) != 2 ||
		list[0].Labels[0] != "prod" || list[0].Labels[1] != "staging" {
		t.Fatalf("List labels: want [prod staging], got %+v", list[0].Labels)
	}

	// An IR Update preserves labels (they are managed separately from the IR).
	if err := m.Update(id, "alice", json.RawMessage(`{"a":2}`), "wf", ""); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if l := mustList(t, m, "alice"); len(l) != 1 || len(l[0].Labels) != 2 {
		t.Fatalf("labels lost on Update: %+v", l)
	}
}

// A row owned by "" (an example seeded earlier, or anything written with
// auth off) is nobody's once auth is on: no team lists it, reads it, or reads
// another team's rows.
func TestEmptyOwnerRowsAreNobodys(t *testing.T) {
	m := NewMemory()
	m.Seed("ex-1", "example", json.RawMessage(`{"x":1}`))
	a, err := m.Create(json.RawMessage(`{"a":1}`), "a's", "", "team-a")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	b, err := m.Create(json.RawMessage(`{"b":1}`), "b's", "", "team-b")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, _, err := m.ResolveOrMint(GlobalOwner, "shared", "h0", json.RawMessage(`{"t":0}`), nil); err != nil {
		t.Fatalf("ResolveOrMint global: %v", err)
	}
	if _, _, err := m.ResolveOrMint("team-b", "shared", "h1", json.RawMessage(`{"t":1}`), nil); err != nil {
		t.Fatalf("ResolveOrMint b: %v", err)
	}

	list := mustList(t, m, "team-a")
	if len(list) != 1 || list[0].ID != a {
		t.Fatalf("team-a List = %+v, want only %s", list, a)
	}
	for _, id := range []string{"ex-1", b} {
		if _, err := m.Get(id, "team-a"); !errors.Is(err, ErrNotFound) {
			t.Errorf("team-a Get(%s): want ErrNotFound, got %v", id, err)
		}
	}
	if _, err := m.GetTemplate("team-a", "shared-v1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("team-a GetTemplate(shared-v1): want ErrNotFound, got %v", err)
	}
	if got, err := m.ListVersionsForBases("team-a", []string{"shared"}); err != nil || len(got) != 0 {
		t.Errorf("team-a ListVersionsForBases = %+v, %v; want none", got, err)
	}

	// Auth off is its own owner and still reads what it wrote.
	if l := mustList(t, m, GlobalOwner); len(l) != 1 || l[0].ID != "ex-1" {
		t.Errorf("GlobalOwner List = %+v, want only ex-1", l)
	}
}

// With auth on, a write with no owner is refused instead of stored.
func TestRequireOwnerRefusesEmptyOwner(t *testing.T) {
	m := NewMemory()
	m.RequireOwner = true
	if _, err := m.Create(json.RawMessage(`{}`), "x", "", GlobalOwner); !errors.Is(err, ErrNoOwner) {
		t.Errorf("Create: want ErrNoOwner, got %v", err)
	}
	if _, _, err := m.ResolveOrMint(GlobalOwner, "b", "h", json.RawMessage(`{}`), nil); !errors.Is(err, ErrNoOwner) {
		t.Errorf("ResolveOrMint: want ErrNoOwner, got %v", err)
	}
	if _, err := m.CreateTrigger(Trigger{}); !errors.Is(err, ErrNoOwner) {
		t.Errorf("CreateTrigger: want ErrNoOwner, got %v", err)
	}
	if _, _, err := m.CreateConnector(GlobalOwner, "c"); !errors.Is(err, ErrNoOwner) {
		t.Errorf("CreateConnector: want ErrNoOwner, got %v", err)
	}
	if _, err := m.CreateRun(Run{}); !errors.Is(err, ErrNoOwner) {
		t.Errorf("CreateRun: want ErrNoOwner, got %v", err)
	}
	if len(mustList(t, m, GlobalOwner)) != 0 {
		t.Error("a refused Create still stored a row")
	}
	if _, err := m.Create(json.RawMessage(`{}`), "x", "", "team-a"); err != nil {
		t.Errorf("Create with an owner: %v", err)
	}
}

func TestMemoryListNamesAGenerateNameOnlyWorkflow(t *testing.T) {
	m := NewMemory()
	if _, err := m.Create(json.RawMessage(`{"name":"","generateName":"nightly-report-"}`), "", "", "alice"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := m.Create(json.RawMessage(`{"name":"kept","generateName":"ignored-"}`), "kept", "", "alice"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := map[string]bool{}
	for _, s := range mustList(t, m, "alice") {
		got[s.Name] = true
	}
	if !got["nightly-report"] || !got["kept"] || len(got) != 2 {
		t.Fatalf("List names = %v, want nightly-report and kept", got)
	}
}
