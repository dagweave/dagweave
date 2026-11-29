package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

func dependsWorkflow(depends string) []byte {
	node := func(id string) ir.Node {
		return ir.Node{ID: id, TypeID: "k8s-resource", Config: json.RawMessage(`{"action":"apply","manifest":"kind: ConfigMap"}`)}
	}
	c := node("report")
	c.Depends = depends
	wire := func(from string) ir.Edge {
		return ir.Edge{ID: from + "-report", Kind: ir.EdgeControl,
			From: ir.Endpoint{NodeID: from, Port: "run-after"}, To: ir.Endpoint{NodeID: "report", Port: "run-after"}}
	}
	raw, _ := json.Marshal(ir.Workflow{Name: "d", Nodes: []ir.Node{node("fetch"), node("build"), c}, Edges: []ir.Edge{wire("fetch"), wire("build")}})
	return raw
}

func reportTask(t *testing.T, out []byte) wfv1.DAGTask {
	t.Helper()
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatal(err)
	}
	for _, task := range findDAG(t, &wft).Tasks {
		if task.Name == "report" {
			return task
		}
	}
	t.Fatal("no report task")
	return wfv1.DAGTask{}
}

// An authored depends replaces the plain && of the wired steps, word for word.
func TestAuthoredDependsIsEmitted(t *testing.T) {
	out, err := Compile(dependsWorkflow("(fetch.Succeeded || fetch.Skipped) && build.Failed"))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if got := reportTask(t, out).Depends; got != "(fetch.Succeeded || fetch.Skipped) && build.Failed" {
		t.Errorf("depends = %q", got)
	}
	out, err = Compile(dependsWorkflow(""))
	if err != nil {
		t.Fatal(err)
	}
	if got := reportTask(t, out).Depends; got != "build && fetch" {
		t.Errorf("default depends = %q", got)
	}
}

// The canvas lines stay the truth about what a step waits for.
func TestAuthoredDependsMustNameExactlyTheWiredSteps(t *testing.T) {
	for depends, want := range map[string]string{
		"fetch.Succeeded":           "connected to 'build', but the condition doesn't mention it",
		"fetch && build && missing": "There's no step called 'missing'",
		"fetch.Finished && build":   "'Finished' isn't a result",
		"(fetch.Succeeded && build": "Missing closing bracket",
	} {
		_, err := Compile(dependsWorkflow(depends))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", depends, err, want)
		}
	}
}
