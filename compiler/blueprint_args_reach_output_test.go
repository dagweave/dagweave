package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/registry"
)

// args and env do not ride out as arguments the way image and command do: they are
// baked into the template body and read back off it. A substring test cannot
// check them, because a multi-line arg becomes a block scalar with every line
// indented and escaped quotes come out escaped differently. Parsing the manifest
// and comparing the actual []string avoids all of that.
func TestBlueprintArgsSurviveCompilation(t *testing.T) {
	dir := "../marketplace/catalog"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	compared, envCompared, missing := 0, 0, 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var bp struct {
			Nodes []struct {
				TypeID string         `json:"typeId"`
				Config map[string]any `json:"config"`
			} `json:"nodes"`
		}
		if json.Unmarshal(raw, &bp) != nil {
			continue
		}
		out, err := Compile(raw)
		if err != nil {
			continue
		}
		// A cron blueprint compiles to a CronWorkflow, which nests the spec under
		// spec.workflowSpec, so unmarshalling everything as a Workflow silently
		// yields no templates at all and the comparison proves nothing.
		var kind struct {
			Kind string `json:"kind"`
		}
		if yaml.Unmarshal(out, &kind) != nil {
			continue
		}
		var templates []wfv1.Template
		switch kind.Kind {
		case "CronWorkflow":
			var cw wfv1.CronWorkflow
			if yaml.Unmarshal(out, &cw) != nil {
				continue
			}
			templates = cw.Spec.WorkflowSpec.Templates
		default:
			var wf wfv1.Workflow
			if yaml.Unmarshal(out, &wf) != nil {
				continue
			}
			templates = wf.Spec.Templates
		}
		// Every arg list the manifest actually carries, from any container, and
		// every environment variable name it sets.
		var got [][]string
		envNames := map[string]bool{}
		for _, tmpl := range templates {
			if tmpl.Container != nil {
				got = append(got, tmpl.Container.Args)
				for _, ev := range tmpl.Container.Env {
					envNames[ev.Name] = true
				}
			}
			if tmpl.Script != nil {
				got = append(got, tmpl.Script.Args)
				for _, ev := range tmpl.Script.Env {
					envNames[ev.Name] = true
				}
			}
		}
		for _, n := range bp.Nodes {
			// env travels the same route as args, baked into the template body, and a
			// dropped variable is silent: the step runs and reads an empty string.
			if envs, ok := n.Config["env"].([]any); ok {
				for _, ev := range envs {
					m, ok := ev.(map[string]any)
					if !ok {
						continue
					}
					name, _ := m["name"].(string)
					if name == "" {
						continue
					}
					envCompared++
					if !envNames[name] {
						t.Errorf("%s: node %s sets env %q, absent from the manifest", e.Name(), n.TypeID, name)
						missing++
					}
				}
			}
			want, _ := n.Config["args"].([]any)
			if len(want) == 0 {
				continue
			}
			var wantS []string
			for _, a := range want {
				if s, ok := a.(string); ok {
					// A looping node's item reads move onto its task, so the body reads each one as an input.
					wantS = append(wantS, registry.ItemRead.ReplaceAllStringFunc(s, func(tag string) string {
						return "{{inputs.parameters." + registry.ItemInputName(registry.ItemRead.FindStringSubmatch(tag)[1]) + "}}"
					}))
				}
			}
			if len(wantS) == 0 {
				continue
			}
			compared++
			found := false
			for _, g := range got {
				if equalStrings(g, wantS) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: want %#v\n   got %#v", e.Name(), wantS, got)
				missing++
			}
		}
	}
	t.Logf("compared %d arg lists and %d env vars, %d not found in the manifest", compared, envCompared, missing)
	if compared < 10 {
		t.Fatalf("only %d arg lists compared; proves nothing", compared)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
