// Command catalog-site writes the public catalogue website from catalog/bundle.json:
// a searchable index, one page per item, an API page, a contributing page and a
// versioned JSON API under api/v1, each template as a raw file kubectl can apply.
// The output is plain static files with no build step, so any web server or
// bucket can host it.
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dagweave/dagweave/catalog/item"
	"sigs.k8s.io/yaml"
)

//go:embed site
var assets embed.FS

// catalogRepo is where the items are authored; the pinned commit is linked from every item.
const catalogRepo = "https://github.com/dagweave/catalog"

type param struct {
	Name, Title, Description, Type, Default, Example string
	Enum                                             []string
	Required, HasDefault                             bool
}

// image is one image a template runs. Tag is the human readable tag the pinned digest was taken from.
type image struct{ Ref, Repo, Tag, Digest string }

// version is one released version of an item. The bundle holds the latest version's manifest.
// An older version installs only when -history found its manifest, which Old then describes.
type version struct {
	Version, Date, Notes string
	Latest, Installable  bool
	URL, Apply, Create   string
	Old                  *page
}

type page struct {
	item.CatalogItem
	Name, Entrypoint, Updated string
	Params                    []param
	Images                    []image
	Tags                      []string
	Versions                  []version
	Apply, Create, Submit     string
	Workflow, StepRef         string
	Source, SHA256            string
	Search                    string
}

type count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type site struct {
	Base, Sha   string
	CatalogRepo string
	Items       []page
	Categories  []count
	Tags        []count
	Params      int
}

func main() {
	in := flag.String("in", "catalog/bundle.json", "the catalog bundle")
	out := flag.String("out", "catalog-site", "directory to write the site to; it must not exist")
	base := flag.String("base", "https://catalog.dagweave.com", "the URL the site is served from, for the install commands")
	ns := flag.String("namespace", "argo", "the namespace the install commands use")
	history := flag.String("history", "", "a checkout of the catalogue repository, to make older versions installable from its history")
	flag.Parse()
	raw, err := os.ReadFile(*in)
	if err != nil {
		log.Fatal(err)
	}
	var b item.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		log.Fatalf("%s: %v", *in, err)
	}
	var old map[string]map[string]string
	if *history != "" {
		if old, err = loadHistory(*history, b); err != nil {
			log.Fatal(err)
		}
	}
	s, err := build(b, strings.TrimRight(*base, "/"), *ns, old)
	if err != nil {
		log.Fatal(err)
	}
	if err := s.write(*out); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %d items to %s\n", len(s.Items), *out)
}

// build makes the site. old maps an item id and version to that version's template, for
// versions before the bundled one; nil leaves only the latest installable.
func build(b item.Bundle, base, ns string, old map[string]map[string]string) (site, error) {
	s := site{Base: base, Sha: b.CatalogSha, CatalogRepo: catalogRepo}
	cats, tags := map[string]int{}, map[string]int{}
	for _, it := range b.Items {
		p, err := newPage(it, base, ns, b.CatalogSha, old[it.ID])
		if err != nil {
			return s, fmt.Errorf("%s: %w", it.ID, err)
		}
		s.Items = append(s.Items, p)
		s.Params += len(p.Params)
		cats[it.Category]++
		for _, t := range p.Tags {
			tags[t]++
		}
	}
	sort.Slice(s.Items, func(i, j int) bool { return s.Items[i].Title < s.Items[j].Title })
	s.Categories, s.Tags = counts(cats), counts(tags)
	return s, nil
}

func counts(m map[string]int) []count {
	var out []count
	for k, n := range m {
		out = append(out, count{k, n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var imageLine = regexp.MustCompile("(?m)^\\s*(?:#\\s*(\\S+)\\s*\\n\\s*)?image:\\s*\"?([^\\s\"]+)\"?")

var nonSlug = regexp.MustCompile("[^a-z0-9]+")

func slug(s string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// splitImage separates a reference into its repository and digest.
func splitImage(ref string) (repo, digest string) {
	repo, digest, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	return repo, digest
}

// semverLess orders two dotted numeric versions.
func semverLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

func (s site) rawURL(id, ver string) string {
	return fmt.Sprintf("%s/api/v1/items/%s/%s/template.yaml", s.Base, id, ver)
}

func newPage(it item.CatalogItem, base, ns, sha string, old map[string]string) (page, error) {
	p := page{CatalogItem: it}
	var wft struct {
		Metadata struct{ Name string }
		Spec     struct{ Entrypoint string }
	}
	if err := yaml.Unmarshal([]byte(it.WFT), &wft); err != nil {
		return p, fmt.Errorf("template: %w", err)
	}
	if wft.Metadata.Name == "" || wft.Spec.Entrypoint == "" {
		return p, fmt.Errorf("template has no name or entrypoint")
	}
	p.Name, p.Entrypoint = wft.Metadata.Name, wft.Spec.Entrypoint
	p.Source = fmt.Sprintf("%s/tree/%s/catalog/%s", catalogRepo, sha, it.ID)
	p.SHA256 = sha256Hex(it.WFT)
	for _, c := range it.Changelog {
		if c.Version == it.Version {
			p.Updated = c.Date
		}
	}
	tags := map[string]bool{slug(it.Category): true}
	seen := map[string]bool{}
	for _, m := range imageLine.FindAllStringSubmatch(it.WFT, -1) {
		if seen[m[2]] {
			continue
		}
		seen[m[2]] = true
		repo, digest := splitImage(m[2])
		im := image{Ref: m[2], Repo: repo, Digest: digest}
		if _, tag, ok := strings.Cut(m[1], ":"); ok {
			im.Tag = tag
		}
		p.Images = append(p.Images, im)
		tags[slug(repo[strings.LastIndex(repo, "/")+1:])] = true
	}
	delete(tags, "")
	for t := range tags {
		p.Tags = append(p.Tags, t)
	}
	sort.Strings(p.Tags)
	var schema struct {
		Required   []string
		Properties map[string]struct {
			Title, Description, Type string
			Enum                     []string
			Default                  any
			Examples                 []any
		}
	}
	if err := json.Unmarshal(it.ConfigSchema, &schema); err != nil {
		return p, fmt.Errorf("config schema: %w", err)
	}
	req := map[string]bool{}
	for _, r := range schema.Required {
		req[r] = true
	}
	for name, pr := range schema.Properties {
		q := param{Name: name, Title: pr.Title, Description: pr.Description, Type: pr.Type, Enum: pr.Enum, Required: req[name]}
		if pr.Default != nil {
			q.HasDefault, q.Default = true, fmt.Sprint(pr.Default)
		}
		if len(pr.Examples) > 0 {
			q.Example = fmt.Sprint(pr.Examples[0])
		}
		p.Params = append(p.Params, q)
	}
	sort.SliceStable(p.Params, func(i, j int) bool {
		if p.Params[i].Required != p.Params[j].Required {
			return p.Params[i].Required
		}
		return p.Params[i].Name < p.Params[j].Name
	})
	p.Versions = versionsOf(it, base, ns, sha, old)
	p.Apply, p.Create = p.Versions[0].Apply, p.Versions[0].Create
	sub := []string{fmt.Sprintf("argo submit -n %s --from workflowtemplate/%s", ns, p.Name)}
	wf := []string{
		"apiVersion: argoproj.io/v1alpha1",
		"kind: Workflow",
		"metadata:",
		"  generateName: " + p.Name + "-",
		"spec:",
		"  workflowTemplateRef:",
		"    name: " + p.Name,
	}
	var args []string
	for _, q := range p.Params {
		if !q.Required {
			continue
		}
		v := q.Example
		if v == "" {
			v = "..."
		}
		sub = append(sub, fmt.Sprintf("  -p %s=%s", q.Name, shellQuote(v)))
		args = append(args, "      - name: "+q.Name, "        value: "+yamlQuote(v))
	}
	p.Submit = strings.Join(sub, " \\\n")
	if len(args) > 0 {
		wf = append(wf, "  arguments:", "    parameters:")
		wf = append(wf, args...)
	}
	p.Workflow = strings.Join(wf, "\n") + "\n"
	p.StepRef = fmt.Sprintf("steps:\n  - - name: %s\n      templateRef:\n        name: %s\n        template: %s\n", it.ID, p.Name, p.Entrypoint)
	words := []string{it.ID, it.Title, it.Description, it.Category}
	words = append(words, p.Tags...)
	for _, q := range p.Params {
		words = append(words, q.Name)
	}
	for _, im := range p.Images {
		words = append(words, im.Ref, im.Tag)
	}
	p.Search = strings.ToLower(strings.Join(words, " "))
	return p, nil
}

// versionsOf lists the released versions from the item's changelog, newest first. The latest
// installs from the bundle, and an older one when old holds its template.
func versionsOf(it item.CatalogItem, base, ns, sha string, old map[string]string) []version {
	var out []version
	have := false
	for _, c := range it.Changelog {
		out = append(out, version{Version: c.Version, Date: c.Date, Notes: c.Notes})
		have = have || c.Version == it.Version
	}
	if !have {
		out = append(out, version{Version: it.Version})
	}
	sort.SliceStable(out, func(i, j int) bool { return semverLess(out[j].Version, out[i].Version) })
	for i := range out {
		v := &out[i]
		v.Latest = v.Version == it.Version
		v.Installable = v.Latest
		if body, ok := old[v.Version]; ok && !v.Latest {
			prev := it
			prev.Version, prev.WFT = v.Version, body
			if op, err := newPage(prev, base, ns, sha, nil); err == nil {
				v.Old, v.Installable = &op, true
			}
		}
		v.URL = fmt.Sprintf("%s/api/v1/items/%s/%s.json", base, it.ID, v.Version)
		if v.Installable {
			raw := fmt.Sprintf("%s/api/v1/items/%s/%s/template.yaml", base, it.ID, v.Version)
			v.Apply = fmt.Sprintf("kubectl apply -n %s -f %s", ns, raw)
			v.Create = fmt.Sprintf("argo template create -n %s %s", ns, raw)
		}
	}
	return out
}

// dict2 builds the small maps the shared head and foot templates take.
func dict2(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func shellQuote(s string) string {
	if regexp.MustCompile("^[A-Za-z0-9_./:@=+-]+$").MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (s site) write(out string) error {
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%s already exists", out)
	}
	t, err := template.New("").Funcs(template.FuncMap{"lower": strings.ToLower, "dict2": dict2}).ParseFS(assets, "site/*.html")
	if err != nil {
		return err
	}
	render := func(path, name string, data any) error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return t.ExecuteTemplate(f, name, data)
	}
	if err := render(filepath.Join(out, "index.html"), "index.html", s); err != nil {
		return err
	}
	if err := render(filepath.Join(out, "api", "index.html"), "api.html", s); err != nil {
		return err
	}
	if err := render(filepath.Join(out, "contribute", "index.html"), "contribute.html", s); err != nil {
		return err
	}
	for _, p := range s.Items {
		dir := filepath.Join(out, "items", p.ID)
		if err := render(filepath.Join(dir, "index.html"), "item.html", struct {
			site
			P page
		}{s, p}); err != nil {
			return err
		}
		// The path the first release of the site published, kept so its install commands still work.
		if err := os.WriteFile(filepath.Join(dir, "template.yaml"), []byte(p.WFT), 0o644); err != nil {
			return err
		}
	}
	if err := s.writeAPI(out); err != nil {
		return err
	}
	for _, f := range []string{"style.css", "site.js", "theme.js"} {
		b, err := assets.ReadFile("site/" + f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, f), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
