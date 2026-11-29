package compiler

import (
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

func loops(n ir.Node) bool {
	return n.ForEach != nil || len(n.WithItems) > 0 || n.WithSequence != nil
}

// hoistItemReads moves every {{item}} read out of a looping node's template and
// returns the arguments its task has to carry instead. Argo substitutes item into
// the task alone (expandTask, workflow/controller/dag.go:903 at v4.1.2), so a
// template that reads {{item.x}} is refused at submit, and one that reads
// {{item}} runs with the tag left in. Each read becomes an input the template
// declares, filled by an argument holding the read itself.
func hoistItemReads(tmpl *wfv1.Template) ([]wfv1.Parameter, error) {
	body, err := json.Marshal(tmpl)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, p := range tmpl.Inputs.Parameters {
		taken[p.Name] = true
	}
	moved := map[string]string{}
	var args []wfv1.Parameter
	var clash error
	rewritten := registry.ItemRead.ReplaceAllStringFunc(string(body), func(tag string) string {
		read := registry.ItemRead.FindStringSubmatch(tag)[1]
		name, ok := moved[read]
		if !ok {
			name = registry.ItemInputName(read)
			if taken[name] && clash == nil {
				clash = fmt.Errorf("template %q: {{%s}} has to move into an input called %q so the loop can fill it, and that name is already in use", tmpl.Name, read, name)
			}
			taken[name] = true
			moved[read] = name
			args = append(args, wfv1.Parameter{Name: name, Value: wfv1.AnyStringPtr("{{" + read + "}}")})
		}
		return "{{inputs.parameters." + name + "}}"
	})
	if clash != nil || len(args) == 0 {
		return nil, clash
	}
	var out wfv1.Template
	if err := json.Unmarshal([]byte(rewritten), &out); err != nil {
		return nil, err
	}
	for _, a := range args {
		out.Inputs.Parameters = append(out.Inputs.Parameters, wfv1.Parameter{Name: a.Name})
	}
	*tmpl = out
	return args, nil
}
