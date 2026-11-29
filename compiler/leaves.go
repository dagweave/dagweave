package compiler

import (
	apiv1 "k8s.io/api/core/v1"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// LeafTemplate is one template the top-level steps run: the ids of the steps
// that run it and the container resources it compiles to.
type LeafTemplate struct {
	Nodes     []string
	Resources apiv1.ResourceRequirements
}

// LeafTemplates maps each template a top-level step runs, by the name Argo
// runs it under, to the steps that run it. Steps with identical bodies share
// one template, so a name can map to several. Subflow, catalog-ref and inline
// steps run no leaf template of their own and are left out.
func LeafTemplates(raw []byte) (map[string]LeafTemplate, error) {
	r, err := build(raw, Options{})
	if err != nil {
		return nil, err
	}
	// The same list processGraph named the tasks from.
	graph := make([]ir.Node, 0, len(r.wf.Nodes))
	for _, n := range r.wf.Nodes {
		if n.TypeID != registry.WorkflowTemplateRefTypeID {
			graph = append(graph, n)
		}
	}
	byID := make(map[string]ir.Node, len(graph))
	for _, n := range graph {
		byID[n.ID] = n
	}
	byTask := map[string]ir.Node{}
	for id, name := range taskNameMap(graph) {
		byTask[name] = byID[id]
	}
	out := map[string]LeafTemplate{}
	for _, t := range r.tasks {
		n, ok := byTask[t.Name]
		if !ok || t.Template == "" || n.TypeID == registry.SubflowTypeID {
			continue
		}
		leaf := out[t.Template]
		leaf.Nodes = append(leaf.Nodes, n.ID)
		if tmpl, ok := r.byName[t.Template]; ok {
			switch {
			case tmpl.Container != nil:
				leaf.Resources = tmpl.Container.Resources
			case tmpl.Script != nil:
				leaf.Resources = tmpl.Script.Resources
			}
		}
		out[t.Template] = leaf
	}
	return out, nil
}
