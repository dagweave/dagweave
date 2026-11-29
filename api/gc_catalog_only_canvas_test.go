// A canvas whose only node is a catalog ref compiles to zero children, and the one
// template it needs is a templateRef on the root, not a child. resolveRegistry must walk
// the root, or nothing records that name and the sweep reads it as unreferenced. A
// catalog-backed name is walked past the vetted guard, so nothing else holds it.
package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// The canvas is saved, exported, run to completion and then swept. An unreferenced control
// template on the same target is reclaimed in the same pass, so a sweep that stops
// deleting anything fails on the control.
func TestGCKeepsTheTemplateACatalogOnlyCanvasRefs(t *testing.T) {
	const (
		owner    = store.GlobalOwner
		item     = "slack-post-message"
		wftName  = "slack-post-message-v1"
		instance = "inst-1"
		ns       = "argo"
	)

	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	connID := servingConnector(t, st, owner, instance, ns)

	cfg, err := json.Marshal(ir.CatalogRefConfig{
		ItemID: item,
		Semver: catalogVersionT(t, item),
		Params: map[string]string{"channel": "#general", "message": "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wf := ir.Workflow{
		Name:  "catalog-only",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfg}},
		Edges: []ir.Edge{},
	}
	body, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	wfID := createWorkflowT(t, srv.URL, body)
	// The editor stamps the minted id into the IR from the first autosave onward.
	wf.WorkflowID = wfID
	if body, err = json.Marshal(wf); err != nil {
		t.Fatal(err)
	}
	updateWorkflowT(t, srv.URL, wfID, body)
	saved := getWorkflowT(t, srv.URL, wfID)

	// A canvas that compiles to even one child takes the path that already worked.
	bundle, err := compiler.CompileBundle(saved, compiler.Options{Decompose: true})
	if err != nil {
		t.Fatalf("CompileBundle: %v", err)
	}
	if len(bundle.Children) != 0 {
		t.Fatalf("the saved canvas compiles to %d children; this test only says anything about a canvas with none", len(bundle.Children))
	}
	if refs := referencedTemplateNames(bundle.Root); len(refs) != 1 || refs[0] != wftName {
		t.Fatalf("the root templateRefs %v, want exactly [%q]; the canvas is not referencing the catalog WFT the way this test assumes", refs, wftName)
	}

	// The Code panel's Decompose, the one call that writes the reverse index.
	postJSON(t, srv.URL+"/api/compile?mode=registry", saved, 200, nil)

	// The deploy path is what puts the WFT on the cluster and leaves the record.
	var runResp struct {
		RunID string `json:"runId"`
	}
	runBody := []byte(`{"connectorId":"` + connID + `","namespace":"` + ns + `","argoInstanceId":"` + instance + `"}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", runBody, 200, &runResp)
	run, err := st.GetRun(runResp.RunID, owner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if _, err := st.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: run.OwnerID, ConnectorID: run.ConnectorID, CommandID: run.CommandID, Phase: "SUCCEEDED",
	}); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	// Everything the save, the export and the run enqueued; only the sweep is read below.
	dispatcher.drain(connID)

	// Without a record the sweep must reclaim, a sweep that deletes nothing passes.
	controlName, _ := installedBackingTemplate(t, st, owner, instance, ns)

	installed := installedNames(t, st, owner)
	if !installed[wftName] {
		t.Fatalf("the run left no install record for %q; there is nothing for the sweep to get wrong", wftName)
	}
	if !installed[controlName] {
		t.Fatalf("the control template %q is not installed; the sweep has nothing it must reclaim", controlName)
	}

	// Four guards sit above the reference count and each would spare it anyway.
	active, err := s.activeRunTargets(owner)
	if err != nil {
		t.Fatalf("activeRunTargets: %v", err)
	}
	if active[runTarget{argoInstanceID: instance, namespace: ns}] {
		t.Fatal("a non-terminal run still holds the target, so the active-run guard spares the template whatever the reverse index says")
	}
	if !isCatalogBackedTemplate(wftName) {
		t.Fatalf("%q does not read as catalog-backed, so the vetted guard spares it and the reference count is never consulted", wftName)
	}
	vetted, err := st.TemplateVetted(owner, wftName)
	if err != nil {
		t.Fatal(err)
	}
	if !vetted {
		t.Fatalf("%q is not vetted, and an unvetted catalog mint makes the catalog-backed exemption the reference count has to survive moot", wftName)
	}
	users, err := st.UsedBy(owner, wftName)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range users {
		if id != wfID {
			t.Fatalf("workflow %s also references %q, so the reference count holds it through the sweep whichever way the catalog-only canvas is recorded", id, wftName)
		}
	}

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}

	left := installedNames(t, st, owner)
	deleted := map[string]bool{}
	for _, cmd := range dispatcher.drain(connID) {
		if del := cmd.GetDeleteResource(); del != nil {
			deleted[deletedObjectName(t, del.GetManifestYaml())] = true
		}
	}

	if !left[wftName] {
		t.Fatalf("the sweep reclaimed the install record for %q, which the catalog-only canvas still references; the workflow submits against a template that is no longer on the cluster", wftName)
	}
	if deleted[wftName] {
		t.Fatalf("the sweep enqueued a DeleteResource for %q, which the catalog-only canvas still references; the next run of that canvas is rejected at admission", wftName)
	}
	if !deleted[controlName] {
		t.Fatalf("the sweep enqueued no delete for the unreferenced control %q, so it reclaimed nothing at all and says nothing about %q surviving", controlName, wftName)
	}
	if left[controlName] {
		t.Fatalf("the sweep kept the install record for the unreferenced control %q, so it is not a sweep that would have deleted anything", controlName)
	}
}

// installedNames is the owner's install records as a set of WFT names.
func installedNames(t *testing.T, st *store.Memory, owner string) map[string]bool {
	t.Helper()
	records, err := st.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	out := map[string]bool{}
	for _, it := range records {
		out[it.WFTName] = true
	}
	return out
}
