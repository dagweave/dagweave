// The registry holds a body under the name it was authored with and hands the run a
// minted base-vN, so the one thing every install has to get right is that the object
// answers to the name the run asks Argo for. These check it on each path that reaches
// the deploy seam, plus the GC delete that has to find the same object again.

package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// manifestNameT reads metadata.name off a manifest.
func manifestNameT(t *testing.T, manifest []byte) string {
	t.Helper()
	var doc struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("parse manifest: %v\n%s", err, manifest)
	}
	return doc.Metadata.Name
}

// installedAs drains the connector's queue after one dispatch and returns the name
// the applied template landed under and the names the submitted run references.
func installedAs(t *testing.T, d *Dispatcher, connID string) (applied string, referenced []string) {
	t.Helper()
	cmds := d.drain(connID)
	if len(cmds) != 2 {
		t.Fatalf("dispatch enqueued %d commands, want 2 (apply + submit)", len(cmds))
	}
	apply := cmds[0].GetApplyWorkflowTemplate()
	if apply == nil {
		t.Fatalf("first command = %T, want ApplyWorkflowTemplate", cmds[0].GetPayload())
	}
	submit := cmds[1].GetSubmitWorkflow()
	if submit == nil {
		t.Fatalf("second command = %T, want SubmitWorkflow", cmds[1].GetPayload())
	}
	for _, ref := range referencedTemplates(submit.GetManifestYaml()) {
		referenced = append(referenced, ref.name)
	}
	return manifestNameT(t, apply.GetManifestYaml()), referenced
}

// assertInstalledUnder fails unless the applied object's name is both the minted
// name and one the submitted run actually references.
func assertInstalledUnder(t *testing.T, applied string, referenced []string, want string) {
	t.Helper()
	if applied != want {
		t.Errorf("applied object metadata.name = %q, want the minted %q: Argo resolves the ref by name and finds nothing", applied, want)
	}
	var found bool
	for _, n := range referenced {
		if n == applied {
			found = true
		}
	}
	if !found {
		t.Errorf("applied object is named %q, but the submitted run references %v", applied, referenced)
	}
}

// My Templates: the canvas is published under a name of the author's choosing, so
// the body's own metadata.name is the canvas name and nothing like the minted one.
func TestPublishedTemplateInstallsUnderTheNameTheRunReferences(t *testing.T) {
	mem := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: dispatcher, Templates: mem}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// publishCanvasIR's canvas is called "my-reusable"; publish it as "mylib".
	name, _ := publishTemplateT(t, srv.URL, "mylib", publishCanvasIR)
	if name != "mylib-v1" {
		t.Fatalf("minted name = %q, want mylib-v1", name)
	}
	stored, err := mem.GetTemplate(store.GlobalOwner, name)
	if err != nil {
		t.Fatal(err)
	}
	if authored := manifestNameT(t, stored); authored == name {
		t.Fatalf("registry body is already named %q, so this proves nothing", name)
	}

	cfg, err := json.Marshal(ir.CatalogRefConfig{WFTName: name, Template: "main"})
	if err != nil {
		t.Fatal(err)
	}
	wf, err := json.Marshal(ir.Workflow{
		Name:  "uses-mylib",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfg}},
		Edges: []ir.Edge{},
	})
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := mem.Create(wf, "wf", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	connID, _ := enrolledOwnedConnector(t, mem, store.GlobalOwner)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	applied, referenced := installedAs(t, dispatcher, connID)
	assertInstalledUnder(t, applied, referenced, name)
}

// The catalog deploy path: bundle items are authored under their item id and minted
// <itemID>-v1, so the same gap opens without going near the publish handler.
func TestCatalogTemplateInstallsUnderTheNameTheRunReferences(t *testing.T) {
	mem := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: dispatcher, Templates: mem}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	cfg, err := json.Marshal(ir.CatalogRefConfig{
		ItemID: "slack-post-message",
		Semver: catalogVersionT(t, "slack-post-message"),
		Params: map[string]string{"channel": "#general", "message": "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wf, err := json.Marshal(ir.Workflow{
		Name:  "uses-slack",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfg}},
		Edges: []ir.Edge{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Saving over HTTP runs the resolve seam, which mints the base-vN the run refs.
	wfID := createWorkflowT(t, srv.URL, wf)
	const want = "slack-post-message-v1"
	stored, err := mem.GetTemplate(store.GlobalOwner, want)
	if err != nil {
		t.Fatal(err)
	}
	if authored := manifestNameT(t, stored); authored == want {
		t.Fatalf("catalog body is already named %q, so this proves nothing", want)
	}
	connID, _ := enrolledOwnedConnector(t, mem, store.GlobalOwner)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	applied, referenced := installedAs(t, dispatcher, connID)
	assertInstalledUnder(t, applied, referenced, want)
}

// Cluster scope is no different, and the rename must not cost the body its kind: a
// ClusterWorkflowTemplate applied as a namespaced one lands where nobody looks.
func TestClusterTemplateInstallsUnderTheNameTheRunReferences(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	name, _, err := st.ResolveOrMint(store.GlobalOwner, "cluster-lib", "hash1", []byte(clusterTemplateBody), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	wfID, err := st.Create(clusterRefWorkflow(name), "wf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	applied, referenced := installedAs(t, dispatcher, connID)
	assertInstalledUnder(t, applied, referenced, name)
}

// The rename goes through a generic doc rewrite so the kind survives it; parsing the
// body as a WorkflowTemplate to set the name would namespace it.
func TestClusterTemplateKeepsItsKindThroughTheRename(t *testing.T) {
	out, err := setManifestName([]byte(clusterTemplateBody), "cluster-lib-v1")
	if err != nil {
		t.Fatalf("setManifestName: %v", err)
	}
	if kind, _ := manifestKind(out); kind != kindClusterWorkflowTemplate {
		t.Errorf("renamed kind = %q, want %q: the scope of the object depends on it", kind, kindClusterWorkflowTemplate)
	}
}

// GC deletes by manifest, so it has to name the object the install created. Delete
// the authored name instead and the record goes while the object stays.
func TestGCDeletesTheObjectTheInstallNamed(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}
	owner := "owner-x"

	name, _ := installedBackingTemplate(t, st, owner, "inst-1", "argo")
	connID := servingConnector(t, st, owner, "inst-1", "argo")

	if err := s.gcInstalledTemplates(owner, nil); err != nil {
		t.Fatalf("gcInstalledTemplates: %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetDeleteResource() == nil {
		t.Fatalf("GC enqueued %d commands, want 1 delete", len(cmds))
	}
	if got := manifestNameT(t, cmds[0].GetDeleteResource().GetManifestYaml()); got != name {
		t.Errorf("delete names %q, want the installed %q: the object outlives its record", got, name)
	}
}

// setManifestName moves metadata.name and nothing else. The entrypoint and the inner
// template names are what a reference's template field points at, so renaming them
// the way compiler.RenameChildren renames a decomposed child would break the ref.
func TestSetManifestNameLeavesTheRestOfTheBodyAlone(t *testing.T) {
	const body = "apiVersion: argoproj.io/v1alpha1\n" +
		"kind: WorkflowTemplate\n" +
		"metadata:\n  name: authored\n  labels:\n    dagweave.io/catalog-item: authored\n" +
		"spec:\n  entrypoint: authored\n  templates:\n    - name: authored\n" +
		"      container:\n        image: alpine:3\n"

	out, err := setManifestName([]byte(body), "authored-v3")
	if err != nil {
		t.Fatalf("setManifestName: %v", err)
	}
	if got := manifestNameT(t, out); got != "authored-v3" {
		t.Errorf("metadata.name = %q, want authored-v3", got)
	}
	var doc struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Entrypoint string `json:"entrypoint"`
			Templates  []struct {
				Name string `json:"name"`
			} `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse renamed body: %v\n%s", err, out)
	}
	if doc.Metadata.Labels["dagweave.io/catalog-item"] != "authored" {
		t.Errorf("labels = %v, want the catalog-item label kept", doc.Metadata.Labels)
	}
	if doc.Spec.Entrypoint != "authored" {
		t.Errorf("spec.entrypoint = %q, want it untouched: the ref's template field names it", doc.Spec.Entrypoint)
	}
	if len(doc.Spec.Templates) != 1 || doc.Spec.Templates[0].Name != "authored" {
		t.Errorf("spec.templates = %+v, want the template name untouched", doc.Spec.Templates)
	}
	if !strings.Contains(string(out), "image: alpine:3") {
		t.Errorf("renamed body lost the container spec:\n%s", out)
	}

	// A body already answering to the name is not reformatted on its way out.
	same, err := setManifestName([]byte(body), "authored")
	if err != nil {
		t.Fatalf("setManifestName (no-op): %v", err)
	}
	if string(same) != body {
		t.Errorf("renaming to the name it already carries rewrote the body:\n%s", same)
	}
}
