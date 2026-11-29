package compiler

import (
	"fmt"
	"strings"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// ValidateRunnable rejects a workflow that would compile to an Argo Workflow the
// cluster cannot run, before it is dispatched, so the caller gets a 4xx instead
// of a run that lands on the cluster and fails there with a bare "FAILED 0/0".
// One required input is checked: a container/script leaf with no image, since an
// Argo container/script template needs one.
//
// An artifact input port with no producer is not refused: the compiler emits an
// unsupplied input as optional, and ValidateArgoAccepts checks the admission rule
// against the compiled manifest.
//
// It is called on the run path only, so publishing and Get-YAML are unaffected.
func ValidateRunnable(raw []byte) error {
	wf, err := ir.Parse(raw)
	if err != nil {
		return err
	}
	for _, n := range wf.Nodes {
		if n.TypeID == registry.RawTemplateTypeID {
			continue
		}
		bp, err := registry.Resolve(n.TypeID, n.NodeVersion)
		if err != nil {
			continue // an unknown type is reported elsewhere (indexNodes)
		}
		if err := validateNodeImage(n, bp); err != nil {
			return err
		}
	}
	return nil
}

// validateNodeImage rejects a container/script leaf node whose compiled template
// carries no image. An Argo container/script template requires an image; one
// compiled empty is dispatched and fails on the cluster with a bare
// "FAILED 0/0". Instead of enumerating node types, it asks the blueprint for the
// template it would emit (the same projection compile.go uses) and inspects that:
// a leaf that models a container or script exposes its image there, so any such
// node is covered, while non-pod leaves (resource/http/suspend) have no
// container/script section and are skipped.
func validateNodeImage(n ir.Node, bp registry.Blueprint) error {
	tmpl := bp.Template(n.Config)
	var image string
	switch {
	case tmpl.Container != nil:
		image = tmpl.Container.Image
	case tmpl.Script != nil:
		image = tmpl.Script.Image
	default:
		return nil // not a container/script leaf; no image to require
	}
	if strings.TrimSpace(image) != "" {
		return nil
	}
	label := n.Name
	if label == "" {
		label = n.ID
	}
	return fmt.Errorf("step %q is missing a container image", label)
}
