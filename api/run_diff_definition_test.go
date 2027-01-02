package api

import (
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// A definition change carries both YAML documents, without what each run was sent with.
func TestRunDiffShowsHowTheDefinitionChanged(t *testing.T) {
	manifest := func(name, script, env string) string {
		return "metadata:\n  name: " + name + "\nspec:\n  entrypoint: main\n  serviceAccountName: sa-" + name +
			"\n  arguments:\n    parameters:\n    - name: env\n      value: " + env +
			"\n  templates:\n  - name: main\n    script:\n      image: bash:5.2\n      source: " + script + "\n"
	}
	st := store.NewMemory()
	now := time.Now()
	mk := func(phase, script, hash string, ago time.Duration) string {
		id, _ := st.CreateRun(store.Run{WorkflowID: "wf", Phase: phase, CreatedAt: now.Add(-ago)})
		if err := st.SetRunManifest(id, "", manifest("r-"+hash, script, hash), hash); err != nil {
			t.Fatal(err)
		}
		return id
	}
	good := mk("SUCCEEDED", "echo hello", "a", 3*time.Hour)
	mk("FAILED", "exit 1", "b", 2*time.Hour)
	id := mk("FAILED", "exit 1", "c", time.Hour)
	srv := healthServer(t, st)

	var d runDiff
	getJSON(t, srv.URL+"/api/runs/"+id+"/diff", &d)
	if d.PreviousRunID != good {
		t.Fatalf("previousRunId = %q, want the last success %q", d.PreviousRunID, good)
	}
	c, ok := changeFor(d, "definition", "workflow definition")
	if !ok || !strings.Contains(c.Before, "echo hello") || !strings.Contains(c.After, "exit 1") {
		t.Fatalf("definition change = %+v (ok=%v), want both definitions", c, ok)
	}
	if strings.Contains(c.Before+c.After, "sa-r-") || strings.Contains(c.Before+c.After, "arguments") {
		t.Fatalf("per-run fields left in the definitions: %s", c.After)
	}

	moved := diffRuns(
		store.Run{IRHash: "a", Manifest: manifest("one", "echo", "x")},
		store.Run{IRHash: "b", Manifest: manifest("two", "echo", "y")},
	)
	// An edit the two documents do not show is still reported, as two equal ones.
	if c, ok := changeFor(moved, "definition", "workflow definition"); !ok || c.Before == "" || c.Before != c.After {
		t.Fatalf("definition change = %+v (ok=%v), want two equal definitions", c, ok)
	}
}

// stepsOf names what the definition change between two manifests lists.
func stepsOf(t *testing.T, before, after string) string {
	t.Helper()
	d := diffRuns(store.Run{IRHash: "a", Manifest: before}, store.Run{IRHash: "b", Manifest: after})
	c, ok := changeFor(d, "definition", "workflow definition")
	if !ok {
		t.Fatalf("no definition change in %+v", d.Changes)
	}
	out := []string{}
	for _, s := range c.Steps {
		out = append(out, s.Change+" "+s.Name)
	}
	return strings.Join(out, ", ")
}

func TestRunDiffNamesTheChangedSteps(t *testing.T) {
	// Two steps share one leaf template, as the compiler emits them, and "group" nests a dag.
	base := `spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: extract
        template: extract
      - name: load
        template: shared
        arguments: {parameters: [{name: table, value: users}]}
      - name: other
        template: shared
        arguments: {parameters: [{name: table, value: orders}]}
      - name: cleanup
        template: extract
      - name: group
        template: group
      - name: sub
        template: sub
        onExit: note
        hooks: {running: {template: alert, expression: "true"}}
      - name: remote
        templateRef: {name: lib, template: one}
  - name: extract
    script: {image: bash, source: echo one}
  - name: shared
    inputs: {parameters: [{name: table}]}
    container: {image: bash, args: ["{{inputs.parameters.table}}"]}
  - name: group
    steps:
    - - name: first
        template: inner
      - name: twin
        template: inner
    - - name: second
        template: inner2
  - name: inner
    script: {image: bash, source: echo in}
  - name: inner2
    script: {image: bash, source: echo in2}
  - name: sub
    dag:
      tasks:
      - name: deep
        template: deep
  - name: deep
    script: {image: bash, source: echo deep}
  - name: note
    script: {image: bash, source: echo bye}
  - name: alert
    steps:
    - - name: ping
        template: ping
  - name: ping
    script: {image: bash, source: echo ping}
`
	for _, tc := range []struct{ name, old, new, want string }{
		{"script", "source: echo one", "source: echo two", "changed cleanup, changed extract"},
		{"argument", "value: users", "value: people", "changed load"},
		{"added and removed", "- name: cleanup", "- name: notify", "removed cleanup, added notify"},
		{"nested", "echo in2", "echo other", "changed group.second"},
		{"nested dag", "echo deep", "echo deeper", "changed sub.deep"},
		{"nested dag task added", "        template: deep\n", "        template: deep\n      - name: more\n        template: deep\n", "added sub.more"},
		{"parallel steps reordered", "name: first\n        template: inner\n      - name: twin", "name: twin\n        template: inner\n      - name: first", ""},
		{"templateRef", "template: one}", "template: two}", "changed remote"},
		{"group's own task", "template: group\n", "template: group\n        when: \"false\"\n", "changed group"},
		{"renamed template", "shared", "shared-2", ""},
		{"exit handler", "echo bye", "echo goodbye", "changed sub"},
		{"nested hook", "echo ping", "echo pong", "changed sub"},
		{"hook expression", "expression: \"true\"", "expression: \"false\"", "changed sub"},
		{"renamed exit handler", "note", "note-2", ""},
		{"regrouped", "    - - name: second", "      - name: second", "changed group.second"},
	} {
		after := strings.ReplaceAll(base, tc.old, tc.new)
		if got := stepsOf(t, base, after); got != tc.want {
			t.Errorf("%s: steps = %q, want %q", tc.name, got, tc.want)
		}
	}
	// A step added on its own, and one whose manifest cannot be read.
	added := strings.Replace(base, "      - name: remote", "      - name: notify\n        template: extract\n      - name: remote", 1)
	if got := stepsOf(t, base, added); got != "added notify" {
		t.Errorf("added: steps = %q", got)
	}
	if got := stepsOf(t, "", added); got != "" {
		t.Errorf("no earlier manifest: steps = %q, want none", got)
	}
}

func TestRunDiffOfAnUneditedWorkflowNamesNothing(t *testing.T) {
	manifest := func(run string) string {
		return "metadata:\n  name: " + run + "\n  labels: {run: " + run + "}\nspec:\n  entrypoint: main\n  serviceAccountName: sa-" + run +
			"\n  podMetadata: {labels: {run: " + run + "}}\n  arguments: {parameters: [{name: env, value: " + run + "}]}\n" +
			"  templates:\n  - name: main\n    script: {image: bash, source: \"echo {{workflow.parameters.env}}\"}\n"
	}
	same := diffRuns(store.Run{IRHash: "a", Manifest: manifest("one")}, store.Run{IRHash: "a", Manifest: manifest("two")})
	if c, ok := changeFor(same, "definition", "workflow definition"); ok {
		t.Fatalf("equal hashes report %+v", c)
	}
	if got := stepsOf(t, manifest("one"), manifest("two")); got != "" {
		t.Fatalf("per-run differences name %q", got)
	}
}
