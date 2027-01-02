package store

import (
	"encoding/json"
	"slices"
	"time"
)

// A retried step keeps its node id, and a report carries only its latest start, so the run
// keeps every start it has been told of. That is where its log is cut into executions.
func addNodeStarts(prev, nodes json.RawMessage) json.RawMessage {
	var ns []struct {
		ID        string     `json:"id"`
		StartedAt *time.Time `json:"startedAt"`
	}
	if json.Unmarshal(nodes, &ns) != nil {
		return prev
	}
	all := Run{NodeStarts: prev}.Starts()
	changed := false
	for _, n := range ns {
		if n.StartedAt == nil || slices.ContainsFunc(all[n.ID], n.StartedAt.Equal) {
			continue
		}
		if all == nil {
			all = map[string][]time.Time{}
		}
		all[n.ID] = append(all[n.ID], *n.StartedAt)
		changed = true
	}
	if !changed {
		return prev
	}
	out, err := json.Marshal(all)
	if err != nil {
		return prev
	}
	return out
}

// Starts is NodeStarts decoded: node id to every start reported for it.
func (r Run) Starts() map[string][]time.Time {
	var out map[string][]time.Time
	if len(r.NodeStarts) > 0 {
		_ = json.Unmarshal(r.NodeStarts, &out)
	}
	return out
}
