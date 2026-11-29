// The emit half of the extras rescue described in decompiler/extras.go: keys the
// IR does not model were kept verbatim on it at import, and are merged back over
// the generic manifest tree here, after the typed marshal.
//
// The merge finds a template by name, so the rescued keys have to reach the name
// too: two leaves with the same body and different rescued keys would otherwise
// dedup onto one emitted template, one set of keys would win, and the other node
// would silently inherit it. extrasHash is the same suffix trick as advancedHash.

package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/dagweave/dagweave/ir"
)

// extrasHash content-hashes a template's rescued keys into a name suffix.
func extrasHash(raw json.RawMessage) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:12]
}

// mergeExtras overlays the IR's carried cron, spec and template keys onto a marshalled manifest tree.
func mergeExtras(tree any, wf *ir.Workflow, renamed map[string]string) {
	if wf == nil {
		return
	}
	doc, ok := tree.(map[string]any)
	if !ok {
		return
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		return
	}
	// The cron spec's own rescued keys belong here, before the descent.
	if len(wf.CronExtras) > 0 {
		var extras any
		if err := json.Unmarshal(wf.CronExtras, &extras); err == nil {
			mergeTree(spec, extras)
		}
	}

	// A CronWorkflow nests the workflow spec one level down.
	if nested, ok := spec["workflowSpec"].(map[string]any); ok {
		spec = nested
	}

	if len(wf.SpecExtras) > 0 {
		var extras any
		if err := json.Unmarshal(wf.SpecExtras, &extras); err == nil {
			mergeTree(spec, extras)
		}
	}

	if len(wf.TemplateExtras) == 0 {
		return
	}
	// A typed node's template is re-emitted under a content-hash name.
	byEmitted := make(map[string]json.RawMessage, len(wf.TemplateExtras))
	for name, raw := range wf.TemplateExtras {
		if to, ok := renamed[name]; ok && to != "" {
			name = to
		}
		byEmitted[name] = raw
	}
	templates, _ := spec["templates"].([]any)
	for _, t := range templates {
		tmpl, ok := t.(map[string]any)
		if !ok {
			continue
		}
		name, _ := tmpl["name"].(string)
		raw, ok := byEmitted[name]
		if !ok {
			continue
		}
		var extras any
		if err := json.Unmarshal(raw, &extras); err == nil {
			mergeTree(tmpl, extras)
		}
	}
}

// mergeTree writes extra into dst, recursing where both sides agree on shape and leaving dst alone where they do not.
func mergeTree(dst, extra any) any {
	if dm, ok := dst.(map[string]any); ok {
		em, ok := extra.(map[string]any)
		if !ok {
			return dst
		}
		for k, v := range em {
			if cur, present := dm[k]; present {
				dm[k] = mergeTree(cur, v)
				continue
			}
			dm[k] = v
		}
		return dm
	}
	if dl, ok := dst.([]any); ok {
		el, ok := extra.([]any)
		if !ok || len(el) != len(dl) {
			return dst
		}
		for i, v := range el {
			if v == nil {
				continue
			}
			dl[i] = mergeTree(dl[i], v)
		}
		return dl
	}
	return dst
}
