package store

import "encoding/json"

// Every status report replaces a run's whole node list. A connector reads these
// off the pod, so once podGC has deleted it the next report arrives without
// them, and a step that showed its wait while it ran lost it when the run ended.
var podTimeFields = []string{"containerStartedAt", "podCreatedAt", "podScheduledAt"}

// carryPodTimes fills the pod timestamps a report left out back in from the
// stored nodes, matched by node id. A field the report does carry wins. It
// returns next untouched when there is nothing to carry or either side does
// not parse.
func carryPodTimes(prev, next json.RawMessage) json.RawMessage {
	if len(prev) == 0 || len(next) == 0 {
		return next
	}
	var old []map[string]json.RawMessage
	if json.Unmarshal(prev, &old) != nil {
		return next
	}
	byID := make(map[string]map[string]json.RawMessage, len(old))
	for _, n := range old {
		var id string
		if json.Unmarshal(n["id"], &id) == nil && id != "" {
			byID[id] = n
		}
	}
	var fresh []map[string]json.RawMessage
	if json.Unmarshal(next, &fresh) != nil {
		return next
	}
	carried := false
	for _, n := range fresh {
		var id string
		if json.Unmarshal(n["id"], &id) != nil {
			continue
		}
		was := byID[id]
		if was == nil {
			continue
		}
		for _, f := range podTimeFields {
			if _, ok := n[f]; ok {
				continue
			}
			if v, ok := was[f]; ok {
				n[f] = v
				carried = true
			}
		}
	}
	if !carried {
		return next
	}
	out, err := json.Marshal(fresh)
	if err != nil {
		return next
	}
	return out
}
