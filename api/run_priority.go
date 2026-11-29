package api

import (
	"strings"

	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// Argo admits a workflow held back by parallelism highest spec.priority first, then
// oldest. Middle is 0, which is also what an unset priority means, so those runs
// are submitted exactly as before.
const (
	priorityHigh int32 = 10
	priorityLow  int32 = -10
)

// botBranchPrefix marks a dependency bot's branch, whose runs may wait.
const botBranchPrefix = "renovate/"

// runPriority is the spec.priority a run is submitted with, from what started it.
func runPriority(source string, params map[string]string) int32 {
	switch source {
	case "cron":
		return priorityLow
	case runSourceGitHub:
	default:
		return 0
	}
	switch params[paramGitHubEvent] {
	case store.GitEventTag:
		return priorityHigh
	case store.GitEventPush:
		branch := params[paramGitHubBranch]
		switch {
		case branch != "" && branch == params[paramGitHubDefaultBranch]:
			return priorityHigh
		case strings.HasPrefix(branch, botBranchPrefix):
			return priorityLow
		}
	}
	return 0
}

// setRunPriority writes spec.priority onto the manifest unless it is zero or the
// workflow set its own.
func setRunPriority(manifest []byte, priority int32) ([]byte, error) {
	if priority == 0 {
		return manifest, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		spec = map[string]any{}
		doc["spec"] = spec
	}
	if _, set := spec["priority"]; set {
		return manifest, nil
	}
	spec["priority"] = priority
	return yaml.Marshal(doc)
}
