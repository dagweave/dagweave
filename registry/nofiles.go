package registry

import (
	"encoding/json"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

// DropUnusedFiles removes the "repo" artifact sides a noFiles step has no edge for,
// so a workflow that passes no files needs no artifact store. It returns what it left
// ("" when it dropped nothing), which the caller puts in the template's name.
func DropUnusedFiles(config json.RawMessage, tmpl *wfv1.Template, fed, used bool) string {
	var c struct {
		NoFiles bool `json:"noFiles"`
	}
	if json.Unmarshal(config, &c) != nil || !c.NoFiles {
		return ""
	}
	switch {
	case fed && used:
		return ""
	case fed:
		tmpl.Outputs.Artifacts = nil
		return "files-in"
	case used:
		tmpl.Inputs.Artifacts = nil
		return "files-out"
	default:
		tmpl.Inputs.Artifacts, tmpl.Outputs.Artifacts = nil, nil
		if tmpl.Script != nil {
			tmpl.Script.WorkingDir = ""
		}
		return "no-files"
	}
}

// lacksFiles reports that a compiled script or container step declares at most one side of "repo".
func lacksFiles(tmpl wfv1.Template) bool {
	return tmpl.Inputs.Artifacts.GetArtifactByName("repo") == nil || tmpl.Outputs.Artifacts.GetArtifactByName("repo") == nil
}
