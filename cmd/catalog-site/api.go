package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// The JSON documents of /api/v1. They are the contract documented in openapi.yaml.

type apiImage struct {
	Ref        string `json:"ref"`
	Repository string `json:"repository"`
	Tag        string `json:"tag,omitempty"`
	Digest     string `json:"digest"`
	Software   string `json:"software,omitempty"`
}

type apiParam struct {
	Name        string   `json:"name"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type,omitempty"`
	Required    bool     `json:"required"`
	Default     *string  `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Example     string   `json:"example,omitempty"`
}

type apiVersion struct {
	Version     string `json:"version"`
	Date        string `json:"date,omitempty"`
	Notes       string `json:"notes,omitempty"`
	Latest      bool   `json:"latest"`
	Installable bool   `json:"installable"`
	URL         string `json:"url"`
	TemplateURL string `json:"templateUrl,omitempty"`
}

type apiInstall struct {
	Kubectl string `json:"kubectl"`
	Argo    string `json:"argo"`
}

type apiIndexItem struct {
	Name          string   `json:"name"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Category      string   `json:"category"`
	Tags          []string `json:"tags"`
	LatestVersion string   `json:"latestVersion"`
	Versions      []string `json:"versions"`
	Parameters    []string `json:"parameters"`
	Images        []string `json:"images"`
	URL           string   `json:"url"`
	TemplateURL   string   `json:"templateUrl"`
	Page          string   `json:"page"`
}

type apiIndex struct {
	APIVersion string         `json:"apiVersion"`
	CatalogSha string         `json:"catalogSha"`
	Count      int            `json:"count"`
	Categories []count        `json:"categories"`
	Tags       []count        `json:"tags"`
	Items      []apiIndexItem `json:"items"`
}

type apiItem struct {
	apiIndexItem
	Entrypoint    string       `json:"entrypoint"`
	ParameterDocs []apiParam   `json:"parameterDetails"`
	ImageDocs     []apiImage   `json:"imageDetails"`
	VersionDocs   []apiVersion `json:"versionDetails"`
	Source        string       `json:"source"`
	CatalogSha    string       `json:"catalogSha"`
}

type apiVersionDoc struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Category string   `json:"category"`
	Tags     []string `json:"tags"`
	apiVersion
	Entrypoint     string      `json:"entrypoint"`
	Parameters     []apiParam  `json:"parameters"`
	Images         []apiImage  `json:"images"`
	Install        *apiInstall `json:"install,omitempty"`
	Template       string      `json:"template,omitempty"`
	TemplateSha256 string      `json:"templateSha256,omitempty"`
	Source         string      `json:"source"`
	CatalogSha     string      `json:"catalogSha"`
}

type apiSearchEntry struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
	Tags        []string `json:"tags"`
	Parameters  []string `json:"parameters"`
	Images      []string `json:"images"`
	Version     string   `json:"version"`
	URL         string   `json:"url"`
	Text        string   `json:"text"`
}

type apiSearch struct {
	APIVersion string           `json:"apiVersion"`
	Items      []apiSearchEntry `json:"items"`
}

func (p page) paramNames() []string {
	out := []string{}
	for _, q := range p.Params {
		out = append(out, q.Name)
	}
	return out
}

func (p page) imageRefs() []string {
	out := []string{}
	for _, im := range p.Images {
		out = append(out, im.Ref)
	}
	return out
}

func (p page) apiParams() []apiParam {
	out := []apiParam{}
	for _, q := range p.Params {
		a := apiParam{Name: q.Name, Title: q.Title, Description: q.Description, Type: q.Type, Required: q.Required, Enum: q.Enum, Example: q.Example}
		if q.HasDefault {
			d := q.Default
			a.Default = &d
		}
		out = append(out, a)
	}
	return out
}

func (p page) apiImages() []apiImage {
	out := []apiImage{}
	for _, im := range p.Images {
		out = append(out, apiImage{Ref: im.Ref, Repository: im.Repo, Tag: im.Tag, Digest: im.Digest, Software: im.Software})
	}
	return out
}

func (s site) apiVersions(p page) []apiVersion {
	out := []apiVersion{}
	for _, v := range p.Versions {
		a := apiVersion{Version: v.Version, Date: v.Date, Notes: v.Notes, Latest: v.Latest, Installable: v.Installable, URL: v.URL}
		if v.Installable {
			a.TemplateURL = s.rawURL(p.ID, v.Version)
		}
		out = append(out, a)
	}
	return out
}

func (s site) indexItem(p page) apiIndexItem {
	vs := []string{}
	for _, v := range p.Versions {
		vs = append(vs, v.Version)
	}
	return apiIndexItem{
		Name: p.ID, Title: p.Title, Description: p.Description, Category: p.Category,
		Tags: p.Tags, LatestVersion: p.Version, Versions: vs, Parameters: p.paramNames(), Images: p.imageRefs(),
		URL:         fmt.Sprintf("%s/api/v1/items/%s.json", s.Base, p.ID),
		TemplateURL: s.rawURL(p.ID, "latest"),
		Page:        fmt.Sprintf("%s/items/%s/", s.Base, p.ID),
	}
}

func (s site) versionDoc(p page, v version) apiVersionDoc {
	src := p
	if v.Old != nil {
		src = *v.Old
	}
	d := apiVersionDoc{
		Name: p.ID, Title: p.Title, Category: p.Category, Tags: p.Tags,
		apiVersion: s.apiVersions(p)[indexOf(p, v.Version)],
		Entrypoint: src.Entrypoint, Parameters: src.apiParams(), Images: src.apiImages(),
		Source: p.Source, CatalogSha: s.Sha,
	}
	if v.Installable {
		d.Install = &apiInstall{Kubectl: v.Apply, Argo: v.Create}
		d.Template, d.TemplateSha256 = src.WFT, src.SHA256
	}
	return d
}

func indexOf(p page, ver string) int {
	for i, v := range p.Versions {
		if v.Version == ver {
			return i
		}
	}
	return 0
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'))
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// writeAPI writes api/v1: the index, the search index, one document per item and per
// item version, the raw templates, and the OpenAPI description.
func (s site) writeAPI(out string) error {
	root := filepath.Join(out, "api", "v1")
	idx := apiIndex{APIVersion: "v1", CatalogSha: s.Sha, Count: len(s.Items), Categories: s.Categories, Tags: s.Tags, Items: []apiIndexItem{}}
	srch := apiSearch{APIVersion: "v1", Items: []apiSearchEntry{}}
	for _, p := range s.Items {
		ii := s.indexItem(p)
		idx.Items = append(idx.Items, ii)
		srch.Items = append(srch.Items, apiSearchEntry{
			Name: p.ID, Title: p.Title, Description: p.Description, Category: p.Category, Tags: p.Tags,
			Parameters: p.paramNames(), Images: p.imageRefs(), Version: p.Version, URL: ii.Page, Text: p.Search,
		})
		doc := apiItem{apiIndexItem: ii, Entrypoint: p.Entrypoint, ParameterDocs: p.apiParams(), ImageDocs: p.apiImages(),
			VersionDocs: s.apiVersions(p), Source: p.Source, CatalogSha: s.Sha}
		base := filepath.Join(root, "items", p.ID)
		if err := writeJSON(base+".json", doc); err != nil {
			return err
		}
		for _, v := range p.Versions {
			vd := s.versionDoc(p, v)
			if err := writeJSON(filepath.Join(base, v.Version+".json"), vd); err != nil {
				return err
			}
			if !v.Installable {
				continue
			}
			if err := writeFile(filepath.Join(base, v.Version, "template.yaml"), []byte(vd.Template)); err != nil {
				return err
			}
			if !v.Latest {
				continue
			}
			if err := writeJSON(filepath.Join(base, "latest.json"), vd); err != nil {
				return err
			}
			if err := writeFile(filepath.Join(base, "latest", "template.yaml"), []byte(p.WFT)); err != nil {
				return err
			}
		}
	}
	if err := writeJSON(filepath.Join(root, "index.json"), idx); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(root, "search-index.json"), srch); err != nil {
		return err
	}
	spec, err := assets.ReadFile("site/openapi.yaml")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(root, "openapi.yaml"), []byte(strings.ReplaceAll(string(spec), "__BASE__", s.Base)))
}
