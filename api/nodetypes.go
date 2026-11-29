// What a model may write. The registry already holds every node type an IR
// document can place, the fields each one's config takes, and which of them get
// a pod. This hands that over, read-only, so a draft names fields that exist
// instead of guessing at them. The list is read off the registry on every call,
// so a node type added there shows up here with nothing edited.
//
// The validate endpoint is the other half: this one stops a fault being written,
// that one finds it after.

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/registry"
)

// nodeTypeIDParam narrows the answer to one type, named as an IR node names it.
const nodeTypeIDParam = "typeId"

// nodeTypeEntry is one node type as an author needs it. The palette's changelog
// and trust fields are absent: neither says anything about what a config takes.
type nodeTypeEntry struct {
	TypeID      string `json:"typeId"`
	Label       string `json:"label"`
	Description string `json:"description"`
	// Version is what a node's nodeVersion must quote to pin this type.
	Version string `json:"version"`
	// Core false marks a type that reaches past the workflow itself: a Kubernetes resource, a plugin or a container set.
	Core bool `json:"core"`
	// PodBased says the node gets a pod, so its advanced block (resources, env, placement) reaches something.
	PodBased bool `json:"podBased"`
	// PaletteHidden marks a type that exists so a foreign Argo template imports faithfully.
	PaletteHidden bool           `json:"paletteHidden"`
	Ports         registry.Ports `json:"ports"`
	// Carried only when one type was named; every schema at once is bulk a caller rarely wants.
	ConfigSchema json.RawMessage `json:"configSchema,omitempty"`
}

// v1NodeTypes answers with every node type as a summary, or with the one typeId
// names, its config schema attached. An unknown id gets a 404 listing the ids
// that exist, so a misspelling is corrected in one call.
func (s *Server) v1NodeTypes(w http.ResponseWriter, r *http.Request) {
	types := registry.NodeTypes()
	wanted := r.URL.Query().Get(nodeTypeIDParam)
	out := make([]nodeTypeEntry, 0, len(types))
	for _, t := range types {
		if wanted != "" && t.TypeID != wanted {
			continue
		}
		entry := nodeTypeEntry{
			TypeID:        t.TypeID,
			Label:         t.Label,
			Description:   t.Description,
			Version:       t.Version,
			Core:          t.Core,
			PodBased:      t.PodBased,
			PaletteHidden: t.PaletteHidden,
			Ports:         t.Ports,
		}
		if wanted != "" {
			entry.ConfigSchema = t.ConfigSchema
		}
		out = append(out, entry)
	}
	if wanted != "" && len(out) == 0 {
		writeError(w, http.StatusNotFound, unknownNodeTypeError(wanted, types))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// unknownNodeTypeError names every id that does exist, off the same list the endpoint serves.
func unknownNodeTypeError(wanted string, types []registry.NodeTypeInfo) error {
	ids := make([]string, 0, len(types))
	for _, t := range types {
		ids = append(ids, t.TypeID)
	}
	return fmt.Errorf("There's no step type %q. The step types are: %s", wanted, strings.Join(ids, ", "))
}
