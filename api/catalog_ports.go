package api

import (
	"encoding/json"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/registry"
	"sigs.k8s.io/yaml"
)

// catalogOutputPorts are the outputs a catalogue item's entrypoint declares. A step
// dropped from the item copies them into its config, which makes them ports a later
// step can wire from.
func catalogOutputPorts(wft string) []registry.Port {
	var t wfv1.WorkflowTemplate
	if err := yaml.Unmarshal([]byte(wft), &t); err != nil {
		return []registry.Port{}
	}
	for _, tmpl := range t.Spec.Templates {
		if tmpl.Name == t.Spec.Entrypoint {
			raw, _ := json.Marshal(map[string]any{"outputs": tmpl.Outputs})
			return append([]registry.Port{}, registry.DeclaredPorts(raw).Outputs...)
		}
	}
	return []registry.Port{}
}
