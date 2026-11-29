package catalog

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

var (
	semver       = regexp.MustCompile("^\\d+\\.\\d+\\.\\d+$")
	imageLine    = regexp.MustCompile("(?m)^\\s*image:\\s*\"?([^\\s\"]+)\"?")
	pinnedDigest = regexp.MustCompile("@sha256:[0-9a-f]{64}$")
)

// Every item the app vendors has to be publishable on the catalogue site: complete
// metadata, a template Argo accepts, images that cannot move, and a changelog entry
// for the version it claims. The contract is written up in catalog/README.md.
func TestEveryItemIsPublishable(t *testing.T) {
	items := List()
	if len(items) == 0 {
		t.Fatal("no catalog items embedded; run make sync-catalog")
	}
	ids := map[string]bool{}
	for _, it := range items {
		t.Run(it.ID, func(t *testing.T) {
			if it.ID == "" || ids[it.ID] {
				t.Fatalf("id %q is empty or repeated", it.ID)
			}
			ids[it.ID] = true
			for name, v := range map[string]string{"title": it.Title, "description": it.Description, "category": it.Category} {
				if strings.TrimSpace(v) == "" {
					t.Errorf("%s is empty", name)
				}
			}
			if !semver.MatchString(it.Version) {
				t.Errorf("version %q is not a semver", it.Version)
			}

			var wt wfv1.WorkflowTemplate
			if err := yaml.UnmarshalStrict([]byte(it.WFT), &wt); err != nil {
				t.Fatalf("template is not a valid WorkflowTemplate: %v", err)
			}
			if wt.Kind != "WorkflowTemplate" || !strings.HasPrefix(wt.APIVersion, "argoproj.io/") {
				t.Errorf("template is %s %s, want an argoproj.io WorkflowTemplate", wt.APIVersion, wt.Kind)
			}
			if wt.Name != it.ID {
				t.Errorf("template name %q differs from the item id %q", wt.Name, it.ID)
			}
			found := false
			for _, tp := range wt.Spec.Templates {
				found = found || tp.Name == wt.Spec.Entrypoint
			}
			if wt.Spec.Entrypoint == "" || !found {
				t.Errorf("entrypoint %q is not one of the template's templates", wt.Spec.Entrypoint)
			}
			if got := wt.Annotations["dagweave.io/catalog-version"]; got != it.Version {
				t.Errorf("dagweave.io/catalog-version annotation is %q, the item version is %q", got, it.Version)
			}

			for _, m := range imageLine.FindAllStringSubmatch(it.WFT, -1) {
				if !pinnedDigest.MatchString(m[1]) {
					t.Errorf("image %q is not pinned by sha256 digest", m[1])
				}
			}

			var schema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			}
			if err := json.Unmarshal(it.ConfigSchema, &schema); err != nil {
				t.Fatalf("config schema is not valid JSON: %v", err)
			}
			for _, tp := range wt.Spec.Templates {
				if tp.Name != wt.Spec.Entrypoint {
					continue
				}
				for _, p := range tp.Inputs.Parameters {
					if _, ok := schema.Properties[p.Name]; !ok {
						t.Errorf("entrypoint parameter %q is missing from the config schema", p.Name)
					}
				}
			}

			has := false
			for i, c := range it.Changelog {
				if !semver.MatchString(c.Version) || strings.TrimSpace(c.Notes) == "" {
					t.Errorf("changelog entry %d (%q) needs a semver version and notes", i, c.Version)
				}
				has = has || c.Version == it.Version
			}
			if !has {
				t.Errorf("the changelog has no entry for version %s", it.Version)
			} else if it.Changelog[0].Version != it.Version {
				t.Errorf("the changelog must list the current version %s first, not %s", it.Version, it.Changelog[0].Version)
			}
		})
	}
}
