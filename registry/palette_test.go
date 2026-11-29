package registry

import "testing"

// paletteOffered is what the node picker enumerates: every row of
// GET /api/node-types minus the paletteHidden ones the builder drops
// (App.tsx stepItems). Anything missing here cannot be added to a canvas
// except by importing a workflow that already contains it.
func paletteOffered() []NodeTypeInfo {
	var out []NodeTypeInfo
	for _, info := range NodeTypes() {
		if !info.PaletteHidden {
			out = append(out, info)
		}
	}
	return out
}

func hasArtifactPort(ports []Port) bool {
	for _, p := range ports {
		if p.Type == PortArtifact {
			return true
		}
	}
	return false
}

// The git blueprints have to be pickable. The catalog copies that replaced them
// carry no ports, so they cannot hand a working tree to anything; only these two
// can, and a step that wants one has nowhere else to get it.
func TestPaletteOffersTheGitNodes(t *testing.T) {
	missing := map[string]bool{"git-checkout": true, "git-commit-push": true}
	for _, info := range paletteOffered() {
		delete(missing, info.TypeID)
	}
	for typeID := range missing {
		t.Errorf("the node picker does not offer %q, so an author cannot add one from an empty canvas", typeID)
	}
}

// Every artifact-consuming node (run-script, run-container, git-commit-push)
// re-exports the working tree it was handed, so a canvas built only from those
// has no origin and every step runs against an empty /work. The picker must offer
// at least one node that produces a working tree without needing one.
func TestPaletteCanOriginateAWorkingTree(t *testing.T) {
	for _, info := range paletteOffered() {
		if !hasArtifactPort(info.Ports.Inputs) && hasArtifactPort(info.Ports.Outputs) {
			return
		}
	}
	t.Fatal("no pickable node produces an artifact without consuming one, so no artifact input can ever be satisfied from an empty canvas")
}
