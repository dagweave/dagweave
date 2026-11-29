package store

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func sampleSource(owner string) Source {
	return Source{
		OwnerID:     owner,
		ConnectorID: "conn-1",
		Name:        "prod orders DB",
		Type:        SourceTypePostgres,
	}
}

func TestSourceCreateAndGet(t *testing.T) {
	m := NewMemory()

	id, err := m.CreateSource(sampleSource("alice"))
	if err != nil {
		t.Fatalf("CreateSource: %v", err)
	}
	if id == "" {
		t.Fatal("want non-empty id")
	}

	s, err := m.GetSource(id, "alice")
	if err != nil {
		t.Fatalf("GetSource: %v", err)
	}
	if s.Name != "prod orders DB" || s.Type != SourceTypePostgres {
		t.Fatalf("unexpected source: %+v", s)
	}
	if s.CreatedAt.IsZero() {
		t.Fatal("CreatedAt should default to now")
	}

	// Another owner cannot read it (ErrNotFound, not a leak).
	if _, err := m.GetSource(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Get: want ErrNotFound, got %v", err)
	}
}

func TestSourceListAndDeleteOwnerScoped(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateSource(sampleSource("alice"))
	m.CreateSource(sampleSource("alice"))
	m.CreateSource(sampleSource("bob"))

	list, err := m.ListSources("alice")
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("want 2 sources for alice, got %d", len(list))
	}
	if got, _ := m.ListSources("bob"); len(got) != 1 {
		t.Fatalf("want 1 source for bob, got %d", len(got))
	}

	// A non-owner cannot delete another owner's source.
	if err := m.DeleteSource(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Delete: want ErrNotFound, got %v", err)
	}
	if err := m.DeleteSource(id, "alice"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got, _ := m.ListSources("alice"); len(got) != 1 {
		t.Fatalf("want 1 source after delete, got %d", len(got))
	}
}

func TestSourceGetByIDUnscoped(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateSource(sampleSource("alice"))

	// The by-id lookup is unscoped (backs the read path after REST authorizes).
	s, err := m.GetSourceByID(id)
	if err != nil {
		t.Fatalf("GetSourceByID: %v", err)
	}
	if s.OwnerID != "alice" {
		t.Fatalf("GetSourceByID returned owner %q, want alice", s.OwnerID)
	}
	if _, err := m.GetSourceByID("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: want ErrNotFound, got %v", err)
	}
}

// TestSourceNoSecretMaterial guards the invariant that Source holds no credential material. The
// connector picks a source's Secret by an operator-applied label, so dagweave naming one would
// describe a choice it does not get to make. No field here may look like a credential or like a
// Secret.
func TestSourceNoSecretMaterial(t *testing.T) {
	forbidden := []string{"password", "passwd", "credential", "privatekey", "apikey", "accesskey", "token"}

	check := func(typ reflect.Type) {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			for _, bad := range forbidden {
				if strings.Contains(name, bad) {
					t.Errorf("%s.%s looks like it holds credential material; Option A forbids storing secret material in dagweave", typ.Name(), typ.Field(i).Name)
				}
			}
			if strings.Contains(name, "secret") || name == "key" || strings.Contains(name, "pem") {
				t.Errorf("%s.%s names a Secret; the operator's label decides which Secret a source reads, and dagweave cannot override it (Option A)", typ.Name(), typ.Field(i).Name)
			}
		}
	}
	check(reflect.TypeOf(Source{}))
}

// TestSourceFieldsAreOnlyWhatDagweaveOwns pins the struct's whole field list.
// Dagweave sends the connector a SourceRef of id + type, and the connector takes the connection
// out of a Secret it resolves by an operator-applied label, so connection hints or a Secret name
// on Source would only drift from the cluster they claim to describe. A field added here is a
// claim that dagweave owns it.
func TestSourceFieldsAreOnlyWhatDagweaveOwns(t *testing.T) {
	want := []string{"ID", "OwnerID", "ConnectorID", "Name", "Type", "CreatedAt"}
	typ := reflect.TypeOf(Source{})
	var got []string
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Source fields are %v, want %v", got, want)
	}
}
