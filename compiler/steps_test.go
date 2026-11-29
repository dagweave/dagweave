// tasksToSteps decides whether re-emitting a graph as steps still means the same
// thing. A wrongly-grouped steps template silently runs a different workflow to
// the one the author wrote. These cases pin both directions of the decision,
// including the `depends` result conditions that steps cannot express in any
// grouping.

package compiler

import (
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func task(name, depends string) wfv1.DAGTask {
	return wfv1.DAGTask{Name: name, Template: name, Depends: depends}
}

func layout(groups []wfv1.ParallelSteps) string {
	out := ""
	for _, g := range groups {
		out += "["
		for i, s := range g.Steps {
			if i > 0 {
				out += " "
			}
			out += s.Name
		}
		out += "]"
	}
	return out
}

func TestTasksToSteps(t *testing.T) {
	for _, c := range []struct {
		name  string
		tasks []wfv1.DAGTask
		want  string
	}{
		{
			name:  "sequential chain",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", "a"), task("c", "b")},
			want:  "[a][b][c]",
		},
		{
			name:  "one group of parallel roots",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", "")},
			want:  "[a b]",
		},
		{
			name:  "fan out then fan in",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", "a"), task("c", "a"), task("d", "b && c")},
			want:  "[a][b c][d]",
		},
		{
			name:  "dependency on an earlier group is implied by the ordering",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", "a"), task("c", "a && b")},
			want:  "[a][b][c]",
		},
		{
			name:  "a subset of the previous group has no grouping",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", ""), task("c", "a")},
			want:  "",
		},
		{
			name:  "a root beside a later phase has no grouping",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", "a"), task("c", "")},
			want:  "",
		},
		{
			name:  "a result condition has no grouping",
			tasks: []wfv1.DAGTask{task("a", ""), task("b", ""), task("c", "a.Succeeded || b.Failed")},
			want:  "",
		},
		{
			name:  "no tasks",
			tasks: nil,
			want:  "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			groups, ok := tasksToSteps(c.tasks)
			if c.want == "" {
				if ok {
					t.Errorf("converted to %s, want a fallback to dag", layout(groups))
				}
				return
			}
			if !ok {
				t.Fatalf("fell back to dag, want %s", c.want)
			}
			if got := layout(groups); got != c.want {
				t.Errorf("grouping = %s, want %s", got, c.want)
			}
		})
	}
}

// The legacy dependencies list means the same as a plain depends conjunction.
func TestTasksToStepsReadsLegacyDependencies(t *testing.T) {
	tasks := []wfv1.DAGTask{
		{Name: "a"},
		{Name: "b", Dependencies: []string{"a"}},
	}
	groups, ok := tasksToSteps(tasks)
	if !ok {
		t.Fatal("fell back to dag on a dependencies list")
	}
	if got := layout(groups); got != "[a][b]" {
		t.Errorf("grouping = %s, want [a][b]", got)
	}
}

func TestRewriteTaskScope(t *testing.T) {
	for in, want := range map[string]string{
		"{{tasks.a.outputs.result}}":    "{{steps.a.outputs.result}}",
		"{{ tasks.a.id }}":              "{{ steps.a.id }}",
		"{{workflow.name}}":             "{{workflow.name}}",
		"{{inputs.parameters.tasks}}":   "{{inputs.parameters.tasks}}",
		"a {{tasks.x.y}} b {{tasks.z}}": "a {{steps.x.y}} b {{steps.z}}",
		// Inside {{=...}} only a real tasks identifier moves, never text in quotes.
		"{{=tasks.a.outputs.result == 'x'}}":                          "{{=steps.a.outputs.result == 'x'}}",
		"{{=tasks['my-step'].outputs.result}}":                        "{{=steps['my-step'].outputs.result}}",
		`{{=tasks["my-step"].status == "Succeeded"}}`:                 `{{=steps["my-step"].status == "Succeeded"}}`,
		"{{= asInt(tasks.a.outputs.result) > 2 && tasks.b.id != ''}}": "{{= asInt(steps.a.outputs.result) > 2 && steps.b.id != ''}}",
		"{{=tasks.a.outputs.result == 'tasks.a'}}":                    "{{=steps.a.outputs.result == 'tasks.a'}}",
		`{{="see tasks.a" + workflow.name}}`:                          `{{="see tasks.a" + workflow.name}}`,
		"{{=inputs.parameters.tasks}}":                                "{{=inputs.parameters.tasks}}",
		"{{=let tasks = 1; tasks + 1}}":                               "{{=let tasks = 1; tasks + 1}}",
		"{{=tasks.a.outputs.result == 'unclosed}}":                    "{{=tasks.a.outputs.result == 'unclosed}}",
		"é {{=tasks.a.id}} {{tasks.b.id}}":                            "é {{=steps.a.id}} {{steps.b.id}}",
	} {
		if got := rewriteTaskScope(in); got != want {
			t.Errorf("rewriteTaskScope(%q) = %q, want %q", in, got, want)
		}
	}
}
