package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// putJSON issues a PUT and asserts the status, mirroring postJSON.
func putJSON(t *testing.T, url string, body []byte, wantStatus int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		t.Fatalf("PUT %s = %d, want %d", url, resp.StatusCode, wantStatus)
	}
}

// TestWorkspaceFilters covers the workspace filter facets on GET /api/workflows:
// namespace (derived from settings.namespace), labels (set via the labels
// endpoint), folder, and free-text name search.
func TestWorkspaceFilters(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	mk := func(ir string) string {
		var out struct {
			ID string `json:"id"`
		}
		postJSON(t, srv.URL+"/api/workflows", []byte(ir), http.StatusOK, &out)
		return out.ID
	}

	a := mk(`{"name":"alpha deploy","folder":"prod","nodes":[],"edges":[],"settings":{"namespace":"team-a"}}`)
	_ = mk(`{"name":"beta build","folder":"dev","nodes":[],"edges":[],"settings":{"namespace":"team-b"}}`)

	// Label the first workflow, with dupes/whitespace to exercise normalisation.
	putJSON(t, srv.URL+"/api/workflows/"+a+"/labels",
		[]byte(`{"labels":["prod"," urgent ","prod"]}`), http.StatusOK)

	list := func(query string) []store.Summary {
		var l []store.Summary
		getJSON(t, srv.URL+"/api/workflows"+query, &l)
		return l
	}

	// No filter: both workflows.
	if got := list(""); len(got) != 2 {
		t.Fatalf("unfiltered = %d, want 2", len(got))
	}
	// Namespace facet is derived from the IR.
	if got := list("?namespace=team-a"); len(got) != 1 || got[0].ID != a {
		t.Fatalf("?namespace=team-a = %+v", got)
	}
	// Folder facet.
	if got := list("?folder=dev"); len(got) != 1 || got[0].Name != "beta build" {
		t.Fatalf("?folder=dev = %+v", got)
	}
	// Free-text name search (case-insensitive substring).
	if got := list("?q=ALPHA"); len(got) != 1 || got[0].ID != a {
		t.Fatalf("?q=ALPHA = %+v", got)
	}
	// Label facet, normalised (trim + dedup).
	if got := list("?label=urgent"); len(got) != 1 || got[0].ID != a {
		t.Fatalf("?label=urgent = %+v", got)
	}
	// Combined facets AND together; team-b has no urgent label -> empty.
	if got := list("?namespace=team-b&label=urgent"); len(got) != 0 {
		t.Fatalf("combined = %+v, want empty", got)
	}
}

// TestWorkflowPagination covers the opt-in ?limit/?offset pagination on GET /api/workflows: the no-param default is unchanged, a page is a correct slice, X-Total-Count carries the filtered total, and pagination is applied after the facet filters.
func TestWorkflowPagination(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	mk := func(ir string) {
		var out struct {
			ID string `json:"id"`
		}
		postJSON(t, srv.URL+"/api/workflows", []byte(ir), http.StatusOK, &out)
	}
	// Five in folder "prod", two in "dev".
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		mk(`{"name":"prod ` + n + `","folder":"prod","nodes":[],"edges":[]}`)
	}
	mk(`{"name":"dev one","folder":"dev","nodes":[],"edges":[]}`)
	mk(`{"name":"dev two","folder":"dev","nodes":[],"edges":[]}`)

	// listPage returns the decoded page and the X-Total-Count header.
	listPage := func(query string) ([]store.Summary, string) {
		resp, err := http.Get(srv.URL + "/api/workflows" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var l []store.Summary
		if err := json.NewDecoder(resp.Body).Decode(&l); err != nil {
			t.Fatal(err)
		}
		return l, resp.Header.Get("X-Total-Count")
	}

	// No params: full list of 7, header still reports the total.
	if got, total := listPage(""); len(got) != 7 || total != "7" {
		t.Fatalf("no-param = %d rows, total=%q; want 7 rows, total 7", len(got), total)
	}
	// First page of 3 (the base List is id-ordered, so paging is deterministic).
	full, _ := listPage("")
	if got, total := listPage("?limit=3"); len(got) != 3 || total != "7" || got[0].ID != full[0].ID {
		t.Fatalf("?limit=3 = %d rows head=%v total=%q; want 3 rows head=%v total 7", len(got), ids(got), total, full[0].ID)
	}
	// offset=3 skips the first three; header total is unchanged.
	if got, total := listPage("?limit=3&offset=3"); len(got) != 3 || total != "7" || got[0].ID != full[3].ID {
		t.Fatalf("?limit=3&offset=3 head=%v total=%q; want head=%v total 7", ids(got), total, full[3].ID)
	}
	// offset past the end is an empty (non-nil) array.
	if got, _ := listPage("?offset=100"); len(got) != 0 {
		t.Fatalf("?offset=100 = %v, want empty", ids(got))
	}
	// Pagination applies after filtering: 5 prod, header reflects the filtered
	// total, and limit pages within that filtered set.
	if got, total := listPage("?folder=prod&limit=2"); len(got) != 2 || total != "5" {
		t.Fatalf("?folder=prod&limit=2 = %d rows total=%q; want 2 rows total 5", len(got), total)
	}
}

// ids extracts the id list of a summary page for readable failure messages.
func ids(list []store.Summary) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.ID
	}
	return out
}

// TestVetTemplate covers promoting a minted WorkflowTemplate version to vetted
// through the endpoint, and that ListVersions then reports it.
func TestVetTemplate(t *testing.T) {
	reg := store.NewMemory()
	name, _, err := reg.ResolveOrMint("", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer srv.Close()

	putJSON(t, srv.URL+"/api/templates/"+name+"/vetted", []byte(`{"vetted":true}`), http.StatusOK)

	versions, err := reg.ListVersions("", "run-container")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || !versions[0].Vetted {
		t.Fatalf("want vetted version, got %+v", versions)
	}

	// A name that was never minted -> 404.
	putJSON(t, srv.URL+"/api/templates/nope-v9/vetted", []byte(`{"vetted":true}`), http.StatusNotFound)
}
