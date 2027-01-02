package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"

	workflowpkg "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow"
	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/ir"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// contentHashSuffix matches the trailing "-<12 lowercase hex>" segments that the
// decomposed compile appends to a content-varying child template name (e.g.
// run-container-a1b2c3d4e5f6, or a base + advancedHash). Bases are hyphenated
// words (run-container, git-checkout-public) whose segments are never 12 hex
// chars, so stripping this segment recovers the base cleanly without a registry
// lookup. A name with no such suffix (run-container, approval-timed) is its own
// base.
var contentHashSuffix = regexp.MustCompile(`(-[0-9a-f]{12})+$`)

// ChildBase strips the content-hash suffix a decomposed child WFT name carries,
// yielding the version-free family base. run-container-a1b2c3d4e5f6 -> run-container;
// a name without the suffix is returned unchanged.
func ChildBase(name string) string {
	return contentHashSuffix.ReplaceAllString(name, "")
}

// ChildContentHash returns the canonical content hash of a decomposed child
// WFT's YAML body: it parses the manifest, blanks metadata.name (so the
// content-hash name, which the registry replaces with a vN name, does not feed
// the hash), and hashes the re-marshaled canonical form. Two children with
// identical bodies but different content-hash names hash the same, which lets the
// registry dedup them to one version.
func ChildContentHash(childYAML []byte) (string, error) {
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(childYAML, &wft); err != nil {
		return "", fmt.Errorf("parse child manifest: %w", err)
	}
	wft.ObjectMeta.Name = ""
	// Also blank the entrypoint: for a leaf child the entrypoint equals the
	// content-hash name (see emitDecomposed), so it too varies with the name and
	// must not feed the hash. The single template's own Name is the real identity;
	// keep it (it also equals the content-hash name, so blank it as well).
	wft.Spec.Entrypoint = ""
	for i := range wft.Spec.Templates {
		wft.Spec.Templates[i].Name = ""
	}
	sum, err := contentSum(wft.Spec)
	if err != nil {
		return "", fmt.Errorf("marshal child spec: %w", err)
	}
	return sum, nil
}

// IRContentHash returns the content hash of a workflow's IR: the same recipe
// ChildContentHash uses, run over the graph an author edits rather than over a
// compiled manifest. A run stamps it at dispatch so a later run can be asked
// whether the definition moved underneath it.
//
// Node positions are blanked first: they are canvas layout the compiler ignores,
// and dragging a box must not read as rewriting the workflow. Nothing else is
// normalised: reordering nodes or edges changes the hash, as does re-keying a
// node's raw config, so equal hashes mean the same definition while different
// ones mean only that the stored bytes are not the same.
func IRContentHash(irJSON []byte) (string, error) {
	var wf ir.Workflow
	if err := json.Unmarshal(irJSON, &wf); err != nil {
		return "", fmt.Errorf("parse IR: %w", err)
	}
	for i := range wf.Nodes {
		wf.Nodes[i].Position = ir.Position{}
	}
	sum, err := contentSum(wf)
	if err != nil {
		return "", fmt.Errorf("marshal IR: %w", err)
	}
	return sum, nil
}

// contentSum is the one content-hash recipe: canonical JSON of an already-parsed
// value, SHA-256, hex. Both hashes above share it so they cannot drift apart on
// what counts as a content change.
func contentSum(v any) (string, error) {
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// RenameChildren rebuilds a decomposed Bundle with each child WFT renamed per
// rename (old content-hash name -> new vN name). For each renamed child it
// rewrites the child's own metadata.name, its entrypoint and single template name
// (all equal to the old name), and every root templateRef.Name/Template that
// pointed at it. Children whose name is not in rename are left untouched. The
// Root, per-child YAML, and Combined are all re-marshaled so the returned Bundle
// is internally consistent.
//
// This is the pure counterpart to the registry resolve done in the api layer:
// the api computes the vN names via ResolveOrMint, then hands the mapping here.
func RenameChildren(b *Bundle, rename map[string]string) (*Bundle, error) {
	if len(rename) == 0 {
		return b, nil
	}

	children := make([]ChildManifest, 0, len(b.Children))
	childDocs := make([][]byte, 0, len(b.Children))
	for _, ch := range b.Children {
		newName, ok := rename[ch.Name]
		if !ok {
			children = append(children, ch)
			childDocs = append(childDocs, ch.YAML)
			continue
		}
		var wft wfv1.WorkflowTemplate
		if err := yaml.Unmarshal(ch.YAML, &wft); err != nil {
			return nil, fmt.Errorf("parse child %q: %w", ch.Name, err)
		}
		wft.ObjectMeta.Name = newName
		if wft.Spec.Entrypoint == ch.Name {
			wft.Spec.Entrypoint = newName
		}
		for i := range wft.Spec.Templates {
			if wft.Spec.Templates[i].Name == ch.Name {
				wft.Spec.Templates[i].Name = newName
			}
		}
		wft.TypeMeta = metav1.TypeMeta{
			APIVersion: wfv1.SchemeGroupVersion.String(),
			Kind:       workflowpkg.WorkflowTemplateKind,
		}
		out, err := marshalClean(&wft)
		if err != nil {
			return nil, fmt.Errorf("marshal child %q: %w", newName, err)
		}
		children = append(children, ChildManifest{Name: newName, Kind: ch.Kind, YAML: out})
		childDocs = append(childDocs, out)
	}

	// Rewrite the root's templateRefs to point at the vN names.
	root, err := renameRootRefs(b.Root, rename)
	if err != nil {
		return nil, err
	}

	combined := root
	if len(childDocs) > 0 {
		docs := append(childDocs, root)
		combined = joinDocs(docs)
	}
	return &Bundle{Root: root, Children: children, Combined: combined}, nil
}

// renameRootRefs rewrites every templateRef in the root manifest whose Name is a
// key of rename to the mapped vN name (Template too when it matched the old leaf
// name). Both shapes carry refs: a template holds either a DAG or Steps, and a
// steps template that was skipped here would keep its content-hash refs while its
// children were emitted under vN names, so the bundle would name templates nobody
// wrote.
func renameRootRefs(rootYAML []byte, rename map[string]string) ([]byte, error) {
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(rootYAML, &wft); err != nil {
		// The root may be a Workflow/CronWorkflow/ClusterWorkflowTemplate. Fall back
		// to a generic tree rewrite so any manifest kind still gets rebound.
		return renameRootRefsGeneric(rootYAML, rename)
	}
	if len(wft.Spec.Templates) == 0 {
		return renameRootRefsGeneric(rootYAML, rename)
	}
	changed := false
	rebind := func(ref *wfv1.TemplateRef) {
		if ref == nil {
			return
		}
		nn, ok := rename[ref.Name]
		if !ok {
			return
		}
		if ref.Template == ref.Name {
			ref.Template = nn
		}
		ref.Name = nn
		changed = true
	}
	// onExit names a template rather than carrying a templateRef, and the name it
	// carries is the source one, which the registry has just renamed to base-vN. Left
	// alone it points at a template no document defines, so the handler never runs:
	// the workflow applies and executes, and the cleanup or the notification silently
	// does not happen.
	rebindName := func(name *string) {
		if *name == "" {
			return
		}
		if nn, ok := rename[*name]; ok {
			*name = nn
			changed = true
		}
	}
	rebindName(&wft.Spec.OnExit)
	for ti := range wft.Spec.Templates {
		if dag := wft.Spec.Templates[ti].DAG; dag != nil {
			for i := range dag.Tasks {
				rebind(dag.Tasks[i].TemplateRef)
				rebindName(&dag.Tasks[i].OnExit)
			}
		}
		for si := range wft.Spec.Templates[ti].Steps {
			steps := wft.Spec.Templates[ti].Steps[si].Steps
			for i := range steps {
				rebind(steps[i].TemplateRef)
				rebindName(&steps[i].OnExit)
			}
		}
	}
	if !changed {
		return rootYAML, nil
	}
	return marshalClean(&wft)
}

// renameRootRefsGeneric rewrites templateRef names on any manifest kind by
// walking the decoded JSON tree: it finds objects with both "name" and
// "template" keys under a "templateRef" and remaps the name. Kept as a fallback
// so non-WorkflowTemplate roots (Workflow, CronWorkflow) still rebind.
func renameRootRefsGeneric(rootYAML []byte, rename map[string]string) ([]byte, error) {
	j, err := yaml.YAMLToJSON(rootYAML)
	if err != nil {
		return nil, fmt.Errorf("root to json: %w", err)
	}
	var tree any
	if err := json.Unmarshal(j, &tree); err != nil {
		return nil, fmt.Errorf("unmarshal root: %w", err)
	}
	remapTemplateRefs(tree, rename)
	return yaml.Marshal(tree)
}

// remapTemplateRefs recursively finds templateRef objects and remaps their name.
func remapTemplateRefs(v any, rename map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := t["templateRef"].(map[string]any); ok {
			if name, ok := ref["name"].(string); ok {
				if nn, has := rename[name]; has {
					if tmpl, ok := ref["template"].(string); ok && tmpl == name {
						ref["template"] = nn
					}
					ref["name"] = nn
				}
			}
		}
		for _, child := range t {
			remapTemplateRefs(child, rename)
		}
	case []any:
		for _, child := range t {
			remapTemplateRefs(child, rename)
		}
	}
}

// joinDocs joins manifests into the multi-doc YAML stream the Bundle uses.
func joinDocs(docs [][]byte) []byte {
	out := make([]byte, 0)
	for i, d := range docs {
		if i > 0 {
			out = append(out, []byte(docSep)...)
		}
		out = append(out, d...)
	}
	return out
}
