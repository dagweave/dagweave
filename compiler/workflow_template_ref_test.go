package compiler

import (
	"strings"
	"testing"
)

// The shape the Inspector's "Run WorkflowTemplate (ref)" field produces on a
// canvas that already has steps: settings.workflowTemplateRef alongside a graph
// the compiler turns into spec.templates. Argo's WorkflowTemplateRefFields
// refuses the pair on create, so the compile has to.
func TestCompileRefusesRefWithGraphTemplates(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","kind":"Workflow",
		"settings":{"workflowTemplateRef":{"name":"backing-template"}},
		"nodes":[
			{"id":"n1","typeId":"container","name":"build","config":{"image":"alpine:3","command":["make"]},"position":{"x":0,"y":0}}
		],"edges":[]}`
	_, err := Compile([]byte(raw))
	if err == nil {
		t.Fatal("expected a compile error for a workflowTemplateRef alongside local templates")
	}
	msg := err.Error()
	if !strings.Contains(msg, "backing-template") {
		t.Errorf("error should name the referenced template, got: %v", err)
	}
	if !strings.Contains(msg, "Advanced") {
		t.Errorf("error should name the setting to clear, got: %v", err)
	}
}

// The imported shape: no nodes, but templates carried through verbatim behind the
// ref (decompiler/decompile.go keeps them because spec.onExit may name one).
func TestCompileRefusesRefWithCarriedTemplates(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","kind":"Workflow",
		"settings":{"workflowTemplateRef":{"name":"backing-template"},"onExit":"cleanup"},
		"rawTemplates":[{"name":"cleanup","container":{"image":"alpine:latest","command":["echo","bye"]}}],
		"nodes":[],"edges":[]}`
	_, err := Compile([]byte(raw))
	if err == nil {
		t.Fatal("expected a compile error for carried templates behind a ref")
	}
	if !strings.Contains(err.Error(), "cleanup") {
		t.Errorf("error should name the local template, got: %v", err)
	}
}

// The decomposed bundle splits leaves into child WorkflowTemplates but its root
// still carries the wrapper DAG in spec.templates, so it is refused too.
func TestCompileBundleDecomposedRefusesRefWithTemplates(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","kind":"Workflow",
		"settings":{"workflowTemplateRef":{"name":"backing-template"}},
		"nodes":[
			{"id":"n1","typeId":"container","name":"build","config":{"image":"alpine:3","command":["make"]},"position":{"x":0,"y":0}},
			{"id":"n2","typeId":"container","name":"test","config":{"image":"alpine:3","command":["make","test"]},"position":{"x":0,"y":0}}
		],"edges":[{"id":"e1","kind":"control","from":{"nodeId":"n1","port":"out"},"to":{"nodeId":"n2","port":"in"}}]}`
	if _, err := CompileBundle([]byte(raw), Options{Decompose: true}); err == nil {
		t.Fatal("expected a compile error for a decomposed bundle behind a ref")
	}
}

// A workflow that is nothing but the reference is the legal shape and still
// compiles: the guard must not catch it.
func TestCompileRefOnlyStillCompiles(t *testing.T) {
	raw := `{"workflowId":"w","name":"x","kind":"Workflow",
		"settings":{"workflowTemplateRef":{"name":"backing-template"}},
		"nodes":[],"edges":[]}`
	out, err := Compile([]byte(raw))
	if err != nil {
		t.Fatalf("a reference-only workflow should compile, got: %v", err)
	}
	if !strings.Contains(string(out), "backing-template") {
		t.Fatalf("the reference was dropped:\n%s", out)
	}
}
