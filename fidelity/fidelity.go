// Package fidelity scores what importing one Argo manifest costs its author.
//
// An import that silently drops a field is worse than one that refuses, so the
// questions are kept apart: does every key survive the round trip, is every
// template still editable at the far end, and would a cluster take the result
// back. Losslessness and editability are different properties, and a manifest
// routinely has one without the other.
package fidelity

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// Grade is the one-word answer, worst finding first.
type Grade string

const (
	// GradeFailed: nothing came in, the decompiler or the compiler refused it.
	GradeFailed Grade = "failed"
	// GradeLossy: it came in and a key the source carried did not.
	GradeLossy Grade = "lossy"
	// GradeRefused: every key survived and a cluster would not take the result back.
	GradeRefused Grade = "refused"
	// GradeReadOnly: every key survived and it runs the same, but a template cannot be edited.
	GradeReadOnly Grade = "read-only"
	// GradeFull: every key survived and every template is editable.
	GradeFull Grade = "full"
	// GradeUnscored: nothing was measured, because the caller ran out of budget before this one.
	GradeUnscored Grade = "unscored"
)

// Report is one manifest's answer, with the evidence behind the headline.
type Report struct {
	Grade Grade `json:"grade"`
	// LostPaths are the manifest paths the round trip did not put back.
	LostPaths []string `json:"lostPaths,omitempty"`
	// ReadOnlyTemplates name the templates carried verbatim, editable nowhere.
	ReadOnlyTemplates []string `json:"readOnlyTemplates,omitempty"`
	// Templates is how many the manifest declares, so read-only reads as a share of it.
	Templates int `json:"templates"`
	// Refusal is why a cluster would reject the imported copy, in Argo's own words.
	Refusal string `json:"refusal,omitempty"`
	// SourceRefusal asks the same of the source, so a refusal import did not cause is not blamed on it.
	SourceRefusal string `json:"sourceRefusal,omitempty"`
	// Error is why nothing came in at all.
	Error string `json:"error,omitempty"`
}

// serverOwnedPaths are written by the API server rather than by whoever wrote
// the manifest, so losing them is not a loss. Read straight off a cluster, every
// object drops all four metadata ones and every Workflow drops its status, which
// scores a whole namespace lossy and tells the reader nothing.
// metadata.finalizers is absent: an author can set one, and the
// corpus gate already tracks it going missing.
var serverOwnedPaths = []string{
	"status",
	"metadata.uid",
	"metadata.resourceVersion",
	"metadata.generation",
	"metadata.creationTimestamp",
	"metadata.managedFields",
	"metadata.selfLink",
	"metadata.ownerReferences",
	"metadata.deletionTimestamp",
	"metadata.deletionGracePeriodSeconds",
}

// serverOwned reports whether a path belongs to the API server and not the author.
func serverOwned(path string) bool {
	for _, p := range serverOwnedPaths {
		if path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[]") {
			return true
		}
	}
	return false
}

// Assess imports a manifest and compiles it straight back out, then reads the
// difference. It returns no error: a manifest that will not import is the
// finding the caller wants, not something to hide behind an error path.
func Assess(manifest []byte) Report {
	rep := Report{Grade: GradeFull, Templates: templateCount(manifest)}
	// The source is asked first, so a manifest Argo already refuses is not import's fault.
	if err := compiler.ValidateArgoAccepts(manifest); err != nil {
		rep.SourceRefusal = err.Error()
	}

	failed := func(err error) Report {
		return Report{Grade: GradeFailed, Error: err.Error(), Templates: rep.Templates, SourceRefusal: rep.SourceRefusal}
	}

	wf, err := decompiler.Decompile(manifest)
	if err != nil {
		return failed(err)
	}
	irJSON, err := json.Marshal(wf)
	if err != nil {
		return failed(err)
	}
	out, err := compiler.Compile(irJSON)
	if err != nil {
		return failed(err)
	}

	rep.LostPaths, err = lostPaths(manifest, out)
	if err != nil {
		return failed(err)
	}
	rep.ReadOnlyTemplates = readOnlyTemplates(wf)
	if err := compiler.ValidateArgoAccepts(out); err != nil {
		rep.Refusal = err.Error()
	}

	switch {
	case len(rep.LostPaths) > 0:
		rep.Grade = GradeLossy
	case rep.Refusal != "" && rep.SourceRefusal == "":
		rep.Grade = GradeRefused
	case len(rep.ReadOnlyTemplates) > 0:
		rep.Grade = GradeReadOnly
	}
	return rep
}

// lostPaths is decompiler.DroppedPaths without the fields the API server writes.
func lostPaths(manifest, out []byte) ([]string, error) {
	lost, err := decompiler.DroppedPaths(manifest, out)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lost, serverOwned), nil
}

// Dropped names the manifest paths wf, just decompiled from it, no longer
// carries. It errors when wf doesn't compile, which leaves nothing to compare.
func Dropped(manifest []byte, wf *ir.Workflow) ([]string, error) {
	named := *wf
	if named.Name == "" && named.GenerateName == "" {
		named.Name = "untitled" // The canvas names it, so a missing name hides nothing.
	}
	irJSON, err := json.Marshal(named)
	if err != nil {
		return nil, err
	}
	out, err := compiler.Compile(irJSON)
	if err != nil {
		return nil, err
	}
	return lostPaths(manifest, out)
}

// readOnlyTemplates names every template the import carries verbatim. A raw node
// and a raw template lose editability the same way, by two different import paths.
func readOnlyTemplates(wf *ir.Workflow) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw json.RawMessage, fallback string) {
		name := rawName(raw)
		if name == "" {
			name = fallback
		}
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, raw := range wf.RawTemplates {
		add(raw, "")
	}
	for _, n := range wf.Nodes {
		if n.TypeID == registry.RawTemplateTypeID {
			add(n.Raw, n.ID)
		}
	}
	sort.Strings(out)
	return out
}

// rawName reads the template name out of a verbatim body, to name what came in read-only.
func rawName(raw json.RawMessage) string {
	var t struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &t)
	return t.Name
}

// templateCount reads how many templates the source declares, so a read-only
// count means something next to it. A manifest it cannot parse counts zero.
func templateCount(manifest []byte) int {
	_, spec, _, err := decompiler.ManifestSpec(manifest)
	if err != nil || spec == nil {
		return 0
	}
	return len(spec.Templates)
}
