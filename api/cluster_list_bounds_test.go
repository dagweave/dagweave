// What dagweave will take off a ListResources reply, and what it says when it takes less than
// the connector sent. ListResources has no cursor, so there is no second page to ask for, and
// a clip the caller cannot see misreports the namespace. Every case below arranges enough
// manifest to be clipped; a listing of three definitions that comes back whole proves nothing
// about the budget.
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

func TestClusterListClipsWhatItCannotCarry(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []*connectorv1.ListResourcesResult_Item
		keep  int
		clip  bool
	}{
		{
			"a namespace weighing exactly the budget",
			manifestsOfSize(8, clusterListMaxBytes/8),
			8, false,
		},
		{
			"one byte more than the budget",
			manifestsOfSize(7, clusterListMaxBytes/8, clusterListMaxBytes/8+1),
			7, true,
		},
		{
			"a thousand definitions that cost almost nothing",
			manifestsOfSize(1000, 512),
			1000, false,
		},
		{
			"one definition bigger than the whole budget",
			manifestsOfSize(1, clusterListMaxBytes+1),
			0, true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			total := 0
			for _, it := range tc.items {
				total += len(it.GetManifestYaml())
			}
			got := clusterListOver(t, &connectorv1.ListResourcesResult{Items: tc.items})

			if len(got.Items) != tc.keep {
				t.Errorf("a %d-definition namespace weighing %d bytes listed %d of them against a %d-byte budget, want %d",
					len(tc.items), total, len(got.Items), clusterListMaxBytes, tc.keep)
			}
			if got.Truncated != tc.clip {
				t.Errorf("%d bytes of manifest against a %d-byte budget reported truncated=%v, want %v; the picker has no other way to know it is not seeing the namespace",
					total, clusterListMaxBytes, got.Truncated, tc.clip)
			}
		})
	}
}

// A name the caller asked for and the clip removed has to come back as a row. The
// import loop only ever walks what the listing carried, so without one the name
// leaves no trace at all and the summary reads like a clean partial success.
func TestClusterImportNamesADefinitionTheClipRemoved(t *testing.T) {
	filler := manifestsOfSize(1, clusterListMaxBytes)
	wanted := &connectorv1.ListResourcesResult_Item{
		Kind: "WorkflowTemplate", Name: "imported-tmpl", Namespace: "argo",
		ManifestYaml: []byte(importableTemplateYAML),
	}
	out := clusterImportOver(t,
		&connectorv1.ListResourcesResult{Items: append(filler, wanted)},
		[]string{"imported-tmpl"})

	if out.Imported != 0 {
		t.Fatalf("imported %d definitions from a listing that never carried the one asked for", out.Imported)
	}
	if len(out.Results) != 1 {
		t.Fatalf("asking for 1 definition the clip removed produced %d result rows, want 1; a name that vanishes from the summary is a silent truncation", len(out.Results))
	}
	row := out.Results[0]
	if row.Status != importFailed {
		t.Errorf("a definition the clip removed came back %q, want %q", row.Status, importFailed)
	}
	for _, want := range []string{"imported-tmpl", "argo", "clipped", strconv.Itoa(clusterListMaxBytes)} {
		if !strings.Contains(row.Error, want) {
			t.Errorf("the caller reads %q, which does not mention %q; they cannot tell a missing definition from a clipped one", row.Error, want)
		}
	}
}

// A definition the connector really does not have reads the same way, minus the
// clip: the row exists, and it does not blame a clip that did not happen.
func TestClusterImportNamesADefinitionTheNamespaceDoesNotHold(t *testing.T) {
	out := clusterImportOver(t, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{{
			Kind: "WorkflowTemplate", Name: "imported-tmpl", Namespace: "argo",
			ManifestYaml: []byte(importableTemplateYAML),
		}},
	}, []string{"imported-tmpl", "gone-last-week"})

	if out.Imported != 1 || len(out.Results) != 2 {
		t.Fatalf("importing one present and one absent name gave imported=%d rows=%d, want 1 and 2", out.Imported, len(out.Results))
	}
	absent := out.Results[1]
	if absent.Name != "gone-last-week" || absent.Status != importFailed {
		t.Fatalf("the absent name came back as %+v", absent)
	}
	if strings.Contains(absent.Error, "clipped") {
		t.Errorf("the caller reads %q, which blames a clip on a listing that was never clipped", absent.Error)
	}
}

// manifestsOfSize builds n definitions of `each` bytes of manifest, plus one of
// every extra size given, so a case can sit a byte either side of the budget.
func manifestsOfSize(n, each int, extra ...int) []*connectorv1.ListResourcesResult_Item {
	sizes := make([]int, 0, n+len(extra))
	for range n {
		sizes = append(sizes, each)
	}
	sizes = append(sizes, extra...)
	items := make([]*connectorv1.ListResourcesResult_Item, 0, len(sizes))
	for i, size := range sizes {
		items = append(items, &connectorv1.ListResourcesResult_Item{
			Kind:         "WorkflowTemplate",
			Name:         fmt.Sprintf("tmpl-%03d", i),
			Namespace:    "argo",
			ManifestYaml: bytes.Repeat([]byte("y"), size),
		})
	}
	return items
}

// clusterListOver runs POST /api/cluster/list against a connector that answers with res.
func clusterListOver(t *testing.T, res *connectorv1.ListResourcesResult) clusterListResponse {
	t.Helper()
	srv, connID := clusterFixture(t, res)
	body, _ := json.Marshal(clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	resp, err := http.Post(srv.URL+"/api/cluster/list", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out clusterListResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// clusterImportOver runs POST /api/cluster/import for names against a connector that answers with res.
func clusterImportOver(t *testing.T, res *connectorv1.ListResourcesResult, names []string) importBulkResponse {
	t.Helper()
	srv, connID := clusterFixture(t, res)
	body, _ := json.Marshal(clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo", Names: names,
	})
	resp, err := http.Post(srv.URL+"/api/cluster/import", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out importBulkResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// clusterFixture stands up a server whose one connector answers any ListResources with res.
func clusterFixture(t *testing.T, res *connectorv1.ListResourcesResult) (*httptest.Server, string) {
	t.Helper()
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "test-conn")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	servesArgoNamespace(t, mem, connID, "argo-a", "argo")
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	t.Cleanup(srv.Close)
	playConnector(d, connID, res)
	return srv, connID
}
