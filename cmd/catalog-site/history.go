package main

import (
	"fmt"
	"os/exec"
	"path"
	"strings"

	"github.com/dagweave/dagweave/catalog/item"
	"sigs.k8s.io/yaml"
)

// loadHistory reads, from a checkout of the catalogue repository, the template each older
// version of each item last had at or before the bundle's pinned commit. It returns item id,
// then version, then template.
func loadHistory(dir string, b item.Bundle) (map[string]map[string]string, error) {
	git := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		return string(out), err
	}
	if _, err := git("cat-file", "-e", b.CatalogSha+"^{commit}"); err != nil {
		return nil, fmt.Errorf("history: %s does not have the pinned commit %s", dir, b.CatalogSha)
	}
	all := map[string]map[string]string{}
	for _, it := range b.Items {
		meta, tmpl := "catalog/"+it.ID+"/metadata.yaml", "catalog/"+it.ID+"/template.yaml"
		log, err := git("log", "--format=%H", b.CatalogSha, "--", meta, tmpl)
		if err != nil {
			return nil, fmt.Errorf("history: %s: %w", it.ID, err)
		}
		found := map[string]string{}
		// Newest first, so the first commit seen for a version is that version's final state.
		for _, c := range strings.Fields(log) {
			m, err := git("show", c+":"+meta)
			if err != nil {
				continue
			}
			var v struct{ Version string }
			if yaml.Unmarshal([]byte(m), &v) != nil || v.Version == "" || v.Version == it.Version {
				continue
			}
			if _, ok := found[v.Version]; ok {
				continue
			}
			if t, err := git("show", c+":"+tmpl); err == nil {
				found[v.Version] = t
			}
		}
		// Versions from before this repository's first commit are kept as archive/<id>/<version>.yaml.
		files, _ := git("ls-tree", "--name-only", b.CatalogSha, "archive/"+it.ID+"/")
		for _, f := range strings.Fields(files) {
			v := strings.TrimSuffix(path.Base(f), ".yaml")
			if _, ok := found[v]; ok || v == it.Version {
				continue
			}
			if t, err := git("show", b.CatalogSha+":"+f); err == nil {
				found[v] = t
			}
		}
		if len(found) > 0 {
			all[it.ID] = found
		}
	}
	return all, nil
}

// noLocalReasons sets NoLocal on each item whose metadata.yaml at the pinned commit says it
// is unsupported on Dagweave Local; the bundle does not carry that field.
func noLocalReasons(dir string, s *site) error {
	for i := range s.Items {
		p := &s.Items[i]
		out, err := exec.Command("git", "-C", dir, "show", s.Sha+":catalog/"+p.ID+"/metadata.yaml").Output()
		if err != nil {
			return fmt.Errorf("history: %s metadata: %w", p.ID, err)
		}
		var m struct {
			LocalSupport struct{ Status, Reason string } `json:"localSupport"`
		}
		if err := yaml.Unmarshal(out, &m); err != nil {
			return fmt.Errorf("history: %s metadata: %w", p.ID, err)
		}
		if m.LocalSupport.Status == "unsupported" {
			p.NoLocal = strings.Join(strings.Fields(m.LocalSupport.Reason), " ")
		}
	}
	return nil
}
