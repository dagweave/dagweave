package compiler

import (
	"encoding/json"
	"fmt"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/dagweave/dagweave/ir"
)

// leafPref is what a typed leaf would like to be called, and the name it arrived
// under when it was imported.
type leafPref struct {
	base   string
	source string
	typeID string
}

// stepBase is the name a step's template asks for: its source name when imported,
// otherwise its name, its label, then its id.
func stepBase(n ir.Node) string {
	if n.SourceTemplate != "" {
		return n.SourceTemplate
	}
	for _, s := range []string{n.Name, n.Label, n.ID} {
		if strings.TrimSpace(s) != "" {
			return sanitizeName(s)
		}
	}
	return sanitizeName(n.ID)
}

// nameLeaves renames every typed leaf from its content-hash name to one taken from
// its step. Content hashes stay the dedupe key inside processGraph, so identical
// bodies still share one template; only what gets written out changes.
func nameLeaves(byName map[string]wfv1.Template, nameOrder []string, tasks []wfv1.DAGTask, renamed map[string]string, sourced map[string]bool, prefer map[string]leafPref, raws []json.RawMessage, epName string) map[string]string {
	// Argo refuses a longer template name: workflowFieldMaxLength in workflow/validate/validate.go.
	const limit = 128
	held := map[string]bool{epName: true}
	for name := range byName {
		if _, typed := prefer[name]; !typed {
			held[name] = true
		}
	}
	for _, raw := range raws {
		var t struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &t) == nil && t.Name != "" {
			held[t.Name] = true
		}
	}

	friendly := map[string]string{}
	used := map[string]bool{}
	for _, hash := range nameOrder {
		p, typed := prefer[hash]
		if !typed {
			continue
		}
		name := fitName(p.base, limit)
		// An imported leaf may keep its own name even where the source also listed it.
		ownSource := name == p.source && !used[name]
		// A name another template already holds gets -2, -3 and so on.
		for i := 2; (held[name] && !ownSource) || used[name]; i++ {
			suffix := fmt.Sprintf("-%d", i)
			name = fitName(p.base, limit-len(suffix)) + suffix
			ownSource = false
		}
		used[name] = true
		friendly[hash] = name
	}
	if len(friendly) == 0 {
		return nil
	}

	types := make(map[string]string, len(friendly))
	for hash, name := range friendly {
		types[name] = prefer[hash].typeID
		tmpl := byName[hash]
		delete(byName, hash)
		tmpl.Name = name
		byName[name] = tmpl
		if prefer[hash].source == name {
			sourced[name] = true
		}
	}
	for name, tmpl := range byName {
		rewriteTemplateRefs(&tmpl, friendly)
		byName[name] = tmpl
	}
	for i, hash := range nameOrder {
		nameOrder[i] = renameRef(friendly, hash)
	}
	shell := wfv1.Template{DAG: &wfv1.DAGTemplate{Tasks: tasks}}
	rewriteTemplateRefs(&shell, friendly)
	for src, hash := range renamed {
		name := renameRef(friendly, hash)
		if name == src {
			delete(renamed, src)
		} else {
			renamed[src] = name
		}
	}
	return types
}
