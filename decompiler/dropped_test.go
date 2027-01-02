package decompiler

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// An unknown key is named at every level whatever it holds, and a known key left at its zero is not.
func TestDroppedPathsNamesUnknownKeys(t *testing.T) {
	orig := `kind: WorkflowTemplate
bad: [unclosed]
badfalse: false
metadata: {name: etl, colour: {a: 1, b: 2}, labels: {mine: ""}}
spec:
  suspend: false
  specbad: ""
  templates:
  - name: main
    container: {image: alpine, TTY: false, contbad: false}
  - name: seq
    steps: [[{name: a, template: main, when: "", stepbad: false}]]
`
	cron := `kind: CronWorkflow
metadata: {name: c}
spec: {schedules: [], cronbad: 0, workflowSpec: {specbad: false}}
`
	for _, tc := range []struct {
		orig, out string
		want      []string
	}{
		{orig, "kind: WorkflowTemplate\nmetadata: {name: etl}\nspec: {templates: [{name: main, container: {image: alpine}}, {name: seq, steps: [[{name: a, template: main}]]}]}", []string{
			"bad", "badfalse", "metadata.colour", "spec.specbad", "spec.templates[].container.contbad", "spec.templates[].steps[][].stepbad",
		}},
		{cron, "kind: CronWorkflow\nmetadata: {name: c}", []string{"spec.cronbad", "spec.workflowSpec.specbad"}},
		{orig, orig, nil},
	} {
		got, err := DroppedPaths([]byte(tc.orig), []byte(tc.out))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("got %q\nwant %q", got, tc.want)
		}
	}
}

func TestBadYAMLIsSaidInWords(t *testing.T) {
	_, err := Decompile([]byte("a: b\nc: d: e\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "This isn't valid YAML.") || !strings.Contains(err.Error(), "line 2") ||
		strings.Contains(err.Error(), "mapping values") {
		t.Errorf("got %v", err)
	}
	var d interface{ Detail() string }
	if !errors.As(err, &d) || !strings.Contains(d.Detail(), "mapping values") {
		t.Errorf("no parser detail in %v", err)
	}
	_, err = Decompile([]byte("just some words"))
	if err == nil || err.Error() != "the manifest has to be a set of key: value fields, not text" {
		t.Errorf("got %v", err)
	}
	_, err = Decompile([]byte("kind: [a]\n"))
	if err == nil || strings.Contains(err.Error(), "isn't valid YAML") || !strings.Contains(err.Error(), "kind has to be text, not a list") {
		t.Errorf("got %v", err)
	}
}

// The parser can name the line before the broken one, so the hint covers the line below too.
func TestBadYAMLHintCoversTheLineBelow(t *testing.T) {
	_, err := Decompile([]byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: a\nspec:\n  entrypoint: main\n templates:\n  - name: main\n    container:\n      image: alpine\n"))
	want := "This isn't valid YAML. Check line 6 and the lines just above and below it: indentation, colons and quotes."
	if err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
	want = "This isn't valid YAML. Check the indentation, colons and quotes."
	if got := (yamlSyntaxError{errors.New("yaml: no line here")}).Error(); got != want {
		t.Errorf("got %q", got)
	}
}
