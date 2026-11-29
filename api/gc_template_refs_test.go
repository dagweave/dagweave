// The template GC reads the owner's whole reverse index once. That is only safe if it
// answers the same as asking UsedBy once per install record, for every record. The failure
// directions are not symmetric: a name missing from the set is a cluster WorkflowTemplate
// deleted while a workflow still submits against it, and an extra name is an inert object
// left resident. Both are pinned below.
package api

import (
	"testing"

	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// referencedByAskingPerRecord asks UsedBy once per install record and keeps the record
// when the list is not empty. It is the oracle for the differential test, independent of
// the real implementation.
func referencedByAskingPerRecord(t *testing.T, st *store.Memory, owner string, records []store.InstalledTemplate) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, it := range records {
		users, err := st.UsedBy(owner, it.WFTName)
		if err != nil {
			t.Fatalf("UsedBy(%q, %q): %v", owner, it.WFTName, err)
		}
		if len(users) > 0 {
			out[it.WFTName] = true
		}
	}
	return out
}

// The two guards agree on a corpus built to disagree: names referenced by one owner only,
// by the other only, by both, by several of one owner's workflows, and by nobody, with
// every name installed under both owners.
func TestReferencedNamesMatchTheUsedByLoopTheyReplaced(t *testing.T) {
	st := store.NewMemory()
	const owner, other = "acme", "globex"

	names := []string{
		"backing-both-v1", "backing-acme-v1", "backing-globex-v1",
		"backing-nobody-v1", "backing-twice-v1", "backing-old-v1", "backing-old-v2",
	}
	// Both owners install every name on four targets, so the records say nothing about
	// references.
	for _, o := range []string{owner, other} {
		for _, n := range names {
			for _, inst := range []string{"inst-1", "inst-2"} {
				for _, ns := range []string{"argo", "argo-staging"} {
					if err := st.RecordTemplateInstall(o, inst, ns, n, "hash-"+n, false); err != nil {
						t.Fatalf("RecordTemplateInstall %s/%s: %v", o, n, err)
					}
				}
			}
		}
	}

	for _, r := range []struct {
		workflow string
		owner    string
		names    []string
	}{
		{"wf-a1", owner, []string{"backing-both-v1", "backing-acme-v1"}},
		{"wf-a2", owner, []string{"backing-twice-v1", "backing-old-v2"}},
		{"wf-a3", owner, []string{"backing-twice-v1"}},
		{"wf-g1", other, []string{"backing-both-v1", "backing-globex-v1"}},
		{"wf-g2", other, []string{"backing-acme-v1"}},
	} {
		if err := st.RecordRefs(r.workflow, r.owner, r.names); err != nil {
			t.Fatalf("RecordRefs %s: %v", r.workflow, err)
		}
	}

	for _, o := range []string{owner, other} {
		records, err := st.ListInstalledTemplates(o)
		if err != nil {
			t.Fatalf("ListInstalledTemplates(%q): %v", o, err)
		}
		want := referencedByAskingPerRecord(t, st, o, records)
		if len(want) == 0 {
			t.Fatalf("the oracle found nothing referenced for %q, so the comparison below holds for a guard that keeps nothing", o)
		}

		list, err := st.ListReferencedTemplateNames(o)
		if err != nil {
			t.Fatalf("ListReferencedTemplateNames(%q): %v", o, err)
		}
		got := map[string]bool{}
		for _, n := range list {
			got[n] = true
		}

		for _, it := range records {
			if want[it.WFTName] && !got[it.WFTName] {
				t.Fatalf("the set dropped %q, which the UsedBy loop kept for %q; the GC now believes nothing uses that template and deletes the cluster object a workflow still submits against", it.WFTName, o)
			}
			if !want[it.WFTName] && got[it.WFTName] {
				t.Fatalf("the set added %q, which the UsedBy loop did not keep for %q; the GC now spares a template nothing references and it stays resident on the cluster forever", it.WFTName, o)
			}
		}
	}

	// One read answers for every record.
	records, err := st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	list, err := st.ListReferencedTemplateNames(owner)
	if err != nil {
		t.Fatalf("ListReferencedTemplateNames: %v", err)
	}
	if len(list) >= len(records) {
		t.Fatalf("%d referenced names off %d install records; the fixture cannot tell one read from one read per record", len(list), len(records))
	}
}

// One sweep over install records on a quiet target that differ only in who references
// them, asserting the exact set left behind and the exact deletes enqueued. It asserts on
// deleted objects, not set membership, since that is how a failure would reach a user.
func TestGCKeepsExactlyTheTemplatesAWorkflowReferences(t *testing.T) {
	const owner, other = "acme", "globex"
	const inst, ns = "inst-1", "argo"

	cases := []struct {
		base  string
		hash  string
		spare bool
		why   string
	}{
		{"backing-used", "h1", true, "one of the owner's workflows references it"},
		{"backing-shared", "h2", true, "two of the owner's workflows reference it, and one read has to see both"},
		{"backing-pair", "h3", true, "it is the second name on a workflow that references two"},
		{"backing-idle", "h4", false, "no workflow of any tenant references it"},
		{"backing-theirs", "h5", false, "only the other tenant's workflow references it, and a ref count is per owner"},
		{"backing-old", "h6", false, "the workflow that used it was edited onto v2"},
		{"backing-old", "h7", true, "it is the version the edited workflow now references"},
	}

	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Templates: st}
	connID, _ := enrolledOwnedConnector(t, st, owner)
	if err := st.TouchHeartbeat(connID, "v1",
		[]store.ServedInstance{{ArgoInstanceID: inst, Namespace: ns, Healthy: true}}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}

	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n")
	minted := make([]string, len(cases))
	for i, c := range cases {
		name, _, err := st.ResolveOrMint(owner, c.base, c.hash, body, nil)
		if err != nil {
			t.Fatalf("ResolveOrMint %s/%s: %v", c.base, c.hash, err)
		}
		minted[i] = name
		if err := st.RecordTemplateInstall(owner, inst, ns, name, c.hash, false); err != nil {
			t.Fatalf("RecordTemplateInstall %s: %v", name, err)
		}
	}

	for _, r := range []struct {
		workflow string
		owner    string
		names    []string
	}{
		{"wf-1", owner, []string{minted[0], minted[2]}},
		{"wf-2", owner, []string{minted[1]}},
		{"wf-3", owner, []string{minted[1], minted[6]}},
		{"wf-4", other, []string{minted[4]}},
	} {
		if err := st.RecordRefs(r.workflow, r.owner, r.names); err != nil {
			t.Fatalf("RecordRefs %s: %v", r.workflow, err)
		}
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	left := map[string]bool{}
	records, err := st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	for _, it := range records {
		left[it.WFTName] = true
	}
	for i, c := range cases {
		if c.spare && !left[minted[i]] {
			t.Fatalf("GC deleted the WorkflowTemplate installed as %s, which it must keep: %s", minted[i], c.why)
		}
		if !c.spare && left[minted[i]] {
			t.Fatalf("GC kept the WorkflowTemplate installed as %s, which it must reclaim: %s", minted[i], c.why)
		}
	}

	// The deletes went out too, so the records above did not just fall off a nil registry.
	deleted := map[string]bool{}
	for _, cmd := range s.Dispatcher.drain(connID) {
		del := cmd.GetDeleteResource()
		if del == nil {
			t.Fatalf("GC enqueued a %T, want DeleteResource", cmd.GetPayload())
		}
		deleted[deletedObjectName(t, del.GetManifestYaml())] = true
	}
	for i, c := range cases {
		if c.spare == deleted[minted[i]] {
			t.Fatalf("GC enqueued deleted=%v for %s, want %v: %s", deleted[minted[i]], minted[i], !c.spare, c.why)
		}
	}
}

// deletedObjectName reads metadata.name off a delete's manifest, which is the minted
// name the install gave the cluster object.
func deletedObjectName(t *testing.T, manifest []byte) string {
	t.Helper()
	var doc struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("parse delete manifest %q: %v", manifest, err)
	}
	if doc.Metadata.Name == "" {
		t.Fatalf("delete manifest carries no metadata.name: %s", manifest)
	}
	return doc.Metadata.Name
}
