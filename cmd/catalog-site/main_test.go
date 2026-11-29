package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/catalog/item"
)

func TestSiteHasAPageAndAnApplyableTemplateForEveryItem(t *testing.T) {
	raw, err := os.ReadFile("../../catalog/bundle.json")
	if err != nil {
		t.Fatalf("%v (run make catalog/bundle.json)", err)
	}
	var b item.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	s, err := build(b, "https://example.test", "argo", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := s.write(out); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range s.Items {
		if !strings.Contains(string(index), `href="items/`+p.ID+`/"`) {
			t.Errorf("%s: the index does not link to it", p.ID)
		}
		wft, err := os.ReadFile(filepath.Join(out, "items", p.ID, "template.yaml"))
		if err != nil || string(wft) != p.WFT {
			t.Errorf("%s: template.yaml is not the bundled template (%v)", p.ID, err)
		}
		if _, err := os.Stat(filepath.Join(out, "items", p.ID, "index.html")); err != nil {
			t.Errorf("%s: %v", p.ID, err)
		}
		for _, q := range p.Params {
			if q.Required && !strings.Contains(p.Workflow, "- name: "+q.Name+"\n") {
				t.Errorf("%s: the Workflow snippet leaves out required parameter %s", p.ID, q.Name)
			}
		}
	}
	if err := s.write(out); err == nil {
		t.Error("writing over an existing site succeeded")
	}
}
