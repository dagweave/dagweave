// Eligibility: which of the connected clusters could actually run this run, as
// opposed to which are up and have room. Both dimensions covered here are read off
// what the connector reports about a served instance, so a run held for an hour
// gets the same answer as one submitted a second ago.
package api

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// serving enrols a cluster whose connector reports one instance verbatim, so a
// test can say what it found on the cluster and not only whether it is reachable.
func (h *placeHarness) serving(t *testing.T, name string, si store.ServedInstance) string {
	t.Helper()
	id := h.cluster(t, name, si.Healthy)
	if err := h.store.TouchHeartbeat(id, "v1", []store.ServedInstance{si}, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	return id
}

// workflowIR stores hello-world with edit applied to its IR and returns the id. It
// goes through the store rather than the save endpoint so a test can say what the
// definition contains without also satisfying every gate on the way in.
func (h *placeHarness) workflowIR(t *testing.T, edit func(map[string]any)) string {
	t.Helper()
	raw, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	var wf map[string]any
	if err := json.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	edit(wf)
	body, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	id, err := h.store.Create(body, "needs-something", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	return id
}

// needsArgo41 is the settings block both version tests run against: one Argo 4.1
// field, set at the workflow level.
func needsArgo41(wf map[string]any) {
	wf["settings"] = map[string]any{"podResources": map[string]any{"cpuRequest": "100m"}}
}

// A resource claim is as much a 4.1 field as the budget beside it, and a 4.0 API
// server drops it just as silently, so the pod starts with no device at all.
// The walk is generic, so a claim on a step counts the same as one on the spec.
func TestResourceClaimsAskForArgo41(t *testing.T) {
	cases := map[string]string{
		"workflow level": `{"settings":{"resourceClaims":[{"name":"accelerator","resourceClaimName":"shared"}]},"nodes":[],"edges":[]}`,
		"step level":     `{"nodes":[{"advanced":{"resourceClaims":[{"name":"accelerator","resourceClaimName":"shared"}]}}],"edges":[]}`,
	}
	for name, irJSON := range cases {
		needs := irNeeds([]byte(irJSON))
		if !needs.argo41 {
			t.Errorf("%s resourceClaims did not ask for Argo 4.1, so the run may land on a controller that drops it", name)
		}
		// The API server is the second gate, and it is a separate ask from Argo's.
		if !needs.dra {
			t.Errorf("%s resourceClaims did not ask for resource.k8s.io, so the run may land where the claim cannot exist", name)
		}
	}
	if needs := irNeeds([]byte(`{"settings":{"resourceClaims":[]},"nodes":[],"edges":[]}`)); needs.argo41 || needs.dra {
		t.Error("an empty claim list asked for something, which would refuse clusters over nothing")
	}
}

// TestRunNeedingArgo41IsRefusedByAnOlderController: a workflow that sets
// spec.podResources does not go to a 4.0 controller. A 4.0 API server takes the
// field and drops it, so the run starts and the budget it asked for never reaches
// the pod, which nobody can see from the run view.
//
// Both refused clusters are refused over a version that was read: one reports 4.0.3,
// the other is the pre-metric bound (a controller answered and served no version
// metric, so it predates v3.6.0).
//
// Delete the argo41 arm of needsBlocked and this fails on the submit landing on
// old, which is first choice.
func TestRunNeedingArgo41IsRefusedByAnOlderController(t *testing.T) {
	h := newPlaceHarness(t, 2)
	old := h.serving(t, "old", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersion: "v4.0.3", ArgoVersionSource: "controller-metric",
	})
	ancient := h.serving(t, "ancient", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersionSource: store.ArgoVersionPreMetric,
	})
	current := h.serving(t, "current", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersion: "v4.1.0", ArgoVersionSource: "controller-metric",
	})

	h.wfID = h.workflowIR(t, needsArgo41)
	runID := h.runRanked(t, target(old), target(ancient), target(current))

	for _, c := range []struct{ name, id string }{{"old", old}, {"ancient", ancient}} {
		if got := len(h.submits(c.id)); got != 0 {
			t.Fatalf("%s runs Argo below 4.1 and took %d submits, want 0", c.name, got)
		}
	}
	if got := len(h.submits(current)); got != 1 {
		t.Fatalf("current runs 4.1 and took %d submits, want 1", got)
	}
	p := store.DecodePlacement(h.run(t, runID).Placement)
	if len(p.Skipped) != 2 {
		t.Fatalf("skipped %+v, want old and ancient", p.Skipped)
	}
	for _, sk := range p.Skipped {
		if sk.Reason != clusterArgoTooOld {
			t.Fatalf("%s was skipped for %q, want %q", sk.ConnectorID, sk.Reason, clusterArgoTooOld)
		}
	}
}

// needsDevice is the settings block the DRA tests run against: one device claim,
// which needs Argo 4.1 to carry the field and an API server serving
// resource.k8s.io to hold what the field names.
func needsDevice(wf map[string]any) {
	wf["settings"] = map[string]any{
		"resourceClaims": []any{
			map[string]any{"name": "accelerator", "resourceClaimName": "shared"},
		},
	}
}

// draInstance is a healthy 4.1 instance reporting one DRA answer. Argo is 4.1 on
// every one of them, so what separates them is resource.k8s.io and nothing else.
func draInstance(state, version, kube string) store.ServedInstance {
	return store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoVersion: "v4.1.0", ArgoVersionSource: "controller-metric",
		KubernetesVersion: kube, DRAAPIState: state, DRAAPIVersion: version,
	}
}

// TestDeviceClaimIsRefusedOnlyWhereTheGroupIsReportedAbsent: a run that claims a
// device is kept off a cluster whose API server serves no resource.k8s.io, where
// nothing can create the ResourceClaim the pod names and the pod would run with
// no device at all. Argo 4.1 on a cluster without the group is not eligible.
//
// The other two clusters are the ones a version test would get wrong, and both
// have to stay eligible. `gated` runs Kubernetes 1.31, where the gate is off by
// default, and reports the group served anyway: an operator turned it on, and its
// claims work. 1.31 carries no v1 of the group, so what it serves is the beta.
// `beta` serves v1beta1 on 1.34. Argo calls no version of the group at all, so
// refusing either cluster would take a working setup off the picker.
//
// Delete the dra arm of needsBlocked and this fails on the submit landing on
// absent, which is first choice.
func TestDeviceClaimIsRefusedOnlyWhereTheGroupIsReportedAbsent(t *testing.T) {
	h := newPlaceHarness(t, 2)
	absent := h.serving(t, "absent", draInstance(store.DRAAbsent, "", "v1.34.1"))
	beta := h.serving(t, "beta", draInstance(store.DRAServed, "v1beta1", "v1.34.1"))
	gated := h.serving(t, "gated", draInstance(store.DRAServed, "v1beta1", "v1.31.4"))

	h.wfID = h.workflowIR(t, needsDevice)
	runID := h.runRanked(t, target(absent), target(beta), target(gated))

	if got := len(h.submits(absent)); got != 0 {
		t.Fatalf("a cluster serving no resource.k8s.io took %d submits, want 0", got)
	}
	if got := len(h.submits(beta)); got != 1 {
		t.Fatalf("the beta-only cluster took %d submits, want 1: a warning is not a refusal", got)
	}
	p := store.DecodePlacement(h.run(t, runID).Placement)
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != clusterNoDRA {
		t.Fatalf("skipped %+v, want absent for %q", p.Skipped, clusterNoDRA)
	}

	// The picker has to agree, and in particular has to keep offering the pre-1.34
	// cluster whose operator turned the gate on.
	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)
	byID := map[string]runClusterOption{}
	for _, o := range view.Clusters {
		byID[o.ConnectorID] = o
	}
	if o := byID[absent]; o.Available || o.Reason != clusterNoDRA {
		t.Fatalf("absent offered as %+v, want unavailable with a reason", o)
	}
	for _, c := range []struct{ name, id string }{{"beta", beta}, {"gated", gated}} {
		if o := byID[c.id]; !o.Available || o.Reason != "" {
			t.Fatalf("%s offered as %+v, want available", c.name, o)
		}
	}
}

// TestClusterSilentAboutTheDRAAPIIsNotRefused: a connector too old to read
// discovery says nothing about resource.k8s.io, and saying nothing is not the group
// being off. The cluster here runs Kubernetes 1.31, so anything that reached for
// the version instead of the reported state would refuse it, even when its operator
// has the gate on and its claims work.
//
// It cannot pass by accident: the workflow really does claim a device and
// needsOf is asked to confirm it first, the quiet cluster is the only one ranked so
// there is nowhere else to land, the team has a slot free so the queue is not what
// holds it, and what is asserted is that the submit went out.
func TestClusterSilentAboutTheDRAAPIIsNotRefused(t *testing.T) {
	h := newPlaceHarness(t, 2)
	quiet := h.serving(t, "quiet", draInstance("", "", "v1.31.4"))

	h.wfID = h.workflowIR(t, needsDevice)
	if needs := h.srv.needsOf(store.Run{OwnerID: store.GlobalOwner, WorkflowID: h.wfID}); !needs.dra {
		t.Fatal("the workflow under test claims no device, so passing would prove nothing")
	}

	runID := h.runRanked(t, target(quiet))

	if got := len(h.submits(quiet)); got != 1 {
		t.Fatalf("quiet took %d submits, want 1", got)
	}
	run := h.run(t, runID)
	if run.Phase == store.PhaseQueued {
		t.Fatal("the run is waiting on a cluster that reported nothing about DRA, which is evidence of nothing")
	}
	if p := store.DecodePlacement(run.Placement); len(p.Skipped) != 0 {
		t.Fatalf("quiet was skipped for %+v, want no reason at all", p.Skipped)
	}
}

// TestClusterReportingNoArgoVersionIsNotRefused: nothing reported is not an old
// cluster. A connector too old to read a version, or one whose controller never
// gave it a number, must not have its cluster taken off the picker for a
// workflow that happens to use a 4.1 field.
//
// The workflow really does need 4.1 and needsOf is asked to confirm it first. The
// quiet cluster is the only one ranked, so the run cannot land elsewhere and pass by
// accident. The team has a slot free, so the queue is not what holds it. What is
// asserted is that the run went out, not just that it carries no reason. Read a
// silent version as ineligible and the run sits at QUEUED with a skip against it.
func TestClusterReportingNoArgoVersionIsNotRefused(t *testing.T) {
	h := newPlaceHarness(t, 2)
	quiet := h.serving(t, "quiet", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
	})

	h.wfID = h.workflowIR(t, needsArgo41)
	if needs := h.srv.needsOf(store.Run{OwnerID: store.GlobalOwner, WorkflowID: h.wfID}); !needs.argo41 {
		t.Fatal("the workflow under test asks for nothing, so passing would prove nothing")
	}

	runID := h.runRanked(t, target(quiet))

	if got := len(h.submits(quiet)); got != 1 {
		t.Fatalf("quiet took %d submits, want 1", got)
	}
	run := h.run(t, runID)
	if run.Phase == store.PhaseQueued {
		t.Fatal("the run is waiting on a cluster that reported no version, which is evidence of nothing")
	}
	if p := store.DecodePlacement(run.Placement); len(p.Skipped) != 0 {
		t.Fatalf("quiet was skipped for %+v, want no reason at all", p.Skipped)
	}
}

// TestRunNamingAClusterTemplateIsRefusedByANamespacedArgo: a
// ClusterWorkflowTemplate lives in no namespace, so a controller installed for one
// namespace holds no grant that reaches it, and neither does the connector beside
// it. A run that references one cannot go there however healthy and empty the
// cluster is.
//
// The picker is checked too: the namespaced cluster is still offered, greyed with
// its reason, not dropped from the list.
//
// Delete the clusterTemplate arm of needsBlocked and this fails on the submit
// landing on penned, which is first choice.
func TestRunNamingAClusterTemplateIsRefusedByANamespacedArgo(t *testing.T) {
	h := newPlaceHarness(t, 2)
	penned := h.serving(t, "penned", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoInstallScope: store.ArgoScopeNamespaced,
	})
	wide := h.serving(t, "wide", store.ServedInstance{
		ArgoInstanceID: "inst-1", Namespace: "argo", Healthy: true,
		ArgoInstallScope: store.ArgoScopeCluster,
	})

	// Argo refuses a Workflow that references a template and carries its own as well.
	h.wfID = h.workflowIR(t, func(wf map[string]any) {
		wf["nodes"], wf["edges"] = []any{}, []any{}
		wf["settings"] = map[string]any{
			"workflowTemplateRef": map[string]any{"name": "shared-lib", "clusterScope": true},
		}
	})
	runID := h.runRanked(t, target(penned), target(wide))

	if got := len(h.submits(penned)); got != 0 {
		t.Fatalf("the namespaced cluster took %d submits, want 0", got)
	}
	if got := len(h.submits(wide)); got != 1 {
		t.Fatalf("the cluster-scoped install took %d submits, want 1", got)
	}
	p := store.DecodePlacement(h.run(t, runID).Placement)
	if len(p.Skipped) != 1 || p.Skipped[0].Reason != clusterNoClusterWFTs {
		t.Fatalf("skipped %+v, want penned for %q", p.Skipped, clusterNoClusterWFTs)
	}

	var view runClustersView
	getJSON(t, h.http.URL+"/api/workflows/"+h.wfID+"/clusters", &view)
	byID := map[string]runClusterOption{}
	for _, o := range view.Clusters {
		byID[o.ConnectorID] = o
	}
	if len(byID) != 2 {
		t.Fatalf("picker offers %d clusters, want both: %+v", len(byID), view.Clusters)
	}
	if o := byID[penned]; o.Available || o.Reason != clusterNoClusterWFTs {
		t.Fatalf("penned offered as %+v, want unavailable with a reason", o)
	}
	if o := byID[wide]; !o.Available || o.Reason != "" {
		t.Fatalf("wide offered as %+v, want available", o)
	}
}
