// Rescue for manifest keys the round trip would otherwise drop, in two classes.
//
// One: keys the vendored wfv1 structs cannot hold, gone at decode before any code
// here runs, the v3.5 singular mutex/semaphore, and whatever a future Argo adds
// ahead of the pinned types.
// Two: keys wfv1 decodes fine and the IR has nowhere to put, so the compiler never
// writes them back. modelledSpecKeys names what the IR does own; a key only PART
// modelled stays in it, because a verbatim copy would fight the typed emit.

package decompiler

import (
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// modelledSpecKeys are the spec keys the IR carries and the compiler re-emits.
var modelledSpecKeys = map[string]bool{
	"templates":             true,
	"entrypoint":            true,
	"arguments":             true,
	"serviceAccountName":    true,
	"volumes":               true,
	"volumeClaimTemplates":  true,
	"parallelism":           true,
	"artifactRepositoryRef": true,
	"imagePullSecrets":      true,
	"dnsConfig":             true,
	"onExit":                true,
	"ttlStrategy":           true,
	"activeDeadlineSeconds": true,
	"priority":              true,
	"podGC":                 true,
	"podSpecPatch":          true,
	"podDisruptionBudget":   true,
	"metrics":               true,
	"workflowTemplateRef":   true,
	"podResources":          true,
	"resourceClaims":        true,
	"synchronization":       true,
	"podMetadata":           true,
	"templateDefaults":      true,
	"archiveLogs":           true,
	"hooks":                 true,
	"workflowMetadata":      true,
	"artifactGC":            true,
}

// modelledTemplateKeys are the template keys a name-matched leaf writes back:
// what its blueprint body carries, plus what the Advanced block replays. It
// applies to that one import path. Two others re-marshal the source template and
// carry everything already; the fourth is the entrypoint, which is rebuilt from
// the graph and has modelledEntrypointKeys. The polarity is modelledSpecKeys', so a
// key listed here is trusted to the typed emit and a wrong entry is a silent
// loss; TestEveryModelledTemplateKeyIsExercised is what stops one being added on
// faith. dag and steps are left out because no leaf blueprint emits either,
// so a dagweave-named template carrying one is not reproduced.
var modelledTemplateKeys = map[string]bool{
	"name":                  true,
	"inputs":                true,
	"outputs":               true,
	"container":             true,
	"script":                true,
	"resource":              true,
	"http":                  true,
	"data":                  true,
	"containerSet":          true,
	"suspend":               true,
	"plugin":                true,
	"metadata":              true,
	"nodeSelector":          true,
	"retryStrategy":         true,
	"memoize":               true,
	"synchronization":       true,
	"activeDeadlineSeconds": true,
	"timeout":               true,
	"pendingTimeout":        true,
	"podSpecPatch":          true,
	"podResources":          true,
	"resourceClaims":        true,
	"daemon":                true,
	"sidecars":              true,
	"initContainers":        true,
	"priorityClassName":     true,
	"schedulerName":         true,
	"tolerations":           true,
	"affinity":              true,
	"serviceAccountName":    true,
	"securityContext":       true,
	"metrics":               true,
}

// modelledEntrypointKeys are the template keys the compiler puts back on the
// entrypoint wrapper it synthesizes. That template's dag or steps body flattens
// into canvas nodes on the way in and is rebuilt from them on the way out, so it
// is neither name-matched against a source template nor re-marshalled from one,
// and everything here has to come from a field the IR carries. The polarity is
// modelledTemplateKeys': listing a key takes it off the rescue, and
// TestEveryModelledEntrypointKeyIsExercised is what stops one being added on faith.
var modelledEntrypointKeys = map[string]bool{
	"name":        true, // ir.Workflow.Entrypoint, which the wrapper is emitted under
	"dag":         true, // rebuilt from the nodes; target and failFast ride on Settings
	"steps":       true, // the same, when EntrypointShape says the source used steps
	"inputs":      true, // ir.Workflow.EntrypointInputs
	"outputs":     true, // ir.Workflow.EntrypointOutputs
	"metadata":    true, // ir.Workflow.EntrypointMetadata
	"parallelism": true, // ir.Settings.DagParallelism
	"failFast":    true, // ir.Settings.DagFailFast
	"metrics":     true, // ir.Settings.DagMetrics
}

// modelledCronKeys are the CronWorkflowSpec keys ir.CronConfig carries and the
// compiler re-emits. The rescue runs twice for a CronWorkflow: the descent into
// spec.workflowSpec below only covers the nested spec, so the cron spec keeps its
// own stash, which the compiler merges one level up.
var modelledCronKeys = map[string]bool{
	"workflowSpec":               true,
	"schedules":                  true,
	"timezone":                   true,
	"concurrencyPolicy":          true,
	"startingDeadlineSeconds":    true,
	"suspend":                    true,
	"successfulJobsHistoryLimit": true,
	"failedJobsHistoryLimit":     true,
	"when":                       true,
}

// collectExtras returns the spec keys, the CronWorkflow's own spec keys, and the per-template keys by name, that a typed decode of data dropped.
func collectExtras(data []byte, kind string, spec *wfv1.WorkflowSpec, types stepTypes) (json.RawMessage, json.RawMessage, map[string]json.RawMessage, error) {
	// extractManifest rewrites legacy locks before decoding, so do it here too.
	data, err := upgradeLegacySynchronization(data)
	if err != nil {
		return nil, nil, nil, err
	}
	j, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(j, &doc); err != nil {
		return nil, nil, nil, fmt.Errorf("parse manifest YAML: %w", err)
	}

	rawSpec, _ := doc["spec"].(map[string]any)
	var cronExtras json.RawMessage
	if kind == "CronWorkflow" {
		cronExtras, err = unmodelledCronKeys(rawSpec)
		if err != nil {
			return nil, nil, nil, err
		}
		rawSpec, _ = rawSpec["workflowSpec"].(map[string]any)
	}
	if rawSpec == nil {
		return nil, cronExtras, nil, nil
	}

	typedSpec, err := asTree(spec)
	if err != nil {
		return nil, nil, nil, err
	}
	// Hiding a key wfv1 holds but the IR never re-emits makes the diff carry it too.
	for k := range typedSpec {
		if !modelledSpecKeys[k] {
			delete(typedSpec, k)
		}
	}
	// A budget richer than ir.Resources holds is unmodelled after all.
	if podResourcesFromTyped(spec.PodResources) == nil {
		delete(typedSpec, "podResources")
	}
	// Same for a claim ir.ResourceClaim cannot write back as it was read.
	if resourceClaimsFromTyped(spec.ResourceClaims) == nil {
		delete(typedSpec, "resourceClaims")
	}
	// A GC block saying more than which strategy to use is unmodelled after all.
	if artifactGCBeyondStrategy(spec.ArtifactGC) {
		delete(typedSpec, "artifactGC")
	}
	// Same for a hook that hands its template arguments or names it by reference.
	if hooksBeyondIR(spec.Hooks) {
		delete(typedSpec, "hooks")
	}
	// Same for a global parameter carrying more than a name, value and description.
	if argumentsBeyondIR(spec.Arguments) {
		delete(typedSpec, "arguments")
	}

	// Templates are renamed and reshaped on the way out, so they go by name.
	rawTemplates, _ := rawSpec["templates"].([]any)
	delete(rawSpec, "templates")
	delete(typedSpec, "templates")

	var specExtras json.RawMessage
	if miss := missingKeys(rawSpec, typedSpec); miss != nil {
		b, err := json.Marshal(miss)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("marshal spec extras: %w", err)
		}
		specExtras = b
	}

	byName := make(map[string]*wfv1.Template, len(spec.Templates))
	for i := range spec.Templates {
		byName[spec.Templates[i].Name] = &spec.Templates[i]
	}
	graphEntrypoint := graphRebuiltEntrypoint(spec)
	var tmplExtras map[string]json.RawMessage
	for _, rt := range rawTemplates {
		rawTmpl, ok := rt.(map[string]any)
		if !ok {
			continue
		}
		name, _ := rawTmpl["name"].(string)
		typed, found := byName[name]
		if name == "" || !found {
			continue
		}
		typedTmpl, err := asTree(typed)
		if err != nil {
			return nil, nil, nil, err
		}
		// The wrapper is rebuilt from the graph, so it keeps far less than a leaf does.
		if name == graphEntrypoint {
			for k := range typedTmpl {
				if !modelledEntrypointKeys[k] {
					delete(typedTmpl, k)
				}
			}
		} else if _, named := types.blueprint(name); named {
			for k := range typedTmpl {
				if !modelledTemplateKeys[k] {
					delete(typedTmpl, k)
				}
			}
			// A budget richer than ir.Resources holds is unmodelled after all.
			if podResourcesFromTyped(typed.PodResources) == nil {
				delete(typedTmpl, "podResources")
			}
			// Same for a claim ir.ResourceClaim cannot write back as it was read.
			if resourceClaimsFromTyped(typed.ResourceClaims) == nil {
				delete(typedTmpl, "resourceClaims")
			}
		}
		miss := missingKeys(rawTmpl, typedTmpl)
		if miss == nil {
			continue
		}
		b, err := json.Marshal(miss)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("marshal extras for template %q: %w", name, err)
		}
		if tmplExtras == nil {
			tmplExtras = map[string]json.RawMessage{}
		}
		tmplExtras[name] = b
	}

	return specExtras, cronExtras, tmplExtras, nil
}

// graphRebuiltEntrypoint names the template the canvas graph stands in for: the
// entrypoint, when its dag or steps body is what flattens into nodes. The
// compiler synthesizes that one fresh from the graph, so a full typed decode of
// it says nothing about what comes back out. A spec that only references a
// foreign WorkflowTemplate builds no graph and passes its templates through.
func graphRebuiltEntrypoint(spec *wfv1.WorkflowSpec) string {
	if r := spec.WorkflowTemplateRef; r != nil && r.Name != "" {
		return ""
	}
	tmpl := entrypointTemplate(spec)
	if tmpl == nil || (tmpl.DAG == nil && len(tmpl.Steps) == 0) {
		return ""
	}
	return tmpl.Name
}

// artifactGCBeyondStrategy reports whether spec.artifactGC says anything
// ir.Settings.ArtifactGCStrategy cannot: it is the strategy string and nothing else.
func artifactGCBeyondStrategy(gc *wfv1.WorkflowLevelArtifactGC) bool {
	if gc == nil {
		return false
	}
	return gc.ServiceAccountName != "" || gc.PodMetadata != nil ||
		gc.ForceFinalizerRemoval || gc.PodSpecPatch != ""
}

// hooksBeyondIR reports whether any lifecycle hook says more than ir.Hook holds,
// which is the event, the template name and the expression gating it.
func hooksBeyondIR(hooks wfv1.LifecycleHooks) bool {
	for _, h := range hooks {
		if !h.Arguments.IsEmpty() || h.TemplateRef != nil {
			return true
		}
	}
	return false
}

// argumentsBeyondIR reports whether any global parameter says more than ir.Param
// holds. Its valueFrom is a configmap key and nothing else, so any other source
// counts too.
func argumentsBeyondIR(args wfv1.Arguments) bool {
	for _, p := range args.Parameters {
		if len(p.Enum) > 0 || p.Default != nil || p.GlobalName != "" {
			return true
		}
		if p.ValueFrom != nil && p.ValueFrom.ConfigMapKeyRef == nil {
			return true
		}
	}
	return false
}

// unmodelledCronKeys stashes the CronWorkflowSpec keys ir.CronConfig has no field
// for. Nothing at this level is only PART modelled, every key the IR owns there
// is a scalar or a list of them, so a name list is enough and no typed decode is
// needed. Zeros are kept as written: a key the IR never reads cannot have been
// omitempty'd away on the way back out, so a false here was written.
func unmodelledCronKeys(rawCron map[string]any) (json.RawMessage, error) {
	extras := map[string]any{}
	for k, v := range rawCron {
		if !modelledCronKeys[k] {
			extras[k] = v
		}
	}
	if len(extras) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(extras)
	if err != nil {
		return nil, fmt.Errorf("marshal cron extras: %w", err)
	}
	return b, nil
}

// asTree marshals a typed Argo value into the generic tree the raw manifest parses to.
func asTree(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal typed manifest: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("marshal typed manifest: %w", err)
	}
	return out, nil
}

// missingKeys returns the part of raw that typed does not carry, at any depth.
func missingKeys(raw, typed any) any {
	switch r := raw.(type) {
	case map[string]any:
		t, ok := typed.(map[string]any)
		if !ok {
			return nil
		}
		out := map[string]any{}
		for k, rv := range r {
			tv, present := t[k]
			if !present {
				if !isZero(rv) || keptZero(k, rv) {
					out[k] = rv
				}
				continue
			}
			if sub := missingKeys(rv, tv); sub != nil {
				out[k] = sub
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		// Aligning by index is only sound when nothing was added or removed.
		t, ok := typed.([]any)
		if !ok || len(t) != len(r) {
			return nil
		}
		out := make([]any, len(r))
		lost := false
		for i := range r {
			if sub := missingKeys(r[i], t[i]); sub != nil {
				out[i] = sub
				lost = true
			}
		}
		if !lost {
			return nil
		}
		return out
	default:
		return nil
	}
}

// meaningfulZeroKeys are the keys Argo does NOT default to their zero value, so
// a written false or 0 is the author overriding the default rather than
// restating it. Dropping one of these changes what the workflow does. Everything
// else keeps the isZero rule: after an omitempty round trip a zero cannot be told
// from unset, and re-emitting Argo's own default is not a loss.
//
// The coverage walk in coverage_test.go reads the same set.
var meaningfulZeroKeys = map[string]bool{
	"automountServiceAccountToken": true, // the token is mounted unless this says false
	"failFast":                     true, // Argo: "The FailFast flag default is true"
	"archiveLogs":                  true, // unset inherits the repo/spec setting, which is often true
	"compressionLevel":             true, // unset is gzip.DefaultCompression, 0 is no compression at all
	"limit":                        true, // retryStrategy without one retries to completion, 0 not at all
	"successfulJobsHistoryLimit":   true, // a cron keeps 3 by default, 0 keeps none
	"failedJobsHistoryLimit":       true, // a cron keeps 1 by default, 0 keeps none
	"secondsAfterCompletion":       true, // no ttlStrategy never deletes, 0 deletes on completion
	"secondsAfterSuccess":          true, // as above, on success
	"secondsAfterFailure":          true, // as above, on failure
	"activeDeadlineSeconds":        true, // unset is no deadline, 0 is one that has already passed
}

// keptZero reports whether a zero at key has to survive. A null stays unset: it
// is the one zero nobody writes to mean something.
func keptZero(key string, v any) bool {
	return v != nil && meaningfulZeroKeys[key]
}

// isZero reports whether v is a JSON zero value, which the wfv1 types omitempty away rather than drop.
func isZero(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case float64:
		return t == 0
	case string:
		return t == ""
	case map[string]any:
		return len(t) == 0
	case []any:
		return len(t) == 0
	}
	return false
}
