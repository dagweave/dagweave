package api

import (
	"encoding/json"
	"log"
	"strconv"
	"strings"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// templateRefNames is every namespaced WorkflowTemplate a workflow calls, which is
// what a run installs: config.wftName on its steps, subflows included, and
// settings.workflowTemplateRef. A cluster-scoped call names another object, so it
// is left out, as in referencedTemplateNames.
func templateRefNames(body []byte) []string {
	var doc struct {
		Nodes    []json.RawMessage `json:"nodes"`
		Settings struct {
			WorkflowTemplateRef *ir.WorkflowTemplateRef `json:"workflowTemplateRef"`
		} `json:"settings"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	if ref := doc.Settings.WorkflowTemplateRef; ref != nil && ref.Name != "" && !ref.ClusterScope {
		seen[ref.Name] = true
		out = append(out, ref.Name)
	}
	var walk func(nodes []json.RawMessage)
	walk = func(nodes []json.RawMessage) {
		for _, raw := range nodes {
			var n struct {
				TypeID string          `json:"typeId"`
				Config json.RawMessage `json:"config"`
			}
			if json.Unmarshal(raw, &n) != nil || len(n.Config) == 0 {
				continue
			}
			switch n.TypeID {
			case registry.CatalogRefTypeID:
				var cfg ir.CatalogRefConfig
				if json.Unmarshal(n.Config, &cfg) == nil && cfg.WFTName != "" && !cfg.ClusterScope && !seen[cfg.WFTName] {
					seen[cfg.WFTName] = true
					out = append(out, cfg.WFTName)
				}
			case registry.SubflowTypeID:
				var sub struct {
					Nodes []json.RawMessage `json:"nodes"`
				}
				if json.Unmarshal(n.Config, &sub) == nil {
					walk(sub.Nodes)
				}
			}
		}
	}
	walk(doc.Nodes)
	return out
}

// recordTemplateRefs keeps "used by" in step with a save. Best-effort: the save
// has landed, and a stale index costs a wrong count and not an edit.
func (s *Server) recordTemplateRefs(workflowID, owner string, body []byte) {
	if s.Templates == nil {
		return
	}
	if err := s.Templates.RecordRefs(workflowID, owner, templateRefNames(body)); err != nil {
		log.Printf("template refs for %s: %v", workflowID, err)
	}
}

// splitTemplateVersion reads "base-vN" back into its base and N.
func splitTemplateVersion(name string) (string, int, bool) {
	i := strings.LastIndex(name, "-v")
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(name[i+2:])
	if err != nil || n < 1 {
		return "", 0, false
	}
	return name[:i], n, true
}

// templateMove is where a step calling one version goes: the newer name and that
// version's entrypoint, which need not match the old one's.
type templateMove struct {
	name     string
	template string
}

// templateMoves maps each of the team's WorkflowTemplate versions the workflow
// calls to the latest published version of the same base, when that is newer.
// only, when set, limits it to one base. A name the team doesn't own (a
// teammate's shared template) is left where it is.
func (s *Server) templateMoves(owner string, body []byte, only string) (map[string]templateMove, error) {
	moves := map[string]templateMove{}
	for _, name := range templateRefNames(body) {
		base, cur, ok := splitTemplateVersion(name)
		if !ok || (only != "" && base != only) {
			continue
		}
		versions, err := s.Templates.ListVersions(owner, base)
		if err != nil {
			return nil, err
		}
		owned, latest := false, -1
		for i, v := range versions {
			if v.Name == name {
				owned = true
			}
			if v.Published && (latest < 0 || v.Version > versions[latest].Version) {
				latest = i
			}
		}
		if !owned || latest < 0 || versions[latest].Version <= cur {
			continue
		}
		wft, err := s.Templates.GetTemplate(owner, versions[latest].Name)
		if err != nil {
			return nil, err
		}
		entry, err := wftEntrypoint(wft)
		if err != nil {
			continue
		}
		moves[name] = templateMove{name: versions[latest].Name, template: entry}
	}
	return moves, nil
}

// moveTemplateRefs rewrites config.wftName and config.template on every step
// that calls a moved version, subflows included, and counts them. A step
// authored from the catalog is skipped: the resolve seam owns its wftName.
func moveTemplateRefs(nodesRaw json.RawMessage, moves map[string]templateMove) (json.RawMessage, int, error) {
	var nodes []map[string]json.RawMessage
	if err := json.Unmarshal(nodesRaw, &nodes); err != nil {
		return nil, 0, err
	}
	moved := 0
	for _, n := range nodes {
		var typeID string
		_ = json.Unmarshal(n["typeId"], &typeID)
		var cfg map[string]json.RawMessage
		if json.Unmarshal(n["config"], &cfg) != nil || cfg == nil {
			continue
		}
		switch typeID {
		case registry.CatalogRefTypeID:
			var ref ir.CatalogRefConfig
			_ = json.Unmarshal(n["config"], &ref)
			m, ok := moves[ref.WFTName]
			if !ok || ref.ItemID != "" || ref.ClusterScope {
				continue
			}
			cfg["wftName"], _ = json.Marshal(m.name)
			cfg["template"], _ = json.Marshal(m.template)
			moved++
		case registry.SubflowTypeID:
			if cfg["nodes"] == nil {
				continue
			}
			inner, k, err := moveTemplateRefs(cfg["nodes"], moves)
			if err != nil {
				return nil, 0, err
			}
			if k == 0 {
				continue
			}
			cfg["nodes"] = inner
			moved += k
		default:
			continue
		}
		out, err := json.Marshal(cfg)
		if err != nil {
			return nil, 0, err
		}
		n["config"] = out
	}
	out, err := json.Marshal(nodes)
	return out, moved, err
}

// behindNewest is the users of a base that Update would move: those on none of
// the versions from the newest published one up. One UsedBy per such version,
// which is usually one.
func (s *Server) behindNewest(owner string, versions []store.TemplateSummary, used []string) ([]string, error) {
	newest := -1
	for _, v := range versions {
		if v.Published && v.Version > newest {
			newest = v.Version
		}
	}
	if newest < 0 || len(used) == 0 {
		return []string{}, nil
	}
	current := map[string]bool{}
	for _, v := range versions {
		if v.Version < newest {
			continue
		}
		ids, err := s.Templates.UsedBy(owner, v.Name)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			current[id] = true
		}
	}
	out := []string{}
	for _, id := range used {
		if !current[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
