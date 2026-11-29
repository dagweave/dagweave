package decompiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// A template named from any reference below the entrypoint, not only task.template or step.template, must not be pruned.
func TestReachabilityWalkFollowsEveryReferenceKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "nested task onExit",
			want: "nested-exit",
			src: `
  - name: main
    dag:
      tasks: [{name: inner, template: sub}]
  - name: sub
    dag:
      tasks: [{name: work, template: work, onExit: nested-exit}]
  - name: work
    container: {image: alpine, command: [echo, work]}
  - name: nested-exit
    container: {image: alpine, command: [echo, "nested exit"]}
`,
		},
		{
			name: "nested task hook",
			want: "hooked",
			src: `
  - name: main
    dag:
      tasks: [{name: inner, template: sub}]
  - name: sub
    dag:
      tasks:
      - name: work
        template: work
        hooks:
          running: {template: hooked, expression: "true"}
  - name: work
    container: {image: alpine, command: [echo, work]}
  - name: hooked
    container: {image: alpine, command: [echo, hooked]}
`,
		},
		{
			name: "nested step onExit",
			want: "step-exit",
			src: `
  - name: main
    dag:
      tasks: [{name: inner, template: sub}]
  - name: sub
    steps:
    - - {name: work, template: work, onExit: step-exit}
  - name: work
    container: {image: alpine, command: [echo, work]}
  - name: step-exit
    container: {image: alpine, command: [echo, "step exit"]}
`,
		},
		{
			name: "nested step hook",
			want: "step-hooked",
			src: `
  - name: main
    dag:
      tasks: [{name: inner, template: sub}]
  - name: sub
    steps:
    - - name: work
        template: work
        hooks:
          running: {template: step-hooked, expression: "true"}
  - name: work
    container: {image: alpine, command: [echo, work]}
  - name: step-hooked
    container: {image: alpine, command: [echo, hooked]}
`,
		},
		{
			name: "inline body reference",
			want: "deep",
			src: `
  - name: main
    dag:
      tasks:
      - name: inner
        inline:
          dag:
            tasks: [{name: deep, template: deep}]
  - name: deep
    container: {image: alpine, command: [echo, deep]}
`,
		},
		{
			name: "exit handler's own task onExit",
			want: "deep-exit",
			src: `
  - name: main
    container: {image: alpine, command: [echo, main]}
  - name: exit-dag
    dag:
      tasks: [{name: t, template: leaf, onExit: deep-exit}]
  - name: leaf
    container: {image: alpine, command: [echo, leaf]}
  - name: deep-exit
    container: {image: alpine, command: [echo, "deep exit"]}
`,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			head := "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: reach-\nspec:\n  entrypoint: main\n"
			if strings.Contains(tc.src, "name: exit-dag") {
				head += "  onExit: exit-dag\n"
			}
			out := roundTripYAML(t, head+"  templates:"+tc.src)
			assertNoDanglingTemplates(t, out)

			var w wfv1.Workflow
			if err := yaml.Unmarshal(out, &w); err != nil {
				t.Fatalf("parse compiled output: %v\n%s", err, out)
			}
			for i := range w.Spec.Templates {
				if w.Spec.Templates[i].Name == tc.want {
					return
				}
			}
			t.Errorf("template %q was pruned as unreachable:\n%s", tc.want, out)
		})
	}
}
