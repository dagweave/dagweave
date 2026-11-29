// The entrypoint name and a blueprint's template name live in one flat
// namespace, so they can collide. Reading a collision as "the entrypoint is
// already a leaf" costs the wrapper and everything only the wrapper carries: its
// declared inputs, its steps, and the leaf the name was taken from. This is the
// shipped slack-approval catalog item's shape, cut down to what reproduces it.

package compiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

// collidingEntrypoint is a steps entrypoint named "approval" whose suspend step
// compiles to the approval blueprint's template, which is also named "approval".
// Nothing here sources the entrypoint template: it is the wrapper, rebuilt from
// the graph.
func collidingEntrypoint() ir.Workflow {
	return ir.Workflow{
		Name:            "slack-approval",
		Kind:            "WorkflowTemplate",
		Entrypoint:      "approval",
		EntrypointShape: ir.ShapeSteps,
		EntrypointInputs: json.RawMessage(
			`{"parameters":[{"name":"channel"},{"name":"token-secret-name","default":"slack-bot-token"}]}`),
		Nodes: []ir.Node{
			{
				ID:     "notify",
				TypeID: "raw-template",
				Raw: json.RawMessage(`{"name":"notify","inputs":{"parameters":[{"name":"channel"}]},` +
					`"container":{"image":"busybox","command":["echo"],"args":["{{inputs.parameters.channel}}"]}}`),
				Arguments: json.RawMessage(
					`{"parameters":[{"name":"channel","value":"{{inputs.parameters.channel}}"}]}`),
			},
			{ID: "await", TypeID: "approval", Config: json.RawMessage(`{"duration":""}`), SourceTemplate: "await"},
		},
		Edges: []ir.Edge{{
			ID:   "e1",
			Kind: "control",
			From: ir.Endpoint{NodeID: "notify", Port: "run-after"},
			To:   ir.Endpoint{NodeID: "await", Port: "run-after"},
		}},
	}
}

// TestEntrypointCollidingWithABlueprintKeepsItsWrapper: the entrypoint template
// must be rebuilt with the declared inputs its steps read, and the blueprint's
// leaf must survive under a name of its own instead of being deduped away by the
// wrapper.
func TestEntrypointCollidingWithABlueprintKeepsItsWrapper(t *testing.T) {
	out := compileIR(t, collidingEntrypoint())

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}
	if wft.Spec.Entrypoint != "approval" {
		t.Errorf("entrypoint = %q, want %q", wft.Spec.Entrypoint, "approval")
	}

	byName := map[string]wfv1.Template{}
	for _, tmpl := range wft.Spec.Templates {
		byName[tmpl.Name] = tmpl
	}
	ep, ok := byName["approval"]
	if !ok {
		t.Fatalf("no template named \"approval\" for the entrypoint to point at, got %v", templateNames(wft))
	}
	// The declared inputs are the whole loss: the steps below read them by name.
	if len(ep.Inputs.Parameters) != 2 {
		t.Errorf("the entrypoint declares %d inputs, want 2 (%v).\n"+
			"Its steps read {{inputs.parameters.channel}}, so dropping them makes every run fail.",
			len(ep.Inputs.Parameters), ep.Inputs.Parameters)
	}
	if len(ep.Steps) == 0 {
		t.Errorf("the entrypoint template carries no steps, so the graph was not rebuilt onto it")
	}
	if ep.Suspend != nil {
		t.Errorf("the blueprint's suspend body was welded onto the entrypoint template")
	}

	// The suspend leaf keeps a template of its own, under the name it came in with.
	var suspendName string
	for name, tmpl := range byName {
		if tmpl.Suspend != nil {
			suspendName = name
		}
	}
	if suspendName == "" {
		t.Fatalf("the suspend template was dropped, got %v", templateNames(wft))
	}
	if suspendName == "approval" {
		t.Errorf("the suspend template took the entrypoint's name")
	}
	if suspendName != "await" {
		t.Errorf("suspend template = %q, want the name it was imported under", suspendName)
	}
	// The step has to point at the renamed leaf, not back at the wrapper.
	var stepTemplate string
	for _, group := range ep.Steps {
		for _, s := range group.Steps {
			if s.Name == "await" {
				stepTemplate = s.Template
			}
		}
	}
	if stepTemplate != suspendName {
		t.Errorf("the await step calls %q, want %q; a step pointing at its own wrapper recurses", stepTemplate, suspendName)
	}

	if err := ValidateArgoAccepts(out); err != nil {
		t.Errorf("Argo would refuse this: %v", err)
	}
}

// TestSingleBareLeafEntrypointStaysUnwrapped is the case the collision could be
// mistaken for, and why the question is what a node sources, not what names
// exist. A leaf that IS the entrypoint gets no wrapper around it.
func TestSingleBareLeafEntrypointStaysUnwrapped(t *testing.T) {
	wf := ir.Workflow{
		Name:       "bare-leaf",
		Kind:       "WorkflowTemplate",
		Entrypoint: "only",
		Nodes: []ir.Node{{
			ID:     "only",
			TypeID: "raw-template",
			Raw:    json.RawMessage(`{"name":"only","container":{"image":"busybox","command":["echo"],"args":["hi"]}}`),
		}},
		Edges: []ir.Edge{},
	}
	out := compileIR(t, wf)

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}
	if wft.Spec.Entrypoint != "only" {
		t.Errorf("entrypoint = %q, want %q", wft.Spec.Entrypoint, "only")
	}
	if len(wft.Spec.Templates) != 1 {
		t.Fatalf("templates = %v, want just the leaf; a wrapper DAG around a bare leaf is spurious", templateNames(wft))
	}
	if wft.Spec.Templates[0].DAG != nil {
		t.Errorf("the leaf came back as a DAG wrapper")
	}
}

// TestSubflowLeafCannotTakeTheEntrypointName is the same collision one level
// down. Argo's template list is flat, so a subflow's inner leaf lands beside the
// synthesized wrapper and can take its name; the inner task then points at the
// wrapper and the workflow calls itself.
func TestSubflowLeafCannotTakeTheEntrypointName(t *testing.T) {
	inner, err := json.Marshal(ir.SubflowConfig{
		Shell: json.RawMessage(`{"name":"stage"}`),
		Kind:  "dag",
		Nodes: []ir.Node{
			{ID: "gate", TypeID: "approval", Config: json.RawMessage(`{"duration":""}`), SourceTemplate: "gate"},
		},
		Edges: []ir.Edge{},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := compileIR(t, ir.Workflow{
		Name:             "outer",
		Kind:             "WorkflowTemplate",
		Entrypoint:       "approval",
		EntrypointShape:  ir.ShapeSteps,
		EntrypointInputs: json.RawMessage(`{"parameters":[{"name":"channel"}]}`),
		Nodes:            []ir.Node{{ID: "stage", TypeID: "subflow", Config: inner}},
		Edges:            []ir.Edge{},
	})

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}
	var suspendName string
	for _, tmpl := range wft.Spec.Templates {
		if tmpl.Suspend != nil {
			suspendName = tmpl.Name
		}
	}
	if suspendName == "" {
		t.Fatalf("the inner suspend leaf was deduped away by the wrapper, got %v", templateNames(wft))
	}
	if suspendName == "approval" {
		t.Errorf("the inner leaf took the entrypoint's name")
	}
	if err := ValidateArgoAccepts(out); err != nil {
		t.Errorf("Argo would refuse this: %v", err)
	}
}

func templateNames(wft wfv1.WorkflowTemplate) []string {
	out := make([]string, 0, len(wft.Spec.Templates))
	for _, tmpl := range wft.Spec.Templates {
		out = append(out, tmpl.Name)
	}
	return out
}
