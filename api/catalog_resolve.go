package api

import (
	"encoding/json"
	"fmt"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// catalogRefError marks a resolve failure caused by the posted IR (an unknown
// catalog item, malformed nodes) and not by a store/registry failure, so the
// save handlers can answer 400 instead of 500. Store errors from ResolveOrMint /
// SetVetted are returned bare and surface as 500.
type catalogRefError struct{ err error }

func (e *catalogRefError) Error() string { return e.err.Error() }
func (e *catalogRefError) Unwrap() error { return e.err }

// resolveCatalogRefs is the resolve seam: before a workflow
// IR is persisted, it turns every catalog-ref node authored from the catalog (one
// carrying an ItemID) into a deployable base-vN templateRef. For each such node it
//   - looks the catalog item up by (ItemID, Semver) in the vendored catalog bundle;
//   - takes the item's authored WFT body and computes its content hash the same way
//     resolveRegistry does (compiler.ChildContentHash);
//   - ResolveOrMint(owner, ItemID, hash, body, configSchema) -&gt; base-vN, which
//     dedups on content hash so re-saving the same item is idempotent (no v2);
//   - marks that base-vN vetted, since it is a dagweave-authored building block;
//   - writes base-vN into the node's WFTName and the WFT's spec.entrypoint into its
//     Template.
//
// The rewritten IR is returned for persistence, so the run path (compiler.Compile),
// the compile/bundle path, and the deploy path all see WFTName=base-vN. The deploy
// path (ensureTemplatesInstalled -&gt; GetTemplate(owner, base-vN)) then finds the WFT
// body stored under that name and applies it to the cluster with no deploy-path
// change. Ref-counting flows through the existing compile?mode=registry path:
// referencedTemplateNames walks the resolved root for the base-vN templateRef.
//
// No-op (body returned unchanged) when no registry is configured, when there are no
// catalog-ref nodes, or when a catalog-ref node has no ItemID (an already-resolved
// or imported node). An ItemID that names no embedded catalog item is a client
// error (*catalogRefError).
func (s *Server) resolveCatalogRefs(owner string, body []byte) ([]byte, error) {
	if s.Templates == nil {
		return body, nil
	}
	// Parse only enough to reach the nodes; every other field is preserved verbatim
	// so this is a surgical rewrite, not a lossy re-marshal through ir.Workflow.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, &catalogRefError{fmt.Errorf("parse workflow IR: %w", err)}
	}
	rawNodes, ok := top["nodes"]
	if !ok {
		return body, nil
	}
	var nodes []json.RawMessage
	if err := json.Unmarshal(rawNodes, &nodes); err != nil {
		return nil, &catalogRefError{fmt.Errorf("parse workflow nodes: %w", err)}
	}

	changed := false
	for i, rawNode := range nodes {
		var meta struct {
			TypeID string          `json:"typeId"`
			Config json.RawMessage `json:"config"`
		}
		if err := json.Unmarshal(rawNode, &meta); err != nil {
			return nil, &catalogRefError{fmt.Errorf("parse node: %w", err)}
		}
		if meta.TypeID != registry.CatalogRefTypeID || len(meta.Config) == 0 {
			continue
		}
		var cfg ir.CatalogRefConfig
		if err := json.Unmarshal(meta.Config, &cfg); err != nil {
			return nil, &catalogRefError{fmt.Errorf("parse catalog-ref config: %w", err)}
		}
		// Only nodes authored from the catalog carry ItemID; a node with an explicit
		// WFTName and no ItemID is already resolved (e.g. an import), so leave it as-is.
		if cfg.ItemID == "" {
			continue
		}

		item := findCatalogItem(cfg.ItemID, cfg.Semver)
		if item == nil {
			return nil, &catalogRefError{fmt.Errorf("catalog-ref node references unknown catalog item %q (semver %q)", cfg.ItemID, cfg.Semver)}
		}
		wftBody := []byte(item.WFT)
		hash, err := compiler.ChildContentHash(wftBody)
		if err != nil {
			return nil, &catalogRefError{fmt.Errorf("catalog item %q: hash WFT: %w", item.ID, err)}
		}
		entrypoint, err := wftEntrypoint(wftBody)
		if err != nil {
			return nil, &catalogRefError{fmt.Errorf("catalog item %q: %w", item.ID, err)}
		}
		name, _, err := s.Templates.ResolveOrMint(owner, item.ID, hash, json.RawMessage(wftBody), item.ConfigSchema)
		if err != nil {
			return nil, err
		}
		// A catalog WFT is a dagweave-authored building block: protect it from GC.
		if err := s.Templates.SetVetted(owner, name, true); err != nil {
			return nil, err
		}

		cfg.WFTName = name
		cfg.Template = entrypoint
		newCfg, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		// Splice the rewritten config back into the node, preserving its other fields.
		var nodeMap map[string]json.RawMessage
		if err := json.Unmarshal(rawNode, &nodeMap); err != nil {
			return nil, err
		}
		nodeMap["config"] = newCfg
		newNode, err := json.Marshal(nodeMap)
		if err != nil {
			return nil, err
		}
		nodes[i] = newNode
		changed = true
	}

	if !changed {
		return body, nil
	}
	newNodes, err := json.Marshal(nodes)
	if err != nil {
		return nil, err
	}
	top["nodes"] = newNodes
	return json.Marshal(top)
}

// findCatalogItem returns the vendored catalog item with the given id. When semver
// is empty any version matches (first by the bundle's sorted order); otherwise the
// version must match exactly. Returns nil when no item matches.
func findCatalogItem(itemID, semver string) *catalog.CatalogItem {
	for _, it := range catalog.List() {
		if it.ID != itemID {
			continue
		}
		if semver == "" || it.Version == semver {
			match := it
			return &match
		}
	}
	return nil
}

// wftEntrypoint pulls spec.entrypoint out of an authored WorkflowTemplate YAML,
// the template name a catalog-ref node's templateRef targets.
func wftEntrypoint(wftYAML []byte) (string, error) {
	var wft struct {
		Spec struct {
			Entrypoint string `json:"entrypoint"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(wftYAML, &wft); err != nil {
		return "", fmt.Errorf("parse WFT entrypoint: %w", err)
	}
	if wft.Spec.Entrypoint == "" {
		return "", fmt.Errorf("WFT has no spec.entrypoint")
	}
	return wft.Spec.Entrypoint, nil
}

// wftInputParameters returns the entrypoint template's declared input parameters
// (name + optional default) from a WorkflowTemplate YAML: the arguments a reference
// node passes when it templateRefs this WFT. It backs the "My Templates" reference
// node's params form. Returns an empty (non-nil) slice when the entrypoint template
// declares none or cannot be found.
func wftInputParameters(wftYAML []byte, entrypoint string) ([]templateParam, error) {
	var wft struct {
		Spec struct {
			Templates []struct {
				Name   string `json:"name"`
				Inputs struct {
					Parameters []struct {
						Name    string  `json:"name"`
						Default *string `json:"default"`
					} `json:"parameters"`
				} `json:"inputs"`
			} `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(wftYAML, &wft); err != nil {
		return nil, fmt.Errorf("parse WFT inputs: %w", err)
	}
	out := []templateParam{}
	for _, t := range wft.Spec.Templates {
		if t.Name != entrypoint {
			continue
		}
		for _, p := range t.Inputs.Parameters {
			tp := templateParam{Name: p.Name}
			if p.Default != nil {
				tp.Default = *p.Default
			}
			out = append(out, tp)
		}
	}
	return out, nil
}
