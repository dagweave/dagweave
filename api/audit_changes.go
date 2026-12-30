package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
)

const changedNamesShown = 20

// The ids the canvas makes up, which are no name for a step.
var generatedStepID = regexp.MustCompile(`^[a-z]+_[0-9a-z]{6,}_\d+$`)

// Which part of a document each top-level key belongs to. Anything unlisted is a setting.
var workflowPart = map[string]string{
	"name": "name", "generateName": "name", "folder": "folder", "params": "parameters", "artifacts": "parameters",
	"cron": "schedule", "cronExtras": "schedule", "trigger": "trigger", "edges": "connections",
	"rawTemplates": "templates",
}

var workflowPartOrder = []string{"name", "folder", "connections", "parameters", "schedule", "trigger", "templates", "settings"}

// workflowChangeDetails says what a save changed, in names only: any value in a document may be a secret.
func workflowChangeDetails(before, after []byte, name string) map[string]any {
	details := map[string]any{"name": name}
	var a, b map[string]any
	if json.Unmarshal(before, &a) != nil || json.Unmarshal(after, &b) != nil {
		return details
	}
	oldSteps, newSteps := stepsByID(a["nodes"]), stepsByID(b["nodes"])
	keepRebuiltIDs(oldSteps, newSteps, a["edges"])
	var added, removed, changed []string
	for id, n := range newSteps {
		if was, ok := oldSteps[id]; !ok {
			added = append(added, changedStepName(id, n))
		} else if !reflect.DeepEqual(withoutPosition(was), withoutPosition(n)) {
			changed = append(changed, changedStepName(id, n))
		}
	}
	for id, n := range oldSteps {
		if _, ok := newSteps[id]; !ok {
			removed = append(removed, changedStepName(id, n))
		}
	}
	for key, names := range map[string][]string{"stepsAdded": added, "stepsRemoved": removed, "stepsChanged": changed} {
		if len(names) == 0 {
			continue
		}
		sort.Strings(names)
		if more := len(names) - changedNamesShown; more > 0 {
			names = append(names[:changedNamesShown], fmt.Sprintf("and %d more", more))
		}
		details[key] = names
	}

	delete(a, "nodes")
	delete(b, "nodes")
	delete(a, "workflowId")
	delete(b, "workflowId")
	a["edges"], b["edges"] = connections(a["edges"]), connections(b["edges"])
	// Where the trigger card sits is layout too.
	a["trigger"], b["trigger"] = withoutPosition(a["trigger"]), withoutPosition(b["trigger"])
	parts := map[string]bool{}
	for _, doc := range []map[string]any{a, b} {
		for key := range doc {
			if !reflect.DeepEqual(present(a[key]), present(b[key])) {
				part, ok := workflowPart[key]
				if !ok {
					part = "settings"
				}
				parts[part] = true
			}
		}
	}
	var other []string
	for _, p := range workflowPartOrder {
		if parts[p] {
			other = append(other, p)
		}
	}
	if len(other) > 0 {
		details["changed"] = other
	}
	return details
}

func stepsByID(v any) map[string]map[string]any {
	out := map[string]map[string]any{}
	list, _ := v.([]any)
	for _, item := range list {
		if n, ok := item.(map[string]any); ok {
			id, _ := n["id"].(string)
			out[id] = n
		}
	}
	return out
}

// keepRebuiltIDs takes a step that was rebuilt under the same name to be the same step:
// it moves the old one, and its connections, to the new id. An identical one is preferred.
func keepRebuiltIDs(oldSteps, newSteps map[string]map[string]any, oldEdges any) {
	renamed := map[string]string{}
	for _, identical := range []bool{true, false} {
		for _, id := range slices.Sorted(maps.Keys(newSteps)) {
			if _, ok := oldSteps[id]; ok {
				continue
			}
			n := newSteps[id]
			for _, oldID := range slices.Sorted(maps.Keys(oldSteps)) {
				was := oldSteps[oldID]
				if _, kept := newSteps[oldID]; kept || changedStepName(oldID, was) != changedStepName(id, n) {
					continue
				}
				moved := maps.Clone(was)
				moved["id"] = id
				if identical && !reflect.DeepEqual(withoutPosition(moved), withoutPosition(n)) {
					continue
				}
				delete(oldSteps, oldID)
				oldSteps[id], renamed[oldID] = moved, id
				break
			}
		}
	}
	list, _ := oldEdges.([]any)
	for _, item := range list {
		e, _ := item.(map[string]any)
		for _, end := range []string{"from", "to"} {
			if port, ok := e[end].(map[string]any); ok {
				old, _ := port["nodeId"].(string)
				if id, ok := renamed[old]; ok {
					port["nodeId"] = id
				}
			}
		}
	}
}

// changedStepName is the title the canvas gives a step.
func changedStepName(id string, n map[string]any) string {
	if name, _ := n["name"].(string); name != "" {
		return name
	}
	if !generatedStepID.MatchString(id) {
		return id
	}
	for _, k := range []string{"label", "typeId"} {
		if s, _ := n[k].(string); s != "" {
			return s
		}
	}
	return id
}

func withoutPosition(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, val := range m {
		if k != "position" && present(val) != nil {
			out[k] = val
		}
	}
	return out
}

// present treats an empty block the same as a missing one.
func present(v any) any {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			return nil
		}
	case []any:
		if len(t) == 0 {
			return nil
		}
	case []string:
		if len(t) == 0 {
			return nil
		}
	case string:
		if t == "" {
			return nil
		}
	}
	return v
}

// connections is which ports are wired, whatever the edges are called and in whatever order.
func connections(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		if e, ok := item.(map[string]any); ok {
			b, _ := json.Marshal([]any{e["kind"], e["from"], e["to"]})
			out = append(out, string(b))
		}
	}
	slices.Sort(out)
	return out
}
