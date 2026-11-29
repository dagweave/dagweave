// gcInstalledTemplates skips a record whose target no connector currently serves, because
// there is nobody to deliver the DeleteResource to and dropping the record would orphan
// the cluster object. This guard also decides how large the resident install set gets: a
// record it holds back is re-examined by every later sweep.
package api

import (
	"fmt"
	"sort"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A record as the assertions name it: which target it sits on and what it is called.
type installKey struct {
	inst, ns, name string
}

func (k installKey) String() string { return fmt.Sprintf("%s/%s %s", k.inst, k.ns, k.name) }

func sortedInstalls(in map[installKey]bool) []string {
	out := make([]string, 0, len(in))
	for k := range in {
		out = append(out, k.String())
	}
	sort.Strings(out)
	return out
}

// One sweep over six install records on three targets, two of which a connector
// serves and one of which nothing does. It asserts the exact records left standing
// and the exact deletes enqueued, keyed on the target as well as the name, because
// the guard is per target and a name can sit on both sides of it.
func TestGCLeavesTheRecordsNoConnectorCanReach(t *testing.T) {
	const owner = "acme"
	served := [][2]string{{"inst-1", "argo"}, {"inst-1", "argo-staging"}}
	const unreachInst, unreachNS = "inst-2", "argo"

	cases := []struct {
		base       string
		inst, ns   string
		referenced bool
		vetted     bool
		spare      bool
		why        string
	}{
		{"reach-idle", "inst-1", "argo", false, false, false,
			"nothing references it and a connector serves its target"},
		{"unreach-idle", unreachInst, unreachNS, false, false, true,
			"no connector serves its target, so there is nobody to deliver the delete to"},
		{"spans", "inst-1", "argo", false, false, false,
			"the copy on a served target is reclaimable however the other copy is treated"},
		{"spans", unreachInst, unreachNS, false, false, true,
			"the same name on an unserved target, which the per-target guard has to keep"},
		{"reach-used", "inst-1", "argo", true, false, true,
			"one of the owner's workflows references it"},
		{"reach-vetted", "inst-1", "argo-staging", false, true, true,
			"it is a user-vetted template, protected wherever it sits"},
	}

	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Templates: st}
	connID, _ := enrolledOwnedConnector(t, st, owner)
	instances := make([]store.ServedInstance, 0, len(served))
	for _, tg := range served {
		instances = append(instances, store.ServedInstance{ArgoInstanceID: tg[0], Namespace: tg[1], Healthy: true})
	}
	if err := st.TouchHeartbeat(connID, "v1", instances, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}

	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n")
	minted := map[string]string{}
	wantLeft := map[installKey]bool{}
	wantDeleted := map[installKey]bool{}
	why := map[installKey]string{}
	for i, c := range cases {
		name, ok := minted[c.base]
		if !ok {
			var err error
			name, _, err = st.ResolveOrMint(owner, c.base, "h-"+c.base, body, nil)
			if err != nil {
				t.Fatalf("ResolveOrMint %s: %v", c.base, err)
			}
			minted[c.base] = name
		}
		if err := st.RecordTemplateInstall(owner, c.inst, c.ns, name, "h-"+c.base, false); err != nil {
			t.Fatalf("RecordTemplateInstall %s: %v", name, err)
		}
		if c.referenced {
			if err := st.RecordRefs(fmt.Sprintf("wf-%d", i), owner, []string{name}); err != nil {
				t.Fatalf("RecordRefs: %v", err)
			}
		}
		if c.vetted {
			if err := st.SetVetted(owner, name, true); err != nil {
				t.Fatalf("SetVetted %s: %v", name, err)
			}
		}
		k := installKey{c.inst, c.ns, name}
		why[k] = c.why
		if c.spare {
			wantLeft[k] = true
		} else {
			wantDeleted[k] = true
		}
	}

	// Fatal and ahead of the sweep: without a name on both sides, a guard that reads the name agrees anyway.
	straddles := false
	for _, name := range minted {
		if wantLeft[installKey{unreachInst, unreachNS, name}] && wantDeleted[installKey{"inst-1", "argo", name}] {
			straddles = true
		}
	}
	if !straddles {
		t.Fatal("no name in the fixture is installed on both a served and an unserved target; a guard that keys on the name rather than the target agrees with everything below")
	}
	if len(wantDeleted) == 0 || len(wantLeft) == 0 {
		t.Fatalf("the fixture expects %d deletes and %d survivors; one of the two directions is untested", len(wantDeleted), len(wantLeft))
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	records, err := st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	gotLeft := map[installKey]bool{}
	for _, it := range records {
		gotLeft[installKey{it.ArgoInstanceID, it.Namespace, it.WFTName}] = true
	}
	for k := range wantLeft {
		if !gotLeft[k] {
			t.Fatalf("GC dropped the install record %s, which it must keep: %s", k, why[k])
		}
	}
	for k := range wantDeleted {
		if gotLeft[k] {
			t.Fatalf("GC kept the install record %s, which it must reclaim: %s", k, why[k])
		}
	}
	if len(gotLeft) != len(wantLeft) {
		t.Fatalf("GC left %v, want exactly %v", sortedInstalls(gotLeft), sortedInstalls(wantLeft))
	}

	gotDeleted := map[installKey]bool{}
	for _, cmd := range s.Dispatcher.drain(connID) {
		del := cmd.GetDeleteResource()
		if del == nil {
			t.Fatalf("GC enqueued a %T, want DeleteResource", cmd.GetPayload())
		}
		gotDeleted[installKey{
			del.GetTarget().GetArgoInstanceId(),
			del.GetTarget().GetNamespace(),
			deletedObjectName(t, del.GetManifestYaml()),
		}] = true
	}
	for k := range wantDeleted {
		if !gotDeleted[k] {
			t.Fatalf("GC enqueued no delete for %s, which it must reclaim: %s", k, why[k])
		}
	}
	for k := range gotDeleted {
		if !wantDeleted[k] {
			t.Fatalf("GC enqueued a delete for %s, which it must not: %s; a delete aimed at a target no connector serves reaches nobody and the record is dropped anyway", k, why[k])
		}
	}
}
