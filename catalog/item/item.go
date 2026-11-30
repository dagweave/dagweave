// Package item holds the shape of catalog/bundle.json without embedding it, so
// cmd/sync-catalog can compile in a tree that has no bundle yet and write one.
package item

import "encoding/json"

// CatalogItem is one vendored catalog item: its identity/presentation metadata,
// the authored Argo WorkflowTemplate body (WFT, stored as a YAML string), and the
// JSON Schema for the params a user fills. Version is the catalog semver from the
// item's metadata.yaml, distinct from the base-vN name the registry mints.
type CatalogItem struct {
	ID           string           `json:"id"`
	Title        string           `json:"title"`
	Description  string           `json:"description"`
	Category     string           `json:"category"`
	Version      string           `json:"version"`
	Changelog    []ChangelogEntry `json:"changelog,omitempty"`
	Keywords     []string         `json:"keywords,omitempty"` // other words people search with
	WFT          string           `json:"wft"`
	ConfigSchema json.RawMessage  `json:"configSchema"`
}

// ChangelogEntry is one release note from an item's metadata.yaml changelog list:
// the semver, its date, and a human-readable summary of what changed. Optional,
// an item without a changelog carries an empty slice.
type ChangelogEntry struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	Notes   string `json:"notes"`
}

// Bundle is the embedded vendoring artifact: the pinned catalog commit SHA (for
// provenance) plus every item, sorted by id.
type Bundle struct {
	CatalogSha string        `json:"catalogSha"`
	Items      []CatalogItem `json:"items"`
}
