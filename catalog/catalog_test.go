package catalog

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestListEmbedsSlackItem asserts the embedded bundle loads and exposes the
// slack-post-message item with its metadata, WFT body, and config schema.
func TestListEmbedsSlackItem(t *testing.T) {
	items := List()
	if len(items) == 0 {
		t.Fatal("no catalog items embedded; run `make sync-catalog`")
	}

	var slack *CatalogItem
	for i := range items {
		if items[i].ID == "slack-post-message" {
			slack = &items[i]
			break
		}
	}
	if slack == nil {
		t.Fatalf("slack-post-message not found; got %d items", len(items))
	}

	if slack.Title == "" {
		t.Error("empty title")
	}
	// Not a literal: item versions move whenever the pinned catalog is bumped.
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(slack.Version) {
		t.Errorf("version: got %q, want a semver", slack.Version)
	}
	if slack.Category == "" {
		t.Error("empty category")
	}
	if !strings.Contains(slack.WFT, "kind: WorkflowTemplate") {
		t.Errorf("wft does not look like a WorkflowTemplate: %.60q", slack.WFT)
	}

	// The config schema must be well-formed JSON with the item's params.
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(slack.ConfigSchema, &schema); err != nil {
		t.Fatalf("configSchema is not valid JSON: %v", err)
	}
	for _, want := range []string{"channel", "message"} {
		if _, ok := schema.Properties[want]; !ok {
			t.Errorf("configSchema missing property %q", want)
		}
	}
}

// TestShaPinned asserts the bundle records a provenance SHA.
func TestShaPinned(t *testing.T) {
	if got := Sha(); len(got) != 40 {
		t.Errorf("catalog SHA: got %q, want a 40-char commit SHA", got)
	}
}

// The bundle reports the SHA it came from, and PINNED_SHA beside it says which
// one was asked for. Nothing compared the two, so a bumped pin looked fine.
func TestTheBundleWasGeneratedFromThePinBesideIt(t *testing.T) {
	raw, err := os.ReadFile("PINNED_SHA")
	if err != nil {
		t.Fatalf("PINNED_SHA is what says which commit this bundle should hold: %v", err)
	}
	pinned := strings.TrimSpace(string(raw))
	if got := Sha(); got != pinned {
		t.Errorf("the bundle was generated from %s and PINNED_SHA asks for %s, so run make sync-catalog", got, pinned)
	}
}
