package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/dagweave/dagweave/ir"
)

// topoSort returns node ids in dependency order (producers before consumers),
// using both control and data edges. Ties break by the node's position in the
// source node list (a stable topological sort), so independent tasks emit in
// source order, matching hand-written task ordering, while the output stays
// deterministic. It errors if the graph contains a cycle.
func topoSort(nodes []ir.Node, edges []ir.Edge) ([]string, error) {
	srcIndex := make(map[string]int, len(nodes)) // node id -> source order
	for i, n := range nodes {
		srcIndex[n.ID] = i
	}
	preds := map[string]map[string]bool{} // node -> set of predecessors
	succs := map[string]map[string]bool{} // node -> set of successors
	for _, n := range nodes {
		preds[n.ID] = map[string]bool{}
		succs[n.ID] = map[string]bool{}
	}
	for _, e := range edges {
		from, to := e.From.NodeID, e.To.NodeID
		if preds[to] == nil || succs[from] == nil {
			return nil, fmt.Errorf("edge %q references unknown node", e.ID)
		}
		if from == to {
			return nil, fmt.Errorf("edge %q is a self-loop on %q", e.ID, from)
		}
		preds[to][from] = true
		succs[from][to] = true
	}

	indeg := map[string]int{}
	var ready []string
	for id := range preds {
		indeg[id] = len(preds[id])
		if indeg[id] == 0 {
			ready = append(ready, id)
		}
	}

	var order []string
	for len(ready) > 0 {
		sort.Slice(ready, func(i, j int) bool {
			return srcIndex[ready[i]] < srcIndex[ready[j]]
		})
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)
		for s := range succs[id] {
			indeg[s]--
			if indeg[s] == 0 {
				ready = append(ready, s)
			}
		}
	}

	if len(order) != len(nodes) {
		return nil, fmt.Errorf("graph has a cycle")
	}
	return order, nil
}

// sanitizeName turns a display name into a DNS-1123-ish k8s object name.
func sanitizeName(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		default:
			// Collapse runs of separators into a single '-' so ": " and ", "
			// don't emit "--" in the compiled object name.
			if !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "workflow"
	}
	return out
}

// fitName cuts a sanitized name to limit characters. The suffix hashes the whole
// name, so two names that differ only past the cut still come out different.
func fitName(name string, limit int) string {
	if len(name) <= limit {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "-" + hex.EncodeToString(sum[:])[:12]
	return strings.TrimRight(name[:limit-len(suffix)], "-") + suffix
}
