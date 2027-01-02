// What changed between a run and the last successful one before it. dagweave keeps the
// manifest each run was submitted with, so a past run's images, declared
// resources and pod spec are still readable, alongside the parameters we
// dispatched, the target we sent it to, and the per-node resources the connector
// reported back, plus a hash of the IR each run was compiled from. This file
// compares those. A run dispatched before manifests or the hash were kept has
// neither, and those dimensions are named as uncomparable and not guessed at.

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// runDiffChange is one difference between a run and the last success before it.
type runDiffChange struct {
	// Kind is "param", "image", "requests", "limits", "podspec", "target" or "definition".
	Kind string `json:"kind"`
	// Name is the parameter name, the step name, or the target field.
	Name string `json:"name"`
	// From and To are the earlier and the later value. An empty side means the
	// key was absent from that run, which is a difference, not a missing value.
	From string `json:"from"`
	To   string `json:"to"`
	// Before and After are the two YAML definitions of a "definition" change, absent
	// when either run kept none.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Steps names the steps a "definition" change touched, sorted by name. Absent when
	// either manifest cannot be read, or no step differs.
	Steps []runDiffStep `json:"steps,omitempty"`
}

// runDiffStep is one step the later run added, removed or changed.
type runDiffStep struct {
	Name   string `json:"name"`
	Change string `json:"change"`
}

// runDiff is GET /api/runs/{id}/diff. It keeps three answers apart:
// Changes lists what moved, an empty Changes with a non-empty Compared means
// nothing moved in what we can see, and Unknown says what we could not look at.
// Unknown is empty for two runs that both kept their manifest, which is why the
// run view renders it only when it has something in it.
type runDiff struct {
	// PreviousRunID is empty when we hold no earlier success for the workflow,
	// which is the "nothing to compare against" answer.
	PreviousRunID string     `json:"previousRunId,omitempty"`
	PreviousAt    *time.Time `json:"previousAt,omitempty"`
	// Compared names the dimensions actually examined, so "nothing changed" is
	// readable as a claim about something.
	Compared []string        `json:"compared"`
	Changes  []runDiffChange `json:"changes"`
	Unknown  []string        `json:"unknown"`
}

// runDiffHandler answers "what is different about this run" for the run view.
func (s *Server) runDiffHandler(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), owner)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return
	}

	prev, err := s.Runs.PreviousSuccess(owner, run.WorkflowID, store.RunTime(run))
	if failedToAsk(err, store.ErrNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("run diff: reading the previous run", err))
		return
	}
	if err != nil {
		// No earlier run is an answer the view renders, not a 404.
		writeJSON(w, http.StatusOK, runDiff{
			Compared: []string{},
			Changes:  []runDiffChange{},
			Unknown:  []string{},
		})
		return
	}
	writeJSON(w, http.StatusOK, diffRuns(prev, run))
}

// diffRuns compares the two runs on every dimension the two rows retain. The
// connector reads resources off the live pod, which beats what we asked for, so
// the manifest only answers on resources when no pod could be read.
func diffRuns(prev, run store.Run) runDiff {
	at := prev.CreatedAt
	d := runDiff{
		PreviousRunID: prev.ID,
		PreviousAt:    &at,
		Compared:      []string{},
		Changes:       []runDiffChange{},
		Unknown:       []string{},
	}

	d.Compared = append(d.Compared, "parameters")
	d.Changes = append(d.Changes, diffParams(prev.Params, run.Params)...)

	d.Compared = append(d.Compared, "where it ran")
	d.Changes = append(d.Changes, diffTarget(prev, run)...)

	if changes, compared, why := diffDefinition(prev, run); compared {
		d.Compared = append(d.Compared, "the workflow definition")
		d.Changes = append(d.Changes, changes...)
	} else {
		d.Unknown = append(d.Unknown, why)
	}

	prevSpec, prevOK := parseManifest(prev.Manifest)
	runSpec, runOK := parseManifest(run.Manifest)
	bothParsed := prevOK && runOK

	changes, compared, why := diffNodeResources(prev, run)
	switch {
	case compared:
		d.Compared = append(d.Compared, "resource requests and limits")
		d.Changes = append(d.Changes, changes...)
	case bothParsed:
		d.Compared = append(d.Compared, "the resource requests and limits we asked for")
		d.Changes = append(d.Changes, diffStepResources(prevSpec, runSpec)...)
	default:
		d.Unknown = append(d.Unknown, why)
	}

	if !bothParsed {
		d.Unknown = append(d.Unknown, missingManifestReason(prev, run, prevOK, runOK))
		return d
	}
	d.Compared = append(d.Compared, "container images", "the pod spec")
	d.Changes = append(d.Changes, diffStepImages(prevSpec, runSpec)...)
	d.Changes = append(d.Changes, diffPodSpec(prevSpec, runSpec)...)
	if why := unresolvedStepsReason(prevSpec, runSpec); why != "" {
		d.Unknown = append(d.Unknown, why)
	}
	return d
}

// diffDefinition answers whether the workflow itself was edited between the two
// runs, from the IR hash each stamped at dispatch. Nothing else can answer it:
// workflows.ir is overwritten in place, and the manifest carries each run's own
// name, labels, parameters and service account, so it differs even when nobody
// edited anything. How they differ is read from the two manifests without those.
//
// The bool is false when either run predates the hash. A missing hash is not
// evidence that nothing was edited, so the reason is all there is to say.
func diffDefinition(prev, run store.Run) ([]runDiffChange, bool, string) {
	switch {
	case prev.IRHash == "" && run.IRHash == "":
		return nil, false, "whether the workflow definition changed, because neither run saved a copy to compare"
	case prev.IRHash == "":
		return nil, false, "whether the workflow definition changed, because the earlier run is too old to compare"
	case run.IRHash == "":
		return nil, false, "whether the workflow definition changed, because this run is too old to compare"
	case prev.IRHash == run.IRHash:
		return []runDiffChange{}, true, ""
	}
	c := runDiffChange{
		Kind: "definition", Name: "workflow definition",
		From: shortHash(prev.IRHash), To: shortHash(run.IRHash),
	}
	before, after := definitionYAML(prev.Manifest), definitionYAML(run.Manifest)
	if before != "" && after != "" {
		// Equal documents still mean an edit, to something definitionYAML leaves out or the
		// cluster never sees, such as where a step sits. The run view says so.
		c.Before, c.After = before, after
	}
	prevSpec, prevOK := parseManifest(prev.Manifest)
	runSpec, runOK := parseManifest(run.Manifest)
	if prevOK && runOK {
		c.Steps = diffSteps(prevSpec.Definitions, runSpec.Definitions)
	}
	return []runDiffChange{c}, true, ""
}

// diffSteps names the steps whose definition differs between two manifests.
func diffSteps(a, b map[string]string) []runDiffStep {
	out := []runDiffStep{}
	for _, name := range unionKeys(a, b) {
		before, okA := a[name]
		after, okB := b[name]
		switch {
		case !okA:
			out = append(out, runDiffStep{name, "added"})
		case !okB:
			out = append(out, runDiffStep{name, "removed"})
		case before != after:
			out = append(out, runDiffStep{name, "changed"})
		}
	}
	return out
}

// definitionYAML is a run's manifest without what differs from one run to the next
// of the same workflow. Empty when it holds no templates to show.
func definitionYAML(manifest string) string {
	var doc map[string]any
	if yaml.Unmarshal([]byte(manifest), &doc) != nil {
		return ""
	}
	spec := mapAt(doc, "spec")
	if len(sliceAt(spec, "templates")) == 0 {
		return ""
	}
	for _, k := range []string{"arguments", "serviceAccountName", "podMetadata"} {
		delete(spec, k)
	}
	out, err := yaml.Marshal(spec)
	if err != nil {
		return ""
	}
	return string(out)
}

// shortHash trims a content hash to the 12 hex chars the rest of the codebase
// names templates by. This tells two definitions apart on screen without
// verifying either, and a full SHA-256 makes a one-line change unreadable.
func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// missingManifestReason names each side that has no usable manifest, and why.
// The two causes need telling apart: an old run has no manifest at all, while a
// run whose whole spec is a workflowTemplateRef has one that never contained the
// workflow. Sending someone to look for a migration that already ran is worse
// than saying nothing.
func missingManifestReason(prev, run store.Run, prevOK, runOK bool) string {
	parts := []string{}
	if !prevOK {
		parts = append(parts, "the earlier run "+manifestGap(prev.Manifest))
	}
	if !runOK {
		parts = append(parts, "this run "+manifestGap(run.Manifest))
	}
	return "container images and the pod spec, because " + strings.Join(parts, ", and ")
}

// manifestGap explains one run's unusable manifest.
func manifestGap(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "is too old to compare"
	}
	return "ran a template held on the cluster, so Dagweave never saw its steps"
}

// unresolvedStepsReason names steps whose body was never in the submitted bytes,
// so "no image changed" is not read as covering them.
func unresolvedStepsReason(a, b manifestSpec) string {
	names := unionKeys(keySet(a.Unresolved), keySet(b.Unresolved))
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("the image and resources of %s, because that step runs a WorkflowTemplate held on the cluster", strings.Join(names, ", "))
}

func keySet(names []string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

// diffStepImages compares the image each step runs. Unlike the resource diffs it
// covers the union of steps: a step that exists in only one of the two runs is a
// real change to the workflow, not a step that has yet to report.
func diffStepImages(a, b manifestSpec) []runDiffChange {
	out := []runDiffChange{}
	for _, name := range unionKeys(a.Steps, b.Steps) {
		if before, after := a.Steps[name].Image, b.Steps[name].Image; before != after {
			out = append(out, runDiffChange{Kind: "image", Name: name, From: before, To: after})
		}
	}
	return out
}

// diffStepResources compares the requests and limits the manifest declared, for
// steps present in both runs. It is the fallback for diffNodeResources.
func diffStepResources(a, b manifestSpec) []runDiffChange {
	out := []runDiffChange{}
	for _, name := range unionKeys(a.Steps, b.Steps) {
		before, okA := a.Steps[name]
		after, okB := b.Steps[name]
		if !okA || !okB {
			continue
		}
		for _, f := range []struct{ kind, field, from, to string }{
			{"requests", "cpu", before.ReqCPU, after.ReqCPU},
			{"requests", "memory", before.ReqMem, after.ReqMem},
			{"limits", "cpu", before.LimCPU, after.LimCPU},
			{"limits", "memory", before.LimMem, after.LimMem},
		} {
			if f.from != f.to {
				out = append(out, runDiffChange{
					Kind: f.kind, Name: name + " " + f.field, From: f.from, To: f.to,
				})
			}
		}
	}
	return out
}

// diffPodSpec compares the workflow-level pod spec, then the per-step overrides
// for steps in both runs. The two levels stay separate so changing the workflow's
// service account reports once, not once per step.
func diffPodSpec(a, b manifestSpec) []runDiffChange {
	out := []runDiffChange{}
	add := func(name, from, to string) {
		if from != to {
			out = append(out, runDiffChange{Kind: "podspec", Name: name, From: from, To: to})
		}
	}
	add("service account", a.ServiceAccount, b.ServiceAccount)
	add("node selector", a.NodeSelector, b.NodeSelector)
	add("tolerations", a.Tolerations, b.Tolerations)

	for _, name := range unionKeys(a.Steps, b.Steps) {
		before, okA := a.Steps[name]
		after, okB := b.Steps[name]
		if !okA || !okB {
			continue
		}
		add(name+" service account", before.ServiceAccount, after.ServiceAccount)
		add(name+" node selector", before.NodeSelector, after.NodeSelector)
		add(name+" tolerations", before.Tolerations, after.Tolerations)
	}
	return out
}

// diffParams compares the runtime parameters, which dagweave dispatched itself
// and therefore knows exactly.
func diffParams(prev, next json.RawMessage) []runDiffChange {
	a, b := decodeParams(prev), decodeParams(next)
	out := []runDiffChange{}
	for _, k := range unionKeys(a, b) {
		if a[k] != b[k] {
			out = append(out, runDiffChange{Kind: "param", Name: k, From: a[k], To: b[k]})
		}
	}
	return out
}

func decodeParams(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// diffTarget compares the cluster the run went to. The namespace is normalised
// first: under per-run ephemeral namespaces it carries the run id and would
// otherwise report a change on every single run.
func diffTarget(prev, run store.Run) []runDiffChange {
	out := []runDiffChange{}
	add := func(name, from, to string) {
		if from != to {
			out = append(out, runDiffChange{Kind: "target", Name: name, From: from, To: to})
		}
	}
	add("connector", prev.ConnectorID, run.ConnectorID)
	add("argo instance", prev.ArgoInstanceID, run.ArgoInstanceID)
	add("namespace", baseNamespace(prev), baseNamespace(run))
	return out
}

// baseNamespace strips the per-run suffix runNamespaceName appends, so two runs
// of the same scope compare equal. Exact, not a guess: it removes this run's own
// id and nothing else.
func baseNamespace(run store.Run) string {
	suffix := "-" + strings.ToLower(run.ID)
	if strings.HasSuffix(run.ArgoNamespace, suffix) {
		return strings.TrimSuffix(run.ArgoNamespace, suffix)
	}
	return run.ArgoNamespace
}

// diffNodeResources compares per-step CPU/memory requests and limits, which the
// connector reads off the live pod. Only steps present in both runs with
// resources reported on both sides are compared: a step missing from one run has
// usually just not run yet, and calling that a change would be wrong. The bool
// is false when no step could be compared at all, with the reason.
func diffNodeResources(prev, run store.Run) ([]runDiffChange, bool, string) {
	a, b := decodeNodeResources(prev.Nodes), decodeNodeResources(run.Nodes)
	if len(a) == 0 || len(b) == 0 {
		which := "this run didn't report any"
		if len(a) == 0 && len(b) == 0 {
			which = "neither run reported any"
		} else if len(b) > 0 {
			which = "the earlier run didn't report any"
		}
		return nil, false, fmt.Sprintf("resource requests and limits, because %s", which)
	}

	out := []runDiffChange{}
	shared := 0
	for _, name := range unionKeys(a, b) {
		before, okA := a[name]
		after, okB := b[name]
		if !okA || !okB {
			continue
		}
		shared++
		for _, f := range []struct {
			kind, field, from, to string
		}{
			{"requests", "cpu", before.reqCPU, after.reqCPU},
			{"requests", "memory", before.reqMem, after.reqMem},
			{"limits", "cpu", before.limCPU, after.limCPU},
			{"limits", "memory", before.limMem, after.limMem},
		} {
			if f.from != f.to {
				out = append(out, runDiffChange{
					Kind: f.kind, Name: name + " " + f.field, From: f.from, To: f.to,
				})
			}
		}
	}
	if shared == 0 {
		return nil, false, "resource requests and limits, because the two runs share no step that reported them"
	}
	return out, true, ""
}

// nodeQty is one step's four resource quantities, as the canonical k8s strings.
type nodeQty struct{ reqCPU, reqMem, limCPU, limMem string }

// decodeNodeResources keys one run's reported resources by step name, which is
// stable across runs; the Argo node id is not.
func decodeNodeResources(raw json.RawMessage) map[string]nodeQty {
	out := map[string]nodeQty{}
	if len(raw) == 0 {
		return out
	}
	var nodes []runNode
	if json.Unmarshal(raw, &nodes) != nil {
		return out
	}
	for _, n := range nodes {
		if n.Resources == nil {
			continue
		}
		name := n.Name
		if name == "" {
			name = n.ID
		}
		q := nodeQty{}
		if rq := n.Resources.Requests; rq != nil {
			q.reqCPU, q.reqMem = rq.CPU, rq.Memory
		}
		if lq := n.Resources.Limits; lq != nil {
			q.limCPU, q.limMem = lq.CPU, lq.Memory
		}
		if q == (nodeQty{}) {
			continue
		}
		out[name] = q
	}
	return out
}

// unionKeys returns every key in either map, sorted, so a diff is stable.
func unionKeys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	keys := []string{}
	for k := range a {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range b {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
