package decompiler

import (
	"encoding/json"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type stepTypes map[string]string

func readStepTypes(meta *metav1.ObjectMeta) stepTypes {
	raw, ok := meta.Annotations[ir.StepTypesAnnotation]
	if !ok {
		return nil
	}
	delete(meta.Annotations, ir.StepTypesAnnotation)
	if len(meta.Annotations) == 0 {
		meta.Annotations = nil
	}
	var types stepTypes
	if json.Unmarshal([]byte(raw), &types) != nil {
		return nil
	}
	return types
}

func (s stepTypes) blueprint(name string) (registry.Blueprint, bool) {
	if id, ok := s[name]; ok {
		if bp, err := registry.Get(id); err == nil {
			return bp, true
		}
	}
	return registry.BlueprintForTemplate(name)
}
