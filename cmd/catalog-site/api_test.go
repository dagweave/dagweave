package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dagweave/dagweave/catalog/item"
	"sigs.k8s.io/yaml"
)

const testBase = "https://example.test"

// writeSite builds the real bundle into a temporary site.
func writeSite(t *testing.T) (site, item.Bundle, string) {
	t.Helper()
	raw, err := os.ReadFile("../../catalog/bundle.json")
	if err != nil {
		t.Fatalf("%v (run make catalog/bundle.json)", err)
	}
	var b item.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	s, err := build(b, testBase, "argo", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := s.write(out); err != nil {
		t.Fatal(err)
	}
	return s, b, out
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func TestAPIIndexListsEveryItemWithItsShape(t *testing.T) {
	_, b, out := writeSite(t)
	api := filepath.Join(out, "api", "v1")
	var idx apiIndex
	readJSON(t, filepath.Join(api, "index.json"), &idx)
	if idx.APIVersion != "v1" || idx.CatalogSha != b.CatalogSha || idx.Count != len(b.Items) || len(idx.Items) != len(b.Items) {
		t.Fatalf("index header wrong: %q %q count %d items %d, bundle has %d", idx.APIVersion, idx.CatalogSha, idx.Count, len(idx.Items), len(b.Items))
	}
	byName := map[string]apiIndexItem{}
	for _, it := range idx.Items {
		byName[it.Name] = it
	}
	for _, it := range b.Items {
		got, ok := byName[it.ID]
		if !ok {
			t.Errorf("%s: missing from the index", it.ID)
			continue
		}
		if got.Title != it.Title || got.Description != it.Description || got.Category != it.Category || got.LatestVersion != it.Version {
			t.Errorf("%s: index metadata differs from the bundle", it.ID)
		}
		if len(got.Versions) == 0 || got.Versions[0] != it.Version {
			t.Errorf("%s: versions %v should start with the latest %s", it.ID, got.Versions, it.Version)
		}
		if len(got.Tags) == 0 || got.Parameters == nil || got.Images == nil {
			t.Errorf("%s: tags, parameters and images must be present", it.ID)
		}
	}
	// The raw keys are the contract, so check them on the wire and not only through the struct.
	var wire struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	readJSON(t, filepath.Join(api, "index.json"), &wire)
	for _, k := range []string{"name", "title", "description", "category", "tags", "latestVersion", "versions", "parameters", "images", "url", "templateUrl", "page"} {
		if _, ok := wire.Items[0][k]; !ok {
			t.Errorf("index item has no %q key", k)
		}
	}
}

func TestVersionDocsMatchTheIndexAndTheRawYAMLIsTheBundle(t *testing.T) {
	_, b, out := writeSite(t)
	api := filepath.Join(out, "api", "v1")
	var idx apiIndex
	readJSON(t, filepath.Join(api, "index.json"), &idx)
	for _, ii := range idx.Items {
		var it item.CatalogItem
		for _, c := range b.Items {
			if c.ID == ii.Name {
				it = c
			}
		}
		var doc apiItem
		readJSON(t, filepath.Join(api, "items", ii.Name+".json"), &doc)
		if !reflect.DeepEqual(doc.apiIndexItem, ii) {
			t.Errorf("%s: item document and index entry differ", ii.Name)
		}
		if len(doc.VersionDocs) != len(ii.Versions) {
			t.Errorf("%s: %d version summaries for %d versions", ii.Name, len(doc.VersionDocs), len(ii.Versions))
		}
		for _, ver := range ii.Versions {
			var vd apiVersionDoc
			readJSON(t, filepath.Join(api, "items", ii.Name, ver+".json"), &vd)
			if vd.Name != ii.Name || vd.Version != ver || vd.Latest != (ver == ii.LatestVersion) {
				t.Errorf("%s %s: version document does not match its index entry", ii.Name, ver)
			}
			raw, err := os.ReadFile(filepath.Join(api, "items", ii.Name, ver, "template.yaml"))
			if vd.Installable != (err == nil) {
				t.Errorf("%s %s: installable=%v but template.yaml read error is %v", ii.Name, ver, vd.Installable, err)
			}
			if vd.Installable && (string(raw) != it.WFT || vd.Template != it.WFT || vd.Install == nil || vd.TemplateURL != testBase+"/api/v1/items/"+ii.Name+"/"+ver+"/template.yaml") {
				t.Errorf("%s %s: template or install block differs from the bundle", ii.Name, ver)
			}
		}
		latest, err := os.ReadFile(filepath.Join(api, "items", ii.Name, "latest", "template.yaml"))
		if err != nil || string(latest) != it.WFT {
			t.Errorf("%s: latest/template.yaml is not the bundled template (%v)", ii.Name, err)
		}
		var ld apiVersionDoc
		readJSON(t, filepath.Join(api, "items", ii.Name, "latest.json"), &ld)
		if ld.Version != it.Version {
			t.Errorf("%s: latest.json is %s, want %s", ii.Name, ld.Version, it.Version)
		}
	}
}

func TestSearchIndexAndOpenAPI(t *testing.T) {
	_, b, out := writeSite(t)
	api := filepath.Join(out, "api", "v1")
	var srch apiSearch
	readJSON(t, filepath.Join(api, "search-index.json"), &srch)
	if len(srch.Items) != len(b.Items) {
		t.Fatalf("search index has %d entries for %d items", len(srch.Items), len(b.Items))
	}
	for _, e := range srch.Items {
		if e.Text == "" || e.Name == "" {
			t.Errorf("%q: empty search entry", e.Name)
		}
	}
	raw, err := os.ReadFile(filepath.Join(api, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string                 `json:"openapi"`
		Servers []struct{ URL string } `json:"servers"`
		Paths   map[string]any         `json:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" || spec.Servers[0].URL != testBase+"/api/v1" {
		t.Errorf("openapi %q server %v", spec.OpenAPI, spec.Servers)
	}
	for _, p := range []string{"/index.json", "/search-index.json", "/items/{name}.json", "/items/{name}/{version}.json", "/items/{name}/{version}/template.yaml"} {
		if spec.Paths[p] == nil {
			t.Errorf("openapi has no path %s", p)
		}
	}
	for _, f := range []string{"api/index.html", "contribute/index.html"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Error(err)
		}
	}
}

func TestTheSiteIsDeterministic(t *testing.T) {
	_, b, out := writeSite(t)
	s, err := build(b, testBase, "argo", nil)
	if err != nil {
		t.Fatal(err)
	}
	out2 := filepath.Join(t.TempDir(), "again")
	if err := s.write(out2); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"api/v1/index.json", "api/v1/search-index.json", "index.html"} {
		a, _ := os.ReadFile(filepath.Join(out, f))
		c, _ := os.ReadFile(filepath.Join(out2, f))
		if string(a) != string(c) {
			t.Errorf("%s differs between two builds", f)
		}
	}
}
