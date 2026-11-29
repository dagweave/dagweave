package decompiler

import (
	"encoding/json"
	"slices"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/registry"
)

// lowerItemReads undoes the compiler moving a looping node's item reads onto its
// task, so the node's config reads {{item}} again. An input goes back only when
// its argument is exactly the read the input is named after, which a hand-written
// template passing the item on under a name of its own never matches.
func lowerItemReads(tmpl wfv1.Template, task wfv1.DAGTask) (wfv1.Template, error) {
	if len(task.WithItems) == 0 && task.WithParam == "" && task.WithSequence == nil {
		return tmpl, nil
	}
	reads := map[string]string{}
	for _, a := range task.Arguments.Parameters {
		if a.Value == nil {
			continue
		}
		v := a.Value.String()
		if m := registry.ItemRead.FindStringSubmatch(v); m != nil && m[0] == v && registry.ItemInputName(m[1]) == a.Name {
			reads[a.Name] = "{{" + m[1] + "}}"
		}
	}
	if len(reads) == 0 {
		return tmpl, nil
	}
	body, err := json.Marshal(tmpl)
	if err != nil {
		return tmpl, err
	}
	s := string(body)
	for name, read := range reads {
		s = strings.ReplaceAll(s, "{{inputs.parameters."+name+"}}", read)
	}
	var out wfv1.Template
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return tmpl, err
	}
	out.Inputs.Parameters = slices.DeleteFunc(out.Inputs.Parameters, func(p wfv1.Parameter) bool {
		_, moved := reads[p.Name]
		return moved
	})
	return out, nil
}
