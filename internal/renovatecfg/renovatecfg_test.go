// Package renovatecfg holds a test and nothing else: it reads renovate.json the way
// Renovate does, so an image pin no manager reads shows up here instead of going stale.
package renovatecfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The files that start the integration services, and the one image each names. Each file
// carries the pin once, under a "# renovate:" comment, and every message and docker
// argument in it reads the constant. A second literal would go stale on the next bump.
var integrationPins = map[string][]string{
	"scripts/integration-test.sh": {"postgres", "openfga/openfga"},
	"internal/pgtest/pgtest.go":   {"postgres"},
	"api/fga_integration_test.go": {"openfga/openfga"},
}

type manager struct {
	CustomType          string   `json:"customType"`
	ManagerFilePatterns []string `json:"managerFilePatterns"`
	MatchStrings        []string `json:"matchStrings"`
}

func read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// managedPins returns depName to currentValue for every dependency a custom manager reads out of rel.
func managedPins(t *testing.T, cfg []manager, rel string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, m := range cfg {
		for _, p := range m.ManagerFilePatterns {
			if !regexp.MustCompile(strings.Trim(p, "/")).MatchString(rel) {
				continue
			}
			for _, s := range m.MatchStrings {
				re := regexp.MustCompile(s)
				for _, hit := range re.FindAllStringSubmatch(read(t, rel), -1) {
					got[hit[re.SubexpIndex("depName")]] = hit[re.SubexpIndex("currentValue")]
				}
			}
		}
	}
	return got
}

func TestIntegrationImagesAreManagedOnce(t *testing.T) {
	var cfg struct {
		CustomManagers []manager `json:"customManagers"`
	}
	if err := json.Unmarshal([]byte(read(t, "renovate.json")), &cfg); err != nil {
		t.Fatal(err)
	}

	// compose.yaml is read by Renovate's own docker-compose manager.
	compose := regexp.MustCompile(`(?m)^\s+image: postgres:(\S+)`).FindStringSubmatch(read(t, "compose.yaml"))
	if compose == nil {
		t.Fatal("compose.yaml has no postgres image")
	}
	seen := map[string]string{"postgres": compose[1]}

	for rel, deps := range integrationPins {
		pins := managedPins(t, cfg.CustomManagers, rel)
		for _, dep := range deps {
			v, ok := pins[dep]
			if !ok {
				t.Errorf("%s: no custom manager reads the %s pin, so Renovate never bumps it", rel, dep)
				continue
			}
			if n := len(regexp.MustCompile(regexp.QuoteMeta(dep)+`:[0-9v]`).FindAllString(read(t, rel), -1)); n != 1 {
				t.Errorf("%s: %s: appears %d times, want the one managed assignment", rel, dep, n)
			}
			if prev, ok := seen[dep]; ok && prev != v {
				t.Errorf("%s pins %s at %s, another file at %s", rel, dep, v, prev)
			}
			seen[dep] = v
		}
	}
}
