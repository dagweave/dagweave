// Command catalog-pack writes the catalogue as a Helm chart and a kustomize
// directory, so plain Argo Workflows can install it without dagweave.
//
// The chart keeps each WorkflowTemplate under files/ and renders it with
// .Files.Get. Argo's own {{...}} expressions would otherwise meet Helm's.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/dagweave/dagweave/catalog/item"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/marketplace"
)

const chartName = "dagweave-catalog"

func main() {
	in := flag.String("in", "catalog/bundle.json", "the catalog bundle")
	out := flag.String("out", "catalog-pack", "directory to write to; it must not exist")
	version := flag.String("version", "", "the chart version, such as 0.1.0")
	home := flag.String("home", "https://catalog.dagweave.com", "the catalogue website, for the chart's links")
	flag.Parse()
	if *version == "" {
		log.Fatal("catalog-pack: -version is required")
	}
	raw, err := os.ReadFile(*in)
	if err != nil {
		log.Fatal(err)
	}
	var b item.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		log.Fatalf("catalog-pack: parse %s: %v", *in, err)
	}
	if err := write(*out, b, *version, *home); err != nil {
		log.Fatal(err)
	}
	n, err := writeBlueprints(filepath.Join(*out, "blueprints"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %d templates and %d blueprints to %s\n", len(b.Items), n, *out)
}

func write(out string, b item.Bundle, version, home string) error {
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("catalog-pack: %s exists", out)
	}
	chart := filepath.Join(out, "helm", chartName)
	kust := filepath.Join(out, "kustomize")
	files := map[string]string{}
	var resources, values []string
	props := map[string]any{}
	for _, it := range b.Items {
		body := strings.TrimSpace(it.WFT) + "\n"
		files[filepath.Join(chart, "files", it.ID+".yaml")] = body
		files[filepath.Join(kust, it.ID+".yaml")] = body
		resources = append(resources, "  - "+it.ID+".yaml")
		values = append(values, fmt.Sprintf("  # %s (%s, v%s)\n  %s: true", it.Title, it.Category, it.Version, it.ID))
		props[it.ID] = map[string]string{"type": "boolean", "description": it.Title}
	}
	sha := b.CatalogSha
	if len(sha) > 12 {
		sha = sha[:12]
	}
	files[filepath.Join(chart, "Chart.yaml")] = fmt.Sprintf(`apiVersion: v2
name: %s
description: The dagweave catalogue of Argo Workflows WorkflowTemplates, each with its images pinned by digest.
type: application
version: %s
appVersion: "%s"
home: %s
sources:
  - %s
keywords: [argo, argo-workflows, workflowtemplate]
annotations:
  artifacthub.io/category: integration-delivery
  artifacthub.io/license: AGPL-3.0-only
  artifacthub.io/links: |
    - name: Catalogue
      url: %s
`, chartName, version, sha, home, home, home)
	files[filepath.Join(chart, "values.yaml")] = "# Each WorkflowTemplate in the catalogue. Set one to false to leave it out.\ntemplates:\n" + strings.Join(values, "\n") + "\n"
	schema, err := json.MarshalIndent(map[string]any{
		"$schema":              "http://json-schema.org/draft-07/schema#",
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{"templates": map[string]any{
			"type": "object", "additionalProperties": false, "properties": props,
		}},
	}, "", "  ")
	if err != nil {
		return err
	}
	files[filepath.Join(chart, "values.schema.json")] = string(schema) + "\n"
	files[filepath.Join(chart, "templates", "workflowtemplates.yaml")] = `{{- range $id, $on := .Values.templates }}
{{- if $on }}
---
{{ $.Files.Get (printf "files/%s.yaml" $id) }}
{{- end }}
{{- end }}
`
	files[filepath.Join(chart, ".helmignore")] = "*.orig\n"
	files[filepath.Join(kust, "kustomization.yaml")] = "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n" + strings.Join(resources, "\n") + "\n"
	files[filepath.Join(out, "artifacthub-repo.yml")] = "# Push with: oras push <registry>/" + chartName + ":artifacthub.io --config /dev/null:application/vnd.cncf.artifacthub.config.v1+yaml artifacthub-repo.yml:application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml\n# repositoryID is filled in once the repository is added on artifacthub.io.\nowners: []\n"
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// writeBlueprints compiles each Library blueprint to the Argo manifest dagweave would
// submit, one file each, with a kustomization listing them all.
func writeBlueprints(dir string) (int, error) {
	entries, err := marketplace.List()
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	var resources []string
	for _, e := range entries {
		manifest, err := compiler.Compile(e.IR)
		if err != nil {
			return 0, fmt.Errorf("catalog-pack: compile blueprint %s: %w", e.ID, err)
		}
		head := fmt.Sprintf("# %s: %s\n", e.Title, e.Description)
		if err := os.WriteFile(filepath.Join(dir, e.ID+".yaml"), []byte(head+string(manifest)), 0o644); err != nil {
			return 0, err
		}
		resources = append(resources, "  - "+e.ID+".yaml")
	}
	k := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n" + strings.Join(resources, "\n") + "\n"
	return len(entries), os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(k), 0o644)
}
