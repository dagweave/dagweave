package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/catalog/item"
)

func TestWriteBlueprintsCompilesEveryEntry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "blueprints")
	n, err := writeBlueprints(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if n < 100 || len(files) != n+1 {
		t.Fatalf("%d blueprints, %d files", n, len(files))
	}
	k, _ := os.ReadFile(filepath.Join(dir, "kustomization.yaml"))
	if strings.Count(string(k), "\n  - ") != n {
		t.Errorf("kustomization lists the wrong count: %s", k)
	}
}

func TestWriteKeepsArgoExpressionsOutOfHelm(t *testing.T) {
	out := filepath.Join(t.TempDir(), "pack")
	b := item.Bundle{CatalogSha: "0123456789abcdef", Items: []item.CatalogItem{{
		ID: "echo", Title: "Echo", Category: "Utility", Version: "1.0.0",
		WFT: "kind: WorkflowTemplate\nmetadata:\n  name: echo\nspec:\n  args: ['{{inputs.parameters.msg}}']\n",
	}}}
	if err := write(out, b, "0.1.0", "https://catalog.dagweave.com"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"helm/dagweave-catalog/files/echo.yaml", "kustomize/echo.yaml"} {
		body, err := os.ReadFile(filepath.Join(out, p))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "{{inputs.parameters.msg}}") {
			t.Errorf("%s lost the Argo expression: %s", p, body)
		}
	}
	tmpl, _ := os.ReadFile(filepath.Join(out, "helm/dagweave-catalog/templates/workflowtemplates.yaml"))
	if strings.Contains(string(tmpl), "inputs.parameters") {
		t.Error("a template body was inlined into the Helm template")
	}
	chart, _ := os.ReadFile(filepath.Join(out, "helm/dagweave-catalog/Chart.yaml"))
	if !strings.Contains(string(chart), "appVersion: \"0123456789ab\"") {
		t.Errorf("Chart.yaml: %s", chart)
	}
	if err := write(out, b, "0.1.0", ""); err == nil {
		t.Error("wrote over an existing directory")
	}
}
