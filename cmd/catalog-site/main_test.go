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

func TestSnippetsUseDAGTasksAndNeverPrintPlaceholderDots(t *testing.T) {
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
	blank := 0
	for _, p := range s.Items {
		for name, snip := range map[string]string{"DAG": p.DAG, "Workflow": p.Workflow, "Submit": p.Submit} {
			// Examples from the catalog may contain an ellipsis; a value that is only one is the old placeholder.
			if strings.Contains(snip, `value: "..."`) || strings.Contains(snip, "=...\n") || strings.Contains(snip, "=... ") || strings.Contains(snip, "steps:") {
				t.Errorf("%s: the %s snippet has a placeholder or steps:\n%s", p.ID, name, snip)
			}
		}
		for _, want := range []string{"dag:", "tasks:", "templateRef:"} {
			if !strings.Contains(p.DAG, want) {
				t.Errorf("%s: the DAG snippet has no %s", p.ID, want)
			}
		}
		for _, q := range p.Params {
			if q.Required && q.Example == "" {
				blank++
				if !strings.Contains(p.DAG, "- name: "+q.Name+"\n        value: \"\"  # required: fill this in") && !strings.Contains(p.DAG, "- name: "+q.Name+"\n                  value: \"\"  # required: fill this in") {
					t.Errorf("%s: required %s has no example and the DAG does not mark it", p.ID, q.Name)
				}
				if !strings.Contains(p.Submit, "-p "+q.Name+"=\"\"") {
					t.Errorf("%s: submit command leaves %s without an empty value", p.ID, q.Name)
				}
			}
		}
	}
	if blank == 0 {
		t.Log("every required parameter has an example, so the empty-value path was not exercised")
	}
}

func TestHighlightKeepsHashesInValuesAndMarksRealComments(t *testing.T) {
	got := string(highlight("yaml", "  - name: ctx\n    value: \"repo.git#main:sub\"  # required: fill this in\n    image: a@sha256:1 # curlimages/curl:8\n"))
	for _, want := range []string{`<span class="k">name</span>:`, `<span class="s">&#34;repo.git#main:sub&#34;</span>`, `<span class="c"># required: fill this in</span>`, `<span class="c"># curlimages/curl:8</span>`} {
		if !strings.Contains(got, want) {
			t.Errorf("highlight output lacks %s:\n%s", want, got)
		}
	}
	if sh := string(highlight("shell", "echo a#b # note\n")); !strings.Contains(sh, "echo a#b <span class=\"c\"># note</span>") {
		t.Errorf("shell comment wrong: %s", sh)
	}
}

func TestSecretNeedsNameTheParameterOrTheSecret(t *testing.T) {
	wft := "env:\n  - valueFrom:\n      secretKeyRef:\n        name: \"{{inputs.parameters.aws-secret-name}}\"\n        key: k\n  - valueFrom:\n      secretKeyRef:\n        name: \"{{inputs.parameters.aws-secret-name}}\"\n        key: j\nvolumes:\n  - secret:\n      secretName: fixed-secret\n"
	got := secretNeeds(wft)
	want := []string{"A Kubernetes Secret named by the aws-secret-name parameter", "A Kubernetes Secret named fixed-secret"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("secretNeeds = %q, want %q", got, want)
	}
	if n := secretNeeds("image: alpine\n"); len(n) != 0 {
		t.Errorf("a template with no secrets needs %q", n)
	}
}

func TestMajorBumpIsMarkedBreaking(t *testing.T) {
	it := item.CatalogItem{ID: "x", Version: "2.0.0", Changelog: []item.ChangelogEntry{{Version: "2.0.0"}, {Version: "1.1.0"}, {Version: "1.0.0"}}}
	vs := versionsOf(it, "https://example.test", "argo", "sha", nil)
	for _, v := range vs {
		if v.Breaking != (v.Version == "2.0.0") {
			t.Errorf("%s: Breaking = %v", v.Version, v.Breaking)
		}
	}
}

func TestProseShowsBacktickSpansAsCodeAndEscapesTheRest(t *testing.T) {
	got := string(prose("Run `kubectl scale` on <b>"))
	want := "Run <code>kubectl scale</code> on &lt;b&gt;"
	if got != want {
		t.Fatalf("prose = %q, want %q", got, want)
	}
}

func TestImageVersionsLabelsOnlyTheImagesListed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.tsv")
	if err := os.WriteFile(path, []byte("r/k@sha256:aa\tkubectl 1.37.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := site{Items: []page{{Images: []image{{Ref: "r/k@sha256:aa"}, {Ref: "r/p@sha256:bb"}}}}}
	if err := imageVersions(path, &s); err != nil {
		t.Fatal(err)
	}
	if got := s.Items[0].Images; got[0].Software != "kubectl 1.37.3" || got[1].Software != "" {
		t.Fatalf("got %+v", got)
	}
}
