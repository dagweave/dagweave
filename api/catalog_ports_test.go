package api

import (
	"testing"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/registry"
)

func TestCatalogOutputPortsComeFromTheEntrypoint(t *testing.T) {
	byID := map[string]string{}
	for _, it := range catalog.List() {
		byID[it.ID] = it.WFT
	}
	got := catalogOutputPorts(byID["semver-bump"])
	if len(got) != 1 || got[0] != (registry.Port{Name: "next-version", Type: registry.PortParameter}) {
		t.Fatalf("semver-bump outputs = %+v", got)
	}
	if got := catalogOutputPorts(byID["slack-post-message"]); got == nil || len(got) != 0 {
		t.Fatalf("slack-post-message outputs = %#v, want empty and not nil", got)
	}
}
