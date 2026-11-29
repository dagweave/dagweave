package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// run-script is the most used node type in the catalog and its source is the whole of
// what the step does. It goes into a ScriptTemplate body rather than out as an
// argument, so this parses the manifest and compares instead of grepping: a script
// is multi-line by nature and comes out as a block scalar with every line indented.
func TestBlueprintScriptSourceSurvives(t *testing.T) {
	dir := "../marketplace/catalog"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	compared, missing := 0, 0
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
		sources := map[string]bool{}
		for _, tmpl := range templates {
			if tmpl.Script != nil {
				sources[tmpl.Script.Source] = true
			}
		}
		for _, n := range bp.Nodes {
			if n.TypeID != "run-script" {
				continue
			}
			src, _ := n.Config["source"].(string)
			if src == "" || strings.Contains(src, "{{") {
				continue
			}
			compared++
			if !sources[src] {
				t.Errorf("%s: a run-script's source is not carried by any script template", e.Name())
				missing++
			}
		}
	}
	t.Logf("compared %d script sources, %d missing", compared, missing)
	if compared < 15 {
		t.Fatalf("only %d sources compared; proves nothing", compared)
	}
}
