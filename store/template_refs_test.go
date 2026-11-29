// One table over the distinct WFT names an owner's workflows reference, driven over
// both stores. The template GC reads this once instead of asking UsedBy per install
// record, so the failure that matters is a name the set does not contain: the GC
// then believes nothing uses that template and deletes the cluster object a workflow
// still submits against. A name too many only leaks an inert object, so the
// expectations are exact rather than a subset, and the premise ahead of them fails
// if the fixture stops being able to tell a deduplicated owner-scoped answer from a
// raw table scan.
package store

import (
	"reflect"
	"testing"
)

// The fixture is 8 (workflow, name) pairs for alice over 5 distinct names, plus
// mallory's two. Both single-owner populations are present: tpl-mallory-v1 is
// referenced only by mallory and tpl-two-v1 only by alice, so dropping the owner
// predicate cannot agree with the expectations below.
func runReferencedTemplateNames(t *testing.T, s TemplateStore) {
	t.Helper()
	const owner, other = "alice", "mallory"
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\n")

	// Every name but tpl-orphan-v1 and the empty one gets a registry row behind it.
	for _, m := range []struct {
		owner, base, hash string
	}{
		{owner, "tpl-one", "h1"},
		{owner, "tpl-one", "h2"},
		{owner, "tpl-shared", "h3"},
		{owner, "tpl-two", "h4"},
		{owner, "tpl-gone", "h5"},
		{other, "tpl-shared", "h6"},
		{other, "tpl-mallory", "h7"},
	} {
		if _, _, err := s.ResolveOrMint(m.owner, m.base, m.hash, body, nil); err != nil {
			t.Fatalf("ResolveOrMint %s/%s: %v", m.owner, m.base, err)
		}
	}

	refs := []struct {
		workflow string
		owner    string
		names    []string
	}{
		// Two names on one workflow: a fold that stopped at the first loses tpl-shared-v1.
		{"wf-1", owner, []string{"tpl-one-v2", "tpl-shared-v1"}},
		// tpl-one-v2 again from a second workflow, which is what the DISTINCT is for.
		{"wf-2", owner, []string{"tpl-one-v2", "tpl-two-v1"}},
		// The other owner, on a name alice also holds and one only they do.
		{"wf-3", other, []string{"tpl-shared-v1", "tpl-mallory-v1"}},
		// A referenced name the registry holds no row for, which is a legal ref.
		{"wf-4", owner, []string{"tpl-orphan-v1"}},
		// An unnamed reference is still a reference.
		{"wf-5", owner, []string{""}},
	}
	pairs := 0
	for _, r := range refs {
		if err := s.RecordRefs(r.workflow, r.owner, r.names); err != nil {
			t.Fatalf("RecordRefs %s: %v", r.workflow, err)
		}
		if r.owner == owner {
			pairs += len(r.names)
		}
	}
	// Recorded then replaced: tpl-gone-v1 keeps its registry row and loses its reference.
	if err := s.RecordRefs("wf-6", owner, []string{"tpl-gone-v1"}); err != nil {
		t.Fatalf("RecordRefs wf-6: %v", err)
	}
	if err := s.RecordRefs("wf-6", owner, nil); err != nil {
		t.Fatalf("RecordRefs wf-6 (cleared): %v", err)
	}

	want := []string{"", "tpl-one-v2", "tpl-orphan-v1", "tpl-shared-v1", "tpl-two-v1"}

	// Fatal and ahead of the assertions: one pair per name and a store that dedupes nothing passes them all.
	if pairs <= len(want) {
		t.Fatalf("the fixture recorded %d (workflow, name) pairs for %s over %d distinct names; nothing below can tell a DISTINCT from a table scan", pairs, owner, len(want))
	}

	got, err := s.ListReferencedTemplateNames(owner)
	if err != nil {
		t.Fatalf("ListReferencedTemplateNames(%q): %v", owner, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListReferencedTemplateNames(%q) =\n  %q\nwant\n  %q\nthe GC reclaims a template whose name is missing here, so a dropped name is a cluster WorkflowTemplate deleted while a workflow still references it",
			owner, got, want)
	}

	theirs, err := s.ListReferencedTemplateNames(other)
	if err != nil {
		t.Fatalf("ListReferencedTemplateNames(%q): %v", other, err)
	}
	wantTheirs := []string{"tpl-mallory-v1", "tpl-shared-v1"}
	if !reflect.DeepEqual(theirs, wantTheirs) {
		t.Fatalf("ListReferencedTemplateNames(%q) = %q, want %q; one tenant's workflows must not decide what another tenant's GC keeps", other, theirs, wantTheirs)
	}

	// An owner who references nothing gets an empty set, not every name in the table.
	none, err := s.ListReferencedTemplateNames("nobody")
	if err != nil || len(none) != 0 {
		t.Fatalf("ListReferencedTemplateNames(\"nobody\") = %q, %v; want no names and no error", none, err)
	}

	// The whole-set read has to agree with the per-name one, name by name.
	probes := append(append([]string{}, want...), "tpl-one-v1", "tpl-gone-v1", "tpl-mallory-v1")
	for _, name := range probes {
		users, err := s.UsedBy(owner, name)
		if err != nil {
			t.Fatalf("UsedBy(%q, %q): %v", owner, name, err)
		}
		inSet := false
		for _, n := range got {
			if n == name {
				inSet = true
			}
		}
		if inSet != (len(users) > 0) {
			t.Fatalf("the set says referenced=%v for %q but UsedBy(%q, %q) returned %q; the two guards disagree, so the GC now decides differently from the one it replaced",
				inSet, name, owner, name, users)
		}
	}
}

// The memory half of the table, in `go test ./store/` with no tag.
func TestMemoryReferencedTemplateNames(t *testing.T) {
	runReferencedTemplateNames(t, NewMemory())
}
