package compiler

import (
	"strings"

	"sigs.k8s.io/yaml"
)

// ReservedMetadataPrefix is the label and annotation prefix only dagweave's run
// stamp may write. An admission policy trusts dagweave.com/triggered-by because
// no author can put it on a manifest: every compile strips the prefix from
// every labels, annotations and labelsFrom map, wherever the author wrote it.
const ReservedMetadataPrefix = "dagweave.com/"

// metadataMaps are the keys Kubernetes and Argo turn into labels or annotations
// on some object: metadata, workflowMetadata, podMetadata, template metadata.
var metadataMaps = map[string]bool{"labels": true, "annotations": true, "labelsFrom": true}

// IsReservedMetadataKey reports whether key is one only dagweave may set.
func IsReservedMetadataKey(key string) bool {
	return strings.HasPrefix(key, ReservedMetadataPrefix)
}

// StripReservedMetadata is stripReserved over a YAML document, for manifests
// that reach a cluster without being compiled here, such as a registry
// WorkflowTemplate. Bytes with nothing to strip come back unchanged.
func StripReservedMetadata(manifest []byte) ([]byte, error) {
	var tree any
	if err := yaml.Unmarshal(manifest, &tree); err != nil {
		return nil, err
	}
	if !stripReserved(tree) {
		return manifest, nil
	}
	return yaml.Marshal(tree)
}

// stripReserved deletes reserved keys from every metadata map in tree and
// reports whether it deleted any. A map it empties goes too, and so does a
// parent it empties in turn, because a bare workflowMetadata or podMetadata is
// a key a templateReferencing Strict controller refuses.
func stripReserved(tree any) bool {
	changed := false
	switch t := tree.(type) {
	case map[string]any:
		for k, v := range t {
			m, ok := v.(map[string]any)
			if !ok {
				if stripReserved(v) {
					changed = true
				}
				continue
			}
			hit := false
			if metadataMaps[k] {
				for mk := range m {
					if IsReservedMetadataKey(mk) {
						delete(m, mk)
						hit = true
					}
				}
			} else {
				hit = stripReserved(m)
			}
			if hit {
				changed = true
				if len(m) == 0 {
					delete(t, k)
				}
			}
		}
	case []any:
		for _, e := range t {
			if stripReserved(e) {
				changed = true
			}
		}
	}
	return changed
}
