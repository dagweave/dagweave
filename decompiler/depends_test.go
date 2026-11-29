// A task's depends can ask for a result, such as running D only once B has failed.
// The import kept the step names as edges and dropped the rest, so the compiled
// copy waited for B to succeed instead.

package decompiler

import "testing"

func TestAuthoredDependsSurvivesRoundTrip(t *testing.T) {
	for _, c := range []struct{ file, task, want string }{
		{"dag-continue-on-fail.yaml", "D", "B.Failed && C"},
		{"dag-enhanced-depends.yaml", "should-execute-1", "A && (C.Succeeded || C.Failed)"},
		{"dag-enhanced-depends.yaml", "should-execute-2", "B || C"},
	} {
		wf, w, _ := roundTripCorpus(t, c.file)
		for _, n := range wf.Nodes {
			if n.ID == c.task && n.Depends != c.want {
				t.Errorf("%s: node %s depends = %q, want %q", c.file, c.task, n.Depends, c.want)
			}
		}
		found := false
		for _, tmpl := range w.Spec.Templates {
			if tmpl.DAG == nil {
				continue
			}
			for _, task := range tmpl.DAG.Tasks {
				if task.Name == c.task {
					found = true
					if task.Depends != c.want {
						t.Errorf("%s: compiled task %s depends = %q, want %q", c.file, c.task, task.Depends, c.want)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s: no compiled task %s", c.file, c.task)
		}
	}
}

// A plain list of steps is what the compiler writes from the edges, so the node keeps no copy.
func TestPlainDependsStaysOnTheEdges(t *testing.T) {
	wf, _, _ := roundTripCorpus(t, "dag-diamond.yaml")
	for _, n := range wf.Nodes {
		if n.Depends != "" {
			t.Errorf("node %s carries depends %q", n.ID, n.Depends)
		}
	}
}
