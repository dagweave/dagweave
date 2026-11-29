// One table for the owner clause on the three resource lists, driven over both implementations. A
// leak here is a longer list, not an error, so bob holds a matching row for every one of alice's
// and the auth-off owner holds the newest row of all. Memory filters in a Go loop and Postgres
// puts the owner in a WHERE, and the api suite runs on memory only.
package store

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// listScopeStore is the three lists and what has to be written before they answer.
type listScopeStore interface {
	CreateTrigger(t Trigger) (string, error)
	ListTriggers(ownerID string) ([]Trigger, error)
	CreateConnector(ownerID, name string) (string, string, error)
	ListConnectors(ownerID string) ([]Connector, error)
	CreateSASpec(sp SASpec) (SASpec, error)
	ListSASpecs(ownerID string) ([]SASpec, error)
}

// Whole seconds, because Postgres keeps TIMESTAMPTZ only to the microsecond.
var listBase = time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)

func runListOwnerScope(t *testing.T, s listScopeStore) {
	t.Helper()
	at := func(m int) time.Time { return listBase.Add(time.Duration(m) * time.Minute) }

	t.Run("ListTriggers", func(t *testing.T) {
		// Bob's two are the same types on the same workflows at the same minutes, and the auth-off owner's is newer than every one of them.
		for _, tr := range []Trigger{
			{ID: "a-t2", OwnerID: "alice", WorkflowID: "wf-1", Type: TriggerTypeCron, Enabled: true, CronSpec: "0 * * * *", CreatedAt: at(2)},
			{ID: "a-t1", OwnerID: "alice", WorkflowID: "wf-1", Type: TriggerTypeWebhook, Enabled: true, CreatedAt: at(1)},
			{ID: "b-t2", OwnerID: "bob", WorkflowID: "wf-1", Type: TriggerTypeCron, Enabled: true, CronSpec: "0 * * * *", CreatedAt: at(2)},
			{ID: "b-t1", OwnerID: "bob", WorkflowID: "wf-1", Type: TriggerTypeWebhook, Enabled: true, CreatedAt: at(1)},
			{ID: "g-t1", OwnerID: GlobalOwner, WorkflowID: "wf-1", Type: TriggerTypeManual, Enabled: true, CreatedAt: at(3)},
		} {
			if _, err := s.CreateTrigger(tr); err != nil {
				t.Fatalf("CreateTrigger(%s): %v", tr.ID, err)
			}
		}
		ids := func(owner string) []string {
			t.Helper()
			got, err := s.ListTriggers(owner)
			if err != nil {
				t.Fatalf("ListTriggers(%q): %v", owner, err)
			}
			out := make([]string, len(got))
			for i, tr := range got {
				out[i] = tr.ID
			}
			return out
		}

		// Fatal and ahead of the subtests: subtests are independent, so a premise written as a case leaves the rest green in the run where it goes red.
		if got := ids("alice"); !slices.Equal(got, []string{"a-t2", "a-t1"}) {
			t.Fatalf("alice's own triggers read back as %v, want [a-t2 a-t1]; nothing below proves anything until they do", got)
		}
		if got := ids("bob"); !slices.Equal(got, []string{"b-t2", "b-t1"}) {
			t.Fatalf("bob's triggers read back as %v, want [b-t2 b-t1]; without rows of his to leak, every scoping case below passes on an empty table", got)
		}

		for _, tc := range []struct {
			name  string
			owner string
			want  []string
			why   string
		}{
			{"a tenant reads its own triggers and nobody else's", "alice", []string{"a-t2", "a-t1"},
				"bob's two are the same types on the same workflow at the same minutes, so this list is the owner clause and the newest-first order and nothing else"},
			{"the other tenant reads its own", "bob", []string{"b-t2", "b-t1"},
				"a firing rule is a way into somebody's cluster, so a list that widened hands over the schedule and the workflow it runs"},
			{"the auth-off box reads its own", GlobalOwner, []string{"g-t1"},
				"with auth off every row on the box is owned by GlobalOwner, so a clause tightened to exclude the empty string empties the trigger page on every single-tenant install"},
			{"an owner with no triggers reads an empty list", "carol", nil,
				"a held owner id is the whole input, so an owner who has created nothing answering rows is a directory of every trigger on the box"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := ids(tc.owner); !slices.Equal(got, tc.want) {
					t.Fatalf("ListTriggers(%q) = %v, want %v; %s", tc.owner, got, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("ListConnectors", func(t *testing.T) {
		// CreateConnector stamps its own created_at, so the order these are written in is the order they come back reversed.
		for _, c := range []struct{ owner, name string }{
			{"alice", "alice-one"},
			{"bob", "bob-one"},
			{"alice", "alice-two"},
			{"bob", "bob-two"},
			{GlobalOwner, "global-one"},
		} {
			if _, _, err := s.CreateConnector(c.owner, c.name); err != nil {
				t.Fatalf("CreateConnector(%q, %s): %v", c.owner, c.name, err)
			}
		}
		names := func(owner string) []string {
			t.Helper()
			got, err := s.ListConnectors(owner)
			if err != nil {
				t.Fatalf("ListConnectors(%q): %v", owner, err)
			}
			out := make([]string, len(got))
			for i, c := range got {
				out[i] = c.Name
			}
			return out
		}

		// Fatal and ahead of the subtests, for the reason the trigger leg gives.
		if got := names("alice"); !slices.Equal(got, []string{"alice-two", "alice-one"}) {
			t.Fatalf("alice's own connectors read back as %v, want [alice-two alice-one]; nothing below proves anything until they do", got)
		}
		if got := names("bob"); !slices.Equal(got, []string{"bob-two", "bob-one"}) {
			t.Fatalf("bob's connectors read back as %v, want [bob-two bob-one]; without connectors of his to leak, every scoping case below passes on an empty table", got)
		}

		for _, tc := range []struct {
			name  string
			owner string
			want  []string
			why   string
		}{
			{"a tenant reads its own connectors and nobody else's", "alice", []string{"alice-two", "alice-one"},
				"bob enrolled two of his own between hers, so this list is the owner clause and the newest-first order together"},
			{"the other tenant reads its own", "bob", []string{"bob-two", "bob-one"},
				"a connector row carries the cluster it serves and the enrolment hash, which is the last thing to hand to the wrong tenant"},
			{"the auth-off box reads its own", GlobalOwner, []string{"global-one"},
				"with auth off the box's own connector is owned by GlobalOwner, so a clause tightened to exclude the empty string leaves the connectors page permanently blank"},
			{"an owner with no connectors reads an empty list", "carol", nil,
				"absence is free on a table this owner never reached, so the refusal is only proven by the two lists above that could have been longer"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := names(tc.owner); !slices.Equal(got, tc.want) {
					t.Fatalf("ListConnectors(%q) = %v, want %v; %s", tc.owner, got, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("ListSASpecs", func(t *testing.T) {
		// One name across three owners, so the version each mints is its own count and not the table's.
		for _, sp := range []SASpec{
			{ID: "a-s1", OwnerID: "alice", Name: "deploy", TemplateID: "tpl-1", Params: json.RawMessage(`{"ns":"team-a"}`)},
			{ID: "b-s1", OwnerID: "bob", Name: "deploy", TemplateID: "tpl-1", Params: json.RawMessage(`{"ns":"team-b"}`)},
			{ID: "a-s2", OwnerID: "alice", Name: "deploy", TemplateID: "tpl-1", Params: json.RawMessage(`{"ns":"team-a"}`)},
			{ID: "b-s2", OwnerID: "bob", Name: "deploy", TemplateID: "tpl-1", Params: json.RawMessage(`{"ns":"team-b"}`)},
			{ID: "g-s1", OwnerID: GlobalOwner, Name: "deploy", TemplateID: "tpl-1", Params: json.RawMessage(`{"ns":"default"}`)},
		} {
			out, err := s.CreateSASpec(sp)
			if err != nil {
				t.Fatalf("CreateSASpec(%s): %v", sp.ID, err)
			}
			// A version query that read past its owner would mint 2 for the second owner's first spec.
			if want := map[string]int{"a-s1": 1, "b-s1": 1, "a-s2": 2, "b-s2": 2, "g-s1": 1}[sp.ID]; out.Version != want {
				t.Fatalf("%s minted v%d, want v%d; the next version is counted per owner, and counting it across the table forks one tenant's spec off another's number", sp.ID, out.Version, want)
			}
		}
		ids := func(owner string) []string {
			t.Helper()
			got, err := s.ListSASpecs(owner)
			if err != nil {
				t.Fatalf("ListSASpecs(%q): %v", owner, err)
			}
			out := make([]string, len(got))
			for i, sp := range got {
				out[i] = sp.ID
			}
			return out
		}

		// Fatal and ahead of the subtests, for the reason the trigger leg gives.
		if got := ids("alice"); !slices.Equal(got, []string{"a-s2", "a-s1"}) {
			t.Fatalf("alice's own specs read back as %v, want [a-s2 a-s1]; nothing below proves anything until they do", got)
		}
		if got := ids("bob"); !slices.Equal(got, []string{"b-s2", "b-s1"}) {
			t.Fatalf("bob's specs read back as %v, want [b-s2 b-s1]; without specs of his to leak, every scoping case below passes on an empty table", got)
		}

		for _, tc := range []struct {
			name  string
			owner string
			want  []string
			why   string
		}{
			{"a tenant reads its own specs and nobody else's", "alice", []string{"a-s2", "a-s1"},
				"all five specs share one name and one template id, so nothing but the owner clause separates alice's two from the other three"},
			{"the other tenant reads its own", "bob", []string{"b-s2", "b-s1"},
				"a spec is a reviewed intention about an identity, and the approval page is where a widened list gets one tenant approving another's"},
			{"the auth-off box reads its own", GlobalOwner, []string{"g-s1"},
				"with auth off every spec on the box is owned by GlobalOwner, so a clause tightened to exclude the empty string hides the specs the operator is meant to approve"},
			{"an owner with no specs reads an empty list", "carol", nil,
				"an owner id is the whole input, so one that has written nothing must answer nothing however many rows the table holds"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := ids(tc.owner); !slices.Equal(got, tc.want) {
					t.Fatalf("ListSASpecs(%q) = %v, want %v; %s", tc.owner, got, tc.want, tc.why)
				}
			})
		}
	})
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryListOwnerScope(t *testing.T) {
	runListOwnerScope(t, NewMemory())
}
