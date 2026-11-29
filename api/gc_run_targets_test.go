// The template GC reads the distinct combinations of four run scalars. That is only safe
// if it gives the same set as folding those scalars off every run. The failure directions
// differ: a target missing from the set is a WorkflowTemplate deleted while a run is still
// submitting against it, and an extra target is a leaked object that costs nothing. Both
// are pinned below.
package api

import (
	"fmt"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// targetsByScanningEveryRun reads four fields off every run with the same predicate. It is
// the oracle for the differential test: an independent implementation the real one must
// agree with.
func targetsByScanningEveryRun(t *testing.T, st *store.Memory, owner string) map[runTarget]bool {
	t.Helper()
	runs, err := st.ListRuns(owner)
	if err != nil {
		t.Fatalf("ListRuns(%q): %v", owner, err)
	}
	out := map[runTarget]bool{}
	for _, r := range runs {
		if r.Adopted || isTerminalRunPhase(r.Phase) {
			continue
		}
		out[runTarget{argoInstanceID: r.ArgoInstanceID, namespace: r.ArgoNamespace}] = true
	}
	return out
}

// The two folds agree on a corpus built to disagree: duplicated rows, every phase the
// connector reports and some it spells its own way, both populations, several targets per
// instance, and a second owner on the same target names.
func TestActiveRunTargetsMatchTheScanTheyReplaced(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Templates: st}
	const owner, other = "acme", "globex"

	phases := []string{
		"PENDING", "RUNNING", "SUCCEEDED", "FAILED", "ERROR", store.PhaseQueued,
		// The fold upper-cases and trims, so these four are terminal too.
		"Succeeded", "failed", " ERROR ", "\tSucceeded\n",
		// Not terminal by any reading, and the empty one is a run that has not reported.
		"", "Omitted", "SUCCEEDED_LATER", "unknown",
	}
	instances := []string{"inst-1", "inst-2"}
	namespaces := []string{"argo", "argo-staging"}

	n := 0
	for _, o := range []string{owner, other} {
		for _, inst := range instances {
			for _, ns := range namespaces {
				for _, ph := range phases {
					for _, adopted := range []bool{false, true} {
						// Three copies of every row, so a fold that lost duplicates would still pass.
						for copies := 0; copies < 3; copies++ {
							n++
							if _, err := st.CreateRun(store.Run{
								OwnerID:        o,
								ConnectorID:    "conn-1",
								ArgoUID:        fmt.Sprintf("uid-%d", n),
								ArgoInstanceID: inst,
								ArgoNamespace:  ns,
								Phase:          ph,
								Adopted:        adopted,
							}); err != nil {
								t.Fatalf("CreateRun %d: %v", n, err)
							}
						}
					}
				}
			}
		}
	}
	// A queued run has no cluster identity at all, and the empty target is a target.
	if _, err := st.CreateRun(store.Run{OwnerID: owner, ArgoUID: "uid-queued", Phase: store.PhaseQueued}); err != nil {
		t.Fatalf("CreateRun queued: %v", err)
	}
	// Every target above holds both populations, so confusing them agrees with the oracle everywhere.
	for _, only := range []struct {
		instance string
		phase    string
		adopted  bool
	}{
		{"inst-adopted-only", "RUNNING", true},
		{"inst-terminal-only", "SUCCEEDED", false},
		{"inst-live-only", "PENDING", false},
	} {
		for copies := 0; copies < 3; copies++ {
			n++
			if _, err := st.CreateRun(store.Run{
				OwnerID:        owner,
				ArgoUID:        fmt.Sprintf("uid-%d", n),
				ArgoInstanceID: only.instance,
				ArgoNamespace:  "argo",
				Phase:          only.phase,
				Adopted:        only.adopted,
			}); err != nil {
				t.Fatalf("CreateRun %s: %v", only.instance, err)
			}
		}
	}

	for _, o := range []string{owner, other} {
		want := targetsByScanningEveryRun(t, st, o)
		if len(want) == 0 {
			t.Fatalf("the oracle found no active targets for %q, so the comparison below holds for a fold that returns nothing", o)
		}
		got, err := s.activeRunTargets(o)
		if err != nil {
			t.Fatalf("activeRunTargets(%q): %v", o, err)
		}
		for target := range want {
			if !got[target] {
				t.Fatalf("activeRunTargets(%q) dropped %+v, which the scan over every run kept; the GC now believes that target is idle and deletes the WorkflowTemplates a live run there still needs", o, target)
			}
		}
		for target := range got {
			if !want[target] {
				t.Fatalf("activeRunTargets(%q) added %+v, which the scan over every run did not; the GC now spares templates nothing is using and they stay resident on the cluster forever", o, target)
			}
		}
	}

	// The answer is far smaller than the corpus.
	locations, err := st.ListRunLocations(owner)
	if err != nil {
		t.Fatalf("ListRunLocations: %v", err)
	}
	rows, err := st.ListRuns(owner)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(locations) >= len(rows) {
		t.Fatalf("%d locations off %d rows; the sweep still costs as much as the run history", len(locations), len(rows))
	}
}

// gcFixture installs one backing WorkflowTemplate per target, all of them served
// by one connector so every install has somewhere to route a delete.
type gcFixture struct {
	st     *store.Memory
	s      *Server
	connID string
}

func newGCFixture(t *testing.T, owner string, instances ...string) *gcFixture {
	t.Helper()
	st := store.NewMemory()
	f := &gcFixture{st: st}
	f.s = &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Templates: st}

	connID, _ := enrolledOwnedConnector(t, st, owner)
	served := make([]store.ServedInstance, 0, len(instances))
	for _, inst := range instances {
		served = append(served, store.ServedInstance{ArgoInstanceID: inst, Namespace: "argo", Healthy: true})
	}
	if err := st.TouchHeartbeat(connID, "v1", served, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	f.connID = connID

	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n")
	for _, inst := range instances {
		hash := "hash-" + inst
		name, _, err := st.ResolveOrMint(owner, "backing-"+inst, hash, body, nil)
		if err != nil {
			t.Fatalf("ResolveOrMint %s: %v", inst, err)
		}
		if err := st.RecordTemplateInstall(owner, inst, "argo", name, hash, false); err != nil {
			t.Fatalf("RecordTemplateInstall %s: %v", inst, err)
		}
	}
	return f
}

// One sweep over six targets that differ only in what is running on them, asserting
// the exact set of install records left behind. A LIMIT or a filter that lost a
// location shows up here as a record that is gone, which is the object deleted.
func TestGCKeepsExactlyTheTargetsWithLiveRuns(t *testing.T) {
	const owner, other = "acme", "globex"

	cases := []struct {
		instance string
		spare    bool
		why      string
		runs     []store.Run
	}{
		{"inst-live", true, "a PENDING run is still submitting against the template", []store.Run{
			{OwnerID: owner, Phase: "PENDING"},
			{OwnerID: owner, Phase: "SUCCEEDED"},
		}},
		{"inst-done", false, "every run on it has reached a terminal phase", []store.Run{
			{OwnerID: owner, Phase: "SUCCEEDED"},
			{OwnerID: owner, Phase: "FAILED"},
			{OwnerID: owner, Phase: "ERROR"},
		}},
		{"inst-adopted", false, "an adopted run is somebody else's Workflow, not work dagweave sent", []store.Run{
			{OwnerID: owner, Phase: "RUNNING", Adopted: true},
		}},
		{"inst-tenant", false, "the live run there belongs to another tenant", []store.Run{
			{OwnerID: other, Phase: "RUNNING"},
		}},
		{"inst-cased", true, "the connector spelt a live phase its own way", []store.Run{
			{OwnerID: owner, Phase: "Running"},
		}},
		{"inst-unknown", true, "a phase this build does not recognise is read as live, so GC errs toward keeping", []store.Run{
			{OwnerID: owner, Phase: "Omitted"},
		}},
		{"inst-quiet", false, "nothing ever ran there", nil},
	}

	instances := make([]string, 0, len(cases))
	for _, c := range cases {
		instances = append(instances, c.instance)
	}
	f := newGCFixture(t, owner, instances...)

	n := 0
	for _, c := range cases {
		for _, r := range c.runs {
			n++
			r.ConnectorID, r.ArgoInstanceID, r.ArgoNamespace = f.connID, c.instance, "argo"
			r.ArgoUID = fmt.Sprintf("uid-%d", n)
			if _, err := f.st.CreateRun(r); err != nil {
				t.Fatalf("CreateRun on %s: %v", c.instance, err)
			}
		}
	}

	if err := f.s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	left := map[string]bool{}
	records, err := f.st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	for _, it := range records {
		left[it.ArgoInstanceID] = true
	}
	for _, c := range cases {
		if c.spare && !left[c.instance] {
			t.Fatalf("GC deleted the WorkflowTemplate installed on %s, which it must keep: %s", c.instance, c.why)
		}
		if !c.spare && left[c.instance] {
			t.Fatalf("GC kept the WorkflowTemplate installed on %s, which it must reclaim: %s", c.instance, c.why)
		}
	}

	// The deletes went out too, so the records above did not just fall off a nil registry.
	deleted := map[string]bool{}
	for _, cmd := range f.s.Dispatcher.drain(f.connID) {
		del := cmd.GetDeleteResource()
		if del == nil {
			t.Fatalf("GC enqueued a %T, want DeleteResource", cmd.GetPayload())
		}
		deleted[del.GetTarget().GetArgoInstanceId()] = true
	}
	for _, c := range cases {
		if c.spare == deleted[c.instance] {
			t.Fatalf("GC enqueued deleted=%v for %s, want %v: %s", deleted[c.instance], c.instance, !c.spare, c.why)
		}
	}
}
