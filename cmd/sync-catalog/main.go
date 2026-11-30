// Command sync-catalog vendors the external dagweave-catalog repo into this
// repo's embeddable catalog/bundle.json, deterministically.
//
// The catalog has no release tag yet, so it is pinned by commit SHA. The SHA lives
// in catalog/PINNED_SHA; bumping the catalog is an edit of that file alone, because
// the bundle is never committed and every build writes it from the pin. Every file
// is read at the pinned commit via `git show <sha>:<path>`, independent of the
// source clone's working tree, so re-running produces byte-identical output.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"

	"github.com/dagweave/dagweave/catalog/item"
	"sigs.k8s.io/yaml"
)

func main() {
	repo := flag.String("repo", "../catalog", "path to a local dagweave/catalog clone (any working-tree state; files are read at the pinned SHA)")
	shaFile := flag.String("sha-file", "catalog/PINNED_SHA", "file holding the pinned catalog commit SHA")
	out := flag.String("out", "catalog/bundle.json", "output bundle path")
	flag.Parse()

	if err := run(*repo, *shaFile, *out); err != nil {
		log.Fatalf("sync-catalog: %v", err)
	}
}

func run(repo, shaFile, out string) error {
	shaBytes, err := os.ReadFile(shaFile)
	if err != nil {
		return fmt.Errorf("read pinned SHA: %w", err)
	}
	sha := strings.TrimSpace(string(shaBytes))
	if sha == "" {
		return fmt.Errorf("%s is empty", shaFile)
	}

	// Verify the SHA resolves to a commit in the source clone before reading.
	if _, err := git(repo, "cat-file", "-e", sha+"^{commit}"); err != nil {
		return fmt.Errorf("commit %s not found in %s (fetch it first): %w", sha, repo, err)
	}

	ids, err := itemDirs(repo, sha)
	if err != nil {
		return err
	}

	items := make([]item.CatalogItem, 0, len(ids))
	for _, id := range ids {
		it, err := readItem(repo, sha, id)
		if err != nil {
			return fmt.Errorf("item %s: %w", id, err)
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })

	bundle := item.Bundle{CatalogSha: sha, Items: items}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return err
	}
	log.Printf("wrote %s: %d item(s) pinned at %s", out, len(items), sha)
	return nil
}

// itemDirs lists the immediate catalog/<item-id>/ subdirectories at the pinned
// commit, sorted.
func itemDirs(repo, sha string) ([]string, error) {
	stdout, err := git(repo, "ls-tree", sha, "catalog/")
	if err != nil {
		return nil, fmt.Errorf("ls-tree catalog/: %w", err)
	}
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		if line == "" {
			continue
		}
		// Format: "<mode> <type> <hash>\t<path>".
		meta, p, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) < 2 || fields[1] != "tree" {
			continue // skip index.json and any other non-directory entries
		}
		ids = append(ids, path.Base(p))
	}
	sort.Strings(ids)
	return ids, nil
}

// metadata is the subset of an item's metadata.yaml the bundle carries.
type metadata struct {
	ID          string                `json:"id"`
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Category    string                `json:"category"`
	Version     string                `json:"version"`
	Changelog   []item.ChangelogEntry `json:"changelog"`
	Keywords    []string              `json:"keywords"`
}

func readItem(repo, sha, id string) (item.CatalogItem, error) {
	base := "catalog/" + id + "/"

	metaRaw, err := showFile(repo, sha, base+"metadata.yaml")
	if err != nil {
		return item.CatalogItem{}, err
	}
	var meta metadata
	if err := yaml.Unmarshal(metaRaw, &meta); err != nil {
		return item.CatalogItem{}, fmt.Errorf("metadata.yaml: %w", err)
	}
	if meta.ID == "" {
		meta.ID = id
	}
	if meta.Version == "" {
		return item.CatalogItem{}, fmt.Errorf("metadata.yaml: missing version")
	}

	wft, err := showFile(repo, sha, base+"template.yaml")
	if err != nil {
		return item.CatalogItem{}, err
	}

	schemaRaw, err := showFile(repo, sha, base+"config.schema.json")
	if err != nil {
		return item.CatalogItem{}, err
	}
	// Round-trip through json.RawMessage so MarshalIndent re-indents the schema
	// into the bundle consistently; also validates it is well-formed JSON.
	var schema json.RawMessage
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		return item.CatalogItem{}, fmt.Errorf("config.schema.json: %w", err)
	}

	return item.CatalogItem{
		ID:           meta.ID,
		Title:        meta.Title,
		Description:  meta.Description,
		Category:     meta.Category,
		Version:      meta.Version,
		Changelog:    meta.Changelog,
		Keywords:     meta.Keywords,
		WFT:          string(wft),
		ConfigSchema: schema,
	}, nil
}

// showFile returns the contents of path at the pinned commit.
func showFile(repo, sha, p string) ([]byte, error) {
	out, err := git(repo, "show", sha+":"+p)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return []byte(out), nil
}

func git(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			return "", fmt.Errorf("%w: %s", err, s)
		}
		return "", err
	}
	return string(out), nil
}
