package api

import (
	"encoding/json"
	"fmt"

	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// gitSource is what a run records about the Git link it went out under.
type gitSource struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	Path string `json:"path"`
	SHA  string `json:"sha"`
}

func gitSourceOf(l store.GitLink) json.RawMessage {
	b, _ := json.Marshal(gitSource{Repo: l.Repo, Ref: l.Ref, Path: l.Path, SHA: l.CommitSHA})
	return b
}

func isWorkflowTemplateKind(kind string) bool {
	return kind == "WorkflowTemplate" || kind == kindClusterWorkflowTemplate
}

// linkedNamespaceRefusal stops a run aimed at a namespace the WorkflowTemplate
// isn't in, which Argo would only answer with "not found".
func linkedNamespaceRefusal(irJSON []byte, l store.GitLink, namespace string) error {
	if l.Kind == kindClusterWorkflowTemplate {
		return nil
	}
	if ns := irNamespace(irJSON); ns != "" && ns != namespace {
		return &badRequest{fmt.Errorf("The WorkflowTemplate %s is in the namespace %s in Git. Run it there.", l.Name, ns)}
	}
	return nil
}

// irNamespace is the namespace a workflow's own file names, "" when it names none.
func irNamespace(irJSON []byte) string {
	var v struct {
		Settings struct {
			Namespace string `json:"namespace"`
		} `json:"settings"`
	}
	_ = json.Unmarshal(irJSON, &v)
	return v.Settings.Namespace
}

// runArtifactNames is every artifact the run itself supplied.
func runArtifactNames(raw map[string]string, uploads map[string]runFile) map[string]bool {
	names := map[string]bool{}
	for n := range raw {
		names[n] = true
	}
	for n := range uploads {
		names[n] = true
	}
	return names
}

// workflowTemplateRefRun cuts a compiled and checked run manifest down to a
// reference to the WorkflowTemplate on the cluster. It keeps the metadata, the
// pod labels and only the arguments the run supplied, so the defaults are the
// cluster's and not those of whichever commit Dagweave last read.
func workflowTemplateRefRun(manifest []byte, l store.GitLink, params map[string]string, artifacts map[string]bool) ([]byte, error) {
	if l.Name == "" {
		return nil, &badRequest{fmt.Errorf("The file %s has no metadata.name, so there's nothing to run by name.", l.Path)}
	}
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, _ := doc["spec"].(map[string]any)
	ref := map[string]any{"name": l.Name}
	if l.Kind == kindClusterWorkflowTemplate {
		ref["clusterScope"] = true
	}
	out := map[string]any{"workflowTemplateRef": ref}
	if pm, ok := spec["podMetadata"]; ok {
		out["podMetadata"] = pm
	}
	if args, ok := spec["arguments"].(map[string]any); ok {
		kept := map[string]any{}
		if ps := suppliedEntries(args["parameters"], func(n string) bool { _, ok := params[n]; return ok }); len(ps) > 0 {
			kept["parameters"] = ps
		}
		if as := suppliedEntries(args["artifacts"], func(n string) bool { return artifacts[n] }); len(as) > 0 {
			kept["artifacts"] = as
		}
		if len(kept) > 0 {
			out["arguments"] = kept
		}
	}
	doc["spec"] = out
	return yaml.Marshal(doc)
}

func suppliedEntries(list any, supplied func(string) bool) []any {
	items, _ := list.([]any)
	var out []any
	for _, it := range items {
		m, _ := it.(map[string]any)
		if name, _ := m["name"].(string); name != "" && supplied(name) {
			out = append(out, m)
		}
	}
	return out
}
