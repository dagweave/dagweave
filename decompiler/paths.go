// Which paths a manifest carries, and which of them a round trip drops. Both
// answers are shared by the corpus gate in coverage_test.go and the per-manifest
// fidelity report, which asks the same question of a manifest pulled off a cluster.

package decompiler

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// ManifestPaths returns every value-bearing path in a manifest, list indices collapsed.
func ManifestPaths(data []byte) (map[string]bool, error) {
	// The importer rewrites v3.5 singular locks before decoding, so match it here.
	data, err := upgradeLegacySynchronization(data)
	if err != nil {
		return nil, err
	}
	j, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(j, &doc); err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	out := map[string]bool{}
	flattenPaths("", doc, out)
	return out, nil
}

// LostPaths returns the paths orig carries that the round-tripped manifest does
// not, sorted. Both sides are read as generic trees, so a key the vendored Argo
// types cannot hold is still visible on the original side.
func LostPaths(orig, roundTripped []byte) ([]string, error) {
	before, err := ManifestPaths(orig)
	if err != nil {
		return nil, fmt.Errorf("parse original: %w", err)
	}
	after, err := ManifestPaths(roundTripped)
	if err != nil {
		return nil, fmt.Errorf("parse round-tripped YAML: %w", err)
	}
	var lost []string
	for p := range before {
		if after[p] || expectedTransform(p) {
			continue
		}
		lost = append(lost, p)
	}
	sort.Strings(lost)
	return lost, nil
}

// DroppedPaths is LostPaths plus every key Argo has no field for that roundTripped
// lacks, whatever its value. LostPaths passes over an empty or false value, because
// a known key goes missing that way for good reason; an unknown one never does.
func DroppedPaths(orig, roundTripped []byte) ([]string, error) {
	lost, err := LostPaths(orig, roundTripped)
	if err != nil {
		return nil, err
	}
	before, err := manifestTree(orig)
	if err != nil {
		return nil, err
	}
	after, err := manifestTree(roundTripped)
	if err != nil {
		return nil, err
	}
	t := reflect.TypeFor[wfv1.Workflow]()
	if before["kind"] == "CronWorkflow" {
		t = reflect.TypeFor[wfv1.CronWorkflow]()
	}
	unknown, kept := map[string]bool{}, map[string]bool{}
	unknownKeys("", before, t, unknown)
	allKeys("", after, kept)
	for k := range unknown {
		if kept[k] {
			continue
		}
		// The key stands for everything under it.
		lost = slices.DeleteFunc(lost, func(p string) bool {
			return p == k || strings.HasPrefix(p, k+".") || strings.HasPrefix(p, k+"[]")
		})
		lost = append(lost, k)
	}
	sort.Strings(lost)
	return lost, nil
}

// manifestTree reads a manifest as a generic tree, the way the importer does.
func manifestTree(data []byte) (map[string]any, error) {
	data, err := upgradeLegacySynchronization(data)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse manifest YAML: %w", err)
	}
	return doc, nil
}

// unknownKeys records the path of every key v has and t has no field for. A type
// that decodes itself is not looked into: its fields don't say what it accepts.
func unknownKeys(prefix string, v any, t reflect.Type, out map[string]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[wfv1.ParallelSteps]() {
		t = reflect.TypeFor[[]wfv1.WorkflowStep]() // A group of steps is written as a plain list.
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return
	}
	switch v := v.(type) {
	case []any:
		if t.Kind() == reflect.Slice {
			for _, e := range v {
				unknownKeys(prefix+"[]", e, t.Elem(), out)
			}
		}
	case map[string]any:
		for k, child := range v {
			p := strings.TrimPrefix(prefix+"."+k, ".")
			switch t.Kind() {
			case reflect.Map:
				unknownKeys(p, child, t.Elem(), out)
			case reflect.Struct:
				if ft := jsonField(t, k); ft != nil {
					unknownKeys(p, child, ft, out)
				} else {
					out[p] = true
				}
			}
		}
	}
}

// jsonField is the type of the field encoding/json would decode key into, or nil.
func jsonField(t reflect.Type, key string) reflect.Type {
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" && !f.Anonymous {
			name = f.Name
		}
		if f.IsExported() && name != "" && name != "-" && strings.EqualFold(name, key) {
			return f.Type
		}
	}
	return nil
}

// allKeys records the path of every key in v, whatever its value.
func allKeys(prefix string, v any, out map[string]bool) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			allKeys(prefix+"[]", e, out)
		}
	case map[string]any:
		for k, child := range v {
			p := strings.TrimPrefix(prefix+"."+k, ".")
			out[p] = true
			allKeys(p, child, out)
		}
	}
}

// flattenPaths walks a generic tree and records a dotted path per value-bearing leaf.
func flattenPaths(prefix string, v any, out map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			if isEmptyMap(child) && (meaningfulEmptyMaps[k] || meaningfulEmptyMapParents[lastKey(prefix)]) {
				// Nothing below it to walk, so the key itself is the leaf.
				out[p] = true
				continue
			}
			if isZero(child) && !keptZero(k, child) {
				continue
			}
			flattenPaths(p, child, out)
		}
	case []any:
		// Renaming, dedup and reshaping resize lists, so indices would be noise.
		for _, e := range t {
			if isZero(e) {
				continue
			}
			flattenPaths(prefix+"[]", e, out)
		}
	default:
		if prefix != "" {
			out[prefix] = true
		}
	}
}

// meaningfulEmptyMaps are keys whose presence is the whole signal, so `{}` there is not absence.
var meaningfulEmptyMaps = map[string]bool{
	"none":             true, // wfv1.NoneStrategy, do not archive this artifact
	"zip":              true, // wfv1.ZipStrategy
	"supplied":         true, // wfv1.SuppliedValueFrom, a suspend step fills the value in
	"nodeAntiAffinity": true, // wfv1.RetryNodeAntiAffinity, retry on a different node
	"suspend":          true, // wfv1.SuspendTemplate, suspend until resumed by hand
	"retryStrategy":    true, // retry with Argo's defaults
	"emptyDir":         true, // the volume's source, and a volume needs exactly one
}

// meaningfulEmptyMapParents are keys whose children are named by the author, so no list can name them.
var meaningfulEmptyMapParents = map[string]bool{"plugin": true}

// isEmptyMap reports whether v is `{}` rather than some other zero value.
func isEmptyMap(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 0
}

// lastKey returns the final component of a dotted path.
func lastKey(prefix string) string {
	if i := strings.LastIndex(prefix, "."); i >= 0 {
		return prefix[i+1:]
	}
	return prefix
}

// expectedTransform reports whether a path's disappearance is a documented normalisation.
func expectedTransform(path string) bool {
	// Argo defines dependencies as the deprecated spelling of depends.
	return strings.HasSuffix(path, "dag.tasks[].dependencies[]")
}
