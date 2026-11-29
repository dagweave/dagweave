package decompiler

import (
	"testing"
)

// A leaf a node re-emits under a content-hash name must be re-pointed at wherever a passthrough template names it.
func TestRenamedLeafIsRepointedEverywhere(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
	}{
		{
			name: "task onExit",
			src: `
  - name: exit-body
    dag:
      tasks: [{name: t, template: leaf, onExit: shared}]
`,
		},
		{
			name: "step onExit",
			src: `
  - name: exit-body
    steps:
    - - {name: t, template: leaf, onExit: shared}
`,
		},
		{
			name: "step hook",
			src: `
  - name: exit-body
    steps:
    - - name: t
        template: leaf
        hooks:
          running: {template: shared, expression: "true"}
`,
		},
		{
			name: "inline body",
			src: `
  - name: exit-body
    dag:
      tasks:
      - name: t
        inline:
          dag:
            tasks: [{name: deep, template: shared}]
`,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			src := `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: repoint-
spec:
  entrypoint: main
  onExit: exit-body
  templates:
  - name: main
    dag:
      tasks: [{name: a, template: shared}]
  - name: leaf
    container: {image: alpine, command: [echo, leaf]}
  - name: shared
    container: {image: alpine, command: [echo, shared]}` + tc.src
			out := roundTripYAML(t, src)
			assertNoDanglingTemplates(t, out)
		})
	}
}
