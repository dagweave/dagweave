package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// A ClusterWorkflowTemplate body, the one kind of body a cluster-scoped reference
// can legitimately resolve to.
const clusterTemplateBody = "apiVersion: argoproj.io/v1alpha1\n" +
	"kind: ClusterWorkflowTemplate\n" +
	"metadata:\n  name: cluster-lib\n" +
	"spec:\n  entrypoint: main\n  templates:\n    - name: main\n" +
	"      container:\n        image: alpine:3\n        command: [echo, hi]\n"

// The same thing as a namespaced WorkflowTemplate, for the mismatch cases.
const namespacedTemplateBody = "apiVersion: argoproj.io/v1alpha1\n" +
	"kind: WorkflowTemplate\n" +
	"metadata:\n  name: cluster-lib\n" +
	"spec:\n  entrypoint: main\n  templates:\n    - name: main\n" +
	"      container:\n        image: alpine:3\n        command: [echo, hi]\n"

// clusterRefWorkflow is a workflow whose whole spec is a cluster-scoped workflowTemplateRef,
// which is what ticking "Cluster-scoped template" in the Inspector produces.
func clusterRefWorkflow(name string) []byte {
	return []byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","settings":{"workflowTemplateRef":{"name":"` +
		name + `","clusterScope":true}},"nodes":[],"edges":[]}`)
}

// The manifest walker keeps cluster-scoped references and says so, while the reverse index it
// also feeds still counts only namespaced names: a cluster-scoped reference points at a
// different object that happens to share a spelling, so counting it would protect a namespaced
// template from GC.
func TestReferencedTemplatesCarriesClusterScope(t *testing.T) {
	manifest := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: wf
spec:
  entrypoint: e
  workflowTemplateRef:
    name: backing-v1
  templates:
    - name: e
      dag:
        tasks:
          - name: a
            templateRef:
              name: shared-lib
              clusterScope: true
          - name: b
            templateRef:
              name: shared-lib
`)
	got := referencedTemplates(manifest)
	want := []templateRef{
		{name: "backing-v1"},
		{name: "shared-lib", clusterScope: true},
		{name: "shared-lib"},
	}
	if len(got) != len(want) {
		t.Fatalf("referencedTemplates = %+v, want %+v", got, want)
	}
	for _, w := range want {
		var found bool
		for _, g := range got {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("referencedTemplates = %+v, missing %+v", got, w)
		}
	}

	names := referencedTemplateNames(manifest)
	var cluster int
	for _, n := range names {
		if n == "shared-lib" {
			cluster++
		}
	}
	if cluster != 1 {
		t.Fatalf("referencedTemplateNames = %v, want the namespaced shared-lib exactly once", names)
	}
}

// A cluster-scoped reference to a name dagweave holds as a ClusterWorkflowTemplate is
// deployed, not skipped: the apply carries the body with no namespace on its target, and the
// install is recorded under the cluster-scoped key so the second run does not re-apply it.
func TestDeployInstallsClusterScopedTemplate(t *testing.T) {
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
	cmds := dispatcher.drain(connID)
	if len(cmds) != 2 {
		t.Fatalf("dispatch enqueued %d commands, want 2 (apply + submit)", len(cmds))
	}
	apply := cmds[0].GetApplyWorkflowTemplate()
	if apply == nil {
		t.Fatalf("first command = %T, want ApplyWorkflowTemplate", cmds[0].GetPayload())
	}
	if !strings.Contains(string(apply.GetManifestYaml()), "kind: ClusterWorkflowTemplate") {
		t.Fatalf("apply manifest is not a ClusterWorkflowTemplate:\n%s", apply.GetManifestYaml())
	}
	if ns := apply.GetTarget().GetNamespace(); ns != "" {
		t.Fatalf("apply target namespace = %q, want empty: a ClusterWorkflowTemplate is in no namespace", ns)
	}
	if inst := apply.GetTarget().GetArgoInstanceId(); inst != "inst-1" {
		t.Fatalf("apply target instance = %q, want inst-1", inst)
	}

	// Recorded cluster-scoped, at no namespace.
	list, err := st.ListInstalledTemplates(store.GlobalOwner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	if len(list) != 1 || !list[0].ClusterScope || list[0].Namespace != "" {
		t.Fatalf("install record = %+v, want one cluster-scoped record at no namespace", list)
	}

	// Second run of the same workflow: already installed, so submit only.
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun (second): %v", err)
	}
	cmds = dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("second dispatch enqueued %d commands, want 1 (submit only)", len(cmds))
	}
}

// The registry body's kind and the reference's scope have to agree. Deploying one
// for the other puts an object where nothing will look for it, and records the
// install, so no later run retries. Both directions refuse before anything is sent.
func TestDeployRefusesTemplateScopeMismatch(t *testing.T) {
	for _, tc := range []struct {
		name         string
		body         string
		clusterScope bool
		want         string
	}{
		{
			name:         "cluster-scoped reference, namespaced body",
			body:         namespacedTemplateBody,
			clusterScope: true,
			want:         "not a ClusterWorkflowTemplate. Untick",
		},
		{
			name:         "namespaced reference, cluster-scoped body",
			body:         clusterTemplateBody,
			clusterScope: false,
			want:         "is a ClusterWorkflowTemplate. Tick",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := store.NewMemory()
			dispatcher := NewDispatcher()
			s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

			name, _, err := st.ResolveOrMint(store.GlobalOwner, "cluster-lib", "hash1", []byte(tc.body), nil)
			if err != nil {
				t.Fatalf("ResolveOrMint: %v", err)
			}
			ir := clusterRefWorkflow(name)
			if !tc.clusterScope {
				ir = []byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","settings":{"workflowTemplateRef":{"name":"` +
					name + `"}},"nodes":[],"edges":[]}`)
			}
			wfID, err := st.Create(ir, "wf", "", store.GlobalOwner)
			if err != nil {
				t.Fatalf("Create workflow: %v", err)
			}
			connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

			_, err = s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
			if err == nil {
				t.Fatal("dispatchRun succeeded, want a scope/kind mismatch refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("dispatchRun error = %q, want it to mention %q", err, tc.want)
			}
			// Nothing was applied and nothing was recorded.
			if cmds := dispatcher.drain(connID); len(cmds) != 0 {
				t.Fatalf("dispatch enqueued %d commands, want none", len(cmds))
			}
			if list, _ := st.ListInstalledTemplates(store.GlobalOwner); len(list) != 0 {
				t.Fatalf("install records = %+v, want none", list)
			}
		})
	}
}

// The chart ships features.clusterWorkflowTemplates off, so the first thing a user
// who ticks the checkbox against a stock connector meets is an RBAC refusal from
// the apiserver. On its own that names a resource and a ServiceAccount and gives no
// hint that a Helm value governs it, so the deploy error says which one.
func TestDeployExplainsMissingClusterTemplateGrant(t *testing.T) {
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

	// A connector whose ServiceAccount holds no ClusterRole over the kind, answering
	// the apply the way the apiserver answers it.
	const forbidden = `executor: get ClusterWorkflowTemplate "cluster-lib-v1": ` +
		`clusterworkflowtemplates.argoproj.io "cluster-lib-v1" is forbidden: ` +
		`User "system:serviceaccount:argo:dagweave-connector" cannot get resource ` +
		`"clusterworkflowtemplates" in API group "argoproj.io" at the cluster scope`

	sub := dispatcher.Subscribe(connID)
	defer dispatcher.Unsubscribe(connID, sub)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range dispatcher.drain(connID) {
				if cmd.GetApplyWorkflowTemplate() == nil {
					continue
				}
				dispatcher.ResolveApply(connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{
					Ok:    false,
					Error: forbidden,
				})
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()

	_, err = s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil)
	if err == nil {
		t.Fatal("dispatchRun succeeded, want the apply refusal to surface")
	}
	msg := err.Error()
	// The apiserver's own words survive, so the refusal is still recognisable.
	if !strings.Contains(msg, "is forbidden") {
		t.Fatalf("dispatch error = %q, want the apiserver refusal kept intact", msg)
	}
	// And dagweave's half: the toggle that governs it.
	if !strings.Contains(msg, "features.clusterWorkflowTemplates") {
		t.Fatalf("dispatch error = %q, want it to name the Helm toggle to turn on", msg)
	}
	// Nothing is recorded as installed, so fixing the grant and re-running retries.
	if list, _ := st.ListInstalledTemplates(store.GlobalOwner); len(list) != 0 {
		t.Fatalf("install records = %+v, want none after a failed apply", list)
	}
}

// explainApplyRefusal only speaks up for the refusal it recognises; every other
// apply error goes back exactly as the connector sent it.
func TestExplainApplyRefusalLeavesOtherErrorsAlone(t *testing.T) {
	for _, msg := range []string{
		"",
		`executor: apply WorkflowTemplate "x": connection refused`,
		`workflowtemplates.argoproj.io "x" is forbidden: cannot patch resource "workflowtemplates"`,
	} {
		if got := explainApplyRefusal(msg); got != msg {
			t.Fatalf("explainApplyRefusal(%q) = %q, want it unchanged", msg, got)
		}
	}
}

// A canvas whose output kind is ClusterWorkflowTemplate, which is what the Inspector's Output
// section offers and "Publish as template" preserves.
const clusterCanvasIR = `{
  "name": "cluster-lib",
  "kind": "ClusterWorkflowTemplate",
  "nodes": [
    {"id": "s1", "typeId": "run-script", "config": {"language": "bash", "source": "echo hi"}}
  ],
  "edges": []
}`

// Publishing a ClusterWorkflowTemplate canvas has to leave one in the registry, and
// GET /api/templates/{name} has to report the kind. The picker has no other way to
// know a reference to that template must be cluster-scoped: a reference node carries
// no scope control, so a namespaced reference to it is refused at dispatch with
// nothing in the UI to correct.
func TestPublishedClusterTemplateKeepsAndReportsItsKind(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	name, _ := publishTemplateT(t, srv.URL, "cluster lib", clusterCanvasIR)
	body, err := mem.GetTemplate(store.GlobalOwner, name)
	if err != nil {
		t.Fatalf("GetTemplate(%q): %v", name, err)
	}
	if kind, _ := manifestKind(body); kind != kindClusterWorkflowTemplate {
		t.Fatalf("published body kind = %q, want %q:\n%s", kind, kindClusterWorkflowTemplate, body)
	}
	if tb := getTemplateBodyT(t, srv.URL, name); tb.Kind != kindClusterWorkflowTemplate {
		t.Fatalf("GET /api/templates/%s kind = %q, want %q", name, tb.Kind, kindClusterWorkflowTemplate)
	}
}

// The reference the picker builds from that kind, a catalog-ref node carrying clusterScope,
// deploys the template at cluster scope, with no namespace on the apply target and the install
// recorded cluster-scoped.
func TestDeployInstallsClusterScopedTemplateFromReferenceNode(t *testing.T) {
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher, Templates: st}

	name, _, err := st.ResolveOrMint(store.GlobalOwner, "cluster-lib", "hash1", []byte(clusterTemplateBody), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	cfg, err := json.Marshal(ir.CatalogRefConfig{WFTName: name, Template: "main", ClusterScope: true})
	if err != nil {
		t.Fatal(err)
	}
	wf, err := json.Marshal(ir.Workflow{
		Name:  "uses-cluster-lib",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfg}},
		Edges: []ir.Edge{},
	})
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(wf, "wf", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	cmds := dispatcher.drain(connID)
	if len(cmds) != 2 {
		t.Fatalf("dispatch enqueued %d commands, want 2 (apply + submit)", len(cmds))
	}
	apply := cmds[0].GetApplyWorkflowTemplate()
	if apply == nil {
		t.Fatalf("first command = %T, want ApplyWorkflowTemplate", cmds[0].GetPayload())
	}
	if ns := apply.GetTarget().GetNamespace(); ns != "" {
		t.Fatalf("apply target namespace = %q, want empty: a ClusterWorkflowTemplate is in no namespace", ns)
	}
	list, err := st.ListInstalledTemplates(store.GlobalOwner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	if len(list) != 1 || !list[0].ClusterScope {
		t.Fatalf("install record = %+v, want one cluster-scoped record", list)
	}
}
